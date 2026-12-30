# Plan 647: Record an LSP workspace folder only after the server acknowledges it

- **Generated and delivered by**: qoqo/Kimi-K3.2-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. The advisor maintains the `plans/README.md` index
> row for this plan; do not edit the index unless told to.
>
> **Drift check (run first)**: `git diff --stat 8f398631 -- pkg/lsp/instance.go pkg/lsp/instance_test.go`
> and `git status --porcelain -- pkg/lsp/instance.go pkg/lsp/instance_test.go`.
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

`Instance.AddFolder` appends the folder to `i.folders` *before* it sends
`workspace/didChangeWorkspaceFolders`, and a later call that sees the folder
already in `i.folders` returns success without re-sending. If the first
notification fails transiently (server mid-restart, busy connection), the
folder stays recorded; the pool's multi-root reuse (`pool.go:189`) binds the
root to that instance whenever `AddFolder` returns nil — so diagnostics and
code-intel queries for that root are silently empty or wrong, with no error
surfaced. Recording the folder only after a successful notification means a
failed notify is retried on the next `AddFolder` instead of masked as "already
known".

## Current state

Files (roles):

- `pkg/lsp/instance.go` — `Instance.AddFolder` (lines 1296–1320) and `Notify`
  (line 523; returns an error when the instance is stopped/failed or not open).
- `pkg/lsp/pool.go` — multi-root reuse calls `AddFolder` and binds the root on
  `err == nil` (lines 186–204).
- `pkg/lsp/instance_test.go` — `TestAddFolder` (line 1126) is the success-path
  pattern; `TestCrashRestart` (line 572) is the failure-injection seam
  (`crash_after_requests` drives the instance to `StateFailed`).

Excerpt as it exists today, `pkg/lsp/instance.go:1296-1320`:
```go
func (i *Instance) AddFolder(ctx context.Context, root string) error {
	folder := WorkspaceFolder{URI: PathToURI(root), Name: filepath.Base(root)}
	i.mu.Lock()
	known := false
	for _, f := range i.folders {
		if f.URI == folder.URI {
			known = true
			break
		}
	}
	if !known {
		i.folders = append(i.folders, folder)
	}
	i.mu.Unlock()
	if known {
		return nil
	}
	return i.Notify("workspace/didChangeWorkspaceFolders", map[string]any{
		"event": map[string]any{
			"added":   []WorkspaceFolder{folder},
			"removed": []WorkspaceFolder{},
		},
	})
}
```

`pkg/lsp/pool.go:189` — the consumer that trusts a nil return:
```go
if err := inst.AddFolder(ctx, root); err == nil {
```

Conventions: `i.mu` guards `i.folders`; `Notify` takes its own lock internally
(do not hold `i.mu` across the `Notify` call — that would deadlock or serialize
badly). Tests use `startFake(t, script, mutate)` and `findRecv`/`pollRecord`;
`Folders()` (instance.go:1386) exposes the recorded URIs.

## Commands you will need

| Purpose | Command | Expected on success |
|---------|---------|---------------------|
| Env (PDFium cgo) | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"` | exit 0 |
| Focused tests | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/lsp -run 'TestAddFolder' -count=1` | ok |
| Whole package | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/lsp -count=1` | ok |
| Vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/lsp` | exit 0 |
| Format | `gofmt -l pkg/lsp/instance.go pkg/lsp/instance_test.go` | prints nothing |

(The fake LSP server is compiled by the test binary; real servers run only with
`FOREBRAIN_LSP_INTEGRATION`, which this plan does not need.)

## Scope

**In scope** (the only files you should modify):
- `pkg/lsp/instance.go` (only `AddFolder`)
- `pkg/lsp/instance_test.go` (add a failure-path case)

**Out of scope** (do NOT touch):
- `pkg/lsp/pool.go` — its `err == nil` contract is correct once `AddFolder`
  returns an error on a failed notify; do not change the pool.
- `Notify`, `Folders`, the restart machinery — reuse unchanged.
- The model-visible diagnostic text / golden tests — unrelated.

## Git workflow

- Worktree `.worktrees/647-lsp-addfolder-after-ack` under the project's main
  worktree, created from HEAD by the dispatch; never push or merge into the
  user's branch.
- Bootstrap (harmless, and required if you also run the architecture guard):
  symlink `third_party/{libtokenizers,pdfium,silk}` from the main worktree and
  COPY `pkg/gateway/dist` (go:embed `all:dist` does not follow symlinks), and
  export `PKG_CONFIG_PATH` as in Commands. `pkg/lsp`
  itself imports only `pkg/home`+`pkg/config` (no cgo), so its focused tests run
  without the native deps; the export is carried for consistency.
- One commit; conventional style (`fix(lsp): record a workspace folder only after the server ack`),
  `Signed-off-by` (DCO) + `Executed-by:` display model name.

## Steps

### Step 1: Red regression test — a failed notify must not record the folder

In `pkg/lsp/instance_test.go`, add `TestAddFolderFailedNotifyDoesNotRecord`
(model the failure injection on `TestCrashRestart`, line 572):
- `startFake(t, map[string]any{"crash_after_requests": 1, "state_dir": t.TempDir()}, func(s *InstanceSpec){ s.RestartOnCrash = false })`
  so one request crashes the server and the instance ends `StateFailed` (no restart).
- Trigger the crash with one `inst.Call(ctx, "fake/env", nil, &out)`; assert
  `inst.State() == StateFailed` (adjust the script/`MaxRestarts` if needed to
  reach `StateFailed`, following `TestCrashRestart`).
- `err := inst.AddFolder(ctx, t.TempDir())`; assert `err != nil` (Notify fails on
  a failed instance).
- Assert `inst.Folders()` does NOT contain the NEW folder's URI. **Do not assert
  `len(Folders()) == 0`**: initialize seeds `spec.Root` into `i.folders`
  (`instance.go:454`), so `Folders()` is never empty — assert absence of the new
  `t.TempDir()` URI specifically (it differs from `spec.Root`). **Before the fix
  this fails**: the current code appends before Notify, so the new folder is
  recorded despite the failed notification.

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/lsp -run 'TestAddFolderFailedNotifyDoesNotRecord' -count=1` → FAIL (folder recorded despite failed notify), confirming the bug reproduces.

### Step 2: Append only after a successful Notify

Rewrite `AddFolder` in `pkg/lsp/instance.go` so the folder is recorded only once
`Notify` succeeds. Recorded-state dedup is preserved by the post-Notify re-check;
note that two concurrent same-root adds may now each send an `added` notification
(the old code deduped under the lock before Notify) — LSP keys folders by URI and
treats a duplicate `added` idempotently, so this is harmless:
```go
func (i *Instance) AddFolder(ctx context.Context, root string) error {
	folder := WorkspaceFolder{URI: PathToURI(root), Name: filepath.Base(root)}
	i.mu.Lock()
	for _, f := range i.folders {
		if f.URI == folder.URI {
			i.mu.Unlock()
			return nil
		}
	}
	i.mu.Unlock()
	if err := i.Notify("workspace/didChangeWorkspaceFolders", map[string]any{
		"event": map[string]any{
			"added":   []WorkspaceFolder{folder},
			"removed": []WorkspaceFolder{},
		},
	}); err != nil {
		return err
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	for _, f := range i.folders {
		if f.URI == folder.URI {
			return nil
		}
	}
	i.folders = append(i.folders, folder)
	return nil
}
```
Do not hold `i.mu` across `Notify`. A failed `Notify` leaves `i.folders`
unchanged, so the next `AddFolder` re-sends.

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/lsp -run 'TestAddFolder' -count=1` → PASS (both the existing `TestAddFolder` success/known path and the new failure-path case).

### Step 3: Whole package + gates

**Verify**:
- `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/lsp -count=1` → ok
- `CGO_ENABLED=1 go vet -tags fts5 ./pkg/lsp` → exit 0
- `gofmt -l pkg/lsp/instance.go pkg/lsp/instance_test.go` → prints nothing

## Test plan

- New `TestAddFolderFailedNotifyDoesNotRecord` in `pkg/lsp/instance_test.go`:
  failed instance → `AddFolder` errors and `Folders()` does not contain the new
  folder URI (NOT `len==0` — `spec.Root` is seeded at `instance.go:454`). Model the
  crash seam on `TestCrashRestart`.
- Regression: existing `TestAddFolder` (success records the folder; a second add
  of the same root returns nil without re-sending) stays green.
- Verification: focused command in Step 2 passes; whole `pkg/lsp` green.

## Done criteria

Machine-checkable. ALL must hold:

- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/lsp -count=1` exits 0; the new failure-path case exists and passes.
- [ ] The Step 1 test failed before Step 2 and passes after (reproduce-then-fix proven).
- [ ] In `AddFolder`, the `i.folders = append` occurs after the `i.Notify(...)` call returns nil (read the diff).
- [ ] `CGO_ENABLED=1 go vet -tags fts5 ./pkg/lsp` exits 0.
- [ ] `gofmt -l pkg/lsp/instance.go pkg/lsp/instance_test.go` prints nothing.
- [ ] No in-scope-adjacent source files outside the in-scope list are modified: `git status --porcelain -- pkg/lsp` shows only the two in-scope files (untracked sibling `plans/64x-*.md` from parallel sessions are expected, not a violation).
- [ ] The `plans/README.md` index row for this plan exists and reflects the final status (advisor maintains the index).

## STOP conditions

Stop and report back (do not improvise) if:

- The code at the locations in "Current state" doesn't match the excerpts.
- A step's verification fails twice after a reasonable fix attempt.
- The fix appears to require touching an out-of-scope file (e.g. the pool).
- You cannot drive the fake instance to a state where `Notify` returns an error
  (the crash seam differs from `TestCrashRestart`) — report what you tried.

## Maintenance notes

- The pool binds a root only when `AddFolder` returns nil; this fix makes nil
  mean "the server actually registered the folder". Keep that contract.
- Reviewer should scrutinize: `i.mu` is not held across `Notify` (deadlock risk),
  and the post-Notify re-check dedups the recorded state. Concurrent same-root
  adds may send a duplicate `added` notification (idempotent by URI) — accepted.
- Adjacent pre-existing behavior (NOT changed here): a crash-restart resets
  `i.folders` to just `spec.Root` (`instance.go:454`), so folders added after
  initialize are not re-sent after a restart. Out of scope for this plan.
- A transient notify failure now surfaces as an error to the pool caller instead
  of a silent empty-diagnostics root; the pool falls through to a fresh instance
  (pool.go:205+), which is the intended recovery.

## Implementation Status

- **Verdict**: APPROVE（执行阶段 0 修订轮；执行器 `qoqo/Kimi-K3.2-Flash`）
- **Executor worktree / branch**: `.worktrees/647-lsp-addfolder-after-ack`（已随合入清理）
- **Commits / merge**: 原提交 `1670ce3f` rebase 到 `dev` `f2a6a555` 后为 `80b726ff`；rebase 前后 `git diff` 经 `cmp` 逐字节一致，`--ff-only` 落 `dev` `80b726ff`。`check-commit-message.sh` 通过。
- **Documented / reviewed notes**: 新测试用 5s deadline + 10ms 轮询等待异步 `StateFailed` 并在超时 `t.Fatalf`（避免状态迁移竞态），断言新目录 URI 不在 `Folders()`（未误用 `len==0`）；文件内新增了一个 7 行测试辅助 `containsString`（未在 executor NOTES 单独列出的微小测试内辅助，位于 in-scope 测试文件，评审接受）。
- **Advisor verification (own runs)**: worktree 内 `pkg/lsp` 全套 PASS（41.958s）、`go vet` exit 0、`gofmt -l` 空、diff 确认 `append` 在 `Notify` 成功之后且未跨 `Notify` 持锁、仅 2 个 in-scope 文件；一次性 detached worktree 仅回退 `instance.go`，新测试如期 FAIL（`Folders()` 含未确认目录），临时 worktree 已删除。