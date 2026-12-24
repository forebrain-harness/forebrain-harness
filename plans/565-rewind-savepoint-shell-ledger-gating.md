# Plan 565: Record shell writes in the rewind ledger and restore exact savepoint state under project gating

- **Generated and delivered by**: zhipuai/glm-5.4@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. Work only in the assigned worktree on its branch;
> never merge into `dev` or push. Do not edit `plans/README.md` unless your
> reviewer explicitly tells you to.
>
> **Drift check (run first)**: `git diff --stat ff290a5f3cd4469b6fbf4106b77b312d9f8465b3 -- <in-scope paths>` and `git status --porcelain -- <in-scope paths>`.

## Status

- **Priority**: P1
- **Effort**: L
- **Risk**: HIGH
- **Depends on**: none
- **Category**: bug
- **Planned at**: commit `ff290a5f3cd4469b6fbf4106b77b312d9f8465b3`, 2026-12-24
- **Worktree**: was `.worktrees/exec-565-savepoint-rewind` (branch `exec-565-savepoint-rewind`, created from `ff290a5f`) — rebased onto `a9c4a476`, fast-forwarded into `dev` as `8f7fc4d4` on 2026-12-24, worktree and branch removed (see Implementation Status)

## Why this matters

Today rewinding a conversation to before a message restores only files written by file tools (`edit_file`, `write_file`, `apply_patch`) — never files created, edited or deleted by `shell` commands, even though shell commands do much of the real editing and the workbench explicitly says shell changes are not undone. File-only rewind also has data-safety defects: restoring forces `0644` on mode and non-atomically overwrites, follows symlinks to external targets, silently truncates a file to 0 bytes when its snapshot file is missing, leaves half-restored files when file #N fails without persisting an undo record, and never prunes abandoned-branch `fb_file_changes` rows when a rewind is fixed. Meanwhile `shell_edit_diff` has gaps of its own: nothing in non-git directories, external tool writes eating the 5-file display cap before filtering, mutable `large` state shared across snapshots, and symlinked-directory paths dropped silently. This plan fixes all of these in one batch, records shell writes into the rewind ledger with durable snapshots, and opens file rewind to every non-batch conversation with a project root (coding or office, git or non-git) while keeping chat-only rewind everywhere.

## Owner contract (frozen rulings — do not reopen or reinterpret)

1. **Savepoint = before a user message**: file state before a given user message (`anchor_message_id` = `fb_messages.id` of that user message). No new manual/named savepoint entity.
2. **Shell writes go into `fb_file_changes`**: created, modified and deleted files from `shell` (including failed commands and whole-command git tree movers) are recorded with durable `before_snapshot` and `before_mode` (git-mode file permissions: `0644` vs executable `0755`, and symlink target where captured from git) so `Rewind` returns them to savepoint. Non-executable permission bits (`0600`, `0700`) are not tracked by git tree snapshots and are outside `before_mode` restoration (state this in maintenance notes, never claim `chmod 700` round-trips). Replaces old copy "Terminal command changes are not undone." / 「终端命令造成的改动不会撤回。」.
3. **File-level rewind open scope**: every conversation with an explicit non-empty project root, `NormalizeProjectType(projectType) != batch`, whose root directory still exists on disk — **both `coding` and `office`, git or non-git**. Non-git roots use a **standalone private `GIT_DIR` under `/tmp`** (never create, write, or use `alternates` of `<root>/.git`).
4. **Non-open sessions keep chat-only rewind (`mode=chat`)**: sessions with empty project root, `project_type == batch`, or missing root directory keep `chat` and lose `both`/`code` (`ErrSavepointUnsupported` → HTTP 409). They write no `fb_file_changes` rows and no pre-write snapshots (from either file tools or shell), and hide the workbench 变更文件 tab.
5. **All three modes `chat`, `code`, `both` are kept** (`RewindModeChat`, `RewindModeCode`, `RewindModeBoth`). Exact visibility semantics: `chat` and `both` hide/restore messages on Rewind/Undo and always write a `fb_rewinds` pending record (even `chat`, with `FilesJSON="[]"`, so `UndoRewind` can undo chat rewind); `code` touches files only and Undo of `code` restores files only. `chat` works regardless of scope.
6. **Gaps are persisted and shown**: `fb_savepoint_gaps` records paths snapshot tracking cannot restore (existing >20MB / unreadable files, blob read or snapshot save failure, per-command 2000-path cap overflow, symlinked-directory paths, budget exhaustion, watch before-snapshot failure) and shows them in `RewindDialog` (for `both`/`code`) and the workbench changed-files tab. Gaps carry `anchor_message_id` so abandoned-branch gaps are pruned alongside abandoned-branch ledger rows; gaps with `anchor_message_id == 0` are always shown and never branch-pruned. Gaps are cleared per path by `RevertFile` or by branch pruning (no automatic time-based clearing).
7. **`shell_edit_diff` existing defects D1–D6 are fixed in this batch** with the single decisions below.
8. **Project standing rules**:
   - Runtime DB verification is **SQLite only** (`FOREBRAIN_TEST_DATABASE_URL` unset so dialect-server tests skip). MySQL/PostgreSQL `dbx.SQL` arms, migrations and `schema_mysql.sql` / `schema_postgres.sql` must stay in exact parity, verified by **offline** SQL script tests that do not need a server. Do not start Docker or run `scripts/test-db.sh`.
   - Chinese and English UI copy must be idiomatic native wording (no translation-ese, no `file(s)`).
   - Do not write Claude Code or other competitor names in new comments/docs. Remove every `Claude Code` mention in `pkg/tool/shell_diff.go`, `pkg/tool/shell_tool.go`, `pkg/tool/file_tools.go`, `pkg/tool/diff_blocks.go` comments (comment text only, zero behavior change).
   - Never touch `DiffView.vue`, `ConversationTurn.vue`, `useChatStream.ts` diff accumulation or `pkg/turn/events.go` — `turn_diff_updated` and the 「本轮变更」 card are out of scope.

## `shell_edit_diff` D1–D6 (single frozen decision each — implement exactly these)

- **D1 Non-git directories have no shell diff**: `shellDiffRepoFor` returns nil outside git and `beginShellEditDiff` returns nil.
  - **Decision**: add standalone private repos (`shellDiffRepo.standalone = true`, `top = canonical root`, no `alternates`, empty seed index) and a 5th parameter `watchRoot string` on `beginShellEditDiff`. In `shell_tool.go`:
    - batch branch passes `watchRoot = ""` (batch card diff stays git-only, ledger disabled).
    - normal branch passes `watchRoot = ProjectRootFromContext(ctx)` when `ProjectRootFromContext(ctx) != ""` and `state.NormalizeProjectType(ProjectTypeFromContext(ctx)) != state.ProjectTypeBatch`, else `""`. This gives non-git non-batch project roots real shell card diffs on cards via standalone repo.
    - Ledger recording is gated separately by `st.savepointEnabled(ctx)` (`FileChangeRecorder != nil` + non-batch + non-empty root), so unit tests with `watchRoot` passed explicitly still control ledger writes through `recordShellLedger` which uses `r.watches` and `r.watchResults` — ledger only runs when `savepointEnabled` is true.
    - When `watchRoot == ""` outside git, `beginShellEditDiff` returns nil exactly as today (`shell_diff_test.go:295` stays valid).
- **D2 External tool writes filtered AFTER truncation**: `computeDiff` calls `dropExternalWrites` after `diffSince` capped `Files` at 5 and `MoreFiles`.
  - **Decision**: replace `diffSince` and `dropExternalWrites` with per-watch `computeWatchResult(ctx, before string, beforeSnap shellSnapState, cwd string, exclude map[string]struct{}, nestedExclude []string) (*watchDiffResult, error)` and a merged `computeDiff` that filters `exclude` before selecting display `Files` (details and formulas in Step 3 — there is only one filtering stage). Delete `dropExternalWrites` and `unavailableDiff` and `diffSince` (`grep -n "dropExternalWrites\|unavailableDiff\|diffSince("` in `pkg/tool` shows only `shell_diff.go` references them — verify with `rg` before deleting, and if any test references them update/remove that assertion in `shell_diff_test.go`).
- **D3 Count caps vs ledger**: `ShellEditDiff.ChangedFiles` stays capped at `shellDiffMaxChangedFiles = 200`; `turn_diff_updated` and `DiffView` are untouched. `MoreFiles` = `totalSurvivingCountAcrossWatches - len(mergedShownFiles)` (exact count of changed files not displayed, clamped `>= 0`). Ledger recording consumes untruncated `wr.records` up to `shellLedgerMaxPaths = 2000` per command, overflow → `gaps`.
- **D4 Whole-command git tree movers** (`shellCommandMovesGitTreeAlone(command)`): card keeps `run.skipped == true` and `diff.Skipped == true` with empty `Files` (`shell_diff_test.go:363-375`).
  - **Decision**: when `shellCommandMovesGitTreeAlone(command)` and `watchRoot != ""`, build `run` with `skipped: true` and populate `watches` (snapshots before/after) so ledger recording still captures working-tree file effects (`git reset --hard` contents restored; git HEAD/index not touched). When `watchRoot == ""`, return `&shellEditDiffRun{skipped: true}` with no watches exactly as today.
- **D5 `readBlob` 5MB cap vs 20MB hash cap**: ledger blob extraction reads up to `shellDiffMaxHashBytes` (20MB) via one `git cat-file --batch` streaming process per direction per repo (Step 4), never `readBlob`.
- **D6 Symlinked-directory paths silently dropped + shared mutable `r.large`/`r.largeChanged`**:
  - **Decision**: introduce `type shellSnapState struct { tree string; large map[string]string; symlink map[string]bool }` stored on `shellDiffRepo` as a single value field `lastSnap shellSnapState` (replaces `lastTree`, `large`, `largeChanged` on `shellDiffRepo`; `snapshot` returns `(shellSnapState, error)` — one struct return, never three parallel maps). `classifyChanged` returns `(kept []string, newLarge map[string]string, symlinkSkipped map[string]bool)`: `symlinkSkipped` holds rel paths skipped for `!shellDiffParentDirsReal(...)`. Ledger records every path in `afterSnap.symlink` (union with `beforeSnap.symlink` restricted to paths currently existing on disk — simply union both maps and filter `os.Stat` exists, dedup) into `gaps` with reason `"symlinked_dir"`. They never enter `kept`, `newLarge` or `wr.largeRel`, so card `Files`/`ChangedFiles`/`Unavailable` semantics for them are unchanged. Compute `largeChanged` per watch comparison from `beforeSnap.large` and `afterSnap.large` (never shared mutable cross-snapshot fields). In `shell_diff_test.go` the 3 `repo.snapshot(ctx)` calls at `:506, :507, :534` destructure into `(snap, err)` and read `snap.tree` where they previously read the string (`sed -n 500,540p` read them before editing).

## Current state (verified against `ff290a5f`)

### Rewind engine and ledger (`pkg/turn/rewind.go`, `pkg/state/rewind.go`, `pkg/state/session_store.go`)

- `pkg/turn/rewind.go`:
  - `RewindModeBoth="both"`, `RewindModeChat="chat"`, `RewindModeCode="code"` at `:20-24`; `normalizeRewindMode` at `:450-459` maps unknown to `both` (keep).
  - `RewindStore` (`:43`): `{Store *state.SessionStore; Runs *state.RunStore; Snap SnapshotWriter}`.
  - `Rewind` (`:128`): busy check, `UserMessageContent`, `FixPendingRewinds` (`:153`), file loop calling `restoreFile` (`:168`) **before** `InsertRewind` (`:203`), then `RewindEventStart`/`RewindMessagesFrom` when `mode == both || mode == chat` (`:182`). For `chat` today `InsertRewind` IS called with empty `FilesJSON` (whole body runs outside `if mode...` — verify at `sed -n 180,212p pkg/turn/rewind.go`: yes `rec` and `InsertRewind` at `:187-205` are outside the file block; preserve that so chat Undo works).
  - `UndoRewind` (`:216`): `undoFile` for `undos` in `rec.FilesJSON`, `RestoreRewoundMessages` when `rec.Mode == both || rec.Mode == chat` (`:242`), `DeleteRewind` last. Matches `Rewind` (`chat` restores messages, `code` does not).
  - `groupFileChanges` (`:340`) groups by exact `r.Path` taking first/last in row order. `previewFile` (`:353`) calls `restoredBytes` (`:422`) which returns `nil` when snapshot file unreadable — used for preview counts; for restore use strict `requiredBeforeContent` that errors instead of returning nil.
  - `restoreFile` (`:383`), `undoFile` (`:406`), `writeFileBytes` (`:445` `os.WriteFile(..., 0o644)`), `readFileBytes` (`:436`). `RevertFile` (`:283`) calls `restoreFile` then `DeleteFileChangePath`. Check `writeFileBytes(` callers with `rg -n "writeFileBytes" pkg/turn` before deleting/replacing.
- `pkg/state/rewind.go`:
  - `fileChangeInsertSQL` (`:35`), `deleteFileChangePathSQL` (`:43`), `insertRewindSQL` (`:87`), `pendingRewindSQL` (`:92`, `LIMIT 1`), `fixPendingRewindsSQL` (`:103`).
  - `changedFileColumns` (`:142`): `SELECT id, run_id, step_id, anchor_message_id, path, existed_before, before_snapshot, after_sha256, deleted, created_at_ms`, `changedFileFromSQLite` (`:143`) = `"\n\t\t FROM fb_file_changes WHERE session_id=?"`, `changedFileFromPostgres` (`:144`) with `$1`. `FileChangesSince` (`:207`) appends `` AND anchor_message_id>=? ORDER BY id ASC `` (PG `$2`) and `AllFileChanges` (`:217`) appends `` ORDER BY id ASC ``; `FileChangesForRunTree` (`:266`) builds its own clause using `changedFileColumns` + `FROM fb_file_changes WHERE session_id=$3` for PG — so keep `changedFileColumns` as a `dbx.SQL` or keep it as the exact column-list string WITHOUT `SELECT` prefix change that breaks `FileChangesForRunTree`: read `FileChangesForRunTree` at `sed -n 264,280p pkg/state/rewind.go` — it uses `changedFileColumns + changedFileFromSQLite + ...` and `changedFileColumns` currently starts with `SELECT`. Only append `, before_mode, origin` before `, created_at_ms` in `changedFileColumns` string — do not change its `SELECT ` prefix or `FROM` clauses, and update `queryFileChanges` `rows.Scan` to match. `FileChangesForRunTree` `ORDER BY` stays `id ASC` or can stay unchanged (only `FileChangesSince` and `AllFileChanges` change to `ORDER BY created_at_ms ASC, id ASC`).
  - `RecordFileChange` (`:182`) currently validates: nil store → `"record file change: session store unavailable"`, empty trimmed `SessionID` → `"record file change: empty session id"`, empty trimmed `Path` → `"record file change: empty path"`. Preserve all three exact error messages per row inside `RecordFileChanges` (validate all rows **before** opening transaction so no partial insert happens on invalid input).
  - `queryFileChanges` (`:313`), `DeleteFileChangePath` (`:338`). `pkg/state/rewind_test.go` exists (`package state`).
- `pkg/state/session_store.go:3239-3263` (`appendRowInTx`): at `:3247-3255` for `row.Role == "user" && row.Visibility == messageVisible` runs `q.ExecContext(ctx, fixPendingRewindsSQL.For(dbx.DialectOf(q)), row.SessionID)` inside caller transaction. Replace that `q.ExecContext` call with `s.fixPendingRewindsInTx(ctx, q, row.SessionID)` (compute `d` from `s.db` — `dbx.DialectOf(s.db)` — or pass `dbx.DialectOf(q)`; `q` in `appendRow` is `*dbx.Tx` and in `message_sync.go` `appendMessage` is `*dbx.Tx` — `dbx.DialectOf(q)` handles `*dbx.Tx` and `*sql.DB`; pass `dbx.DialectOf(q)`).
- `pkg/state/dbx`: `DialectOf(any)` (`dbx.go:158`) handles `*dbx.Tx` and `*sql.DB`; `Rebind(d, query)` (`dbx.go:97`) renumbers `?` → `$1..` **only** for Postgres and leaves SQLite/MySQL `?` unchanged; `Placeholders(d, start, n)` (`dbx.go:78`) returns `?,?` (SQLite/MySQL) or `$start..$start+n-1` (PG). Use **one rule everywhere in new code**: write all `dbx.SQL` arms with `?` placeholders (including Postgres arm), and call `dbx.Rebind(dbx.DialectOf(q), query)` at execution time so Postgres numbering is always generated fresh from 1 — zero `$1`/`?` mixing and zero manual offsets. (Existing static `dbx.SQL` arms we edit in place like `fileChangeInsertSQL`, `insertRewindSQL`, `pendingRewindSQL` keep their existing `$1..` PG spelling to minimize diff; **new** `dbx.SQL` constants created for gaps/pruning use `?` in all three arms + `dbx.Rebind` — or `dbx.SQL` with `$1` on PG executed directly without `dbx.Rebind`. Choose strictly: **for every NEW `dbx.SQL` constant in this plan, write all three arms using `?` and always execute via `query.For(d)` only when `d` is SQLite/MySQL, and `dbx.Rebind(d, query.For(d))` uniformly — `Rebind` is a no-op for SQLite/MySQL and converts `?`→`$n` for PG.** Use that single uniform call `q.ExecContext(ctx, dbx.Rebind(d, sqlObj.For(d)), args...)` for all new SQL in `rewind.go`.)

### SQL and file-naming architecture gates (`pkg/architecture`)

- `TestSQLiteStatementsUnchanged` (`sqlite_sql_test.go:22`): compares set of literal SQL (`dbx.SQL` `.SQLite` fields and first `BasicLit` string arg of `ExecContext`/`QueryContext`/`QueryRowContext`) against `pkg/architecture/testdata/sqlite_sql_snapshot.json`. Any `dbx.SQL` change requires regenerating via `go run ./scripts/sqlite-sql-snapshot` (run from worktree root).
- `TestStatementsHaveDialectArms` (`dialect_coverage_test.go:19`): flags raw `BasicLit` SQL strings naming `fb_` tables passed to query methods — EXCEPT files in `dialectAllowlist` (`pkg/architecture/dialect_coverage.go:46-70`), which **already includes `pkg/state/schema_migrations.go` whole-file allowance** (`:53-59`, verified). So migration v3 SQL inside `apply*` functions in `schema_migrations.go` can use plain `conn.ExecContext(ctx, ...)` like existing v2 migrations. Everywhere else (`pkg/state/rewind.go`) use `dbx.SQL` three-arm constants (with `?` in all three arms + `dbx.Rebind` at call time as specified above).
- Also pass: `TestEveryDBXSQLArmIsFilled` (all 3 arms non-empty in every `dbx.SQL`), `TestStateTablesExistInEveryDialectSchema` (`fb_savepoint_gaps` declared via `CREATE TABLE` line in all three `schema*.sql`), `TestNoBareHandleWrites`, `TestFanOutOnlyShrinks` (**correct name** — `pkg/architecture/cache_test.go:263`; `fanOutBudgets["tool"] = {9, 8}` must not grow: `pkg/tool` adds zero new `pkg/...` imports; `pkg/state` adds zero new `pkg/...` imports and never imports `tool`), `TestLayerCeiling` (`state` Layer 1 < `tool` Layer 2 < `turn` Layer 3; `gateway` Layer 5 test files exempt from fan-out scan which skips `_test.go`), `TestTestFilesCorrespondToProductionFiles` and `TestFileNamesHaveAtMostTwoUnderscores` (`cache_test.go:1560` and `:1585` — test filenames must match an existing sibling `.go` filename and contain at most 2 `_` total).

### Shell watcher (`pkg/tool/shell_diff.go`, `pkg/tool/shell_tool.go`)

- `shellDiffRepo` (`shell_diff.go:159`): `mu, top, seedIndex, excludeFile, objects, sha256, private, lastTree, large, largeChanged, failures, inflight`. `setup` at `:344` (`alternates` written at `:375`, `excludeFile` at `:384`, `seedIndex` copied at `:412`, `r.lastTree = tree` at `:431`). `snapshot` at `:509` (returns `r.lastTree` early at `:578, :590`, sets `r.lastLarge` does not exist yet — sets `r.large = newLarge; r.largeChanged = largeChanged` at `:594`, returns `tree` at `:628`). `snapshotFailed` at `:484` clears `private`, `lastTree`, `large`, `largeChanged`, increments `failures` (`shellDiffGiveUpAfter = 2`).
- `classifyChanged` at `:702`: skips `!shellDiffParentDirsReal` via `continue` (`:719`), tracks `newLarge` for files > `shellDiffMaxHashBytes` (20,000,000 bytes) or unreadable (`noteLarge` `:741` comparing `r.large`), returns `(kept, newLarge, largeChanged)`.
- `shellDiffTreeRecord` at `:776` (`sha1, sha2, status, path`); `diffSince` at `:811` (raw header format `:mode1 mode2 sha1 sha2 status\0path\0` — `parts[0]` mode1, `parts[1]` mode2, `parts[2]` sha1, `parts[3]` sha2, `parts[4][0]` status); `selectRecord` at `:909` (skips binary or `bytes.Equal` → `ok=false` → not in `Files`); `readBlob` at `:950` (5MB cap `shellDiffMaxBlobBytes`). `shellDiffMaxExamined = 50`, `shellDiffMaxFiles = 5`, `shellDiffMaxChangedFiles = 200`, `shellDiffFirstTimeout = 10s`, `shellDiffTimeout = 750ms`.
- `shellDiffWatch` at `:983` (`repo, before, cwd`); `shellEditDiffRun` at `:991` (`watches, token, skipped, left, shared, startedAt, externalWrites`); `beginShellEditDiff` at `:1084`; `computeDiff` at `:1122`; `finish` at `:1198` (non-failed `computeDiff(ctx)`, failed `computeDiff(dctx)` with 10s `WithoutCancel` timeout, early `Skipped` return `nil` on failed — preserve `Skipped` card note behavior: today `finish` returns `{Skipped:true}` on non-failed and `nil` on failed when `r.skipped` — check `shell_diff_test.go` expectations for skipped failed commands and keep current `finish` card return contract unchanged).
- `shell_tool.go`:
  - `NewShellTool` (`:96`) batch branch `beginShellEditDiff` at `:182`, normal branch at `:273`. Both inside `shellTool.Handle` where `ctx` carries `ConversationSessionIDFromContext`, `ProjectRootFromContext`, `ProjectTypeFromContext`, `TurnAnchorMessageIDFromContext`, `RunIDFromContext`, `ToolStepIDFromContext`.
  - `runSandboxedShellCommand(ctx context.Context, st *State, rt *AgentToolRuntime, req sandboxedShellRequest) (string, error)` signature at `:325` (`st *State` is parameter name).
  - Inside `runSandboxedShellCommand` returns **before** `:789`:
    - `:621` (`return "", runErr` on caller cancellation / non-timeout deadline exceeded of first run);
    - `:655` (`return "", runErr` on cancellation of escalated retry);
    - `sandbox denied` non-retry return around `:778` (`return "", sandboxDeniedCommandError(...)` — command ran in sandbox and failed);
    - `requestSandboxRetryApproval` error return around `:645` (if approval request failed after command ran — call ledger hook before returning too, or use a single deferred ledger hook that does NOT write `shell_edit_diff` card output and let `:789` only compute card diff!). **Cleanest**: install one `defer` in `runSandboxedShellCommand` right after `startedAt := time.Now()` (`:329`):
      - `ledgerDone := false` local flag; `finishCardAndLedger` runs card `finish` once (guarded by `cardFinished bool` inside `shellEditDiffRun.finish` itself so calling `finish` twice returns cached `*ShellEditDiff` — add `finished bool` and `cachedDiff *ShellEditDiff` fields on `shellEditDiffRun` and make `finish` idempotent!). Then:
        - keep `:789` as `if diff := req.editDiff.finish(ctx, req.command, exitCode, runErr); diff != nil { completionOutput["shell_edit_diff"] = *diff }`;
        - add `defer st.recordShellLedger(ctx, req.command, req.editDiff)` at `:330` (right after `startedAt := time.Now()`). Because `finish` is now idempotent and populates `watchResults` even when not called, the deferred `recordShellLedger` simply ensures `watchResults` exist (calling `finish` internally if not yet called on its own bounded `dctx`) and records ledger/gaps on **every** exit path of `runSandboxedShellCommand` (normal, timeout, cancel, denied, approval error), without ever modifying `completionOutput` or model-visible output on early return paths!
      - `finish` idempotency check on existing tests: `shell_diff_test.go` never calls `finish` twice on the same run expecting different results (verified via `rg -n "\.finish\(" pkg/tool/shell_diff_test.go` — tests create a new `run` per call; assert in test that calling `finish` twice returns equal result and does not duplicate ledger rows because `recordShellLedger` is called once via deferred flag per run — also guard `recordShellLedger` with `r.ledgerRecorded` bool + mutex or only called once from the single defer in `runSandboxedShellCommand` plus explicit calls in tests; store `ledgerRecorded bool` on `shellEditDiffRun` checked inside `recordShellLedger` to make double-call harmless in tests).

### File tools (`pkg/tool/file_tools.go`, `pkg/tool/state.go`)

- `SnapshotBeforeWrite` (`state.go:2914`) public signature `(ctx, absPath, content, existed) (string, error)`: returns `"", nil` when `!existed` or `HistoryDir() == ""`; writes `<HistoryDir>/<snapshotDirComponent(sessionID)>/<sha256(absPath)[:8 bytes hex]>/<UnixNano>.snapshot` with `0o600`. Used by file tools, `RewindStore.Snap` undo snapshots, and tests. Change only filename to `<sha256(content) hex>.snapshot` using temp file + `os.Link` (atomic create-if-absent; never write directly to the content-hash filename).
- `recordFileChange` (`state.go:2020`): single choke point called by all file-tool `recordFileChange` sites — stamp `SessionID/RunID/StepID/AnchorMessageID`, normalize `c.Path = resolveForLedger(c.Path)` (`resolveForLedger` at `tool_writes.go:209` calls `normalizeRootPath` at `state.go:2539` resolving symlinks of existing path or nearest existing parent).
- Pre-write `SnapshotBeforeWrite` sites in `file_tools.go`:
  - write_file `:1180` (record at `:1190`);
  - edit_file `:1436` (record at `:1444`);
  - apply_patch `:2040` (`absSnapshot`) and `:2046` (`moveSnapshot`), records at `:2056` (delete), `:2096` (move source delete), `:2102` (move dest), `:2110` (normal write).
- Mode capture for file tools: file tools read pre-write bytes with `os.ReadFile` (follows symlink to target content) and then `atomicWrite` (`:1246`) uses `os.Rename(tmpPath, target)` which **replaces** a symlink with a regular file containing those bytes. Therefore for file-tool ledger rows set `BeforeMode = beforeRegularFileMode(abs, existed)` which returns `int(os.FileMode(perm)) | 0o100000` using `os.Stat` (following symlink to the regular file whose bytes were snapshotted; fallback `0o100644` = 33188 when `!existed` or stat fails). Never store `0120000` for file-tool rows because `BeforeSnapshot` holds regular file bytes, not a link target.

### Gateway, TUI and frontend facts

- Gateway `pkg/gateway/api_extra_subagents.go`:
  - `rewindStore()` at `:496` (returns `&turn.RewindStore{...}` at `:504`); 6 handlers at `:526-688` call `s.rewindStore()` before `s.rewindRoute(w, r)`. `rewindRoute` (`:508`) returns 404 if unowned via `sessionOwned`.
  - `handleSessionRewind` 409 mapping at `:576-584` (`errors.Is(err, turn.ErrRewindBusy)` → `http.Error(w, "session_busy", http.StatusConflict)` — read exact lines before editing and add a separate `else if errors.Is(err, turn.ErrSavepointUnsupported)` branch returning `http.Error(w, "savepoint_unsupported", http.StatusConflict)`).
  - `s.projectStore()` (`server.go:240`) nil-safe; `ps.SessionProjectType(ctx, sid)` (`project_store.go:1091`) and `ps.ProjectForSession(ctx, sid)` (`:1123`, returns `(Project, bool, error)` value struct); `hostDirExists(root)` (`host_dirs.go:317`); `session_files.go:69` uses same `ProjectForSession` lookup.
  - Session detail `pkg/gateway/api_extra_sessions.go:425-452` writes `{"id","title","project_type","project"}` with `project` map having `"root"`. Frontend `chatSession` (`api.ts:3437`) uses axios `api.get` → response interceptor `toCamelCase` (`api.ts:2826`) → `sessionInfo.savepointSupported` and `sessionInfo.projectType`.
- TUI `pkg/tui/chat_session.go`:
  - `RewindEngine()` at `:1496` takes no `sessionID`; engine `ResolveScope(ctx, sessionID)` receives `sessionID` from `Rewind`/`PreviewRewind`.
  - `s.projectStoreFor()` (`:739`), `s.ProjectID` (`:109`), `store.SessionProjectTypeKnown` (`project_store.go:1107`), `store.Get(ctx, id)` (`project_store.go:710`, returns `(Project, error)` value struct `p.Root`), `s.conversationRunner(sessionID)` (`chat_session.go:1443`), `runnerProjectRoot(r)` (`:47`), `r.ProjectType()` (`runner.go:3739` returns `string` non-empty normalized).
- TUI `pkg/tui/commands.go` `/rewind` (`:3392-3538`): `MultiSelect` title at `:3504` has `"Terminal command changes are not undone."`; `modes` array at `:3482`; summary at `:3528-3534`. Tests pinning summary text: grep `"rewind to undo"` in `pkg/tui` — update only if a test pins changed text (keep `both`/`code` summary strings unchanged; add a separate `chat` branch `fmt.Sprintf("Rewound conversation to before “%s” /rewind to undo", quoted)` and grep tests for that string to verify no collision).
- `pkg/tui/run_test.go`: `rewindTestSession` (`:7873` area, `RewindEngine()` at `:7875`), `rewindSelector` (`:7877` matches `SelectRich` items by `item.Label == step.value` in order of `richSteps`; `MultiSelect` returns all labels). `TestHandleRewindRestoresAndUndoes` at `:7917` builds `eng := &turn.RewindStore{Store: store, Runs: runs, Snap: tools}` (`:7940` area).
- Frontend:
  - `api.ts`: `RewindFile` `:2181`, `RewindPreview` `:2189`, `ChatSessionInfo` `:1942`, `rewind` `:3964` (`if (r.status === 409) throw new Error('session_busy')`), `sessionFileChanges` `:3990` (uses `gatewayFetch`, no camelCase). `getErrorMessage` in `api.ts` returns error message. `t(key, params)` exported from `@/locales` (`locales/index.ts:5623`) — `locales/index.ts` imports only `vue`, so `api.ts` CAN import `t` from `@/locales` safely? Check if `locales` or any module it imports imports `api.ts` — `locales/index.ts` imports only `computed, readonly, ref` from `vue` (verified `:1`), so no cycle: import `{ t } from '@/locales'` in `api.ts` or map in callers. Mapping in callers (`ChatView.vue`, VS Code `App.vue` — both already have `t` in setup scope) is simpler and avoids any dependency direction change; use caller mapping.
  - `RewindDialog.vue`: props `message, preview, busy, error`; emits `restore {mode, keepPaths}`; `modes` static array `:95`; `mode = ref('both')` `:101`.
  - `ChangedFilesTab.vue`: `props = { scope: WorkspaceScope }` (`:93` area); `watch(sessionId, ...)` (`:168`); `confirmRevert` catch does `void getErrorMessage(cause); revertTarget.value = null`; `ConfirmDialog` has props `open, title, message, confirmLabel, danger, typedConfirm` (`ConfirmDialog.vue:43`) and `pre-line` message styling.
  - `ChatWorkbench.vue`: `<ChangedFilesTab :scope="scope" />` at `:111`; props `hideChanges`, `rootPath` (`:164`), `streaming` (`:166`).
  - `ChatView.vue`: `<ChatWorkbench ... :hide-changes="notACodeConversation" ...>` at `:596`; `notACodeConversation` at `:843` returns true for `office || batch`; `<RewindDialog>` at `:631`; `applyRewind` at `:1080` (sets `rewindError.value = getErrorMessage(cause)` in catch).
  - `editors/vscode/webview/src/App.vue`: `<ChatWorkbench ... :hide-changes="notACodeConversation" ...>` at `:319`; `<RewindDialog>` at `:369` (preview prop `rewindPreview`); `sessionInfo` ref at `:1147` (`ChatSessionInfo | null`, set from `forebrainApi.chatSession` at `:1152`); `restoreRewind` at `:1280`; `notACodeConversation` at `:1535` (office/batch). `App.vue` uses `t` from `useI18n()` — verify `rg -n "const \{ t \}" editors/vscode/webview/src/App.vue` (exists; otherwise `useI18n` destructuring — use whichever identifier is in scope in `<script setup>`).
  - Tests that pin current values:
    - `ChangedFilesTab.test.ts:20` mock array, `:41` asserts `'本会话用文件工具改过的文件。'`.
    - `ChatWorkbench.test.ts:50` `.mockResolvedValue([])`.
    - `ChatView.test.ts:1647,1673` `rewindPreview` mocks without `savepointSupported` → make `RewindPreview.savepointSupported?: boolean` optional in TS.

## Commands you will need

Run from worktree root after Step 0 setup (`MAIN=/Users/doudou/workspace/unionj-cloud/forebrain-harness`, `export PKG_CONFIG_PATH="$MAIN/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`, `export FOREBRAIN_HOME="$(mktemp -d)"`, leave `FOREBRAIN_TEST_DATABASE_URL` unset):

| Purpose | Command | Expected on success |
| :--- | :--- | :--- |
| Worktree setup | symlink `third_party/pdfium`, copy `pkg/gateway/dist`, `pnpm install --frozen-lockfile` | exit 0 |
| SQL snapshot regen | `go run ./scripts/sqlite-sql-snapshot` | `wrote N statements to pkg/architecture/testdata/sqlite_sql_snapshot.json` |
| Format / vet | `gofmt -l cmd pkg third_party plugins` | empty output |
| Vet packages | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/state ./pkg/turn ./pkg/tool ./pkg/gateway ./pkg/tui` | exit 0 |
| Core state/turn/arch tests | `CGO_ENABLED=1 go test -tags fts5 ./pkg/state ./pkg/turn ./pkg/architecture -count=1` | all `ok`, exit 0 |
| Tool tests | `CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -count=1 -timeout 20m` | `ok`, exit 0 |
| Gateway focused | `CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'Rewind|FileChange|Session|Deliverable|Shell' -count=1 -timeout 15m` | `ok`, exit 0 |
| TUI focused | `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'Rewind|Command|Deliverable' -count=1 -timeout 10m` | `ok`, exit 0 |
| Frontend typecheck | `cd frontend && pnpm typecheck` | exit 0 |
| Frontend focused vitest | `cd frontend && pnpm exec vitest run src/components/workbench/ChangedFilesTab.test.ts src/components/chat/ChatWorkbench.test.ts src/components/chat/RewindDialog.test.ts src/views/ChatView.test.ts` | all pass (never `pnpm test -- <file>`) |
| VS Code webview | `cd editors/vscode/webview && pnpm typecheck && pnpm exec vitest run` | exit 0, all pass |

## Scope

**In scope (the only files you may modify)**:
- `pkg/state/schema.sql`, `pkg/state/schema_mysql.sql`, `pkg/state/schema_postgres.sql`, `pkg/state/schema_migrations.go`, `pkg/state/schema_migrations_test.go`, `pkg/state/rewind.go`, `pkg/state/rewind_test.go`, `pkg/state/session_store.go`, `pkg/state/artifact_store.go` (comments only)
- `pkg/architecture/testdata/sqlite_sql_snapshot.json` (regenerated by `go run ./scripts/sqlite-sql-snapshot` only — never hand-edited)
- `pkg/turn/rewind.go`, `pkg/turn/rewind_test.go`
- `pkg/tool/state.go`, `pkg/tool/file_tools.go`, `pkg/tool/shell_diff.go`, `pkg/tool/shell_tool.go`, `pkg/tool/diff_blocks.go` (comments only), `pkg/tool/shell_diff_test.go`, `pkg/tool/shell_tool_test.go`, `pkg/tool/file_tools_test.go`, `pkg/tool/skill_catalog_test.go`, plus any other existing `pkg/tool/*_test.go` found by `rg -l "SetFileChangeRecorder" pkg/tool` whose test ctx only needs `WithProjectRoot` added (list every such extra file in your final report).
- `pkg/gateway/api_extra_subagents.go`, `pkg/gateway/api_extra_sessions.go`, `pkg/gateway/http_server_test.go`, `pkg/gateway/api_routes_test.go` (handler tests — `api_routes_test.go` already has rewind HTTP tests at `:7235-7290` including chat-rewind Undo at `:7281-7285`; adding tests here keeps pairing with `api_routes.go`)
- `pkg/tui/chat_session.go`, `pkg/tui/commands.go`, `pkg/tui/run_test.go`
- `frontend/src/lib/api.ts`, `frontend/src/locales/index.ts`
- `frontend/src/components/chat/RewindDialog.vue`, `frontend/src/components/chat/RewindDialog.test.ts` (create)
- `frontend/src/components/workbench/ChangedFilesTab.vue`, `frontend/src/components/workbench/ChangedFilesTab.test.ts`
- `frontend/src/components/chat/ChatWorkbench.vue`, `frontend/src/components/chat/ChatWorkbench.test.ts`
- `frontend/src/views/ChatView.vue`, `frontend/src/views/ChatView.test.ts`
- `editors/vscode/webview/src/App.vue`, `editors/vscode/webview/src/App.test.ts`

**Out of scope (do NOT touch)**:
- `frontend/src/components/DiffView.vue`, `frontend/src/components/chat/ConversationTurn.vue`, `frontend/src/composables/useChatStream.ts`, `pkg/turn/events.go`, `pkg/tui/render.go`, `pkg/tui/reducer.go`.
- `pkg/turn/deliverables.go` (existing deliverables tests must pass unchanged — `shellChangedPaths` stays as-is).
- `pkg/tool/tool_writes.go`, `pkg/tool/workspace.go`.
- `plans/README.md` and `plans/565-*.md` in worktree commits.

## Git workflow

- Worktree `.worktrees/exec-565-savepoint-rewind`, branch `exec-565-savepoint-rewind` from `ff290a5f`.
- Commit per logical step with `-s` (DCO). Commit message style from `git log -5` plus final footer line `Generated and delivered by: <provider>/<ModelName>@<effort>` copied verbatim from your UI footer Model and Effort values. Run `bash scripts/check-commit-message.sh <msg-file>` (read script header for exact invocation) before committing. Never push, never merge to `dev`.

## Steps

### Step 0: Worktree setup and baseline reproduction

Setup:
```bash
cd .worktrees/exec-565-savepoint-rewind
MAIN=/Users/doudou/workspace/unionj-cloud/forebrain-harness
if [ ! -e third_party/pdfium ]; then ln -s "$MAIN/third_party/pdfium" third_party/pdfium; fi
mkdir -p pkg/gateway/dist
cp -R "$MAIN/pkg/gateway/dist/." pkg/gateway/dist/
export PKG_CONFIG_PATH="$MAIN/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export FOREBRAIN_HOME="$(mktemp -d)"
ls "$PKG_CONFIG_PATH"
pnpm install --frozen-lockfile
git diff --stat ff290a5f3cd4469b6fbf4106b77b312d9f8465b3
```
Expected: `ls "$PKG_CONFIG_PATH"` succeeds, `pnpm install` exit 0, `git diff` empty.

Write failing baseline tests first (using only types that already exist at baseline so they compile on baseline):

1. `pkg/turn/rewind_test.go`:
   - `TestRewindRestoresModeAndNeverWritesThroughSymlink`: subtest `mode`: create file at savepoint with mode `0755` (`os.WriteFile` then `os.Chmod(path, 0o755)`) and save `BeforeSnapshot` bytes; then `os.Remove(path)` and recreate with `os.WriteFile(path, []byte("after"), 0o600)` so current inode mode is definitely `0600`; record ledger row `ExistedBefore: true` and run `Rewind(both)` asserting `Perm() == 0o755` → baseline `os.WriteFile` leaves `0600 ≠ 0755` so it fails deterministically on baseline. After Step 1 adds `FileChange.BeforeMode`, set `BeforeMode: 0o100755` on this row so it also passes at Step 2 (where default `BeforeMode` for `0` would be `0644` — NF6 closed). Subtest `symlink`: create external `victim.txt` (`"VICTIM"`), symlink `path -> victim.txt`, ledger `BeforeSnapshot` holds `"ORIGINAL"` regular content → `Rewind(both)` baseline overwrites `victim.txt` with `"ORIGINAL"` via symlink follow; assert `victim.txt` still equals `"VICTIM"` and `path` is now a regular file with `"ORIGINAL"` (fails on baseline).
   - `TestRewindMissingSnapshotNeverTruncates`: `BeforeSnapshot: "/nonexistent/snap"` → assert `Rewind` returns error and file content unchanged (baseline returns nil error and zeroes file — fails).
2. `pkg/tool/shell_tool_test.go` `TestShellToolRecordsChangesForRewind`: pattern from `shell_tool_test.go:1477-1495` (`NewShellTool` with `Cfg: &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess}`), `st.SetHistoryDir(...)`, `st.SetFileChangeRecorder(rec)` with a simple `recordingFileChanges` recorder (check `file_tools_test.go` `recordingFileChanges` — it's in the same package `tool` so `shell_tool_test.go` can use `recordingFileChanges` directly if it implements `RecordFileChange` — verify `rg -n "type recordingFileChanges" pkg/tool` and reuse it!). Context: `WithConversationSessionID(WithProjectRoot(WithProjectType(context.Background(), "coding"), root), "sess-shell")` plus `WithTurnAnchorMessageID(ctx, 42)`. Run `printf 'hi\n' > made.txt` via `shellTool.Handle`. Assert `len(rec.got) >= 1` with `made.txt` row `ExistedBefore == false`. Baseline fails (`len(rec.got) == 0`).

Run and save failing output:
```bash
CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -run 'TestRewindRestoresMode|TestRewindMissingSnapshot' -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run TestShellToolRecordsChangesForRewind -count=1
```
Expected: FAIL on baseline for the stated reasons.

### Step 1: State schema v3, store API, branch pruning, gaps (`pkg/state`)

Files: `pkg/state/schema.sql`, `pkg/state/schema_mysql.sql`, `pkg/state/schema_postgres.sql`, `pkg/state/schema_migrations.go`, `pkg/state/schema_migrations_test.go`, `pkg/state/rewind.go`, `pkg/state/rewind_test.go`, `pkg/state/session_store.go`, `pkg/state/artifact_store.go` (comments only), `pkg/architecture/testdata/sqlite_sql_snapshot.json` (regenerated via script).

1. **Schema files and migration v3**:
   - `stateSchemaVersion = 3` in `pkg/state/schema_migrations.go`; append to `stateSchemaMigrations`:
     `{version: 3, apply: applySavepointLedgerV3SQLite, applyMySQL: applySavepointLedgerV3MySQL, applyPostgres: applySavepointLedgerV3Postgres}`.
   - New columns on `fb_file_changes` — placed **right after `deleted` and immediately before `created_at_ms`** in all three `CREATE TABLE` scripts:
     - `before_mode`: SQLite `INTEGER NOT NULL DEFAULT 33188`, MySQL `BIGINT NOT NULL DEFAULT 33188`, Postgres `BIGINT NOT NULL DEFAULT 33188` (`33188` = decimal of octal `0100644`).
     - `origin`: SQLite `TEXT NOT NULL DEFAULT 'file_tool'`, MySQL `VARCHAR(32) NOT NULL DEFAULT 'file_tool'`, Postgres `TEXT NOT NULL DEFAULT 'file_tool'`.
   - New column on `fb_rewinds` — appended **after `created_at_ms`** at end of `CREATE TABLE fb_rewinds` in all three scripts:
     - `keep_paths_json`: SQLite `TEXT NOT NULL DEFAULT ''`, MySQL `LONGTEXT NOT NULL DEFAULT ('')` (matches `schema_mysql.sql:194` `before_snapshot LONGTEXT NOT NULL DEFAULT ('')`), Postgres `TEXT NOT NULL DEFAULT ''`.
   - New table `fb_savepoint_gaps` in all three scripts (`CREATE TABLE fb_savepoint_gaps (` at start of line so `schemaTableNames` sees it):
     - columns: `id` (`INTEGER PRIMARY KEY AUTOINCREMENT` SQLite / `BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY` MySQL / `BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY` Postgres); `session_id` (`TEXT NOT NULL` SQLite/PG, `VARCHAR(191) NOT NULL` MySQL); `anchor_message_id` (`INTEGER` SQLite `NOT NULL DEFAULT 0` / `BIGINT NOT NULL DEFAULT 0` MySQL & PG); `path` (`TEXT NOT NULL` all); `reason` (`TEXT NOT NULL` all); `created_at_ms` (`INTEGER NOT NULL` SQLite / `BIGINT NOT NULL` MySQL & PG);
     - options: `) STRICT;` SQLite; `) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;` MySQL; `);` PG;
     - FK: SQLite and PG inline on `session_id` (`REFERENCES fb_sessions(id) ON DELETE CASCADE` SQLite, `REFERENCES fb_sessions (id) ON DELETE CASCADE` PG); MySQL no inline FK in `CREATE TABLE` — add `ALTER TABLE fb_savepoint_gaps ADD CONSTRAINT fk_fb_savepoint_gaps_session_id FOREIGN KEY (session_id) REFERENCES fb_sessions(id) ON DELETE CASCADE;` at the bottom of `schema_mysql.sql` in the FK `ALTER TABLE` block alongside `fk_fb_file_changes_session_id`.
     - Index `idx_fb_savepoint_gaps_session` on `(session_id, anchor_message_id)` only (`CREATE INDEX idx_fb_savepoint_gaps_session ON fb_savepoint_gaps (session_id, anchor_message_id);`) in all three scripts. Do **not** index `path` on `fb_savepoint_gaps`.
   - Migration v3 functions in `schema_migrations.go` (called with `conn *sql.Conn`; `schema_migrations.go` is in `dialectAllowlist` at `dialect_coverage.go:53-59` so plain `conn.ExecContext(ctx, ...)` DDL literals are allowed there):
     - `applySavepointLedgerV3SQLite`: `ALTER TABLE fb_file_changes ADD COLUMN before_mode INTEGER NOT NULL DEFAULT 33188`; `ALTER TABLE fb_file_changes ADD COLUMN origin TEXT NOT NULL DEFAULT 'file_tool'`; `ALTER TABLE fb_rewinds ADD COLUMN keep_paths_json TEXT NOT NULL DEFAULT ''`; `CREATE TABLE fb_savepoint_gaps (...)` (plain `CREATE TABLE`, inline SQLite FK, `) STRICT`); `CREATE INDEX idx_fb_savepoint_gaps_session ON fb_savepoint_gaps (session_id, anchor_message_id)`. Return wrapped errors on first failure (return directly — dispatcher wraps with migration version).
     - `applySavepointLedgerV3MySQL`: 3 `ALTER TABLE ... ADD COLUMN` (MySQL types `BIGINT`/`VARCHAR(32)`/`LONGTEXT NOT NULL DEFAULT ('')`), `CREATE TABLE fb_savepoint_gaps (...)` with `ENGINE=InnoDB ...` and no inline FK, `CREATE INDEX idx_fb_savepoint_gaps_session ...`, then `ALTER TABLE fb_savepoint_gaps ADD CONSTRAINT fk_fb_savepoint_gaps_session_id ...` last.
     - `applySavepointLedgerV3Postgres`: 3 `ALTER TABLE ... ADD COLUMN` (`BIGINT`/`TEXT`/`TEXT NOT NULL DEFAULT ''`), `CREATE TABLE fb_savepoint_gaps` (PG identity PK + inline FK), `CREATE INDEX idx_fb_savepoint_gaps_session ...`.
2. **`pkg/state/rewind.go` structs and SQL**:
   - Add `SavepointScopeSupported(projectType, projectRoot string) bool` (`strings.TrimSpace(projectRoot) != "" && NormalizeProjectType(projectType) != ProjectTypeBatch`).
   - `FileChange` add `BeforeMode int`, `Origin string`, `CreatedAtMs int64`. `FileChangeRow` add `BeforeMode int`, `Origin string`.
   - `fileChangeInsertSQL` all 3 arms → 12 columns `(session_id, run_id, step_id, anchor_message_id, path, existed_before, before_snapshot, after_sha256, deleted, before_mode, origin, created_at_ms)` (keep PG `$1..$12` explicit in Postgres arm, `?` in SQLite/MySQL).
   - `changedFileColumns` string: insert `before_mode, origin, ` immediately before `created_at_ms` (so it stays `SELECT id, ..., deleted, before_mode, origin, created_at_ms` — `FileChangesForRunTree` also uses `changedFileColumns`, so keep its `SELECT ` prefix intact). Update `queryFileChanges` `rows.Scan` to scan `before_mode, origin` right after `deleted` and before `&r.CreatedAtMs` (scan `beforeMode` into `int` local or `&r.BeforeMode`).
   - `FileChangesSince` and `AllFileChanges`: change only the tail `ORDER BY` strings to `ORDER BY created_at_ms ASC, id ASC` (`FileChangesSince` PG tail `AND anchor_message_id>=$2 ORDER BY created_at_ms ASC, id ASC`). Do not touch `FileChangesForRunTree` SQL.
   - `RecordFileChange(ctx, c)` delegates to `RecordFileChanges(ctx, []FileChange{c})`.
   - `RecordFileChanges(ctx, changes []FileChange) error`:
     - if `s == nil || s.db == nil` return `"record file change: session store unavailable"`; if `len(changes) == 0` return `nil`.
     - Validate and normalize every element into a local `norm` slice **before** `dbx.BeginTx`: `sessionID := strings.TrimSpace(c.SessionID)` → if empty return `"record file change: empty session id"`; `path := strings.TrimSpace(c.Path)` → if empty return `"record file change: empty path"`; `origin := c.Origin` (if `""` → `"file_tool"`); `beforeMode := c.BeforeMode` (if `<= 0` → `33188`); `createdAtMs := c.CreatedAtMs` (if `<= 0` → `time.Now().UnixMilli()`).
     - Open `tx, err := dbx.BeginTx(ctx, s.db, nil)` (`defer tx.Rollback()`), loop `tx.ExecContext(ctx, fileChangeInsertSQL.For(dbx.DialectOf(tx)), ...)`, `return tx.Commit()`.
   - `RewindRecord` add `KeepPathsJSON string`. `insertRewindSQL` (all 3 arms) appends `keep_paths_json` at end (`VALUES(?,?,?,?,?,?,?,?,?)` / `$1..$9`); `pendingRewindSQL` appends `keep_paths_json` to SELECT list; update `InsertRewind` args and `PendingRewind` `Scan(&rec.ID, ..., &rec.CreatedAtMs, &rec.KeepPathsJSON)` (match SELECT column order!).
3. **Branch pruning `fixPendingRewindsInTx` — one deterministic placeholder rule**:
   - Rule for all new SQL constants in `pkg/state/rewind.go`: write `?` in all three `dbx.SQL` arms and execute via `q.ExecContext(ctx, dbx.Rebind(d, sqlObj.For(d)), args...)` / `q.QueryContext(ctx, dbx.Rebind(d, sqlObj.For(d)), args...)` with `d = dbx.DialectOf(q)` (or explicit `d` passed in). `dbx.Rebind` is a no-op on SQLite/MySQL and numbers `?` → `$1, $2, ...` on Postgres. Never put `$1` inside these new `dbx.SQL` strings.
   - New `dbx.SQL` constants (`?` in all 3 arms):
     - `allPendingRewindsForFixSQL`: `SELECT mode, anchor_message_id, keep_paths_json FROM fb_rewinds WHERE session_id=? AND state='pending'`.
     - `deleteAbandonedFileChangesBaseSQL`: `DELETE FROM fb_file_changes WHERE session_id=? AND anchor_message_id>=?` (no trailing space issues — trim then append).
     - `deleteAbandonedGapsSQL`: `DELETE FROM fb_savepoint_gaps WHERE session_id=? AND anchor_message_id>=? AND anchor_message_id>0` (`anchor_message_id>0` excludes zero-anchor gaps from branch pruning — matches Owner contract #6 and `SavepointGapsSince`).
   - `func (s *SessionStore) fixPendingRewindsInTx(ctx context.Context, q dbtx, sessionID string) error` (`d := dbx.DialectOf(q)` — `q` from `appendRowInTx` is `*dbx.Tx` so `DialectOf` returns correct dialect; pass `d` explicitly if `q` is ever plain `*sql.Tx`):
     1. Query `rows, err := q.QueryContext(ctx, dbx.Rebind(d, allPendingRewindsForFixSQL.For(d)), sessionID)`; scan all rows into `[]struct{mode string; anchor int64; keepJSON string}`; `rows.Close()` and check `rows.Err()` **before** any `ExecContext`.
     2. For each pending row `r`:
        - Delete abandoned gaps: `q.ExecContext(ctx, dbx.Rebind(d, deleteAbandonedGapsSQL.For(d)), sessionID, r.anchor)` (runs for all modes `chat`/`code`/`both`, excludes `anchor=0` rows).
        - Only when `r.mode == "both" || r.mode == "code"`:
          - unmarshal `keepJSON` into `[]string` (`json.Unmarshal` error → `keep = nil`); build deduped non-empty `[]string` of trimmed non-empty strings `keep` (`k := strings.TrimSpace(...); if k != ""` dedup via set — `Rewind` stores already-trimmed non-empty `keepPaths`, trim here defensively too).
          - Build **ONE single `DELETE` string** using `?` placeholders only: start `query := deleteAbandonedFileChangesBaseSQL.For(d)` — wait: `.For(d)` for PG must also use `?` here, which it does per our rule above (all 3 arms written with `?`) — `query := strings.TrimSpace(deleteAbandonedFileChangesBaseSQL.For(d))`; append `" AND"` + chunks of `" path NOT IN (?,?,...)"` with at most 400 `?` per `NOT IN` chunk (`strings.TrimRight(strings.Repeat("?,", n), ",")`), concatenating each chunk as another `AND path NOT IN (...)` in the **same** string; then `args := append([]any{sessionID, r.anchor}, keepAsAny...)`, and `q.ExecContext(ctx, dbx.Rebind(d, query), args...)`. Because all chunks are in one `AND` chain inside one DELETE, a path is deleted only when it is absent from **every** chunk — `keepPaths` never get deleted.
     3. After loop run `q.ExecContext(ctx, fixPendingRewindsSQL.For(d), sessionID)` (existing `fixPendingRewindsSQL` has explicit `$1` on PG — keep calling it directly with `.For(d)` without `dbx.Rebind`).
   - Update `appendRowInTx` (`session_store.go:3252`): replace `if _, err := q.ExecContext(ctx, fixPendingRewindsSQL.For(dbx.DialectOf(q)), row.SessionID); err != nil {` with `if err := s.fixPendingRewindsInTx(ctx, q, row.SessionID); err != nil {`.
   - Exported `FixPendingRewinds(ctx, sessionID)`:
     - validate store non-nil and `sessionID` non-empty? Keep behavior for empty sessionID harmless (`WHERE session_id=''`) — run `tx, err := dbx.BeginTx(ctx, s.db, nil)`, `defer tx.Rollback()`, `if err := s.fixPendingRewindsInTx(ctx, tx, sessionID); err != nil { return err }`, `return tx.Commit()`.
4. **Gaps store methods** (`pkg/state/rewind.go`, new `dbx.SQL` with `?` in all 3 arms + `dbx.Rebind` on execute):
   - `type SavepointGap struct { Path string \`json:"path"\`; Reason string \`json:"reason"\`; AnchorMessageID int64 \`json:"-"\`; CreatedAtMs int64 \`json:"-"\` }`.
   - `deleteSavepointGapPathSQL`: `DELETE FROM fb_savepoint_gaps WHERE session_id=? AND path=?`.
   - `insertSavepointGapSQL`: `INSERT INTO fb_savepoint_gaps(session_id, anchor_message_id, path, reason, created_at_ms) VALUES(?,?,?,?,?)`.
   - `RecordSavepointGaps(ctx, sessionID string, gaps []SavepointGap) error`: nil store error; empty `gaps` return nil; `dbx.BeginTx`; dedup by `path` in input map; cap 2000 entries; per entry delete `(session_id, path)` then insert (`anchor_message_id` = `g.AnchorMessageID`, `created_at_ms` = `g.CreatedAtMs` or `time.Now().UnixMilli()` if `<= 0`); `tx.Commit()`.
   - `selectSavepointGapsCols` or two full `dbx.SQL` SELECT constants (simpler — write 2 explicit `dbx.SQL` constants):
     - `savepointGapsForSessionSQL`: `SELECT path, reason, anchor_message_id, created_at_ms FROM fb_savepoint_gaps WHERE session_id=? ORDER BY created_at_ms ASC, id ASC`.
     - `savepointGapsSinceSQL`: `SELECT path, reason, anchor_message_id, created_at_ms FROM fb_savepoint_gaps WHERE session_id=? AND (anchor_message_id>=? OR anchor_message_id=0) ORDER BY created_at_ms ASC, id ASC` (**includes `anchor_message_id=0`** so zero-anchor gaps are visible in previews, while `deleteAbandonedGapsSQL` never prunes them).
     - helpers `SavepointGapsForSession(ctx, sessionID)` and `SavepointGapsSince(ctx, sessionID, anchorMessageID)` returning `[]SavepointGap` (`make([]SavepointGap, 0)` non-nil slice).
   - `DeleteSavepointGap(ctx, sessionID, path string) error` using `deleteSavepointGapPathSQL` inside `dbx.Exec`? `dbx.Exec` only runs raw on SQLite — on MySQL/PG it opens a short tx, which is fine (existing `DeleteFileChangePath` uses `dbx.Exec` at `rewind.go:340` — match `DeleteFileChangePath` style with `dbx.Exec(ctx, s.db, dbx.Rebind(d, deleteSavepointGapPathSQL.For(d)), ...)`).
5. **Migration tests & offline schema parity test** (`pkg/state/schema_migrations_test.go`):
   - Update every test in `schema_migrations_test.go` that stamps `user_version < 3` on a DB originally created by current `Open` (grep `stampSchemaVersion(` — at least `TestAttemptCacheColumnsMigrationFromV1` at `:288` and `TestZCodeGLM54WindowCorrectionMigration` at `:367`; check all matches including ones stamping `0` or `1`):
     - before `stampSchemaVersion`, execute `ALTER TABLE fb_file_changes DROP COLUMN before_mode`, `ALTER TABLE fb_file_changes DROP COLUMN origin`, `ALTER TABLE fb_rewinds DROP COLUMN keep_paths_json`, `DROP TABLE fb_savepoint_gaps` alongside their existing `ALTER TABLE fb_llm_attempts DROP COLUMN ...` statements (or helper `dropV3ColumnsForTest(t, db)` in `schema_migrations_test.go` called by each such test). Do not modify tests that already stamp `stateSchemaVersion` or test error cases where drop fails.
   - Add `TestSavepointLedgerMigrationFromV2` (drop v3 cols/table, insert a pre-v3-style row or stamp after drop, `stampSchemaVersion(t, path, 2)`, reopen `Open`, assert `user_version == 3`, old row `BeforeMode == 33188 && Origin == "file_tool"`, `fb_rewinds` row `keep_paths_json == ""`, insert/read gap via store works, `requireForeignKeysClean`).
   - Add `TestSavepointSchemaScriptsOfflineParity` (pure `os.ReadFile("schema_mysql.sql")` etc. relative to package cwd `pkg/state`, plus `os.ReadFile("schema.sql")` — **no** DB server, **never** calls `openDialectStateForTest`):
     - assert all 3 scripts contain `CREATE TABLE fb_savepoint_gaps`, `before_mode`, `origin`, `keep_paths_json`, `idx_fb_savepoint_gaps_session (session_id, anchor_message_id)` (whitespace-normalized via `strings.Fields` join check for index column list) and do NOT create an index on `fb_savepoint_gaps` containing `path`.
     - assert in `schema_mysql.sql` the `fb_savepoint_gaps` `CREATE TABLE` block ends with `ENGINE=InnoDB` and contains `fk_fb_savepoint_gaps_session_id` in bottom `ALTER TABLE`, and contains no inline `FOREIGN KEY` inside `CREATE TABLE fb_savepoint_gaps`.
     - extract `CREATE TABLE fb_file_changes (` block column names from each script and assert `before_mode` and `origin` sit immediately before `created_at_ms` in all three; assert each has default `33188` for `before_mode` and `'file_tool'` for `origin`.
6. Update stale comments in `pkg/state/artifact_store.go` (`:181-185` and `:395-399` — say ledger now records shell file writes too; `fb_artifacts` UNION half is kept for pre-v3 data and failed/cancelled turns). Comment-only — no SQL text edited in `artifact_store.go`.
7. Regenerate SQL snapshot and run Verify:

```bash
go run ./scripts/sqlite-sql-snapshot
git diff --stat pkg/architecture/testdata/sqlite_sql_snapshot.json
export PKG_CONFIG_PATH="/Users/doudou/workspace/unionj-cloud/forebrain-harness/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
CGO_ENABLED=1 go test -tags fts5 ./pkg/state -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -run 'TestSQLiteStatementsUnchanged|TestStatementsHaveDialectArms|TestEveryDBXSQLArmIsFilled|TestStateTablesExistInEveryDialectSchema|TestNoBareHandleWrites|TestFanOutOnlyShrinks|TestTestFilesCorrespondToProductionFiles|TestFileNamesHaveAtMostTwoUnderscores' -count=1
```
Expected: snapshot diff non-empty, both `go test` commands exit 0 (`FOREBRAIN_TEST_DATABASE_URL` unset).

### Step 2: Rewind engine — gating, preflight, atomic all-or-nothing restore, Undo (`pkg/turn`)

Files: `pkg/turn/rewind.go`, `pkg/turn/rewind_test.go`.

1. `var ErrSavepointUnsupported = errors.New("savepoint_unsupported")`.
2. `RewindStore` additions:
   ```go
   ResolveScope func(ctx context.Context, sessionID string) (projectType, projectRoot string, err error)
   ProjectType  string
   ProjectRoot  string
   ```
   - `resolveRewindScope(ctx context.Context, store *RewindStore, sessionID string) (bool, error)`:
     - if `store.ResolveScope != nil`: call it with `sessionID` → `supported = state.SavepointScopeSupported(pt, root)` and if `supported` also require `os.Stat(root)` to succeed and be a directory (any `os.Stat` error or `!fi.IsDir()` → `supported = false`).
     - else (nil `ResolveScope`): if `strings.TrimSpace(store.ProjectRoot) != ""` evaluate `state.SavepointScopeSupported(store.ProjectType, store.ProjectRoot)` + `os.Stat` dir check; if `store.ProjectRoot == ""` return `true` (legacy in-memory harness default; production gateway/TUI constructors always set `ResolveScope`).
   - Export `func SavepointSupported(ctx context.Context, store *RewindStore, sessionID string) (bool, error)` wrapping `resolveRewindScope` (returns error on `store == nil`).
3. `RewindPreview` add `SavepointSupported bool \`json:"savepoint_supported"\`` and `Gaps []state.SavepointGap \`json:"gaps"\``.
   - `PreviewRewind` resolves `supported` (on `resolveRewindScope` error return error), populates `Files` as today, sets `SavepointSupported = supported`, loads `Gaps` via `store.Store.SavepointGapsSince(ctx, sessionID, anchorMessageID)` (non-nil `[]state.SavepointGap{}` when empty). Does not error when `!supported`.
4. **`Rewind` step-by-step control flow (flat top-level sequence — applies to ALL modes unless stated)**:
   - (a) `requireStore`, `sessionID` trim / `anchorMessageID > 0` check, `mode = normalizeRewindMode(mode)`, `store.Runs.SessionHasLiveRun` busy check (`ErrRewindBusy`), `UserMessageContent` found check — all unchanged.
   - (b) **Scope gate before any pending rewind is touched**: if `mode == RewindModeBoth || mode == RewindModeCode` → `supported, err := resolveRewindScope(...)`; on error return; if `!supported` return `ErrSavepointUnsupported`. (`chat` never checks scope.)
   - (c) Build trimmed non-empty deduped `keepList []string` from `keepPaths` (`k := strings.TrimSpace(p); if k != "" && !seen[k]`), and `skip := map[string]bool` from those same trimmed strings (one canonical slice used for skipping, `KeepPathsJSON` and pruning — F11 closed).
   - (d) Build `groups` and preflight targets **only when `mode == both || mode == code`** (`groups = nil` for `chat`):
     - load `FileChangesSince(ctx, sessionID, anchorMessageID)` → `groupFileChanges` → filter out `skip[g.path]`.
     - `groupTargets := make([]restoreTarget, len(groups))` and `undos := make([]rewindFileUndo, len(groups))` (preflight all before mutating anything):
       - `requiredBeforeContent(first)` returns bytes when `first.ExistedBefore` — errors if `first.BeforeSnapshot == ""` or `os.ReadFile` fails (never nil silent); returns `nil` when `!first.ExistedBefore`.
       - inspect current with `os.Lstat(g.path)`:
         - exists and `fi.IsDir() && fi.Mode()&os.ModeSymlink == 0` (real directory at target path) → **return error immediately** refusing restore over a directory (no branch for "empty dir remove" — always refuse).
         - exists and `fi.Mode()&os.ModeSymlink != 0`: `linkTarget, err := os.Readlink(g.path)` → `undoBytes = []byte(linkTarget)`, `undo.IsSymlink = true`, `undo.Mode = 0o120000` (`int(os.ModeSymlink)` not needed — set `undo.IsSymlink=true` and perm 0777), `undo.Existed = true`.
         - exists and regular: `b, err := os.ReadFile(g.path)` → `undoBytes = b`, `undo.Mode = int(fi.Mode().Perm())`, `undo.IsSymlink = false`, `undo.Existed = true`.
         - `os.IsNotExist(err)`: `undo.Existed = false`.
       - for `undo.Existed == true`: require `store.Snap != nil` (else return error before touching files); write `undo.UndoSnapshot, err = store.Snap.SnapshotBeforeWrite(ctx, g.path, undoBytes, true)`; if `err != nil || undo.UndoSnapshot == ""` return error.
   - (e) **Common to all three modes (`both`, `code`, `chat`)** — compute `hiddenFrom := int64(0)`; if `mode == both || mode == chat` call `RewindEventStart` and store result. Marshal `undos` (`nil` → write `[]` by initializing `undos := make([]rewindFileUndo, 0)` and `append` in loop so empty is `[]`) and `keepList` (initialize `keepList := make([]string, 0)` so empty is `"[]"`), build `rec := state.RewindRecord{ID: state.NewID("rw"), SessionID: sessionID, AnchorMessageID: anchorMessageID, Mode: mode, HiddenEventSeqFrom: hiddenFrom, FilesJSON: string(filesJSON), KeepPathsJSON: string(keepJSON), State: "pending", CreatedAtMs: time.Now().UnixMilli()}`.
   - (f) `store.Store.FixPendingRewinds(ctx, sessionID)` (prunes any previous pending rewind's abandoned branch first), then **`store.Store.InsertRewind(ctx, rec)` before any file write and before message hiding** (so even `chat` rewind gets a pending record and `UndoRewind` works — F3 closed).
   - (g) If `mode == both || mode == code`, restore each group `i` via `applyRestore(g, target)`:
     - target file: symlink iff `(targetMode & 0o170000) == 0o120000` where `targetMode = first.BeforeMode` (`<= 0` → `0o100644`) → for symlink: remove existing non-dir target if `lstat` exists (`os.Remove`; error if non-empty dir → triggers compensation) then `os.Symlink(string(content), path)`.
     - target regular file: `perm := os.FileMode(targetMode) & 0o777` (default `0o644` if 0) via `writeRegularFileAtomic(path, content, perm)` — refuses if `lstat(path)` is a real directory; else writes temp in same dir via `os.CreateTemp`, `f.Chmod(perm)`, write bytes, `Close`, `os.Rename(tmp, path)` (`Rename` atomically replaces any symlink itself — never writes through symlink to victim), `defer os.Remove(tmp)`.
     - `!first.ExistedBefore`: remove path via `os.Lstat` → not exist ok; symlink/regular `os.Remove`; real dir `os.Remove` (fails if non-empty).
     - **Compensation on failure at index `k` (F6 closed — include `k` itself because `os.Symlink` can fail after `os.Remove` succeeded)**:
       call helper `compErrs := compensateUndos(undos, k)` which loops `for j := fromIdx; j >= 0; j--` calling `undoFile(undos[j])` and collecting non-nil errors into `compErrs` (`undoFile` restores the exact pre-rewind snapshot bytes and removes pre-rewind nonexistent paths, so it is idempotent for groups not yet touched). If `compErrs` empty → `store.Store.DeleteRewind(ctx, rec.ID)` and return restore error; if `compErrs` non-empty → **keep `rec`** in DB and return `errors.Join(restoreErr, compErrs)`.
   - (h) If `mode == both || mode == chat`: run `RewindMessagesFrom(ctx, sessionID, anchorMessageID)` (check returned error — existing code ignored the error return from `RewindMessagesFrom`? Check `rewind.go:183-186` — it captured `_, err = store.Store.RewindMessagesFrom(...)` and returned on err; on err here for `both` also compensate all `undos` `len(undos)-1 .. 0` and `DeleteRewind` if compensation succeeded before returning error; for `chat` `undos` empty so just return error).
   - Return `RewindResult{AnchorText: text, Mode: mode, Restored: restored}` (`restored` initialized `make([]string, 0)`).
5. `undoFile(u rewindFileUndo) error` (keep existing function name `undoFile` at `rewind.go:406` — signature unchanged, used by `UndoRewind` and `compensateUndos(undos []rewindFileUndo, fromIdx int) (compErrs []error)`):
   - if `!u.Existed` → remove `u.Path` via `os.Lstat` (ignore IsNotExist; real dir use `os.Remove`, error if non-empty).
   - read snapshot bytes from `u.UndoSnapshot` via `readFileBytes` (`!ok` → return error `"undo rewind: snapshot missing for ..."`).
   - if `u.IsSymlink` → remove existing non-dir target if present then `os.Symlink(string(content), u.Path)` (restores the exact link target text captured with `os.Readlink` — M7 closed).
   - else `writeRegularFileAtomic(u.Path, content, permFromInt(u.Mode))` where `permFromInt(m)` returns `os.FileMode(m) & 0o777` if `(os.FileMode(m) & 0o777) != 0` else `0o644` (`u.Mode` stored as `int(fi.Mode().Perm())`).
6. `UndoRewind`:
   - unmarshal `rec.FilesJSON` as today; restore all `undos` via `undoFile`; **on any error return error immediately without deleting `rec`** (so Undo can be retried).
   - after all files restored: if `rec.Mode == RewindModeBoth || rec.Mode == RewindModeChat` run `RestoreRewoundMessages` (on error return, keeping `rec` so retry works); then `DeleteRewind`.
7. `restoreFile` (used by `RevertFile`): update to use `requiredBeforeContent` + `writeRegularFileAtomic` / symlink-aware target from `g.first.BeforeMode` (so `RevertFile` on a shell-restored script also keeps `0755` and never writes through symlink). `RevertFile` after `DeleteFileChangePath` also calls `store.Store.DeleteSavepointGap(ctx, sessionID, path)` (return error if it fails? log or return — return `DeleteSavepointGap` error wrapped only if main work succeeded; keep simple `return store.Store.DeleteSavepointGap(ctx, sessionID, path)`).
8. Update comments in `pkg/turn/rewind.go` (`ChangedFile` at `:73`, `SessionFileChanges` at `:250`, header `:1`) from "file tool" only to "file tool or shell command".

**Tests in `pkg/turn/rewind_test.go`** (also update `newRewindHarness` at `:38` so `eng` has `ProjectType: "coding", ProjectRoot: t.TempDir()` set — all existing tests then run gated. And update Step 0's `TestRewindRestoresMode...` mode subtest ledger row literal now that `BeforeMode` exists after Step 1: add `BeforeMode: 0o100755` to its `state.FileChange` row so Step 2's restore sees savepoint mode `0755` and the Step 0 test turns green here — NF6 closed):
- Existing rewind tests all pass (including `TestRewindChatOnly...` at `:151` and `pkg/gateway/api_routes_test.go:7281` chat rewind → Undo handler test).
- New tests:
  - Step 0 red tests now green.
  - `TestRewindRejectsUnsupportedBothBeforeFixingPending`: seed a `pending` `chat` rewind; set `eng.ResolveScope` returning `("batch", root, nil)`; `Rewind(both)` and `Rewind(code)` return `ErrSavepointUnsupported` (`errors.Is`), file bytes unchanged, and `PendingRewind` still returns that same pending `chat` rewind! `Rewind(chat)` succeeds and can be undone.
  - `TestRewindChatOnlyUndoRestoresMessages` (explicit test for chat Undo with new `FilesJSON="[]"` and `InsertRewind` before `RewindMessagesFrom`).
  - `TestCompensateUndosIncludesFromIdxGroup` (F6): directly call `compensateUndos` with two `undos` (`0` and `1`, each pointing to an existing `UndoSnapshot` file holding different bytes while disk holds modified bytes at both paths) with `fromIdx = 1` → both paths `1` and `0` are restored to their `UndoSnapshot` bytes and `compensateUndos` returns nil errors (proves `fromIdx` itself is compensated and `undoFile` is idempotent). Plus an integration preflight test (`PreflightRefusesDirectoryAndMissingSnapshot`): group #0 normal file and group #1 target is a non-empty real directory → `Rewind` returns error before modifying group #0 and `PendingRewind` stays empty.
  - `TestSymlinkUndoRestoresSymlinkTarget` (create `link` → `"targetB"` on disk after snapshot of `"targetA"`, ledger row `BeforeMode = 0o120000` and `BeforeSnapshot` file containing `"targetA"` bytes; `Rewind(both)` → `os.Readlink(link) == "targetA"`, `victim` file untouched; `UndoRewind` → `os.Readlink(link) == "targetB"`).
  - `TestFixPendingRewindPrunesBranchKeepingKeepPaths`: covers `both` prune (405 keepPaths across >400 chunk boundary — all 405 kept, non-kept removed), `chat` prune (zero `fb_file_changes` deleted), gaps pruning (`anchor_message_id >= anchor` gaps deleted, `anchor_message_id == 0` gap survives and appears in `SavepointGapsSince`), and `appendRowInTx` new user message triggering fix atomically (verify `PendingRewind` false and rows pruned after `store.AppendMessageForRun`).
  - `TestFileChangesSinceOrdersByTimestamp`: insert two `FileChange` rows in one `RecordFileChanges` batch with `CreatedAtMs` explicitly `[2000, 1000]` reversed → `FileChangesSince` returns `1000` first (proves `ORDER BY created_at_ms, id`).

**Verify Step 2**:
```bash
CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/state -count=1
```
Expected: exit 0, all `ok`.

### Step 3: `shell_edit_diff` watcher — `shellSnapState`, D2 pre-filtering, standalone repo, exact merge (`pkg/tool/shell_diff.go`, `pkg/tool/shell_tool.go` call arity)

Files: `pkg/tool/shell_diff.go`, `pkg/tool/shell_diff_test.go`, `pkg/tool/shell_tool.go` (**only the two `beginShellEditDiff` call sites get the 5th arg `""` in this step so Step 3 compiles and tests green standalone** — Step 4 later changes them to pass computed `watchRoot`), `pkg/tool/diff_blocks.go` (competitor comment cleanup at `:27` and `:156`).

1. **Snapshot state struct and `snapshot()` return type**:
   - Define `type shellSnapState struct { tree string; large map[string]string; symlink map[string]bool }`.
   - On `shellDiffRepo` remove fields `lastTree string`, `large map[string]string`, `largeChanged []string` and replace with `lastSnap shellSnapState` (keep `standalone bool` added for non-git). Update `snapshotFailed` (`:484`) to `r.lastSnap = shellSnapState{}`.
   - Change `(r *shellDiffRepo) snapshot(ctx context.Context) (shellSnapState, error)`:
     - timeout `timeout := shellDiffTimeoutFor(r.lastSnap.tree == "")` (instead of `r.lastTree == ""`).
     - if `r.private == ""` call `r.setup(ctx, timeout)` (setup stores `r.lastSnap = shellSnapState{tree: tree}` with **nil** `large`/`symlink` maps so first post-setup `snapshot()` does not take the unchanged fast-path before `classifyChanged` ran).
     - **Prune vanished keys from cached `large` map BEFORE any unchanged fast-path return (fixes deleted untracked large files being invisible to `git status`)**: right after `git status` parses `changed`/`deleted` (and before the first early return, and repeat or hoist once before both early returns — put it right before the first `if len(changed) == 0 ...` block since `expandUntrackedDirs` only adds untracked entries and cannot un-delete a large file), do:
       ```go
       if len(r.lastSnap.large) > 0 {
           liveLarge := make(map[string]string, len(r.lastSnap.large))
           for k, sig := range r.lastSnap.large {
               if _, err := os.Lstat(shellDiffAbsPath(r.top, k)); err == nil {
                   liveLarge[k] = sig
               } else if !os.IsNotExist(err) {
                   liveLarge[k] = sig // keep on transient stat error rather than dropping
               }
           }
           r.lastSnap.large = liveLarge
       }
       ```
       (never mutate the map previously handed out to an earlier watch in place — assigning a **new** `liveLarge` map into `r.lastSnap.large` means any earlier `shellSnapState` value that shared the old map pointer keeps its original `beforeLarge` keys! This is critical: `beforeSnap.large` for an earlier snapshot must still contain `huge.log` so the symmetric-difference gap loop sees `beforeLarge["huge.log"] != afterLarge["huge.log"]`. Add a test asserting the earlier `beforeSnap.large` map is unmutated after deletion.)
     - unchanged fast-path conditions (`len(changed) == 0 && len(deleted) == 0 && len(untrackedDirs) == 0 && r.lastSnap.tree != ""` and the second `len(changed)==0 && len(deleted)==0` check after `expandUntrackedDirs`): add `&& r.lastSnap.large != nil` to both; return `(r.lastSnap, nil)` (uses the pruned `r.lastSnap.large`, with `r.lastSnap.tree` unchanged — so `afterSnap.tree == before` and `len(largeRel)` uses `largeRel` computed from symmetric difference below!).
     - call `kept, newLarge, symlinkSkipped := r.classifyChanged(changed)`; after `write-tree` and `commitTree` success set `st := shellSnapState{tree: tree, large: newLarge, symlink: symlinkSkipped}; r.lastSnap = st; r.failures = 0; return st, nil`.
     - on any error call `r.snapshotFailed(err)` and return `shellSnapState{}, err` (all error return sites updated).
   - Update `setup` (`:344`): for `r.standalone`:
     - do not write `objects/info/alternates` (skip lines 374-377 `if r.objects != ""` — wrap the `alternates` write in `if r.objects != "" { ... }` so both non-standalone and any hypothetical empty-objects non-standalone handle cleanly; non-standalone always has `r.objects != ""`);
     - skip `seedIndex` copy (`if r.seedIndex != "" { ... }` already guards it, and standalone sets `seedIndex: ""`);
     - `excludeFile` is `""` on standalone → existing `os.ReadFile(r.excludeFile)` returns error → writes empty `exclude` file (unchanged code);
     - at end set `r.lastSnap = shellSnapState{tree: tree}` (nil maps) and return `nil`.
   - Update `classifyChanged` signature to `(kept []string, newLarge map[string]string, symlinkSkipped map[string]bool)`:
     - `newLarge = map[string]string{}`, `symlinkSkipped = map[string]bool{}`;
     - for `!shellDiffParentDirsReal(abs, r.top, dirCache)`: `symlinkSkipped[rel] = true; continue` (replaces silent `continue`);
     - regular file > `shellDiffMaxHashBytes` or unreadable open: `newLarge[rel] = fmt.Sprintf("%d %d", fi.Size(), fi.ModTime().UnixNano())` (for unreadable open keep existing `"unreadable"` string value in map — map value is opaque signature string, so `newLarge[rel] = "unreadable"` is fine) and do not add to `kept` (remove old `noteLarge` call — delete `noteLarge` helper or leave unused? Delete `noteLarge` since `go vet`/compiler doesn't complain about unused funcs but keep code clean — grep `noteLarge` first and delete it if only called there). `largeChanged` return removed.
2. **Per-watch untruncated result and D2 external-exclusion before truncation**:
   - Add:
     ```go
     type watchDiffResult struct {
         files        []ShellEditDiffFile   // display candidates for this watch (already excluding external, already <= shellDiffMaxFiles)
         totalCount   int                   // len(records) + len(largeRel) surviving after external exclusion
         records      []shellDiffTreeRecord // ALL non-excluded git tree records (untruncated, for ledger)
         largeRel     []string              // non-excluded changed large rel paths (for card count & Unavailable)
         largeDeltaRel []string             // all symmetric-difference large keys (before external exclusion, after nestedExclude) for ledger gaps
         beforeLarge  map[string]string     // copy of before snapshot's large map for this watch
         afterSymlink map[string]bool       // after snapshot's symlinkSkipped map (for D6 gaps)
         afterLarge   map[string]string     // after snapshot's large map (for large-changed gaps)
     }
     ```
   - Replace `diffSince` and `unavailableDiff` with:
     `(r *shellDiffRepo) computeWatchResult(ctx context.Context, before string, beforeSnap shellSnapState, cwd string, exclude map[string]struct{}, nestedExclude []string) (*watchDiffResult, error)` (caller holds `r.mu`; `nestedExclude` filters out paths under nested watched git repo roots as specified in `watchRoot` coverage above):
     - `afterSnap, err := r.snapshot(ctx)`; if `err != nil` return `nil, err`.
     - **Compute `records` FIRST (when `afterSnap.tree != before`)**: run `diff-tree -r -z --raw --no-renames --no-ext-diff --no-textconv before afterSnap.tree`, parse `(mode1: parts[0], mode2: parts[1], sha1: parts[2], sha2: parts[3], status: parts[4][0], path)` with `shellDiffPathValid(path)` check (add `mode1, mode2 string` to `shellDiffTreeRecord` at `:776`), and filter out `excludedAbs(abs, exclude)` OR `underNestedPrefixes(abs, nestedExclude)` **before** appending to `records`. Build `recordRels := map[string]struct{}{}` of `rec.path` for all surviving `records`. When `afterSnap.tree == before` leave `records` nil (empty `recordRels`).
     - Then compute the two large lists **from symmetric difference minus `records` for card `largeRel` (so no path is counted twice in `totalCount`/`ChangedFiles`/`MoreFiles`)**:
       - `largeDeltaRel` = every rel key `k` in union of `beforeSnap.large` and `afterSnap.large` where `beforeSnap.large[k] != afterSnap.large[k]` (includes keys deleted from `afterSnap.large`), filtered by `!underNestedPrefixes(abs, nestedExclude)` ONLY (not `exclude` — ledger applies `external` itself). Used only for ledger gaps.
       - `largeRel` (card large-only set) = keys of `largeDeltaRel` (which already filtered `nestedExclude`) that are **NOT** in `recordRels` AND `!excludedAbs(shellDiffAbsPath(r.top, k), exclude)`. So a path that moved from large→small or had a stale index record is in `records` and shown in `Files`/`ChangedFiles` once without spurious `Unavailable` or double count; only paths in `large` delta that have no git `records` entry (e.g. untracked >20MB file created/deleted with empty git tree record) go into card `largeRel`.
     - Early return `if afterSnap.tree == before && len(largeRel) == 0`: return `&watchDiffResult{largeRel: largeRel, largeDeltaRel: largeDeltaRel, beforeLarge: beforeSnap.large, afterSymlink: afterSnap.symlink, afterLarge: afterSnap.large}, nil` (`files` nil, `records` nil, `totalCount` 0, all map/slice fields set — `largeDeltaRel` still carries any delta keys for `recordShellLedger`'s external check).
     - filter `largeRel` by `excludedAbs` (already done above).
     - Build display `files` from non-excluded `records` preserving existing card selection rules (`shellDiffMaxFiles=5`, empty-blob priority pass, `selectRecord` for text diffs) with **wall-clock select budget**: `selectDeadline := time.Now().Add(3 * time.Second)` and `examined` cap `shellDiffMaxExamined * 2` (100) — break second loop when `len(files) >= shellDiffMaxFiles || examined >= shellDiffMaxExamined*2 || time.Now().After(selectDeadline)`. (Preserves `selectRecord` filtering binary/oversized-5MB/hunk-too-big from `Files` for the card — ledger does NOT use `files`, ledger uses `records` which includes all text/binary/mode-only records!)
     - return `&watchDiffResult{files: files, totalCount: len(records) + len(largeRel), records: records, largeRel: largeRel, largeDeltaRel: largeDeltaRel, beforeLarge: beforeSnap.large, afterSymlink: afterSnap.symlink, afterLarge: afterSnap.large}, nil` (every field on every return path, matching struct field names).
   - `shellDiffTreeRecord` (`:776`): add `mode1, mode2 string` (`sha1, sha2, status, path` order unchanged, append `mode1, mode2` at end or start — put `mode1, mode2` first then existing fields and update struct literal in `computeWatchResult`).
3. **`shellDiffWatch` fields and `computeDiff` / `finish` idempotency**:
   - `shellDiffWatch` add `beforeAtMs int64`, `beforeSnap shellSnapState` (`before string` field = `beforeSnap.tree` or keep `before string` alongside — keep existing `before string` and add `beforeSnap shellSnapState` + `beforeAtMs int64` so existing `w.before == ""` checks stay unchanged; set `before` to `snap.tree` string).
   - `shellEditDiffRun` add fields: `watchResults []*watchDiffResult`, `lastExternal map[string]struct{}`, `finished bool`, `cachedDiff *ShellEditDiff`, `ledgerRecorded bool` (`ledgerRecorded` guarded by `shellDiffRepos` lock or a `sync.Mutex` on `shellEditDiffRun` — add `mu sync.Mutex` on `shellEditDiffRun` used to guard `finished`/`ledgerRecorded` flags cleanly).
   - `computeDiff(ctx, command) *ShellEditDiff` (caller does not hold `repo.mu` — runs the watch loop for every case including `r.skipped` so `watchResults` and `r.lastExternal` are always populated):
     - compute `exclude` once: `external := r.externalWrites` (if nil → `toolWritesBetween`); `exclude = external(r.startedAt, time.Now())`; store `r.lastExternal = exclude` under `r.mu` (`r.mu.Lock(); r.lastExternal = exclude; r.mu.Unlock()`).
     - iterate `i, w := range r.watches`: `unavailable := false` declared before loop; if `w.before == ""` → `unavailable = true`, continue (preserves baseline `Unavailable: true` card marker when before snapshot failed, baseline `shell_diff.go:1134-1136`); lock `w.repo.mu`, `wr, err := w.repo.computeWatchResult(ctx, w.before, w.beforeSnap, w.cwd, exclude, w.nestedExclude)`, unlock; on err set `unavailable = true` and continue; store `r.watchResults[i] = wr`; accumulate `allFiles` (append `wr.files...`), `totalCount += wr.totalCount`, `changed` (append abs of `wr.records` paths + abs of `wr.largeRel` — untruncated here, capped once after merge to `shellDiffMaxChangedFiles`), and `unavailable = unavailable || len(wr.largeRel) > 0`.
     - if `r.skipped` → return `&ShellEditDiff{Files: []ShellEditDiffFile{}, Skipped: true}` (**card return only after the loop above already filled `watchResults` and `lastExternal`** — tree-mover ledger reads the exact same `watchResults`).
     - if `len(allFiles) > shellDiffMaxFiles` truncate `allFiles = allFiles[:shellDiffMaxFiles]`.
     - `more := totalCount - len(allFiles)`; if `more < 0` `more = 0`.
     - cap `changed` to `shellDiffMaxChangedFiles` (200) — **D3: `ChangedFiles` cap stays 200, `MoreFiles` is exact from `totalCount` minus shown files**.
     - preserve exact empty-result behavior: if `len(allFiles) == 0 && more == 0 && len(changed) == 0 && !unavailable`: return `&ShellEditDiff{Files: []ShellEditDiffFile{}, Shared: true}` if `r.shared` else `nil`.
     - else build `&ShellEditDiff{Files: allFiles, MoreFiles: more, ChangedFiles: changed, Unavailable: unavailable, Shared: r.shared, TreeMoved: shellCommandMovesGitTree(command)}`.
  - **`release()` and `finish()` lock discipline (single non-reentrant rule — never call `release` or `computeDiff` while holding `r.mu`)**:
    - `release()` (`:1016`) uses `r.mu` only for short flag reads/writes and **never** holds `r.mu` while acquiring `shellDiffRepos` lock:
      ```go
      func (r *shellEditDiffRun) release() {
          if r == nil { return }
          r.mu.Lock()
          if r.left || len(r.watches) == 0 { r.mu.Unlock(); return }
          r.left = true
          watches := append([]shellDiffWatch(nil), r.watches...)
          r.mu.Unlock()

          shared := false
          shellDiffRepos.Lock()
          for _, w := range watches {
              if w.repo.inflight[r.token] { shared = true }
              delete(w.repo.inflight, r.token)
          }
          shellDiffRepos.Unlock()

          if shared { r.mu.Lock(); r.shared = true; r.mu.Unlock() }
      }
      ```
    - `finish(ctx, command, exitCode, runErr) *ShellEditDiff` uses a two-phase lock pattern (`begin`/`end`, compute strictly outside `r.mu`):
      1. `r.mu.Lock()`: if `r.finished` → `out := r.cachedDiff; r.mu.Unlock(); return out`. If `r.finishing` is already true (concurrent caller) → `done := r.finishDone` channel (`make(chan struct{})` created on `shellEditDiffRun` or lazily in constructor/beginFinish under `r.mu`); `r.mu.Unlock(); <-done` (bounded — the computing caller always closes `done` via `defer close(done)` before returning); `r.mu.Lock(); out := r.cachedDiff; r.mu.Unlock(); return out`. Otherwise set `r.finishing = true` and `r.finishDone = make(chan struct{})`; `r.mu.Unlock()`.
      2. Outside `r.mu`: call `r.release()` (acquires `r.mu` briefly, safe — no `r.mu` held now), then compute `out`:
         - `failed := ctx.Err() != nil || runErr != nil || shellExitIsFailure(command, exitCode)`;
         - always call `out := r.computeDiff(ctxForCompute, command)` where `ctxForCompute` is `ctx` when `!failed`, else `dctx` (`context.WithTimeout(context.WithoutCancel(ctx), shellDiffFirstTimeout)` with `defer cancel()` on that branch) — `computeDiff` itself fills `watchResults`/`lastExternal` and returns `{Files: [], Skipped: true}` for `r.skipped`; then in `finish` if `failed && r.skipped` set `out = nil` to match baseline failed-`Skipped` card return (`shell_diff.go:1215-1222`).
      3. `defer` in `finish` right after step 1's `finishDone` creation: `defer func() { r.mu.Lock(); r.finished = true; r.cachedDiff = out; r.finishing = false; close(r.finishDone); r.mu.Unlock() }()` (declare `out *ShellEditDiff` before `defer` so closure captures final value).
    - This guarantees `r.mu` is **never** held across `release()`, `computeDiff()` or `<-done` — no self-deadlock, no lock-order inversion (`r.mu` never held while taking `shellDiffRepos` or `repo.mu`). Verified by `go test -race` in Step 4.
4. **`beginShellEditDiff(ctx, command, cwd string, readOnly bool, watchRoot string) *shellEditDiffRun`** and `standaloneRepoFor`:
   - `standaloneRepoFor(root string) *shellDiffRepo`:
     - `abs, err := filepath.Abs(root)`; if err return nil; `clean := filepath.Clean(abs)`; `if resolved, err := filepath.EvalSymlinks(clean); err == nil { clean = resolved }`; `fi, err := os.Stat(clean)` — must exist and `IsDir()` else nil.
     - `key := "standalone:" + clean`; under `shellDiffRepos.Lock()`: if existing `r := shellDiffRepos.m[key]` non-nil and `r.failures < shellDiffGiveUpAfter` return it (if `r.failures >= shellDiffGiveUpAfter` return nil); else create `&shellDiffRepo{top: clean, standalone: true, sha256: false, private: "", inflight: map[*shellDiffToken]bool{}}` (`seedIndex: "", excludeFile: "", objects: ""`) and store in map.
     - `forgetShellDiffRepo(top)` (`:1366`) also deletes `"standalone:" + filepath.Clean(top)` and `"standalone:"` + EvalSymlinks-cleaned `top` under `shellDiffRepos` lock so tests never leak standalone watchers across cases. (Read `forgetShellDiffRepo` body first to match lock usage.)
   - `beginShellEditDiff`:
     - `if readOnly { return nil }`.
     - canonicalize `watchRoot` (`filepath.Abs` + `EvalSymlinks` fallback `Clean`, trim space).
     - `movesAlone := shellCommandMovesGitTreeAlone(command)`.
     - if `movesAlone && watchRoot == ""` → `return &shellEditDiffRun{skipped: true}` (legacy).
     - `run := &shellEditDiffRun{token: &shellDiffToken{}, startedAt: time.Now(), skipped: movesAlone}`.
     - iterate `shellDiffWatchDirs(command, cwd)`: `repo := shellDiffRepoFor(ctx, dir)`; skip nil or already in `seen` set; `repo.enter(run.token)`; lock `repo.mu` → `snap, err := repo.snapshot(ctx)` → unlock; if `err == nil` record `before = snap.tree` else `before = ""` (matches existing error handling at `:1103`); `beforeAtMs := time.Now().UnixMilli()`; append `shellDiffWatch{repo: repo, before: before, beforeSnap: snap, beforeAtMs: beforeAtMs, cwd: dir}`.
     - `watchRoot` coverage and **nested-git deduplication (card never double-counts nested repos)**:
       - first track `nestedTops []string`: for every already-watched repo `w.repo.top` check whether `w.repo.top` lies strictly **inside** `watchRoot` (`rel, err := filepath.Rel(watchRoot, w.repo.top); err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))`) — if so append `w.repo.top` to `nestedTops`.
       - `watchRoot` root watch condition: add the `watchRoot` watch (git repo for `watchRoot` via `shellDiffRepoFor(ctx, watchRoot)` else `standaloneRepoFor(watchRoot)`) when `watchRoot != ""` and no already-added watch's `repo.top` **contains** `watchRoot` (`pathWithinRoot(watchRoot, w.repo.top)` via `filepath.Rel` as above). Note: when a nested git repo's `top` lies inside `watchRoot` and `watchRoot` itself is inside an outer git repo? `shellDiffRepoFor(watchRoot)` discovers that outer git repo whose `top` may already be watched (deduped by `seen`) or a different outer repo; when `watchRoot` is non-git, `standaloneRepoFor(watchRoot)` is added while `nestedTops` holds the nested git `top`s.
       - **Path-level dedup when `len(nestedTops) > 0`**: store the `nestedTops` absolute directory paths on `shellDiffWatch` as field `nestedExclude []string` (non-nil only on the outer `watchRoot` watch). Pass `w.nestedExclude` into `computeWatchResult` as its 6th parameter `nestedExclude []string`, using one single helper name `func underNestedPrefixes(abs string, prefixes []string) bool`:
         ```go
         func underNestedPrefixes(abs string, prefixes []string) bool {
             cleanAbs := filepath.Clean(abs)
             for _, p := range prefixes {
                 if strings.TrimSpace(p) == "" { continue }
                 prefix := strings.TrimSuffix(filepath.Clean(p), string(filepath.Separator)) + string(filepath.Separator)
                 if strings.HasPrefix(cleanAbs, prefix) { return true }
             }
             return false
         }
         ```
         (`prefix` always ends with separator so sibling `/a/sub2` never matches `/a/sub/`.) Inside `computeWatchResult` filter `records` and `largeDeltaRel` via `!underNestedPrefixes(abs, nestedExclude)` **before** counting `Files`/`totalCount`/`ChangedFiles`/ledger `records` (nested files are already reported by their own nested-repo watch, so zero double-count in card or ledger). Pass `nil` for `nestedExclude` in tests calling `computeWatchResult` directly.
     - `if len(run.watches) == 0 && !run.skipped { return nil }`; `return run`.
5. **Call-site arity in this step (so Step 3 compiles green before Step 4)**:
   - In `shell_tool.go:182` and `:273` pass trailing `""` for now (`beginShellEditDiff(ctx, cmd, wdAbs, false, "")` and `beginShellEditDiff(ctx, cmd, wdAbs, readOnlyCommand, "")`).
   - In `shell_diff_test.go` update all 23 `beginShellEditDiff(` calls with trailing `""` (except new non-git tests you add in this step which pass `root`), and update `:506, :507, :534` `repo.snapshot(ctx)` calls to destructure `(snap, err)` (e.g. `s1, err1 := repo.snapshot(ctx)` and compare `s1.tree` / pass `s1.tree` where string expected — read lines 500–540 and keep test semantics identical, e.g. `TestShellDiffGiveUp` checking snapshots). Delete or update any test helper calling `diffSince`/`unavailableDiff`/`dropExternalWrites`/`noteLarge` (grep them in `shell_diff_test.go` first).

**Step 3 tests (add to `pkg/tool/shell_diff_test.go`)**:
- `TestStandaloneShellDiffNonGitRoot`: non-git temp dir `beginShellEditDiff(ctx, "cmd", root, false, root)` non-nil; create/modify/delete files; `finish` returns `diff` with expected `Files` and `ChangedFiles`; `os.Stat(filepath.Join(root, ".git"))` is `IsNotExist`.
- `TestShellDiffFiltersExternalWritesBeforeTruncating`: create 12 text files `f0..f11` committed in scratch repo, modify all 12, `run.externalWrites` returns resolved paths of `f0,f1,f2,f3` → `diff.Files` contains only `f4..f11` files (len 5 of them), `diff.ChangedFiles` contains exactly 8 non-excluded paths and zero `f0..f3`, `diff.MoreFiles == 3` (`12-4-5=3`). Also 6-file case (`f0..f1` external, 4 surviving → `MoreFiles == 0` and all 4 in `Files`).
- `TestShellSnapStatePerWatchLargeIsolation`: two concurrent/overlapping `beginShellEditDiff` runs on same repo with a large (>20MB — lower `shellDiffMaxHashBytes` temporarily to 1024 bytes in test like existing `shell_diff_test.go:451` does — check `:445` for existing pattern of lowering `shellDiffMaxHashBytes`!) file → changing large file in only one window does not leak `largeChanged` into the other run's result.
- Non-git first-snapshot budget check (`TestStandaloneShellDiffBudgetOnManyFiles`): non-git dir with 3000 small files → first `beginShellEditDiff` with `watchRoot=root` completes within `shellDiffFirstTimeout` and `finish` returns without error (time it and report duration; assert `< 10s` — same ceiling as `shellDiffFirstTimeout`; if it exceeds budget on an unusually slow disk mark `t.Log`? No — make assertion `< shellDiffFirstTimeout` so it is a real gate, 3000 tiny files hashes in well under 2s on SSD).
- Update `shell_diff_test.go` existing tests if any asserted `unavailableDiff` internals (`r.largeChanged` etc.) to assert behavior via `finish` instead.

**Verify Step 3**:
```bash
CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run 'ShellDiff|ShellEditDiff' -count=1
```
Expected: exit 0, compiles and all pass.

### Step 4: Ledger recording (all exit paths, batch blobs, before-large protection, budgets) + file-tool modes & gating (`pkg/tool`)

Files: `pkg/tool/state.go`, `pkg/tool/file_tools.go`, `pkg/tool/shell_tool.go`, `pkg/tool/shell_diff.go`, tests in `pkg/tool/file_tools_test.go`, `pkg/tool/shell_diff_test.go`, `pkg/tool/shell_tool_test.go`, `pkg/tool/skill_catalog_test.go` (+ context-only `WithProjectRoot` updates to any other existing test file matching `rg -l "SetFileChangeRecorder" pkg/tool` whose assertions expect ledger rows — list them in report).

1. **Gating & path stamping in `pkg/tool/state.go`**:
   - `func (s *State) savepointEnabled(ctx context.Context) bool`: `s != nil && s.FileChangeRecorder() != nil && state.SavepointScopeSupported(ProjectTypeFromContext(ctx), ProjectRootFromContext(ctx))`. No `WorkingDir` fallback.
   - `func (s *State) stampFileChange(ctx context.Context, c *state.FileChange)`: sets `c.SessionID = strings.TrimSpace(ConversationSessionIDFromContext(ctx))`, `c.RunID = RunIDFromContext(ctx)`, `c.StepID = ToolStepIDFromContext(ctx)`, `c.AnchorMessageID = TurnAnchorMessageIDFromContext(ctx)`, `c.Path = resolveForLedger(c.Path)`. (`stampFileChange` is unexported method on `State` — never exported; test in `pkg/tool` same package.)
   - `recordFileChange(ctx, c)`: if `!s.savepointEnabled(ctx)` return; `c.Origin` default `"file_tool"`; stamp via `stampFileChange`; `if strings.TrimSpace(c.SessionID) == "" { return }`; `_ = rec.RecordFileChange(ctx, c)`.
   - Batch & gaps recorder ports and helpers:
     - `type fileChangeBatchRecorder interface { RecordFileChanges(context.Context, []state.FileChange) error }`
     - `type savepointGapRecorder interface { RecordSavepointGaps(context.Context, string, []state.SavepointGap) error }`
     - `func (s *State) writeShellLedgerRows(ctx context.Context, rows []state.FileChange) error`: stamps all rows (using caller's original session ctx, not an expired context); calls `RecordFileChanges` if recorder implements batch interface else loops `RecordFileChange`.
     - `func (s *State) writeShellLedgerGaps(ctx context.Context, gaps []state.SavepointGap) error`: stamps `AnchorMessageID` from `TurnAnchorMessageIDFromContext(ctx)` (each gap's `Path` already canonicalized by caller or normalize via `resolveForLedger`); calls `RecordSavepointGaps` on recorder if implemented (sessionID from `ConversationSessionIDFromContext(ctx)`).
2. **Content-addressed `SnapshotBeforeWrite` (`state.go:2914`)** (public signature unchanged):
   - keep directory layout `<HistoryDir>/<snapshotDirComponent(sessionID)>/<8-byte-hex-sha256-of-absPath>/`;
   - filename `<hex-sha256-of-content>.snapshot`;
   - create parent `0o755`; write bytes to temp file `os.CreateTemp(targetDir, ".snap-*.tmp")` with `0o600`, `Close`; `os.Link(tmp, target)` — if `err == nil` done; if `os.IsExist(err)` (or target exists on `os.Stat` after `os.Link` error) check `os.Stat(target)` `Size() == int64(len(content))` → reuse `target` (return error if size mismatches); `defer os.Remove(tmp)`. Never `os.WriteFile` directly onto `target`.
3. **File-tool `BeforeMode`, pre-write snapshot gating, and `Origin` (`file_tools.go`)**:
   - helper `beforeRegularFileMode(path string, existed bool) int` in `state.go`: `if !existed { return 0o100644 }`; `fi, err := os.Stat(path)` (follows symlink — matching `os.ReadFile` snapshot of target bytes and `atomicWrite` replacing with regular file); if `err != nil || !fi.Mode().IsRegular()` return `0o100644`; return `int(fi.Mode().Perm()) | 0o100000`.
   - write_file (`:1180`): compute `beforeMode := beforeRegularFileMode(abs, existed)` where `existed`/`before` are already captured; `snapshotPath := ""`; if `st.savepointEnabled(ctx)` → call `SnapshotBeforeWrite` (propagate `err` as today when enabled); pass `BeforeMode: beforeMode, Origin: "file_tool"` in `recordFileChange`.
   - edit_file (`:1436`): same (`beforeRegularFileMode(abs, true)` computed before `atomicWrite`; `SnapshotBeforeWrite` only when `st.savepointEnabled(ctx)`).
   - apply_patch (`:2040-2114`): compute `absBeforeMode := beforeRegularFileMode(abs, absExisted)` and `moveBeforeMode := beforeRegularFileMode(plan.MoveAbs, moveExisted)` before any write; gate `absSnapshot` and `moveSnapshot` on `st.savepointEnabled(ctx)`; pass `BeforeMode`/`Origin: "file_tool"` on all 4 `recordFileChange` calls (`:2056` delete → `absBeforeMode`; `:2096` move source delete → `absBeforeMode`; `:2102` move dest → `moveBeforeMode`; `:2110` normal write → `absBeforeMode`).
4. **`git cat-file --batch` streaming reader in `pkg/tool/shell_diff.go`**:
   - **Single streaming API (no `readBlobsBatch` map-returning function exists — do not write one)**:
     - `type blobRead struct { Data []byte; Found bool; TooLarge bool }`.
     - `func (r *shellDiffRepo) withBlobsBatch(ctx context.Context, shas []string, visit func(sha string, res blobRead))` — caller does **not** hold `r.mu`; **`withBlobsBatch` acquires `r.mu.Lock()` itself and holds it for the whole batch** (`defer r.mu.Unlock()`) so concurrent `snapshot()`/`snapshotFailed()` on the same repo cannot delete `r.private` mid-read (`r.mu` is held at most for `ctx`'s deadline — caller passes build `dctx` which has a hard timeout, so blocking on `r.mu` is bounded by `dctx`; `beginShellEditDiff` before-snapshots on the same repo also acquire `r.mu` under their own bounded git call timeouts).
     - Inside `withBlobsBatch` (holding `r.mu`):
       - dedup `shas` preserving first-seen order and filter `s != "" && shellDiffHashRe.MatchString(s)`; if empty return.
       - run one `exec.CommandContext(cctx, shellDiffGit, "-C", r.top, "--literal-pathspecs", "cat-file", "--batch")` with `cctx, cancel := context.WithTimeout(ctx, 30*time.Second)` (`defer cancel()` — also if `ctx` has an earlier deadline `context.WithTimeout` respects the earlier one); `cmd.Env = r.privateEnv(false)`; `stdin, err := cmd.StdinPipe()`; `stdout, err := cmd.StdoutPipe()` (direct `os.Pipe` — we read every response before writing the next request so neither pipe can ever fill and deadlock).
       - `bw := bufio.NewWriter(stdin)`, `br := bufio.NewReaderSize(stdout, 64*1024)`; start cmd (`if err := cmd.Start(); err != nil { return }`); `defer func() { _ = stdin.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() }()` (kill+wait idempotent cleanup; call `stdin.Close()` + `cmd.Wait()` cleanly at end before return by tracking a `reaped` bool or just always `Kill` after closing stdin — `Kill` on exited process returns error ignored, `Wait` reaps once).
       - loop over unique shas `s`:
         - write `s + "\n"` to `bw`, `if err := bw.Flush(); err != nil { return }`;
         - read header line `line, err := br.ReadString('\n')`; if `err != nil` → `visit(s, blobRead{Found: false})` and `return` (broken pipe — remaining `visit` not called; caller's `beforeOK` defaults to `false` for any unvisited candidate so unvisited files safely become gaps, never partial rows);
         - `fields := strings.Fields(strings.TrimRight(line, "\n"))`:
           - if `len(fields) != 3` (git missing header `"<sha> missing"` has 2 fields and **no body bytes**) → `visit(s, blobRead{Found: false})`, `continue`;
           - `size, err := strconv.ParseInt(fields[2], 10, 64)`; if `err != nil || size < 0` → `return` (protocol desync — stop reading so stream never corrupts later reads);
           - if `size > shellDiffMaxHashBytes` → `_, err := io.CopyN(io.Discard, br, size+1)` (consumes exact body + trailing newline so stream stays in sync for remaining SHAs); if `err != nil { return }`; `visit(s, blobRead{Found: true, TooLarge: true})`; `continue`;
           - else allocate `buf := make([]byte, int(size))`, `if _, err := io.ReadFull(br, buf); err != nil { return }`, then read exactly 1 newline byte `var nl [1]byte; if _, err := io.ReadFull(br, nl[:]); err != nil || nl[0] != '\n' { return }`; `visit(s, blobRead{Data: buf, Found: true})` (synchronous callback — `visit` must NOT retain `buf`, and `withBlobsBatch` never stores `buf` anywhere, so peak memory is one blob ≤ 20MB).
         - at end close `stdin` and `cmd.Wait()`; cleanup defer calls `cmd.Process.Kill()` only if `cmd.ProcessState == nil` then `cmd.Wait()` guarded by a `reaped` flag so `Wait` runs once.
5. **Shell ledger assembly `recordShellLedger(ctx context.Context, command string, r *shellEditDiffRun)`** on `*State` in `shell_diff.go` (takes `command` string so it can call `r.finish` when early return skipped `finish` — exact signature matches the defer call `defer st.recordShellLedger(ctx, req.command, req.editDiff)`):
   - Guard `!s.savepointEnabled(ctx) || r == nil || ConversationSessionIDFromContext(ctx) == ""` → return immediately.
   - Ensure snapshots finished: `r.mu.Lock(); fin := r.finished; r.mu.Unlock()`; if `!fin` call `_ = r.finish(context.WithoutCancel(ctx), command, 1, errors.New("shell exited early"))` (`finish` runs `computeDiff` on detached 10s `dctx` and populates `watchResults` and `lastExternal`).
   - Lock `r.mu`: if `r.ledgerRecorded` → unlock and return; set `r.ledgerRecorded = true`; copy `watches := append([]shellDiffWatch(nil), r.watches...)`, `results := append([]*watchDiffResult(nil), r.watchResults...)`, `external := r.lastExternal`, unlock. Immediately after unlock: `if external == nil { external = toolWritesBetween(r.startedAt, time.Now()) }` so `external` map is never nil.
   - Build phase (`dctx, cancelBuild := context.WithTimeout(context.WithoutCancel(ctx), 25*time.Second); defer cancelBuild()`) — `dctx` is used **only** for snapshot/blob reads and `SnapshotBeforeWrite` file writes, never for DB persistence.
   - Maintain `gapsMap := map[string]state.SavepointGap{}` (dedup key = canonical `path`; helper `addGap(path, reason)` normalizes `path = resolveForLedger(path)` and inserts/updates `gapsMap[path] = state.SavepointGap{Path: path, Reason: reason}`).
   - Per watch `i`:
     - if `watches[i].before == ""` → `addGap(watches[i].repo.top, "snapshot_before_failed")` and `continue` (watch root directory path recorded so user sees snapshot baseline failure).
     - if `results[i] == nil`: compute `wr, err` via `watches[i].repo.computeWatchResult(dctx, watches[i].before, watches[i].beforeSnap, watches[i].cwd, external, watches[i].nestedExclude)` under `watches[i].repo.mu`; if `err != nil` or `wr == nil` → `addGap(watches[i].repo.top, "snapshot_failed")` and `continue`; store `results[i] = wr`.
   - Build `candMap := map[string]shellLedgerCandidate{}` keyed by canonical path `canon`. Define struct explicitly in `shell_diff.go`:
     ```go
     type shellLedgerCandidate struct {
         path       string                // canonical path via resolveForLedger
         rel        string                // repo-relative git path (`rec.path`)
         repo       *shellDiffRepo
         rec        shellDiffTreeRecord
         beforeAtMs int64
         beforeLarge map[string]string    // this watch's before-snapshot large map
     }
     ```
     For each watch `i` (`wr := results[i]` non-nil, `w := watches[i]`):
     - Record-set membership helper: `inRecords` map of `rec.path` rel keys in `wr.records` for this watch.
     - **Large gaps**: iterate `k` in `wr.largeDeltaRel` (already computed by `computeWatchResult` as the symmetric difference of `beforeLarge` and `afterLarge`, filtered by `nestedExclude`): if `k` is **not** in `inRecords` and `resolveForLedger` path not excluded by `external` → `addGap(shellDiffAbsPath(w.repo.top, k), "large_or_unreadable")` — covers >20MB files that stayed large or were deleted while large (keys in `inRecords` are handled by the `skipLargeBefore` candidate guard below, so they also produce the gap via `skipLargeBefore`).
     - **Symlink-dir gaps**: for each rel key `rel` in union of `w.beforeSnap.symlink` and `wr.afterSymlink`: `abs := shellDiffAbsPath(w.repo.top, rel)`, `canon := resolveForLedger(abs)`; if not excluded by `external` and `os.Stat(canon)` succeeds (path currently exists on disk) → `addGap(canon, "symlinked_dir")` (dedup via `gapsMap`).
     - **Candidates from `wr.records`** (already filtered by `external` and `w.nestedExclude` inside `computeWatchResult`, plus re-check `external` cheaply): `abs := shellDiffAbsPath(w.repo.top, rec.path)`, `canon := resolveForLedger(abs)`; if `_, exists := candMap[canon]; exists` skip (first watch in deterministic `watches` order wins — keeps earliest `before` snapshot); else add `candMap[canon] = shellLedgerCandidate{path: canon, rel: rec.path, repo: w.repo, rec: rec, beforeAtMs: w.beforeAtMs, beforeLarge: w.beforeSnap.large}`.
   - Convert `candMap` to sorted slice `cands []shellLedgerCandidate` sorted by `path` ascending. Apply cap `shellLedgerMaxPaths` (`var shellLedgerMaxPaths = 2000` package var next to `shellDiffMaxFiles`): for index `i >= shellLedgerMaxPaths` call `addGap(cands[i].path, "command_path_cap")`; truncate `kept := cands[:min(len(cands), shellLedgerMaxPaths)]` (Go 1.21+ builtin `min` available — module is Go 1.26, builtin `min` works).
   - **Before-large guard BEFORE blob reads (F1/R1 core — prevents deleting an existing large file on shrink and skips its blob read)**:
     - Build `skipLargeBefore := make([]bool, n)` parallel to `kept`: for each `i` in `0..len(kept)-1`, check `if _, wasLarge := kept[i].beforeLarge[kept[i].rel]; wasLarge { skipLargeBefore[i] = true; addGap(kept[i].path, "large_or_unreadable") }` — **for EVERY `rec.status` (`A`, `M` and `D` alike — never restrict to `status == "A"`!)**: if a file's signature was in `beforeLarge` (it was >threshold/unreadable at command start) then even a `D` or `M` git `diff-tree` record carries a `sha1` from a stale earlier small index entry (adversarial probe proved `1 AD` yields `D` with the old 2-byte blob sha), so `sha1` is never the true pre-command bytes and must never be restored. Runs unconditionally at candidate prep time (not gated by `dctx.Err()`), marking that this candidate produces only a gap.
     - In both blob passes below only include indices `i` where `!skipLargeBefore[i]` (so skipped candidates never trigger `sha1`/`sha2` blob reads).
   - Parallel slices indexed `0..len(kept)-1` (`n := len(kept)`): `beforeSnapshotPaths := make([]string, n)`, `beforeOK := make([]bool, n)`, `beforeReason := make([]string, n)` (initialize each to `"snapshot_failed"`), `afterSHA := make([]string, n)`. Zero byte slices stored in slices.
     - **Before blobs (per repo group)**: group kept indices (only `i` with `!skipLargeBefore[i]`) by `*shellDiffRepo` (stable index lists per repo); for each repo `r`: build `beforeSHAs` (for `kept[i].rec.status != "A"` append `kept[i].rec.sha1`) and `pendingBySHA := map[string][]int{}` mapping `sha1` → kept indices `i` with that `sha1` (`ExistedBefore` only and `!skipLargeBefore[i]`). Call `r.withBlobsBatch(dctx, beforeSHAs, visit)` where `visit(sha, res)`:
       `for _, i := range pendingBySHA[sha]`:
       - if `res.Found && !res.TooLarge && dctx.Err() == nil`: write `p, err := s.SnapshotBeforeWrite(dctx, kept[i].path, res.Data, true)`; if `err == nil && p != ""` → `beforeSnapshotPaths[i] = p; beforeOK[i] = true` (else leave `beforeOK[i]=false`, `beforeReason[i]="snapshot_failed"`).
       - else if `res.TooLarge`: `beforeReason[i] = "large_or_unreadable"` (leave `beforeOK[i]=false`).
       - else: `beforeReason[i] = "snapshot_failed"`.
       Never store `res.Data` anywhere after `SnapshotBeforeWrite` returns; peak memory is one blob ≤20MB.
     - **After blobs sha256 (per repo group)**: same pattern with `afterSHAs` for `kept[i].rec.status != "D"` and `!skipLargeBefore[i]` (`kept[i].rec.sha2`), `pendingAfterBySHA map[string][]int`: inside `visit` when `res.Found && !res.TooLarge` compute `sum := sha256.Sum256(res.Data)` and set `afterSHA[i] = hex.EncodeToString(sum[:])` (64-char string) for every `i` in list; otherwise leave `""`. (Import `encoding/hex` in `shell_diff.go` — `shell_diff.go` already imports `encoding/hex` at line 8 for `shellDiffHash12` — verified import at top of file.)
   - Assemble `rows := make([]state.FileChange, 0, n)` and iterate `i := 0; i < n; i++`:
     - `if skipLargeBefore[i] { continue }` (already added to `gapsMap` with `"large_or_unreadable"` above — never emit a ledger row for it).
     - `if dctx.Err() != nil` → `addGap(kept[i].path, "snapshot_budget")`; `continue` (runs for every remaining index after budget expiry — even after budget expiry every remaining candidate gets a gap).
     - `ExistedBefore := kept[i].rec.status != "A"`, `Deleted := kept[i].rec.status == "D"`.
     - `if ExistedBefore && !beforeOK[i]` → `addGap(kept[i].path, beforeReason[i]); continue` (`beforeReason[i]` initialized to `"snapshot_failed"` and set to `"large_or_unreadable"` on `TooLarge` in the visit callback — never empty).
     - `beforeMode := 0o100644`; if `ExistedBefore` → if `m, err := strconv.ParseUint(kept[i].rec.mode1, 8, 32); err == nil && m > 0 { beforeMode = int(m) }` (`"100644"`→`0o100644`, `"100755"`→`0o100755`, `"120000"`→`0o120000`).
     - `rows = append(rows, state.FileChange{Path: kept[i].path, ExistedBefore: ExistedBefore, BeforeSnapshot: beforeSnapshotPaths[i], BeforeMode: beforeMode, AfterSHA256: afterSHA[i], Deleted: Deleted, Origin: "shell", CreatedAtMs: kept[i].beforeAtMs})`.
   - Materialize `gaps := make([]state.SavepointGap, 0, len(gapsMap))` from `gapsMap` values (sorted by `Path` for determinism).
   - **Persist with a fresh context (never `dctx`)**: `pctx, cancelPersist := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second); defer cancelPersist()` — call `s.writeShellLedgerRows(pctx, rows)` then `s.writeShellLedgerGaps(pctx, gaps)`; on error `slog.WarnContext(ctx, "shell ledger write failed", "err", err)` (never fail shell command).
6. **Hook into shell execution paths and `watchRoot` in `shell_tool.go`**:
   - At `runSandboxedShellCommand` (`:325`) right after `startedAt := time.Now()` (`:329`) add exactly one line: `defer st.recordShellLedger(ctx, req.command, req.editDiff)` (`st` and `req` are the parameter names at `:325`; `recordShellLedger` is nil-safe on both receiver `s` via `savepointEnabled` and `r` via `r == nil`). Keep `:789` `finish` call unchanged (now idempotent so calling it again inside `recordShellLedger` only happens on early-return paths and returns cached `cachedDiff` without recomputing). The defer never touches `completionOutput` — card output stays byte-identical on all paths.
   - Update `shell_tool.go` `beginShellEditDiff` call sites (the `""` placeholders from Step 3 replaced with real `watchRoot`):
     - `:182` batch branch: keep trailing `""`.
     - `:273` normal branch: compute before call:
       ```go
       watchRoot := ""
       if projectRoot := strings.TrimSpace(ProjectRootFromContext(ctx)); projectRoot != "" && state.NormalizeProjectType(ProjectTypeFromContext(ctx)) != state.ProjectTypeBatch {
           watchRoot = projectRoot
       }
       editDiff := beginShellEditDiff(ctx, cmd, wdAbs, readOnlyCommand, watchRoot)
       ```
       (`state.NormalizeProjectType` already imported in `shell_tool.go` as `state` — verified import at `:24`.)

7. **Fix existing `pkg/tool` tests broken by `savepointEnabled` or normalized `Path`**:
   - `pkg/tool/file_tools_test.go`:
     - `snapshotTestState` (`:1585`): return ctx `WithProjectRoot(WithProjectType(WithConversationSessionID(context.Background(), "parent"), "coding"), dir)`.
     - `TestFileToolsRecordChangesForRewind` (`:2228` ctx): add `WithProjectRoot(WithProjectType(..., "coding"), dir)`.
     - grep `SetFileChangeRecorder` in `pkg/tool/*_test.go` and open each test function (`file_tools_test.go` matches include around `:1154` area `TestEditFileWithoutPriorRead...` — does it assert `rec`? Check every match and update ctx with `WithProjectRoot` + `WithProjectType("coding")` wherever the test asserts recorded changes or pre-write snapshots; where it asserts non-gating behavior add batch assertions in new test instead).
     - Also check `NewState(...)` `FileChangeRecorder` setups where `WithProjectType` is omitted: `ProjectTypeFromContext` returns `""` → `NormalizeProjectType("")` = `coding`, so only `ProjectRoot` is needed; pass both for clarity.
   - `pkg/tool/skill_catalog_test.go:753` `TestDraftWriteRecordsFileChange`: `ctx := WithProjectRoot(WithProjectType(WithConversationSessionID(context.Background(), "sess-draft"), "coding"), root)` (`root` returned from `draftTestWorkspace` at `:740` is the project root).

8. **New tests in `pkg/tool`**:
   - `file_tools_test.go`:
     - `TestFileToolsBeforeModePreserved`: `edit_file` on a `0755` file → ledger row `BeforeMode == 0o100755` (`33261`), `Origin == "file_tool"`, `Path == resolveForLedger(path)`; on symlink pointing to regular target file (`atomicWrite` replaces link with regular file): row `BeforeMode` is regular file mode (`0o100...`, not `0o120000`) and `Rewind`-equivalent `writeRegularFileAtomic` restores target bytes — assert `BeforeMode & 0o170000 != 0o120000` (F7 closed).
     - `TestFileToolLedgerSkipsNonGated`: batch `ProjectType` ctx and empty `ProjectRoot` ctx → zero `rec.got` entries and no files written under `HistoryDir` (assert `filepath.Walk` finds zero `.snapshot` files).
     - `TestSnapshotBeforeWriteContentAddressed`: same content twice → same path; different content → different path; file content exact; concurrent 8 goroutines same content → all same path and full bytes.
     - `TestLedgerPathNormalizationSameFile`: `ProjectRoot` set via a symlink path `linkRoot -> realDir` (`os.Symlink`), `edit_file` writes through `linkRoot/a.txt` and shell runs in `linkRoot` modifying `a.txt` → stored `FileChange.Path` identical for both rows (`resolveForLedger`).
   - `shell_tool_test.go`:
     - `TestShellToolRecordsChangesForRewind` (Step 0 repro now green — batch recorder capturing `RecordFileChanges` or `RecordFileChange` rows; note `recordingFileChanges` in `file_tools_test.go` only has `RecordFileChange` so batch fallback loops and records rows — good).
     - `TestShellLedgerRecordsUntruncatedModesAndLarge`: non-git `root` with `savepointEnabled` ctx and a recorder implementing `RecordFileChange`, `RecordFileChanges` and `RecordSavepointGaps` (capture into slices):
       - pre-seed `s.sh` (`0755`) and `big.bin` (6MB deterministic bytes, <20MB), `gone.txt` (committed/existing non-git so standalone `before` snapshot indexes them);
       - run shell: create 20 files `f0..f19`, `printf 'v2\n' > s.sh` (or `echo >> s.sh`), overwrite `big.bin` with different 6MB bytes, `rm gone.txt`, `chmod 755 s.sh` (and a second case `chmod 644 s.sh` alone to test **mode-only change**: shell `chmod 644 s.sh` on `0755` file produces `diff-tree` record with `status == "M"` and `sha1 == sha2` — assert ledger row for `s.sh` has `BeforeMode == 0o100755` so rewind restores executable bit after mode-only change! Verify `diff-tree --raw` emits mode-only records: git does emit mode-only `M` entries in `diff-tree --raw` — add explicit test asserting mode-only `chmod` produces ledger row with updated `before_mode`, and if git `status` porcelain `XY` `100755`→`100644` is reported — `snapshot` `porcelain=v2` `1` line checks `fields[1][1]` worktree flag `'M'` so mode change is in `changed` set → indexed with new mode → `diff-tree --raw` emits mode record. Test proves it!).
       - assert all 20 files + modified/deleted files present in ledger (`> 5` files, proving D3 ledger doesn't inherit card 5-file truncation); `s.sh` row `BeforeMode == 0o100755` (after mode-only chmod `644`) and `before_snapshot` has original bytes; `big.bin` (6MB) `before_snapshot` byte-exact equals original 6MB bytes (`D5`); `gone.txt` `Deleted == true` with `before_snapshot` non-empty.
     - `TestShellLedgerBeforeLargeFileNeverDeletedOnShrink`: non-git root with a `21MB` file `huge.log` (exceeds `shellDiffMaxHashBytes` — or lower `shellDiffMaxHashBytes` to 1024 in test for speed by setting package var `shellDiffMaxHashBytes` via save/restore `t.Cleanup`, much faster and deterministic! Use lowered `shellDiffMaxHashBytes = 1024` and a 4KB file — note `withBlobsBatch` size check uses `shellDiffMaxHashBytes` which is now 1024 so blobs <=4KB fit!). Shell command shrinks it to `echo x > huge.log` (5 bytes, now `< 1024`): assert **zero** `ExistedBefore=false` ledger row for `huge.log` and a `gaps` row for `huge.log` with `reason == "large_or_unreadable"` (F1 closed!). Second scenario (fresh temp root so `huge.log` was never indexed as a small file): write 4KB `huge.log` (`>1024` threshold), run a read-only/setup shell command or `beginShellEditDiff` baseline snapshot first, then shell `rm huge.log` on the **untracked large** file (git status shows nothing for deleted untracked file — tests `snapshot` non-in-place `liveLarge` pruning!) → gap row `"large_or_unreadable"` for `huge.log`, zero ledger row. Third scenario: seed `huge.log` small (10 bytes, indexed), grow it to 4KB, then shell `rm huge.log` (git diff-tree emits `D` with stale 10-byte `sha1` — adversarial probe case) → assert gap row `"large_or_unreadable"`, zero ledger row for `huge.log` (never restores the 10-byte stale blob). Fourth assertion in scenario 1: `SnapshotBeforeWrite` earlier `beforeSnap.large` map unmutated by subsequent `snapshot()` calls (assert `beforeSnap.large` still has `"huge.log"` after a second snapshot runs on same `shellDiffRepo`).
     - `TestShellLedgerCancelledCommandStillRecorded` (F4): run shell command that writes file then sleeps so context times out/cancels (or context with short timeout e.g. 200ms `context.WithTimeout` running `sh -c 'echo hi > out.txt; sleep 5'` through `shellTool.Handle(ctx, ...)` — assert `Handle` returns (error or timeout result) and ledger recorded `out.txt` row via the deferred hook in `runSandboxedShellCommand`). Use sandbox `DangerFullAccess` and 500ms timeout budget so test finishes fast.
     - `TestShellLedgerCapOverflowWritesGaps`: set cap via const? `shellLedgerMaxPaths` is a `const 2000` — to test overflow without creating 2001 files on disk, make `shellLedgerMaxPaths` a `var shellLedgerMaxPaths = 2000` (like `shellDiffMaxFiles` which is already a `var` at `shell_diff.go:97` — matches package convention!) and set `shellLedgerMaxPaths = 5` in test with 10 modified files → exactly 5 ledger rows and 5 gap rows (`reason == "command_path_cap"`) and union covers all 10 paths (Done criterion `ledger ∪ gaps ⊇ candidates` proven).
   - `shell_diff_test.go`:
     - `TestCatFileBatchMissingShaDoesNotDesync`: `withBlobsBatch` called with `[zeroSHA(40 zeros), realBlobSHA, anotherMissingSHA, realBlob2SHA]` → middle real blob bytes read correctly after missing header and after another missing — proves framing never desyncs.
     - `TestShellLedgerTreeMoverLedgerOnly` (D4): `git checkout other-branch` whole command with `watchRoot = root` → `finish` returns `Skipped: true` (card unchanged) while `recordShellLedger` records changed files in ledger (call `st.recordShellLedger` or run through `NewShellTool` with recorder and verify ledger rows exist while `completionOutput["shell_edit_diff"]` has `Skipped` or absent — run via `NewShellTool` real `git checkout` to test full integration).
     - `TestShellLedgerSymlinkDirGap` (D6): two deterministic tests — (a) unit test calling `repo.classifyChanged(map[string]struct{}{"linkdir/a.txt": {}})` on a repo with symlink `linkdir -> realdir` (real dir exists): assert `"linkdir/a.txt"` is in `symlinkSkipped` and absent from `kept` and `newLarge`; (b) `recordShellLedger` test with a `shellEditDiffRun` whose `watchResults` entry has `afterSymlink: map[string]bool{"linkdir/a.txt": true}` and existing file on disk → asserts a gap with `reason == "symlinked_dir"` is recorded and no card `Unavailable` flag is set by `symlink`. Also add `TestShellDiffNestedRepoNoDoubleCount` (NF5): non-git outer `watchRoot` containing a git `subrepo` — modify `subrepo/a.txt` via `sh` and run `beginShellEditDiff(ctx, "sh -c ...", subrepoDir, false, outerRoot)` → `finish` `ChangedFiles` contains `subrepo/a.txt` **once** (count occurrences == 1), `MoreFiles` == 0, `Files` contains it once, and ledger has 1 row for it.

**Verify Step 4**:
```bash
CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -count=1 -timeout 20m
```
Expected: `ok`, exit 0. Also run focused race check:
```bash
CGO_ENABLED=1 go test -tags fts5 -race ./pkg/tool -run 'ShellDiff|ShellEditDiff|ShellToolRecords|ShellLedger|CatFileBatch' -count=1
```
Expected: exit 0, no `DATA RACE`.

### Step 5: RewindStore wiring and HTTP API (`pkg/gateway`, `pkg/tui`)

Files: `pkg/gateway/api_extra_subagents.go`, `pkg/gateway/api_extra_sessions.go`, `pkg/gateway/http_server_test.go`, `pkg/gateway/api_routes_test.go`, `pkg/tui/chat_session.go`, `pkg/tui/commands.go`, `pkg/tui/run_test.go`.

1. **Gateway `rewindStore(sessionID string) *turn.RewindStore`** (`pkg/gateway/api_extra_subagents.go:496`):
   - Keep `Store: s.Sessions, Runs: s.RunRT, Snap: snap`; set `ResolveScope` closure `(ctx context.Context, sid string) (string, string, error)`:
     - `ps := s.projectStore()`; if `ps == nil` return `"", "", nil`;
     - `pt, err := ps.SessionProjectType(ctx, sid)` (`err != nil` → return `"", "", err`);
     - `root := ""`; `if p, ok, err := ps.ProjectForSession(ctx, sid); err == nil && ok { root = strings.TrimSpace(p.Root) }`;
     - if `root != "" && !hostDirExists(root)` → `return pt, "", nil`;
     - `return pt, root, nil`.
   - Update all 6 handlers (`:526-688`) to run `sid, ok := s.rewindRoute(w, r)` **before** `store := s.rewindStore(sid)` (and keep `store == nil` → 503 check right after `rewindStore` — note `rewindRoute` writes 404 on unowned session and returns false so return immediately on `!ok` before calling `rewindStore`).
   - `handleSessionRewind` error switch (`:576` area — read lines 574–590 first): add `if errors.Is(err, turn.ErrSavepointUnsupported) { http.Error(w, "savepoint_unsupported", http.StatusConflict); return }` alongside existing `ErrRewindBusy` → `"session_busy"` 409 handling (keep `session_busy` body exact so existing tests at `pkg/gateway` pass).
   - `handleSessionFileChanges` (`:615` area): call `turn.SessionFileChanges` as today, then `supported, err := turn.SavepointSupported(r.Context(), store, sid)` and `gaps, err := store.Store.SavepointGapsForSession(r.Context(), sid)` (on error 500 as existing DB errors); write `writeJSON(w, map[string]any{"files": files, "gaps": gaps, "savepoint_supported": supported})` (`files` and `gaps` non-nil — `SessionFileChanges` returns `out := []ChangedFile{}` and `SavepointGapsForSession` returns non-nil empty slice).
   - Session detail `pkg/gateway/api_extra_sessions.go:452`: compute `savepointSupported := false` before `writeJSON`:
     `if project != nil { if root, ok := project["root"].(string); ok && root != "" && hostDirExists(root) { savepointSupported = state.SavepointScopeSupported(projectType, root) } }`
     and add `"savepoint_supported": savepointSupported` to `writeJSON` map (`state` already imported in this file).

2. **TUI `ChatSession.RewindEngine()`** (`pkg/tui/chat_session.go:1496`):
   - Set `ResolveScope` closure `(ctx context.Context, sessionID string) (string, string, error)`:
     - `ps := s.projectStoreFor()`;
     - `pt := ""`; if `ps != nil` → `if st, born, err := ps.SessionProjectTypeKnown(ctx, sessionID); err == nil && born { pt = st }`; if `pt == ""` → `if r := s.conversationRunner(sessionID); r != nil { pt = r.ProjectType() } else { pt = state.ProjectTypeCoding }` (verify `pkg/tui/chat_session.go` imports `state` package name — check imports at top of file, e.g. `state "github.com/.../pkg/state"` or `statepkg`; use the alias already imported there for `state.ProjectTypeCoding` or string literal `"coding"` — use literal `"coding"` to avoid alias guessing, zero import changes needed!);
     - `root := ""`; if `ps != nil && strings.TrimSpace(s.ProjectID) != ""` → `if p, err := ps.Get(ctx, s.ProjectID); err == nil { root = strings.TrimSpace(p.Root) }` (`Get` returns `(Project, error)` value struct); if `root == ""` → `root = runnerProjectRoot(s.conversationRunner(sessionID))`;
     - if `root != ""` → if `fi, err := os.Stat(root); err != nil || !fi.IsDir()` → `return pt, "", nil` (`os` imported — verify `os` in `chat_session.go` imports, it is used throughout file);
     - `return pt, root, nil`.

3. **TUI `/rewind` `handleRewind`** (`pkg/tui/commands.go:3392-3538`):
   - Keep undo-last-rewind menu item and message picker unchanged.
   - After `anchorRow` parsed (before mode selector at `:3473`):
     - call `preview, err := turn.PreviewRewind(ctx, eng, sid, anchorRow)` here (move existing `PreviewRewind` call from `:3484` up to here; handle `err` identically with `c.renderer.PrintError(err); return "", false`).
     - Build `modeItems []SelectItem` and `modeValues []string`:
       - `preview.SavepointSupported` true → 3 items `{Label: "Code and conversation"}`, `{Label: "Conversation only"}`, `{Label: "Code only"}` and `[]string{turn.RewindModeBoth, turn.RewindModeChat, turn.RewindModeCode}`.
       - `false` → 1 item `{Label: "Conversation only", Description: "File rewind is not available for this session"}` and `[]string{turn.RewindModeChat}`.
     - `modeIdx, okMode, modeErr := c.selector.SelectRich("Restore\nWhat should go back to before that message?", modeItems, 0)` (same title as existing so tests matching selector prompts or steps work — `rewindSelector` matches `step.value` against `item.Label`, and `TestHandleRewindRestoresAndUndoes` steps `{value:"hello"}` then `{value:"Code and conversation"}` still match when `preview.SavepointSupported` true; note its `eng` in `run_test.go` is bare `&turn.RewindStore{...}` → `ProjectRoot == ""` and `ResolveScope == nil` → legacy `supported=true` in `resolveRewindScope` so 3 items are offered — also set `eng.ProjectRoot = filepath.Dir(a)` and `eng.ProjectType = "coding"` in that test at `:7940` to exercise real gate).
     - `mode := modeValues[modeIdx]`.
     - File keep MultiSelect when `(mode == both || mode == code) && len(preview.Files) > 0`:
       - prompt = `"Files to restore\nUncheck a file to keep its current version."`;
       - if `len(preview.Gaps) > 0` append `"\nNot covered by file restore (" + strconv.Itoa(len(preview.Gaps)) + "):"` and up to 8 lines `"\n  " + truncate(g.path, 100)` (use existing `truncate` func in `pkg/tui` — verify signature `truncate(s string, n int)` at `commands.go:3440` — if `len(preview.Gaps) > 8` append `"\n  (" + strconv.Itoa(len(preview.Gaps)-8) + " more)"` — contains no `file(s)`).
     - When `mode != turn.RewindModeChat && len(preview.Gaps) > 0 && len(preview.Files) == 0`: run an explicit confirmation `SelectRich` with 1 item `{Label: "Restore conversation anyway", Description: ...}`? For `mode == code` label must say files not conversation: use generic title `"Files not covered by restore\nSome changed paths cannot be restored (large/untracked paths listed below)."`? Keep concise and language-consistent (TUI strings are English): title `"Proceed without restoring all files?\nSome changed paths are outside automatic file restore."`, items `[{Label: "Continue restore"}, {Label: "Cancel"}]`; if `!ok` or `idx != 0` return `"", false` (m5 closed — gaps never silently skipped when `Files` list empty).
     - Summary at `:3528`: keep `mode == turn.RewindModeCode` branch string unchanged and `else` (`both`) branch unchanged except add `else if mode == turn.RewindModeChat` branch with `fmt.Sprintf("Rewound conversation to before “%s” /rewind to undo", quoted)` — grep `pkg/tui` tests for `Rewound` summary strings (`rg -n "Rewound" pkg/tui/*_test.go`) and update any test expecting old `both` summary on `chat` if one existed.

**Tests for Step 5**:
- `pkg/gateway/api_routes_test.go` (already has HTTP rewind route tests at `:7235-7290` — extend/add there):
  - non-gated batch session `POST /rewind {mode:"both"}` → 409 body contains `"savepoint_unsupported"`, `{mode:"chat"}` → 200 and `/rewind/undo` → 200 (must pass with chat `InsertRewind` guarantee);
  - `GET /file-changes` body contains `"gaps":[]` and `"savepoint_supported":...`; session detail GET includes `"savepoint_supported"`.
- `pkg/tui/run_test.go`: add `TestHandleRewindGatedScopeOffersOnlyChat` using `rewindTestSession` with `eng.ResolveScope` returning `("batch", t.TempDir(), nil)` and `rewindSelector{richSteps: []selectorStep{{value: "hello", ok: true}, {value: "Conversation only", ok: true}}}` (read `rewindSelector` `SelectRich` impl at `run_test.go:7890` first — if selector asserts `step.value` is in offered labels it naturally fails if `"Code and conversation"` were offered; also record labels offered in a custom small selector wrapper or check `applied` and file bytes unchanged). Also set `ProjectRoot` on `eng` in `TestHandleRewindRestoresAndUndoes` so it explicitly exercises gated path.

**Verify Step 5**:
```bash
CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'Rewind|FileChanges' -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'Rewind' -count=1
```
Expected: exit 0, all pass (including pre-existing `api_routes_test.go:7281` chat-rewind Undo test).

### Step 6: Frontend API, locales, dialogs, workbench and gating

Files: `frontend/src/lib/api.ts`, `frontend/src/locales/index.ts`, `frontend/src/components/chat/RewindDialog.vue` + `RewindDialog.test.ts` (create), `frontend/src/components/workbench/ChangedFilesTab.vue` + `.test.ts`, `frontend/src/components/chat/ChatWorkbench.vue` + `.test.ts`, `frontend/src/views/ChatView.vue` + `.test.ts`, `editors/vscode/webview/src/App.vue` + `.test.ts`.

1. **`api.ts`**:
   - `export interface SavepointGap { path: string; reason: string }` near `RewindFile` (`:2181`).
   - `RewindPreview` (`:2189`) add `savepointSupported?: boolean` and `gaps?: SavepointGap[]` (optional so `ChatView.test.ts:1647,1673` mocks compile untouched).
   - `ChatSessionInfo` (`:1942`) add `savepointSupported?: boolean`.
   - `sessionFileChanges` (`:3990` — uses `gatewayFetch`, not camelCased): return `Promise<{ files: RewindChangedFile[]; gaps: SavepointGap[]; savepointSupported: boolean }>` with:
     ```ts
     const data = (await r.json()) as { files?: RewindChangedFile[]; gaps?: SavepointGap[]; savepoint_supported?: boolean }
     return { files: data.files ?? [], gaps: data.gaps ?? [], savepointSupported: data.savepoint_supported !== false }
     ```
   - `rewind` (`:3974` — grep exact line `if (r.status === 409) throw new Error('session_busy')` in `rewind`): replace with:
     ```ts
     if (r.status === 409) {
       const body = (await r.text()).trim()
       throw new Error(body.includes('savepoint_unsupported') ? 'savepoint_unsupported' : 'session_busy')
     }
     ```
     (Read `rewind` body first so `await r.text()` is only called once and does not break following `if (!r.ok) throw new Error(await r.text())`.)

2. **Locales (`frontend/src/locales/index.ts`)** — update zh and en entries with identical keys:
   - `'chat.rewindTerminalNote'`:
     - zh: `'shell 命令改动的文件内容与可执行权限也会一并恢复。'`
     - en: `'Shell changes to file contents and executable permissions are restored too.'` (native phrasing, states exact executable-permission boundary without jargon — NF7 closed)
   - `'chat.changesFootnote'`:
     - zh: `'本会话改动的文件（含 shell 命令，不含 git 忽略文件）。对比与撤销以本会话首次改动前的状态为准。'`
     - en: `'Files changed in this session, including by shell commands. Git-ignored files are excluded; compare and revert use the state before the first change.'`
   - New keys:
     - `'chat.rewindGapsTitle'`: zh `'以下文件不在自动恢复范围内（{n}）'`, en `'Files not covered by automatic restore ({n})'`
     - `'chat.changesGapsTitle'`: zh `'不在自动恢复范围内的文件（{n}）'`, en `'Files not covered by file restore ({n})'`
     - `'chat.rewindUnsupported'`: zh `'此项目仅支持回滚对话。'`, en `'This project supports rewinding the conversation only.'`

3. **`RewindDialog.vue`**:
   - props add `savepointSupported?: boolean` (`withDefaults` default `true`).
   - rename current static `modes` array to `allModes`; `const modes = computed(() => props.savepointSupported ? allModes : allModes.filter((m) => m.value === 'chat'))`; `watch(() => props.savepointSupported, (ok) => { if (!ok) mode.value = 'chat' }, { immediate: true })` (import `watch`).
   - Inside `<template v-if="mode !== 'chat'">` after `<span class="hint">{{ t('chat.rewindTerminalNote') }}</span>` add:
     ```vue
     <div v-if="gaps.length" class="rw-gaps" data-testid="rewind-gaps">
       <div class="cap">{{ t('chat.rewindGapsTitle', { n: gaps.length }) }}</div>
       <ul class="rw-gaps-list">
         <li v-for="g in gaps" :key="g.path" class="mono">{{ g.path }}</li>
       </ul>
     </div>
     ```
     `const gaps = computed(() => props.preview?.gaps ?? [])`; CSS `.rw-gaps-list { max-height: 120px; overflow: auto; margin: 4px 0 0; padding-left: 18px; font-size: 11.5px; color: var(--forebrain-muted-text); overflow-wrap: anywhere; }`.
   - Create `RewindDialog.test.ts` (modeled after `ChangedFilesTab.test.ts` mount pattern):
     - `savepointSupported: false` → 1 `.rw-modes .rc` button with `data-rwmode="chat"`, clicking `[data-testid="rewind-restore"]` emits `restore` with `{ mode: 'chat', keepPaths: [] }` (note `keep` ref initial `[]` — emits `keep` array).
     - default props with `preview: { anchorMessageId: 1, anchorText: 'x', files: [], gaps: [{ path: '/repo/big.bin', reason: 'large_or_unreadable' }] }` → `[data-testid="rewind-gaps"]` contains `/repo/big.bin`; after clicking `[data-rwmode="chat"]` gaps block absent.

4. **`ChangedFilesTab.vue` + test**:
   - props via `withDefaults(defineProps<{ scope: WorkspaceScope; streaming?: boolean; rootPath?: string }>(), { streaming: false, rootPath: '' })`.
   - state `gaps = ref<SavepointGap[]>([])`, `revertError = ref('')`; import `SavepointGap` type from `@/lib/api` and `displayPathOf` from `@/lib/artifacts`.
   - `load()` reads `res.files` and `res.gaps` (`files.value = res.files; gaps.value = res.gaps`; reset both on `!sessionId` and on error).
   - add `watch(() => props.streaming, (now, prev) => { if (prev && !now) void load() })` (keep existing `watch(sessionId, ..., { immediate: true })`).
   - `.chg-path` renders `{{ shownPath(file.path) }}` with `:title="file.path"` where `function shownPath(p: string) { return displayPathOf({ path: p }, props.rootPath) }`, outer row keeps `:data-path="file.path"`.
   - Gaps block above footnote `<p v-if="gaps.length" class="bench-hint" data-testid="changes-gaps">` with title `<b>` or `<div class="cap">` showing `t('chat.changesGapsTitle', { n: gaps.length })` and path lines — use a `<div v-if="gaps.length" data-testid="changes-gaps">` wrapper so test selector clean; CSS `.chg-gaps-list { max-height: 120px; overflow: auto; margin: 4px 0; padding-left: 16px; font-size: 11.5px; color: var(--forebrain-muted-text); overflow-wrap: anywhere; }`.
   - `askRevert` sets `revertError.value = ''`; `confirmRevert` on success clears `revertError`, sets `revertTarget = null`, `await load()`, `await refreshTree()`; on catch sets `revertError.value = getErrorMessage(cause)` only (does not null `revertTarget`). `ConfirmDialog` `:message="revertError ? revertMessage + '\n' + revertError : revertMessage"` and `@cancel` handler resets both `revertTarget` and `revertError` (add small `closeRevert()` function).
   - Update `ChangedFilesTab.test.ts`:
     - `:20` mock `.mockResolvedValue({ files: [...original array...], gaps: [], savepointSupported: true })` (keep original array inside `files`).
     - `:41` expected footnote string updated to new zh string.
     - new tests: (a) `setProps({ streaming: true })` then `setProps({ streaming: false })` → `sessionFileChanges` called twice; (b) mock `sessionFileChangeRevert` rejected → click `[data-testid="chg-revert-..."]` then confirm button inside dialog (`ForebrainModal` confirm button — find via `wrapper.findAll('button').filter(b => b.text().includes('撤销变更'))` or `ConfirmDialog` `.findComponent(ConfirmDialog).vm.$emit('confirm')` — emitting on `ConfirmDialog` component is deterministic) → dialog still open (`revertTarget` non-null / `ConfirmDialog` `open` prop true) and error text present; (c) `rootPath: '/repo'` and mock file `path: '/repo/pkg/a.go'` → row text contains `pkg/a.go` and `data-path` == `/repo/pkg/a.go`; (d) `gaps` non-empty → `[data-testid="changes-gaps"]` renders path.

5. **`ChatWorkbench.vue`, `ChatView.vue`, VS Code `App.vue` and tests**:
   - `ChatWorkbench.vue:111` `<ChangedFilesTab :scope="scope" :streaming="streaming" :root-path="rootPath" />`.
   - `ChatWorkbench.test.ts:50` mock → `.mockResolvedValue({ files: [], gaps: [], savepointSupported: true })`.
   - **`hideChanges` (B5)**:
     - `ChatView.vue:596` `:hide-changes="hideChangesTab"` and define `const hideChangesTab = computed(() => String(sessionInfo.value?.projectType ?? '').trim().toLowerCase() === 'batch' || sessionInfo.value?.savepointSupported === false)` in place of `notACodeConversation` at `:843` (delete old `notACodeConversation`, update comment to say office conversations with project roots also have a changes tab now and only batch/project-type or `savepointSupported === false` hides it).
     - `editors/vscode/webview/src/App.vue:319` `:hide-changes="hideChangesTab"` and replace `notACodeConversation` at `:1535` with `hideChangesTab = computed(() => String(sessionInfo.value?.projectType ?? '').trim().toLowerCase() === 'batch' || sessionInfo.value?.savepointSupported === false)` (`sessionInfo` at `:1147` exists and gets `chatSession` camelCased data — verified).
   - Pass `:savepoint-supported="sessionInfo?.savepointSupported !== false"` to `<RewindDialog>` at `ChatView.vue:631` and `editors/vscode/webview/src/App.vue:369`.
   - `applyRewind` catch (`ChatView.vue` around `:1095`) and `restoreRewind` catch (`App.vue` around `:1290`): `const msg = getErrorMessage(cause); rewindError.value = msg.includes('savepoint_unsupported') ? t('chat.rewindUnsupported') : msg === 'session_busy' ? t('chat.rewindBusy') : msg` (preserves existing `session_busy` → `chat.rewindBusy` localization at `ChatView.vue:1098` and in `App.vue` `restoreRewind` — check `App.vue` existing `session_busy` handling and keep its equivalent branch too). (verify variable name is `rewindError` in both — grep `rewindError` in both files: `ChatView.vue` has `const rewindError = ref('')` at `:1022`, `App.vue` has `rewindError` ref passed `:error="rewindError"` at `:374` — use exact ref var names found in each file; and `t` is in scope in both — grep `const { t }` / `t(` in `App.vue` if needed).
   - Keep `message-rewind` buttons visible (never gated by `savepointSupported`).
   - Tests:
     - **`ChatView` must have workbench open before `findComponent(ChatWorkbench)` (F4 closed — `ChatView.vue:587` gates `<ChatWorkbench v-if="workbench.open.value && ...">`, and `ChatView.test.ts:210` stubs `ChatWorkbench: true`)**: use exact verified recipe — in each subtest `const wb = useWorkbench(); wb.open.value = true` (check `ChatView.test.ts:373` existing import/call of `useWorkbench` — import or call the same way line 373 does) before `await mountView()`, and mock `forebrainApi.chatSession` (via `vi.spyOn(forebrainApi, 'chatSession').mockResolvedValue({ id: 's1', title: 't', projectType: type, savepointSupported: flag, project: { id: 'p1', name: 'p', root: '/work/proj', projectType: type } })` or follow the existing `mockSessionProject` mock helper at `ChatView.test.ts` if it already mocks `chatSession` — read `mockSessionProject` body at its definition and override `savepoint_supported` / `savepointSupported` consistently; with `useWorkbench().open.value = true` and `project` root present so `isFreshChat` is false, `ChatView.vue:587` renders the stubbed `ChatWorkbench`). Assert `wrapper.findComponent(ChatWorkbench).props('hideChanges')` — import `ChatWorkbench` component reference if not imported or use `wrapper.findComponent({ name: 'ChatWorkbench' })`? Stub `ChatWorkbench: true` registers original component in VTU 2.5.1 so `findComponent(ChatWorkbench)` works once `ChatWorkbench` is imported (add `import ChatWorkbench from '@/components/chat/ChatWorkbench.vue'` in test file). Assert `hideChanges` true for `{projectType: 'office', savepointSupported: false}`, false for `{projectType: 'office', savepointSupported: true}`, true for `{projectType: 'batch'}` (note `isFreshChat` must be false: pass `project` with `id` non-empty or seed messages as `seedThread()` at `ChatView.test.ts` existing rewind tests do — reuse `seedThread()` before mount as those tests do).
     - **`App.test.ts` (VS Code) verified recipe** (`App.vue:309` gates `<ChatWorkbench v-if="workbench.open.value && !isFreshChat && !drawerVisible">`; existing working pattern at `App.test.ts:441-476`): push session route body with **snake_case** fields (`routes.push({ prefix: '/api/chat/sessions/s-9', body: { id: 's-9', title: 't', project_type: 'office', savepoint_supported: false, project: { id: 'p1', name: 'p', root: '/repo', project_type: 'office' } } })` — axios interceptor `toCamelCase` converts `savepoint_supported` → `savepointSupported`; verify how `routes.push` matches exact vs prefix paths by reading `App.test.ts` around lines 30-70 and 441-476 and follow the exact route-matching shape used there), then `mountApp()`, `transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })`, `settle()`, `await wrapper.get('[data-testid="header-workbench"]').trigger('click')`, `await settle()` (flush promises), and assert `wrapper.findComponent({ name: 'ChatWorkbench' }).props('hideChanges')` (`findComponent(ChatWorkbench)` with imported component if stubbed — follow `App.test.ts:441-476` which already clicks header-workbench successfully). Run 3 subtests with fresh `mountApp()` / route for office-unsupported (`false`), office-supported (`true`), batch (`true`, note batch may show read-only banner rather than header-workbench — check `App.vue` header buttons for batch; if batch hides header-workbench, test batch via `savepoint_supported: true` + `project_type: 'batch'` only if header-workbench exists, otherwise assert batch `hideChanges` rule in a direct computed unit assertion on `ChatView.test.ts` / component prop check that is rendered — verify with the test run before committing).

**Verify Step 6**:
```bash
cd frontend && pnpm typecheck
cd frontend && pnpm exec vitest run src/components/workbench/ChangedFilesTab.test.ts src/components/chat/ChatWorkbench.test.ts src/components/chat/RewindDialog.test.ts src/views/ChatView.test.ts
cd editors/vscode/webview && pnpm typecheck && pnpm exec vitest run
```
Expected: all exit 0.

### Step 7: Cross-layer end-to-end integration tests (`pkg/gateway/http_server_test.go`)

`http_server_test.go` is `package gateway` (paired with `http_server.go` — in Scope). Tests here may import `pkg/state`, `pkg/tool`, `pkg/turn` and `appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"` (test files are not scanned by `fanOutBudgets`). Reuse existing imports in `http_server_test.go` and add only missing test-file imports.

Helper in test file:
- `setupSavepointSession(t, projectType string, nonGit bool) (ctx, store, projectRoot, sid string, ...)`:
  - real SQLite `state.OpenStateForTest(t.Context() or context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))`; `store := state.NewSessionStore(db, "main")`, `store.Ensure(ctx, sid, sid)`.
  - `ps := state.NewProjectStore(db, "main")`; create project row — inspect `rg -n "func \(s \*ProjectStore\) Create" pkg/state/project_store.go -A 12` for exact signature (`Create(ctx, Project{...})` or params) and create with `Root: root, Name: "p", ProjectType: projectType`; call `ps.BindSession(ctx, sid, project.ID)`; set frozen session `project_type` via SQL `UPDATE fb_sessions SET project_type=? WHERE id=?` using `dbx.Exec` (test file so architecture SQL checks skip `_test.go`).
  - `tools := tool.NewState(root)`, `tools.SetHistoryDir(filepath.Join(t.TempDir(), "history"))`, `tools.SetFileChangeRecorder(store)`.
  - `eng := &turn.RewindStore{Store: store, Runs: &state.RunStore{DB: db}, Snap: tools, ResolveScope: func(ctx, s string) (string, string, error) { pt, err := ps.SessionProjectType(ctx, s); ... return pt, root, nil }}` (or use `&turn.RewindStore{..., ProjectType: projectType, ProjectRoot: root}` — use `ProjectType`/`ProjectRoot` static fields on test engine so no DB session-id mismatch issues, and test `ResolveScope` separately via gateway handler tests).
- `runShell(t, ctx, tools, cmd)` helper: `st` must be `tools` (the same `*tool.State` with recorder) → `shellTool, _ := tool.NewShellTool(tools, &tool.AgentToolRuntime{Home: t.TempDir(), Cfg: &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess}})`, `shellTool.Handle(ctx, JSON command)`. Stamped ctx per turn: `ctx := tool.WithConversationSessionID(tool.WithProjectRoot(tool.WithProjectType(context.Background(), projectType), root), sid)` + `tool.WithTurnAnchorMessageID(ctx, uRowID)` (verify `tool.WithConversationSessionID` and `tool.WithTurnAnchorMessageID` exported signatures — both exist in `pkg/tool/state.go`).

Tests to write in `pkg/gateway/http_server_test.go`:

1. `TestRewindSavepointShellEndToEnd` (subtests `non-git coding`, `non-git office`, `git coding` — run `git init -q` + initial commit only when `!nonGit`, and for git case commit initial files first):
   - Pre-create `existing.sh` with `"old\n"` mode `0755`.
   - User message M1 (`u1, _ := store.Append(ctx, sid, "user", "first task")`).
   - Turn M1 shell (`TurnAnchorMessageID = u1`): `printf 'line1\n' > made.txt && printf 'echo hi\n' > script.sh && chmod 755 script.sh`. Assert `<root>/.git` absent when `nonGit`.
   - User message M2 (`u2` via `store.Append`).
   - Turn M2 shell (`TurnAnchorMessageID = u2`): `echo line2 >> made.txt && printf 'changed\n' > existing.sh && echo extra > extra.txt && printf 'dirty\n' > dirty.txt && chmod 644 script.sh` plus run another shell command `printf 'more\n' > fail.txt; exit 3` (failed command exit code non-zero — assert `Handle` returns without losing ledger).
   - `PreviewRewind(ctx, eng, sid, u2)` → `SavepointSupported == true`, files include `made.txt`, `existing.sh`, `extra.txt`, `dirty.txt`, `fail.txt`, and `script.sh` (because `chmod 644` mode-only change produced a ledger row with `BeforeMode = 0o100755`!). If `script.sh` mode-only produced no row on this git version (test proves it does — verified via test), assert accordingly: our contract test asserts `script.sh` IS in `Files` and after rewind its `Perm() == 0o755`.
   - `Rewind(ctx, eng, sid, u2, turn.RewindModeBoth, nil)`:
     - `made.txt` == `"line1\n"`, `extra.txt` and `dirty.txt` and `fail.txt` absent, `existing.sh` == `"old\n"` with `Perm() == 0o755`, `script.sh` has `Perm() == 0o755` (executable bit restored after `chmod 644`!), M2 hidden (`ListVisibleUserMessages` has only M1).
   - `UndoRewind` → `made.txt` == `"line2..."` (contains `line2`), `extra.txt`/`dirty.txt`/`fail.txt` exist again, `script.sh` perm back to `0o644` (Undo restores pre-rewind mode!), M1 and M2 both visible again.
   - `Rewind(ctx, eng, sid, u1, turn.RewindModeCode, nil)` → `made.txt` and `script.sh` absent (`code` restores files to before M1) while M1 and M2 user messages **still visible** (mode `code` never hides messages). `UndoRewind` → files back and messages still visible.

2. `TestRewindSavepointNonGatedAndGapsEndToEnd`:
   - Non-gated session (`batch` project type): run shell creating `b.txt` → assert `store.AllFileChanges` empty for session; `eng.Rewind` `both` → `ErrSavepointUnsupported`; `eng.Rewind` `chat` → succeeds and `UndoRewind` → succeeds (chat Undo works on non-gated).
   - Gaps with lowered `shellDiffMaxHashBytes` (in `pkg/tool` unit tests gaps are already tested; for gateway test of `gaps` API just insert a gap via `store.RecordSavepointGaps` and a ledger row via `RecordFileChange`, then assert `PreviewRewind` `Gaps` includes it and `Rewind(both)` works and `RevertFile` via `turn.RevertFile` clears that path's gap). Also verify HTTP `/file-changes` `gaps` field round-trips.

**Verify Step 7**:
```bash
CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'TestRewindSavepoint' -count=1 -timeout 10m
```
Expected: exit 0, all pass (on macOS and Linux — avoid GNU-only flags in shell commands; `printf`, `echo`, `chmod`, `rm` are POSIX).

### Step 8: Full gates and hygiene

Run in worktree with `PKG_CONFIG_PATH` set and `FOREBRAIN_HOME` scratch dir, `FOREBRAIN_TEST_DATABASE_URL` unset:

```bash
gofmt -l cmd pkg third_party plugins
# expected: empty output

CGO_ENABLED=1 go vet -tags fts5 ./pkg/state ./pkg/turn ./pkg/tool ./pkg/gateway ./pkg/tui

CGO_ENABLED=1 go test -tags fts5 ./pkg/state ./pkg/turn ./pkg/architecture -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -count=1 -timeout 20m
CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'Rewind|FileChange|Session|Deliverable|Shell' -count=1 -timeout 15m
CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'Rewind|Command|Deliverable' -count=1 -timeout 10m

cd frontend && pnpm typecheck && cd ..
cd frontend && pnpm exec vitest run src/components/workbench/ChangedFilesTab.test.ts src/components/chat/ChatWorkbench.test.ts src/components/chat/RewindDialog.test.ts src/views/ChatView.test.ts && cd ..
cd editors/vscode/webview && pnpm typecheck && pnpm exec vitest run && cd ../../..
```

All must exit 0. Never start Docker MySQL/PostgreSQL or run `scripts/test-db.sh`.

## Test plan

- Existing structural exemplars:
  - `pkg/turn/rewind_test.go` `newRewindHarness` (`:29`) — updated with `ProjectRoot` on `eng`.
  - `pkg/tool/shell_diff_test.go` `newShellDiffRepo` (`:18`) and `shell_tool_test.go` `NewShellTool` runtime (`:1477`).
  - `pkg/tool/file_tools_test.go` `recordingFileChanges` + `snapshotTestState` (`:1585`).
  - `pkg/tui/run_test.go` `rewindSelector` / `rewindTestSession` (`:7873`).
  - `pkg/gateway/api_routes_test.go` rewind HTTP tests (`:7235-7290`).
  - Frontend `ChangedFilesTab.test.ts`, `ChatWorkbench.test.ts`, `ChatView.test.ts` mount/vi.spyOn patterns.
- Every new Go `Test*` function is added to an existing paired `*_test.go` file listed in Scope (`schema_migrations_test.go`, `rewind_test.go`, `shell_diff_test.go`, `shell_tool_test.go`, `file_tools_test.go`, `http_server_test.go`, `api_routes_test.go`, `run_test.go`) — **zero** new Go test files lacking a matching production `.go`, and every modified Go filename has at most 2 underscores (all listed filenames have ≤2).
- Named regression tests added across Steps 1–7 cover: symlink-root path merging, missing snapshot non-truncation, symlink non-write-through, 0755 restore, 6MB binary blob round-trip, mode-only chmod restore, before-large shrink no-delete + gap, cancelled/timeout shell write ledger capture, >5-file untruncated ledger and 2000-cap overflow gap (with lowered var in test), `cat-file --batch` missing-sha stream framing, branch pruning with 405 keep paths, gap branch pruning (`anchor=0` gaps survive), chat-only gate on `batch`/unrooted/missing-root, chat Undo on non-gated, `code` mode leaving messages visible on Undo, non-git shell card + ledger without `.git` creation, office-with-root showing 变更文件 tab, workbench auto-refresh and revert-failure dialog retention, `savepoint_unsupported` 409 distinct from `session_busy`.

## Done criteria

Machine-checkable. ALL must hold:

- [ ] `pkg/state/schema_migrations.go` has `stateSchemaVersion = 3` and v3 migration with non-nil `apply`, `applyMySQL`, `applyPostgres`. `schema.sql`, `schema_mysql.sql`, `schema_postgres.sql` and migration v3 create `fb_savepoint_gaps` with `anchor_message_id`, index `idx_fb_savepoint_gaps_session` on `(session_id, anchor_message_id)` and no `path` index; add `fb_file_changes.before_mode` (`33188`) and `origin` (`'file_tool'`) right before `created_at_ms` and `fb_rewinds.keep_paths_json` after `created_at_ms`. `go test -tags fts5 ./pkg/state -count=1` exits 0 including offline `TestSavepointSchemaScriptsOfflineParity` and `TestSavepointLedgerMigrationFromV2` with `FOREBRAIN_TEST_DATABASE_URL` unset.
- [ ] `pkg/architecture` full suite (`CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1`) passes — including `TestFanOutOnlyShrinks` (`TestFanOutOnlyShrinks` name verified at `cache_test.go:263`), `TestSQLiteStatementsUnchanged` (`git diff` on `sqlite_sql_snapshot.json` only via regenerated script output, re-running `go run ./scripts/sqlite-sql-snapshot` produces clean git status on that file), `TestStatementsHaveDialectArms`, `TestTestFilesCorrespondToProductionFiles`, `TestFileNamesHaveAtMostTwoUnderscores`.
- [ ] Path normalization & file-tool modes: `recordFileChange` and shell ledger both store `resolveForLedger` paths; `edit_file` on `0755` records `BeforeMode = 0o100755`; file-tool rows never store `0120000` symlink `BeforeMode` with regular-file bytes; non-gated `savepointEnabled == false` writes zero ledger rows and zero pre-write snapshots from file tools and shell.
- [ ] Shell ledger coverage: shell create/edit/delete/chmod executable-bit/failed command/cancelled or timed-out command/tree-mover commands produce ledger rows (up to `shellLedgerMaxPaths = 2000`, `CreatedAtMs` = command before-snapshot time, `Origin="shell"`), with exact `before_snapshot` bytes including 6MB binary files and symlink link-target bytes for shell git symlinks. Explicit before-large guard runs before blob reads (`if _, wasLarge := kept[i].beforeLarge[kept[i].rel]; wasLarge { skipLargeBefore[i] = true; addGap(..., "large_or_unreadable") }` for **all** `status` values including `D`, and assembly loop checks `if skipLargeBefore[i] { continue }`) so a shrunk >20MB file never gets an `ExistedBefore=false` row and a deleted path that was large at command start never restores a stale indexed small blob. Large-gap detection uses `wr.largeDeltaRel` (symmetric difference including deleted large keys, computed with non-in-place pruned `r.lastSnap.large` map in `snapshot`) — test proves both `echo x > huge.log` shrink AND plain `rm huge.log` deletion of an untracked 4KB (>1KB threshold in test) file emit `"large_or_unreadable"` gaps and zero bad rows. Ledger reads untruncated `records`, not card `Files` (5-file display cap does not limit ledger). `ChangedFiles` cap on `ShellEditDiff` stays 200.
- [ ] Candidate completeness: every candidate path modified by shell either lands in `fb_file_changes` or in `fb_savepoint_gaps` — proven by tests for `command_path_cap` overflow and before-large shrink/delete (`>20MB` existing file never recorded as `ExistedBefore=false` and never silently dropped; gets `"large_or_unreadable"` gap), plus `"snapshot_before_failed"`/`"snapshot_failed"` gaps on watch/blob/snapshot failure and `"snapshot_budget"` on build-budget exhaustion. `gaps` DB persistence uses a fresh context (`context.WithoutCancel`) never the expired build `dctx`.
- [ ] Blob batch streaming: ledger reads blobs via `git cat-file --batch` streaming (`withBlobsBatch` with synchronous per-blob consumer so peak memory is one blob ≤20MB, never retaining all blobs in a map) with exact byte + trailing newline consumption, >20MB discard keeping stream in sync, and `<sha> missing` handling tested with missing sha before/between real blobs.
- [ ] Non-git snapshots: standalone repo `GIT_DIR` in `/tmp` has no `alternates`, empty seed index, and never creates `<root>/.git` (asserted in integration test for coding and office non-git roots). Shell card `shell_edit_diff` on non-git non-batch project roots is produced (D1). Per-watch snapshot state uses `shellSnapState` (`snapshot() (shellSnapState, error)`) so `large` maps are per-snapshot value fields, never shared mutable cross-watch comparison state.
- [ ] D2/D4/D6 behavior: external tool writes excluded before selecting display `Files` and computing `MoreFiles` (`MoreFiles == max(0, totalSurviving - len(Files))`, test with 4 external + 8 shell files green); whole-command git tree movers keep card `Skipped` note while recording ledger; symlinked-directory paths from `classifyChanged` recorded in `gaps` (`"symlinked_dir"`) and never pushed into `large`/`Files`. Card `shellEditDiffBlocks` note behavior unchanged.
- [ ] Rewind engine safety: scope check for `both`/`code` runs before `FixPendingRewinds` and leaves prior pending chat rewind untouched on rejection (`ErrSavepointUnsupported`); all three modes (`chat` included, with `FilesJSON="[]"`) persist `InsertRewind` pending before hiding messages and after `FixPendingRewinds` so `chat` Undo works; preflight fails before touching files on missing `BeforeSnapshot` or real directory target; regular restore uses temp+rename and preserves `perm` (`0755` restored after current mode differs); symlink restore never writes through symlink and round-trips via `os.Readlink` on Undo; compensation on failure at index `k` compensates indices `k..0` inclusive and only `DeleteRewind`s when all compensation succeeded.
- [ ] Visibility & Undo modes: `chat` and `both` hide messages on Rewind and restore on Undo; `code` never hides/restores messages on Rewind or Undo; non-gated `chat` works via both TUI and HTTP and its Undo works via HTTP (`api_routes_test.go:7281` green).
- [ ] Branch pruning: `fixPendingRewindsInTx` runs inside `appendRowInTx`'s transaction and `FixPendingRewinds` tx; prunes `fb_file_changes` only for `both`/`code` with one single `DELETE` using chained `AND path NOT IN (...)` chunks and `?` placeholders passed through `dbx.Rebind` (405 keep-path test proves zero keep rows deleted); prunes `fb_savepoint_gaps` with `anchor_message_id >= anchor AND anchor_message_id > 0` for all modes; `anchor_message_id == 0` gaps survive pruning and are returned by `SavepointGapsSince`.
- [ ] Gating & UI scope:
  - Non-gated (`projectRoot == ""` or `projectType == batch` or root missing) sessions: `Rewind(both/code)` → `ErrSavepointUnsupported` / HTTP 409 `"savepoint_unsupported"`, `Rewind(chat)` → 200; workbench `hideChanges` true; `RewindDialog` and TUI `/rewind` offer only `chat`; message rewind button remains clickable.
  - Office session with project root and `savepointSupported !== false`: workbench `hideChanges` is **false** on web and VS Code (regression tests assert `ChatWorkbench` `hideChanges` prop false for office-supported, true for office-unsupported and batch).
  - `RewindPreview` exposes `savepoint_supported` and `gaps`; `RewindDialog` renders gaps only for non-chat modes; `ChangedFilesTab` renders gaps and reloads when `streaming` transitions `true → false`, displays project-relative path with `:title` and full `data-path`, and keeps revert confirmation dialog open with error text on failure.
  - Frontend `rewind` 409 handler distinguishes `"savepoint_unsupported"` from `"session_busy"` and callers show `t('chat.rewindUnsupported')` (zh 「此项目仅支持回滚对话。」 / en `This project supports rewinding the conversation only.`) instead of session-busy text.
- [ ] Copy checks:
  - `rg -n "Terminal command changes are not undone|终端命令造成的改动不会撤回" pkg frontend editors` → zero matches.
  - `rg -n "Claude Code" pkg/tool/shell_diff.go pkg/tool/shell_tool.go pkg/tool/file_tools.go pkg/tool/diff_blocks.go` → zero matches.
  - New locale strings contain no `file(s)`.
- [ ] `git diff ff290a5f -- frontend/src/components/DiffView.vue frontend/src/components/chat/ConversationTurn.vue frontend/src/composables/useChatStream.ts pkg/turn/events.go pkg/turn/deliverables.go pkg/tool/tool_writes.go` is **empty**.
- [ ] Step 8 verification commands all pass (`gofmt` empty, `go vet` exit 0, listed Go suites green including `pkg/tool` full and `pkg/architecture` full and deliverables tests in `pkg/turn`, frontend typecheck + vitest, VS Code webview typecheck + vitest), run on SQLite only.
- [ ] Git hygiene: only Scope files modified (`git status --porcelain` reviewed; every extra `pkg/tool/*_test.go` context-only change reported with reason); commits on `exec-565-savepoint-rewind` with `-s` and `Generated and delivered by: <provider>/<ModelName>@<effort>` footer; nothing pushed or merged to `dev`; worktree commits do not touch `plans/`.

## STOP conditions

Stop and report with evidence (do not improvise) if:

- Baseline drift: `git diff ff290a5f` non-empty on in-scope files at start, or `stateSchemaVersion` != `2` at baseline.
- Environment setup fails: `PKG_CONFIG_PATH` missing `pdfium.pc` or `pkg/gateway/dist` missing even after copying from `MAIN` — fix setup; if `Step 0` red tests fail for compiler/setup reasons rather than stated defects, stop and report.
- Any need to add a new `pkg/...` import to `pkg/tool` or `pkg/state` production files (would violate `fanOutBudgets` / layer ceiling) — do not add it; report instead.
- A shell command is proven unable to emit mode-only `chmod 644` diff entries via `diff-tree --raw` on this git version after running the test — do not fake `BeforeMode` by reading disk after the command; report the git behavior with `git diff-tree --raw` output and stop (do not rewrite Step 7's `script.sh` assertions to hide the gap).
- A step's verification command fails **twice** after a reasonable focused fix attempt — report exact failing command, test names and error output.
- Any out-of-scope file must be modified to make code compile or pass existing tests (outside explicitly permitted context-only `WithProjectRoot` additions to `pkg/tool/*_test.go` files found via `rg -l SetFileChangeRecorder pkg/tool`, which you must list in your report) — stop and ask reviewer.

## Maintenance notes

- **Permissions semantics (important for reviewers and future work)**:
  - File-tool rows store regular-file permissions from `os.Stat` (`0o100xxx`) because file tools snapshot regular bytes via `os.ReadFile` and `atomicWrite` replaces any symlink with a regular file via `os.Rename`.
  - Shell ledger rows store git tree modes (`100644` vs `100755`, and `120000` symlink when blob bytes are link target). Git tracks only the executable bit — non-executable permission changes (`chmod 600`, `chmod 700`, group bits) do not produce git tree diffs and are **not** restored. State this plainly in the final report.
- **Performance and snapshot boundaries**:
  - Non-git standalone roots hash the non-ignored project tree into a private `/tmp` git repo: first snapshot cost is bounded by `shellDiffFirstTimeout` (10s) and subsequent snapshots use `git status` porcelain with untracked cache. Ignored files (`.gitignore`, global excludes) are intentionally never hashed (keeps `node_modules` etc. out). Per-watch display `selectRecord` runs under a 3s wall-clock budget and 100-read cap; ledger blob reads run in one `cat-file --batch` process per direction per repo under 25s build budget, streaming one blob into `SnapshotBeforeWrite` at a time (bounded memory). If watch before-snapshot fails, a `"snapshot_before_failed"` gap for the watch root is persisted so users are warned in rewind preview and workbench.
  - `.git` internals (HEAD, branch refs, git index) are never snapshotted or restored — `git checkout` / `git reset --hard` rewind restores **working-tree file contents and executable bit** of tracked non-ignored files only.
  - `process` background daemons and post-exit detached writes are outside snapshot windows.
  - MySQL/PostgreSQL runtime is not exercised per owner SQLite-only rule; parity verified by `dbx.SQL` arm presence tests and offline schema script tests.
- **Reviewer focus list**:
  - `withBlobsBatch` pipe framing and lock bound: acquires `repo.mu` internally for its whole duration (at most `dctx` budget 25s / `cctx` 30s hard timeout — concurrent `beginShellEditDiff` before-snapshots on the same repo block only within that bound, never indefinitely); writes one sha line + flush then immediately reads response before writing next line (no pipe deadlock); `size > shellDiffMaxHashBytes` discards `size+1` bytes; `missing` consumes zero body bytes; `buf` discarded after each `visit` callback returns (`pendingBySHA map[string][]int` stores only candidate indices, never byte slices). `finish`/`release` never hold `r.mu` while calling each other (`finish` two-phase `begin`/`end` lock with `finishDone` channel, compute strictly outside `r.mu`).
  - `finish` idempotency (`finished` / `cachedDiff` under `r.mu`) and `release` lock ordering (never hold `r.mu` while locking `shellDiffRepos` or `repo.mu` — run `-race` check from Step 4).
  - `Rewind` order: scope check → preflight undo snapshots & before bytes → `hiddenFrom` → `FixPendingRewinds` → `InsertRewind` → file restores (with `k..0` compensation) → `RewindMessagesFrom`. `chat` mode goes through `FixPendingRewinds` + `InsertRewind` + `RewindMessagesFrom` with empty `undos` and never checks scope.

## Review notes

- **Full independent round 1** — `plan` cold read by `qoqo/DeepSeek-Flash` (`subagent_type=plan`, task `subagent-f2dedfcf-0f14-4541-8bb2-6afee61ff366`, run `434f524d-c9dd-449e-b2b2-f10cb239f6d3`; prior pre-audit-draft general cold read on the earlier template was run `b3192c5a-d5ad-43de-972b-6deb198cee66`, task `subagent-dfb2dee1-ff2d-4bb6-8281-9f30295e2fb4`): **REVISE**, 16 findings F1–F16 (1 BLOCKER: `beforeLarge` untracked large file shrunk `<20MB` reported as `A` → rewind would delete an existing large file and deleted `>20MB` files produced neither row nor gap; 8 MAJOR: F2 Step 3 compile failure because `shell_tool.go` `beginShellEditDiff` calls updated only in Step 4, F3 indentation placing `InsertRewind` inside `both/code` preflight so `chat` rewind would hide messages without `fb_rewinds` row and break chat Undo, F4 cancelled/timed-out shell commands return at `shell_tool.go:618`/`:655` before `finish` at `:789` losing all writes, F5 expired 25s `dctx` also used for final SQL persistence losing rows and budget-exhaustion gaps, F6 compensation loop `k-1..0` excluding group `k` after non-atomic `os.Remove`+`os.Symlink` failure leaving deleted link unrecorded, F7 file-tool `os.ReadFile` snapshots of symlink targets paired with `0o120000` `BeforeMode` restoring target text as link name, F8 `chmod 700` cannot produce git mode change so Step 7 assertions impossible, F9 `before==""` watch skipped with no gap row; 7 MINOR: F10 `$1` + `?` placeholder mixing, F11 `keepPaths` trim inconsistency between skip and `KeepPathsJSON`, F12 Step 0 `os.WriteFile` not changing existing file perm so red test green on baseline, F13 `TestFanOutOnlyShrinks` real test name + line anchors, F14 residual multiple-choice wording and leftover `diffSince`/`unavailableDiff` compile breaks, F15 non-git cold snapshot latency unmeasured, F16 per-row `sessionID`/`path` validation errors dropped in `RecordFileChanges`). Reviewer ran baseline `pkg/architecture`, `pkg/state` and `pkg/turn` focused tests — all green on baseline — and confirmed `dialectAllowlist` already covers `schema_migrations.go`.
- **Revision 2 (audit `plan` workflow, this revision)**:
  - Author opened and verified each cited location (`shell_tool.go:618-622,655,325,789`, `atomicWrite` `file_tools.go:1246-1275`, `api_routes_test.go:7281-7285`, `cache_test.go:263`, `dialect_coverage.go:46-60`, `ProjectStore.Get` returning value `Project`).
  - F1 fixed via `beforeLarge`/`afterLarge` symmetric comparison and explicit guard refusing `ExistedBefore=false` rows for paths present in `beforeSnap.large` (gap `"large_or_unreadable"` instead).
  - F2 fixed: `shell_tool.go` two call sites pass `""` in Step 3 and are updated to real `watchRoot` in Step 4, so Step 3 compiles and tests green independently.
  - F3 fixed: explicit flat lettered order (a)–(h) in `Rewind` with `FixPendingRewinds` + `InsertRewind` (`FilesJSON="[]"` for empty `undos`) common to all three modes before file writes/message hiding, plus new chat-Undo tests.
  - F4 fixed: idempotent `finish` (`finished`/`cachedDiff` under `r.mu`) plus `defer st.recordShellLedger(...)` in `runSandboxedShellCommand` covering cancel/timeout/denied early returns without touching `completionOutput`.
  - F5 fixed: separate `pctx` (10s `WithoutCancel`) for `writeShellLedgerRows` and `writeShellLedgerGaps`; gap construction for remaining candidates continues even after build `dctx` expires.
  - F6 fixed: compensation runs `j := k; j >= 0; j--` (`k..0` inclusive) and deletes `rec` only when all undo succeed.
  - F7 fixed: file tools use `beforeRegularFileMode` (`os.Stat` regular permissions `0o100xxx`, never `0120000`) matching `atomicWrite` symlink-replacing behavior; shell git symlinks use `mode1` `120000` with blob link-target bytes.
  - F8 fixed: executable-bit (`0644`/`0755`) semantics stated explicitly; non-executable perm changes documented as git snapshot boundary; scenario uses `chmod 644` exec-bit removal with mode-only `BeforeMode` test and STOP condition if git emits no mode-only record.
  - F9 fixed: `w.before == ""` watches persist `"snapshot_before_failed"` gap rows for watch root.
  - F10–F16 fixed: uniform `?` + `dbx.Rebind` rule for all new `dbx.SQL` in `rewind.go`; trimmed deduped `keepList` used once for skip/JSON/prune; Step 0 mode repro removes/recreates file with `0600` so baseline fails deterministically; `TestFanOutOnlyShrinks` and verified line anchors corrected; all conditional design text collapsed to single frozen choices (`lastSnap shellSnapState` single struct return from `snapshot`, delete `diffSince`/`unavailableDiff`/`dropExternalWrites`, refuse restore over real directories, fixed gap-only confirmation condition); `TestStandaloneShellDiffBudgetOnManyFiles` timing test added; per-row error strings preserved in `RecordFileChanges` pre-validation loop.

- **Closure pass 1** (same reviewer `subagent_continue` on `subagent-f2dedfcf-0f14-4541-8bb2-6afee61ff366`): confirmed all original **F1–F16 `CLOSED`**, and returned 7 newly introduced defects **NF1–NF7** (`REVISE`): NF1 `finish` holding `r.mu` while calling `release` which also locks `r.mu` → non-reentrant mutex self-deadlock on first shell command; NF2 superseded `readBlobsBatch` map-returning spec left beside `withBlobsBatch` so executor might implement unbounded map; NF3 missing `afterSymlink` field on `watchDiffResult` and unassigned `beforeReason[i]` / `inBeforeLarge` candidate fields; NF4 `withBlobsBatch` `r.mu` lock scope unspecified (races with `snapshotFailed` deleting `r.private` or blocks up to budget); NF5 non-git outer `watchRoot` plus nested git repo both watched → same files double-counted on card `Files`/`MoreFiles`/`ChangedFiles`; NF6 Step 0 mode test `BeforeMode` still 0 at Step 2 where default is `0644` so Step 0 red test wouldn't turn green; NF7 user-facing `rewindTerminalNote` copy over-claimed restoring all shell changes without stating executable-permission scope.
- **Revision 3**: NF1–NF7 all fixed with single deterministic rules: `release()` and `finish()` strict non-reentrant two-phase locking (`finishDone` channel, `release`/`computeDiff` never called under `r.mu`); `readBlobsBatch` completely removed, only `withBlobsBatch` specified (takes `r.mu` internally with bounded `ctx` deadline, synchronous `visit` callback discarding `buf` after return); `watchDiffResult` fields fixed (`beforeLarge`, `afterSymlink`, `afterLarge` set on every return path), `shellLedgerCandidate` fields fixed (`path`, `rel`, `repo`, `rec`, `beforeAtMs`, `beforeLarge`), `beforeReason` slice initialized to `"snapshot_failed"` and set in `visit`; nested git repo deduplication via `w.nestedExclude` (`nestedExclude []string` parameter on `computeWatchResult`, test `TestShellDiffNestedRepoNoDoubleCount`); Step 0 test instruction explicit to add `BeforeMode: 0o100755` after Step 1; `rewindTerminalNote` narrowed to zh 「shell 命令改动的文件内容与可执行权限也会一并恢复。」 / en 「Shell changes to file contents and executable permissions are restored too.」.

- **Closure pass 2** (same reviewer `subagent_continue`): confirmed all **NF1–NF7 `CLOSED`**, caught 6 localized leftovers from the Revision 3 edits (`R1–R6`): R1 `beforeLarge`+`status=="A"` guard accidentally dropped when `recordShellLedger` prose was rewritten (would re-open original F1 deletion on shrink); R2 `computeDiff` early-return `if r.skipped` at L417 contradicting loop-fill rule + missing `external == nil` fallback for skipped runs; R3 early-return `watchDiffResult` literal omitting `afterLarge` causing false large-file gaps; R4 stale duplicate bullets L569–571 with removed names; R5 stale 2-arg `recordShellLedger` in Current state L103; R6 `anyBeforeMissing` unused variable instead of `unavailable = true` losing card `Unavailable` on failed before-snapshot.
- **Revision 4**: R1–R6 all closed by targeted edits: explicit `skipLargeBefore []bool` precomputed before blob passes (`wasLarge && status=="A"` → `addGap("large_or_unreadable")` and skip both blob passes and row assembly via `if skipLargeBefore[i] { continue }`); `computeDiff` single loop fills `watchResults` and `lastExternal` before `if r.skipped` return, `w.before == ""` sets `unavailable = true` directly; `external` non-nil fallback `if external == nil { external = toolWritesBetween(...) }` in `recordShellLedger` immediately after unlock; both `watchDiffResult` return literals include `afterLarge: afterSnap.large` and `beforeLarge: beforeSnap.large`; `results` local slice allocated and copied from `watchResults` before watch loop; stale duplicate bullets deleted; 3-arg `recordShellLedger` consistent everywhere; Done criterion pins the explicit `skipLargeBefore` guard.

- **Same-reviewer closure pass 3**: returned **`VERDICT: APPROVE`, `FINDINGS: NONE`**, all **R1–R6 `CLOSED`** (task `subagent-f2dedfcf-0f14-4541-8bb2-6afee61ff366`, run `434f524d-c9dd-449e-b2b2-f10cb239f6d3`).
- **Final gate — fresh `verification` subagent** (`qoqo/DeepSeek-Flash`, task `subagent-1869082b-3a2c-4a2b-b633-da2880841022`, run `e9b1d0d6-0517-4385-9c71-3dcd98f6779c`): first pass returned `FAIL` with **F1 (BLOCKER) + F2–F4 (MINOR)** backed by executed git adversarial probes:
  - F1: untracked `>threshold` file deleted by shell is invisible to `git status` → unchanged fast-path returned stale `r.lastSnap.large` so `afterLarge` still contained key with same signature and no gap fired; also a file indexed small earlier then grown large then deleted (`1 AD`) yielded `diff-tree D` with stale small `sha1` which `status=="A"` guard missed → row restoring stale 2-byte bytes. Fix in Revision 5: (a) `snapshot` replaces `r.lastSnap.large` with a **new pruned map** (`liveLarge`, never mutating previous map in place so earlier `beforeSnap.large` keeps deleted key) before unchanged fast-paths; (b) `computeWatchResult` computes `largeDeltaRel` as symmetric difference of `before`/`after` `large` (including deleted keys); (c) `skipLargeBefore` guard checks `wasLarge` in `beforeLarge` for **all** `status` (`A`/`M`/`D` without restriction) → gap only, skip blobs and row; plus three scenarios in test (untracked large shrink, untracked large delete with clean status, indexed-small-then-grown-large delete with stale `sha1`) and non-mutation assertion.
  - F2: preserve existing `session_busy` → `t('chat.rewindBusy')` mapping alongside `savepoint_unsupported` in rewind error handling.
  - F3: stale phrase `takes watchRoot` in D1 replaced with `uses r.watches and r.watchResults`.
  - F4: workbench tests now specify opening workbench first (`useWorkbench().open.value = true` + `seedThread()` on web; `mountApp` + `openSession` + click `[data-testid="header-workbench"]` with snake_case route body in VS Code) so `findComponent` finds `ChatWorkbench` behind `v-if="workbench.open.value ..."`.
  - Verified clean by final gate (no change needed): `FileChangesForRunTree` PG `$1..$5` numbering unaffected by `changedFileColumns` additions; fresh-vs-migrated physical column order differences (`ALTER TABLE ADD COLUMN` appends at end while `CREATE TABLE` places before `created_at_ms`) are never compared by any existing test (`TestStateOpenIsIdempotentAtCurrentVersion` compares same DB before/after reopen only; dialect tests compare name/type sets and skip without `FOREBRAIN_TEST_DATABASE_URL`), and explicit column lists in INSERT/SELECT make physical order irrelevant.

- **Final gate closure (same `verification` verifier `subagent_continue`)**: confirmed F1–F4 closed end-to-end (re-traced all 3 large adversarial scenarios producing gaps and zero bad rows) and found 3 local overlap residuals **G1–G3**: G1 `largeRel` (now symmetric difference) overlapped `records` when large→small shrink or stale index `D` produced a record → double-counted `totalCount`/`ChangedFiles` and false `Unavailable`; G2 `largeChangedKeys` leftover name; G3 `underAnyPrefix` vs `underNestedPrefixes` helper name drift.
- **Revision 6**: G1 fixed by computing `records` first (`recordRels` set of `rec.path`) and defining card `largeRel` = `largeDeltaRel` keys **not in `recordRels`** and not external-excluded (so shrink/stale-record paths count once in `records` with no `Unavailable`, while untracked-large create/delete with no git record stays in card `largeRel` → `Unavailable` count as baseline); `largeDeltaRel` (nested-filtered only) unchanged for ledger gaps. G2/G3 fixed (`largeDeltaRel` named directly; single helper name `underNestedPrefixes(abs, prefixes)` with trailing-separator prefix matching used in both places).

- **Final gate — second closure pass (`subagent_continue` on `subagent-1869082b-3a2c-4a2b-b633-da2880841022`, run `e9b1d0d6-0517-4385-9c71-3dcd98f6779c`, model `qoqo/DeepSeek-Flash`)**: confirmed F1–F4 closed (all 3 adversarial large-file scenarios traced end-to-end on baseline git probes producing gaps and zero bad rows), then found 3 local residuals G1–G3 → fixed in Revision 6 → **FINAL `VERDICT: PASS`, `FINDINGS: NONE`** (G1 verified `records` disjoint from card `largeRel`, `MoreFiles` exact, `ChangedFiles` deduped, all 8 `watchDiffResult` fields present on both return literals, G2/G3 symbols clean). One purely editorial parenthetical wording tweak applied after that PASS (clarifying `largeDeltaRel` carries delta keys on the early-return path — zero contract or code-shape change).

### Convergence summary (per `audit` skill gate)

- **Full independent cold-read rounds**: **2** — (1) `plan` subagent `qoqo/DeepSeek-Flash` cold read of Revision 1 → `REVISE` (F1–F16); (2) fresh-context `verification` subagent `qoqo/DeepSeek-Flash` final gate on Revision 4 → `FAIL` (F1–F4, including executed adversarial git probes). (An earlier pre-`audit`-template general cold read by `qoqo/DeepSeek-Flash` also returned `REVISE` and its findings were superseded by the template rewrite and F1–F16 review.)
- **Same-reviewer closure passes (not counted as full rounds)**: `plan` reviewer `subagent_continue` closure ×3 (`F1–F16` all CLOSED → `NF1–NF7` → `R1–R6` → **`APPROVE` / `NONE`**); `verification` final-gate verifier `subagent_continue` closure ×2 (`F1–F4` → `G1–G3` → **`PASS` / `NONE`**).
- **Final verdict**: **APPROVED / PASS** — executable by a zero-context agent. Implementation baseline drift must still be checked at execution start against `ff290a5f`.
- **Checks run during review (baseline `ff290a5f`)**: read-only `go test -tags fts5 ./pkg/architecture -count=1` (`ok`), `./pkg/state ./pkg/turn` focused and full-package runs (`ok`) with `FOREBRAIN_TEST_DATABASE_URL` unset; `git cat-file`/`diff-tree` adversarial shell probes on non-git private `GIT_DIR` under `/private/tmp` (cleaned up); full static read of schema/migration/architecture/rewind/shell/frontend test harness sources.
- **Checks NOT run (by design / scope)**: frontend `pnpm typecheck` and vitest, VS Code webview suites, and real `pkg/tool` implementation runs (plan-only phase — no production code edited); MySQL/PostgreSQL live containers (prohibited by owner SQLite-only rule).

## Implementation Status

- **Verdict**: **APPROVE**（2026-12-24 `execute`，一轮修订后）。
- **Worktree / branch**: 曾为 `.worktrees/exec-565-savepoint-rewind` / `exec-565-savepoint-rewind`（基线 `ff290a5f`＝planned-at）。**2026-12-24 按 owner 指令合并**：dev 在执行期间前进到 `a9c4a476`（另一会话的 19 文件提交），分支 `git rebase dev` 零冲突（7 提交换号，见下），再 `--ff-only` 落 dev **`a9c4a476..8f7fc4d4`**；合并态树 `932fd907` 与事前只读 `git merge-tree --write-tree a9c4a476 exec-565-savepoint-rewind` 的结果逐字节一致。worktree 与同名分支已删，**未 push**。两分支重叠仅 `pkg/tool/shell_tool.go`（`shellToolDescription` 常量行 vs 本分支两处 `beginShellEditDiff` 调用 + `:272` 注释）与 `pkg/tool/shell_tool_test.go`（golden 等值行 vs 本分支新增测试函数），改动行互不重叠。
- **合并态门禁（rebase 后、合并前在 worktree 内重跑，树＝合并后的 dev）**：`gofmt -l cmd pkg third_party plugins` 空；`go vet -tags fts5` 五包 exit 0；`./pkg/state ./pkg/turn ./pkg/architecture` 全 ok；`./pkg/tool` 全量 ok（36s）；gateway/tui 聚焦 ok；前端 typecheck + 116 用例；webview typecheck + 212 用例；snapshot 重生成干净。全模块 `go vet -tags fts5 ./...` 仅在既有 `pkg/safety/manager_test.go:51` 失败（`windowsShellCompat` 只在 `backend_windows.go` 定义，`c978f021` 2026-12-22 引入，非 Windows 平台 vet/test 均红）——合并前的 dev `a9c4a476` 上同样红，与本计划无关；owner 指令后单独修复：`30803c69` 把该测试移入 `backend_windows_test.go`（`//go:build windows`，函数体不变），`go vet -tags fts5 ./pkg/safety`、`go test -tags fts5 ./pkg/safety` 与全模块 `go vet -tags fts5 ./...` 在 macOS 现绿（Windows 侧本机无交叉 C 工具链无法编译，仅以 `GOOS=windows go list` 确认文件进入 Windows 测试集）。
- **Executor**: `zhipuai/glm-5.3-flash@max`（general-purpose，隔离 worktree）。计划 180 KB 无法内联进 brief，改为给定主树绝对路径并要求先整读（`wc -l` = 959 校验）——对 closing-the-loop「全文内联」规则的有据偏差。
- **Commits**（rebase 到 dev `a9c4a476` 后落在 dev 的哈希；括号内为 rebase 前原哈希。每个提交均绿，DCO `-s` + `Executed-by: zhipuai/glm-5.3-flash@max`）：
  - `854c12b4`（`043c3eac`）feat(state): Step 0 红测试 + Step 1 schema v3/`RecordFileChanges`/`fixPendingRewindsInTx`/gaps + Step 2 回滚引擎（12 文件）
  - `4e0a378c`（`c8c9fff3`）refactor(tool): Step 3 `shellSnapState`/`computeWatchResult`/standalone 仓库/幂等 `finish`
  - `3a9a0aa5`（`f1a29f39`）feat(tool): Step 4 `recordShellLedger`/`withBlobsBatch`/内容寻址快照/文件工具 `BeforeMode` 与门控
  - `c6cd7fc2`（`06aa7217`）feat(gateway): Step 5 `ResolveScope` 接线、`savepoint_unsupported` 409、TUI `/rewind` 门控
  - `91e106d8`（`b911fefb`）feat(frontend): Step 6 API/文案/`RewindDialog`/变更页/`hideChangesTab`
  - `3e82f9bb`（`342cf66d`）test(gateway): Step 7 端到端
  - `8f7fc4d4`（`9d1538f7`）fix(state): 评审修订——`querySavepointGaps` 补 `dbx.Rebind`（新 `?` 三臂常量在 PostgreSQL 会裸发 `?`，违反计划统一占位符规则）；`savepoint_unsupported` 409 改回计划规定的 `http.Error` 纯文本，与 `session_busy` 同形
- **Diff**: 39 文件 +4945/−523，全部在计划 Scope 内（`git status --porcelain` 干净；`artifact_store.go`、`diff_blocks.go` 仅注释）。`rg -l SetFileChangeRecorder pkg/tool` 命中的四个测试文件本就在 Scope 内，未动任何 scope 外测试文件。
- **Tech lead 亲跑（worktree 内，SQLite only）**：`gofmt -l cmd pkg third_party plugins` 空；`go vet -tags fts5` 五包 exit 0；`go test ./pkg/state ./pkg/turn ./pkg/architecture` 全 ok（architecture 全套通过）；`./pkg/tool` 全量 ok（32.6s）；gateway `-run 'Rewind|FileChange|Session|Deliverable|Shell'` ok；tui `-run 'Rewind|Command|Deliverable'` ok；前端 `pnpm typecheck` + 4 个 vitest 文件 116 passed；webview `pnpm typecheck` + vitest 13 文件 212 passed；`go run ./scripts/sqlite-sql-snapshot` 重生成后 `git status` 干净（292 statements）；旧文案与竞品名 grep 均为 0、新 locale 无 `file(s)`；scope 外 diff（DiffView/ConversationTurn/useChatStream/turn/events.go/turn/deliverables.go/tool_writes.go/workspace.go/tui/render.go/reducer.go）为空；修订提交后复跑 state/turn/architecture/gateway 聚焦 + vet 全绿。
- **基线红→绿独立复现**：在临时基线 worktree（`ff290a5f`，用后已删）以仅基线类型写的四条复现用例逐字红：0755 恢复后实为 `0600`（`expected 0x1ed actual 0x180`）、symlink 目标 victim 被写成 `"ORIGINAL"`、缺快照时 `Rewind` 返回 nil 且文件被清零、shell `printf > made.txt` 账本为空；修复分支上对应的 `TestRewindRestoresModeAndNeverWritesThroughSymlink`（mode/symlink）、`TestRewindMissingSnapshotNeverTruncates`、`TestShellToolRecordsChangesForRewind` 全 PASS。端到端 `TestRewindSavepointShellEndToEnd`（非 git coding／非 git office／git coding）证明：`.git` 不被创建、失败命令（exit 3）的写入入账、仅 `chmod 644` 的 `script.sh` 也入账并在回滚后恢复 `0755`、Undo 还原 `0644`、`code` 模式不动消息。
- **有据偏差（按 merit 接受）**：
  1. batch 会话的 `POST /rewind` 先被既有 `batchReadOnly` 路由守卫拦为 409 `batch_session_read_only`（`pkg/gateway/run_control.go`，scope 外），到不了 handler；`TestRewindRoutesSavepointGate` 以 batch 会话断言守卫的 409、以无项目根会话断言 `savepoint_unsupported`（both/code 409、chat 200、Undo 200），并在 HTTP 层覆盖 `/file-changes` 的 `gaps`/`savepoint_supported`、会话详情 `savepoint_supported` 与 anchor=0 gap 的预览可见性。
  2. 嵌套仓库去重按「任一 watch 排除其内层的其它 watch 的路径」实现（计划的字面只在外层 `watchRoot` watch 上设 `nestedExclude`）；是计划规则的超集，`TestShellDiffNestedRepoNoDoubleCount` 证明卡片与账本各记一次。
  3. D4 tree-mover 契约在 `beginShellEditDiff`/`recordShellLedger` 边界测试（`TestShellLedgerTreeMoverLedgerOnly`：卡 `Skipped` 且零文件、账本记 `a.txt` 换前字节、二次 `recordShellLedger` 不重复）。经真实 shell 工具时既有 `safety.Rewrite` 会在 `git` 后插入 `--no-pager`，命令不再匹配 `shellDiffTreeMoveAlone` 正则（基线既有行为，非本计划引入），所以生产上 `git checkout` 类命令走普通 watch 路径（卡片出 diff、账本照记）。
  4. 提交 footer：`scripts/check-commit-message.sh` 实际强制 `Executed-by: <provider>/<ModelName>@<effort>`（dev 近期提交亦然），与本计划 Git workflow 一节及派发 brief 写的「Generated and delivered by」不一致；执行器按仓库门禁用 `Executed-by:`。计划文本待订正。
  5. Step 7 gap 用例：`RevertFile` 只清自身路径的 gap（契约 #6），用例记两条 gap、只断言被撤销那条清掉。
- **未做 / 边界**：MySQL/PostgreSQL 仅静态门禁（`dbx.SQL` 三臂、`schema_*.sql` 离线对齐测试、迁移三方言函数），未起容器（owner SQLite-only 规则）；真机（TUI/web 实际点击回滚）未做。shell 账本只承诺恢复文件内容、可执行位（0644↔0755）与 symlink 目标，`chmod 600/700` 等非可执行位改动不产生 git tree diff、不恢复（文案已据实收窄）。
