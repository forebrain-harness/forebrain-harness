# Plan 574: 落库失败不再被吞：回答丢行、解锁失败、审批状态误报都如实报出来

- **Generated and delivered by**: qkey/kmodel_latest
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in "STOP conditions" occurs, stop and report. When done, update this
> plan's status row in `plans/README.md` unless your reviewer maintains it.
>
> **Drift check (run first)**: `git diff --stat 26983161 -- pkg/turn/session.go pkg/run/abandon.go pkg/state/action_service.go`
> 和它们对应的 `_test.go`，以及 `git status --porcelain -- <same paths>`；内容不一致即 STOP。

## Status

- **Priority**: P2
- **Effort**: S
- **Risk**: LOW
- **Depends on**: none
- **Category**: bug
- **Planned at**: commit `26983161`, 2026-12-25

## Why this matters

三处「写失败就当没发生」的路径，都会让界面与数据库长期不一致，且出错时没有任何证据：

1. `pkg/turn/session.go:417-433`：没有累积会话的单条结构化回答分支用
   `_, _ = store.AppendMessageForRun(...)` / `_, _ = store.AppendStructuredMessageForRun(...)`，
   **不调用** `in.OnSequenceError`。同一函数的兄弟分支（`:401-414`）会调用，并且注释
   `:361-366` 明说「被丢掉的 append 会让转写从此少掉用户刚刚被告知拿到的内容，别处无从观察」。
   结果是回答在界面显示过、库里没有，且 `pkg/tui/chat_turn.go:768-778` 收不到那条错误。
2. `pkg/run/abandon.go:47-49`：`ClearWait` / `SetStatus` / `CancelRunningDescendants` 三个错误全丢，
   之后照样 `ctl.Finish(runID)` 并返回 `true`。`ClearWait` 写的是下一轮活性判断要读的
   `fb_run_waits` 行（`pkg/state/runrt.go:1253-1287`）—— 它失败时内存里「已放弃」，库里仍是等待态，
   下一次 Submit 会回「等待审批」。
3. `pkg/state/action_service.go:378-382, 400-404, 426-430`：`n, err := res.RowsAffected()` 后 `_ = err`，
   把驱动错误与「没有行被更新」混为一谈，一律报 `ErrNotPending`。同文件 `AnswerAsk`
   （`:347-353`）是正确的写法。

## Current state

- `pkg/turn/session.go:411-433`：

```go
		err := store.AppendMessageSequenceForRun(...)
		if err != nil && in.OnSequenceError != nil {
			in.OnSequenceError(err)
		}
		return
	}
	// A surface with no accumulated session (a single structured answer): its
	// reasoning has no block-end writer, so this is the only place it is kept.
	if reasoning != "" {
		_, _ = store.AppendMessageForRun(ctx, in.SessionID, in.RunID, "reasoning", reasoning, "", "", state.MessageExecTiming{})
	}
	if text == "" {
		return
	}
	assistant := llm.AssistantMessage(in.Result.PartsCopy())
	if in.Result != nil {
		assistant.MemoryCitation = in.Result.MemoryCitation
	}
	_, _ = store.AppendStructuredMessageForRun(
		ctx, in.SessionID, in.RunID, "assistant", text, "",
		state.MessagePartsJSON(assistant, text),
		in.Model,
		state.MarshalTokenUsage(in.Result.LastResponseUsageCopy()),
		"", "", state.MessageExecTiming{},
	)
```

- `pkg/run/abandon.go:44-52`：

```go
	if ctx == nil {
		ctx = context.Background()
	}
	if runs != nil {
		_ = runs.ClearWait(ctx, runID)
		_ = runs.SetStatus(ctx, runID, state.RunStatusCancelled)
		_ = runs.CancelRunningDescendants(ctx, runID)
	}
	ctl.Finish(runID)
	return true
```

- `pkg/state/action_service.go:376-384`（`ApproveWithAnswer`，另两处 `Deny` `:400-404`、`DenyWithAnswer` `:426-430` 同形）：

```go
	n, err := res.RowsAffected()
	_ = err
	if n == 0 {
		return nil, ErrNotPending
	}
	return s.Get(ctx, id)
```

- 正确参照 `pkg/state/action_service.go:347-353`（`AnswerAsk`）：

```go
	n, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, ErrNotPending
	}
```

## Commands you will need

| Purpose | Command | Expected on success |
|---------|---------|---------------------|
| gofmt | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/turn ./pkg/run ./pkg/state` | exit 0 |
| turn 测试 | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -run 'Session\|Persist' -count=1` | ok |
| run 测试 | 同上包换 `./pkg/run -run 'Abandon'` | ok |
| state 测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state -run 'Action' -count=1` | ok |

## Scope

**In scope**:
- `pkg/turn/session.go`、`pkg/turn/session_test.go`
- `pkg/run/abandon.go`、`pkg/run/abandon_test.go`
- `pkg/state/action_service.go`、`pkg/state/action_service_test.go`

**Out of scope**:
- 其它 `_, _ =` 的落库调用点（`pkg/run`、`pkg/gateway` 里还有）：只修这三处；Step 4 扫到的其余条目写进报告。
- 不加重试、不改数据库 schema、不改 `ErrNotPending` 语义。
- `pkg/tui/chat_turn.go` 的错误展示（它已经接好了 `OnSequenceError`，不需要改）。

## Git workflow

- Worktree: `.worktrees/574-durable-write-errors`，从 `dev` HEAD 建。
- 每步一个提交；不要 push。

## Steps

### Step 1: 单条结构化回答也走 `OnSequenceError`

`pkg/turn/session.go` 里加一个小闭包（或未导出 helper）：

```go
	report := func(err error) {
		if err != nil && in.OnSequenceError != nil {
			in.OnSequenceError(err)
		}
	}
```

`:411-414` 的兄弟分支与 `:418-433` 的两处 append 都用它（不要改 :401 分支的既有语义，只是复用同一 helper）：
`report` 掉 `AppendMessageForRun` 与 `AppendStructuredMessageForRun` 的返回值。不要提前 return ——
reasoning 写失败不应阻止答案写。

**Verify**: `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -run 'Session\|Persist' -count=1` → ok

### Step 2: `AbandonParkedRun` 在持久化解锁失败时不宣称成功

`pkg/run/abandon.go`：把三处 `_ =` 改成收集错误，失败时 `ctl.Finish(runID)` 仍然执行（内存态必须收尾），
但返回 `false` 并 `slog.Error("parked run abandon could not be persisted", "run_id", runID, "err", err)`：

```go
	if runs != nil {
		err := errors.Join(
			runs.ClearWait(ctx, runID),
			runs.SetStatus(ctx, runID, state.RunStatusCancelled),
			runs.CancelRunningDescendants(ctx, runID),
		)
		if err != nil {
			ctl.Finish(runID)
			slog.Error("parked run abandon could not be persisted", "run_id", runID, "err", err)
			return false
		}
	}
	ctl.Finish(runID)
	return true
```

需要 `errors` 与 `log/slog` 导入（先看该文件现有 import）。调用方对 `false` 的处理先
`grep -rn "AbandonParkedRun" pkg` 看一遍：若某调用方把 `false` 当「没找到这个 run」并可重试，写进报告说明。

**Verify**: `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run 'Abandon' -count=1` → ok

### Step 3: `RowsAffected` 的错误照 `AnswerAsk` 处理

`pkg/state/action_service.go` 的 `ApproveWithAnswer`、`Deny`、`DenyWithAnswer` 三处
`n, err := res.RowsAffected(); _ = err` 改成
`if err != nil { return nil, err }`（与 `AnswerAsk` 逐字一致）。

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state -run 'Action' -count=1` → ok

### Step 4: 扫一遍同类，只报告不修改

**Verify**: `grep -rn '_, _ = .*Append\(Message\|StructuredMessage\)' pkg --include=*.go | grep -v _test` 与
`grep -rn '_, _ = res.RowsAffected()' pkg` → 把命中的 scope 外条目列进报告。

## Test plan

- `pkg/turn/session_test.go`：构造 `in.Result` 无 `Session`、有 `text` 的输入，`OnSequenceError` 记下来，
  store 关闭（或用一个返回错误的假 store —— 先看该测试文件里已有的假 store 写法）时断言回调收到非空错误。
- `pkg/run/abandon_test.go`：让 `runs` 的 `ClearWait` 返回错误（照该文件现有假实现加重载），断言
  `AbandonParkedRun` 返回 false 且 `ctl` 仍已 `Finish`（若可断言）。
- `pkg/state/action_service_test.go`：本次不改驱动，加一条即可 —— 在 `AnswerAsk` 已有用例的同一夹具上
  断言 `ApproveWithAnswer` 在正常路径仍返回动作（防回归）。

## Done criteria

- [ ] `gofmt -l cmd pkg third_party plugins` 无输出
- [ ] `CGO_ENABLED=1 go vet -tags fts5 ./pkg/turn ./pkg/run ./pkg/state` exit 0
- [ ] `go test ./pkg/turn ./pkg/run ./pkg/state -count=1` 全 ok，新用例 PASS
- [ ] `grep -n '_, _ = store.Append' pkg/turn/session.go` 无输出
- [ ] `grep -n '_ = err' pkg/state/action_service.go` 无输出
- [ ] `git status` 只有 scope 内 6 个文件
- [ ] `plans/README.md` 状态行更新

## STOP conditions

Stop and report if:

- 三处代码与摘录不一致（已漂移）。
- `pkg/run/abandon.go` 里没有 `runs` 接口可以注入失败（是具体类型而非接口），无法写失败用例 ——
  这时只做 Step 2 的改动并在报告里说明「无失败注入点」，不要为此新造接口。
- `AbandonParkedRun` 的某个调用方把 `false` 解释成「run 不存在」并因此丢掉一次必要的重试。
- 发现 `AppendStructuredMessageForRun` 在同一函数里还有别的 `_, _ =` 调用点需要一并改（写进报告，
  或在 scope 内的同函数顺手改并说明）。

## Maintenance notes

- 这三处修的是「错误可见性」，不是「错误恢复」：写失败仍然丢数据，只是现在有人观察得到。
- 评审重点：`AppendXxx` 失败后是否仍继续写答案（Step 1 要求不提前 return）；`abandon` 的 `ctl.Finish`
  是否在两条路上都执行。
- 已知未覆盖：`pkg/gateway` 里其余 `_, _ =` 落库点（Step 4 报告会列出）。

## Implementation record

- **Verdict**: APPROVE, zero revision rounds (advisor review, 2026-12-25).
- **Executor**: `qkey/kmodel_latest@default`, isolated worktree
  `.worktrees/574-durable-write-errors`, branch `574-durable-write-errors` from
  `26983161`, three commits (rebased onto `dev` `277e69ab` → `f9f1df46`,
  `b897195b`, `239fc818`); 6 files, +170/−17. Landed on `dev` by
  `git merge --ff-only` (`277e69ab..239fc818`); worktree and branch removed;
  not pushed.
- **Reproduction re-run by the reviewer** (the three production files reverted
  to `26983161`, the new tests kept):
  `TestPersistAssistantTurnReportsASingleAnswerThatFailedToLand` fails
  (`reported []`) and `TestAbandonParkedRunReportsASettleItCouldNotPersist`
  fails (`claimed the run settled although the settle could not be persisted`);
  with the change restored both pass. Step 3 (`RowsAffected` error) has no
  failing-before reproduction on this driver — mattn/sqlite reports the count
  directly — so its proof is the change mirroring `AnswerAsk` plus the
  success / zero-row regression test.
- **Checks re-run by the reviewer in the worktree**: `gofmt -l cmd pkg third_party plugins`
  no output · `CGO_ENABLED=1 go vet -tags fts5 ./pkg/turn ./pkg/run ./pkg/state`
  exit 0 · focused runs `./pkg/turn -run 'Session|Persist'`,
  `./pkg/run -run 'Abandon'`, `./pkg/state -run 'Action|Settle|Service'` all ok ·
  `grep -n '_, _ = store.Append' pkg/turn/session.go` and
  `grep -n '_ = err' pkg/state/action_service.go` both no output.
- **Plan erratum found while executing**: the Verify commands write
  `-run 'Session\|Persist'`; the backslash stays literal in a shell and the
  filter matches nothing (still prints `ok`). Use `-run 'Session|Persist'`.
- **Documented deviations, accepted**: two same-shape sites beyond the plan's
  three were fixed in in-scope files because the plan's own Done-criteria greps
  demand it — `PersistCancelledTurn`'s reasoning row (`slog.ErrorContext`,
  matching its sibling write) and `action_service.go`'s `Cancel` +
  `DenyIfPending` (`DenyIfPending` now returns `(false, err)`). The state test
  pins `ApproveWithAnswer` + `DenyWithAnswer` + both `ErrNotPending` paths
  instead of duplicating the existing approve assertion in `TestServiceLifecycle`.
- **Caller consequences of `AbandonParkedRun` returning false on a failed
  settle (DB-failure path only)**: `pkg/process/peer_inbound.go:951` falls
  through to `ctl.Cancel`, which finds the run already finished and replies
  `peerStopNotRunning`; `pkg/tui/chat_turn.go:1775` returns false before
  publishing `RunEnded`, so the parked approval stays on screen for a run
  already dropped from the controller. No caller retries, so the STOP condition
  (a caller reading false as "run not found" and dropping a needed retry) does
  not apply; both paths now log `parked run abandon could not be persisted`.
- **Follow-up commit `4111812d` on `dev`**: the full-suite gate caught
  `TestEngineLogsCarryContext` (pkg/architecture) rejecting the new
  `slog.Error` in `AbandonParkedRun` — the function holds a context, so a
  function that has one must log through it. Changed to
  `slog.ErrorContext(ctx, …)`; same message and fields, `ctx` is already
  non-nil there. The executor's focused package runs never executed
  `./pkg/architecture`.
- **Out-of-scope sites reported, not changed**: discarded `RowsAffected` errors
  in `pkg/state/task_store.go:552` and `pkg/state/runrt.go:799,1223,1521`;
  discarded transcript writes in `pkg/run/subagent.go:2002,4116`,
  `pkg/run/goal.go:370`, `pkg/process/run_executor.go:391`,
  `pkg/gateway/run_control.go:1885`, `pkg/gateway/api_extra_approvals.go:1086`,
  `pkg/tui/chat_turn.go:1270`, `pkg/tui/chat_session.go:1627,4001,4004`;
  discarded session-event writes in `pkg/tui/chat_slash.go:1071`,
  `pkg/tui/notify.go:1421`, `pkg/tui/chat_session.go:3099`,
  `pkg/process/peer_inbound.go:1031`.
