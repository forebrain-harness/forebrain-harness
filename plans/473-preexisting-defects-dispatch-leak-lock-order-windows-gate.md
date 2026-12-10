# Plan 473: 三处「只报告未修」的既有缺陷——派发失败泄漏、Controller 锁序倒置、Windows 测试门禁

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you
> maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch pkg/run/subagent.go
> pkg/run/controller.go .github/workflows/ci.yml`
> 成功后，跑 `git diff --stat fe87b9f8 -- <这三个文件>` 与
> `git status --porcelain -- <这三个文件>`。两者都必须**为空**（本计划是这三个文件在
> 468–472 全部落地之后的新工作；472 不碰它们）。
> 任一不符即 STOP（行号漂移不算，内容不一致才算）。

## Status

- **Priority**: P1（owner 2026-12-09：「未修只报告的既有缺陷 必须在本期一并修复」）
- **Effort**: M
- **Risk**: HIGH（锁序改动触及 run 生命周期核心；CI 门禁改动可能阻塞全部 PR）
- **Depends on**: 468–471 已全部合入 dev `fe87b9f8`。**与 472 无文件交集，可并行。**
- **Category**: bugfix（run / ci）
- **Planned at**: commit `fe87b9f8`（dev），2026-12-09。下文行号均指该提交。

## Why this matters

owner 2026-12-09 裁决：468–471 执行过程中**只报告、未修复**的三处既有缺陷，必须本期一并修掉。
三处都已由我在 `fe87b9f8` 上逐条打开代码核实为真。

### 缺陷 A：派发失败路径漏 `detach`，child run 与队列永久泄漏

`pkg/run/subagent.go` 的 `prepareSubagentExecutionResolved`：

```go
// ~:2171  先注册 child run，并把 detach 绑成「结束它」
detach := func() {}
if childRunID != "" && own.Control != nil {
    own.Control.TrackChild(childRunID, workerSessionID, tool.ConversationSessionIDFromContext(baseCtx), cancel)
    detach = func() { own.Control.Finish(childRunID) }
}
...
// ~:2303  之后才建 worker session 行；失败时只 cancel，不 detach
if err := ensureSubagentSession(baseCtx, fac, entry); err != nil {
    cancel()
    return preparedSubagent{}, fmt.Errorf("persist subagent session: %w", err)
}
```

`TrackChild` 已经把 child run 放进 `Controller.runs`、并让 `sessionQueue(workerSessionID)`
在 `Controller.inputs` 里建了一个队列。这条错误路径**只调 `cancel()`、不调 `detach()`**，
于是 `Finish(childRunID)` 永不执行：child run 永久留在 `c.runs`（`LiveRuns()` 会一直列它，
plan 468 的枚举与 plan 470 的后台会话发布会把它当成一个活着的 run），worker session 的
`*InputQueue` 永久留在 `c.inputs`（plan 471 刚修的那类泄漏，在这里被重新制造）。

**必须审计 `TrackChild` 与成功 `return` 之间的每一条 early return**，不只这一处。

### 缺陷 B：`Controller` 锁序倒置（ABBA 死锁）

`pkg/run/controller.go`：

- **写侧 `track`**：持 `state.mu` 期间调用 `c.sessionQueue(state.SessionID)`，
  而 `sessionQueue` 内部 `c.mu.Lock()` → **state.mu → c.mu**。
- **读侧 `Get` / `Find` / `Current` / `LiveRuns` / `Queue`**：`c.mu.Lock()` 之后取 `state.mu`
  → **c.mu → state.mu**。

两个相反的嵌套顺序 = 经典 ABBA。两个 goroutine（一个 `track`、一个 `Find`/`LiveRuns`）
各持一把、等另一把，就会**互相死锁**。plan 468 的 `LiveRuns()` 沿用了读侧那一类，
plan 471 的执行器明确记录「`track()` 里的 `state.mu → c.mu` 是既有倒置，本次未新增」。

### 缺陷 C：Windows 上 `pkg/tui` 的测试不是硬门禁（三平台规则的缺口）

`.github/workflows/ci.yml:92-96` 的 `windows-tests` 作业带 `continue-on-error: true`，
而 `:185` 的注释自己写着「unlike windows-tests, nothing here is expected to fail」——
即 Windows 测试是**咨询性**的。owner 2026-12-08 的常设规则要求
「go 代码必须保证兼容 windows/macos/linux…三平台语义和功能完全一致，不降级」，
而 468–471 的评审都记下了同一个口子：Windows 上 `pkg/tui` 的**测试**未被强门禁覆盖。

## Current state

**A 的现场**（`pkg/run/subagent.go`，`prepareSubagentExecutionResolved`，起 `:1894`）

- `:2171` `own.Control.TrackChild(childRunID, workerSessionID, tool.ConversationSessionIDFromContext(baseCtx), cancel)`
  —— plan 468 引入的调用点。
- `:2172` `detach = func() { own.Control.Finish(childRunID) }`。
- `:2303-2306` `ensureSubagentSession` 失败 → `cancel()` + `return`，**没有 `detach()`**。
- 成功路径 `:2307` `return preparedSubagent{... detach: detach ...}`，调用方
  （`startSubagent` 的两个调用点 `subagent.go:2421`、`:4486`）各自 `defer prep.detach()`。

**B 的现场**（`pkg/run/controller.go`）

- `track`：`:c.mu.Lock()` 取/建 state → `c.mu.Unlock()` → `state.mu.Lock()` →
  在**持 `state.mu`** 时 `state.input = c.sessionQueue(state.SessionID)`（`sessionQueue` 取 `c.mu`）
  → `state.mu.Unlock()`。
- `sessionQueue`：`c.mu.Lock(); defer c.mu.Unlock(); return c.sessionQueueLocked(sessionID)`。
- 读侧 `Get`（`:261`）、`Queue`（`:272`）、`Find`（`:345`）、`Current`（`:368`）、
  `LiveRuns`/`liveRunsLocked`（plan 468 新增）：一律 `c.mu` → `state.mu`。

**C 的现场**（`.github/workflows/ci.yml`）

- `:92` `windows-tests:` / `:94` `runs-on: windows-latest` / `:96` `continue-on-error: true`。
- `:134` `windows:`（只 build，无 `continue-on-error`，即阻塞）。
- plan 467 的 README 记录：「Windows 作业 pkg/peer 绿、pkg/process 因既有 libtokenizers 链接缺陷红」——
  **说明 `windows-tests` 今天可能就是红的**，直接删 `continue-on-error` 会阻塞所有 PR。

## Approach

**A. 每条 early return 都必须 `detach()`。**
把 `detach` 的调用做成不可遗漏的形式：在 `TrackChild` 之后、成功 `return` 之前，
任何返回错误/零值的路径都要先 `detach()`（`detach` 本身是 no-op 安全的：未注册时是空函数）。
实现上优先用 `defer` + 一个「已交出所有权」标志，而不是在每条 return 上手写一次——
手写正是这次漏掉的原因。**并加用例**：让 `ensureSubagentSession` 失败，
断言 `Controller.LiveRuns()` 不含该 child run、`c.inputs` 不含该 worker session 的队列。

**B. 消除嵌套，统一锁序。**
目标：**`c.mu` 与 `state.mu` 在任何路径上都不嵌套**（既不 `state.mu → c.mu`，也不 `c.mu → state.mu`），
这样两个方向的 ABBA 都不可能发生。
- 写侧 `track`：需要队列时，**先在 `state.mu` 之外**解析出 session id，
  释放 `state.mu` 后调 `c.sessionQueue(sid)`，再重拿 `state.mu` 赋值。
  **必须保住两条不变量**：① 同一 session 只有一个队列对象——重拿锁后若 `state.input` 已非 nil，
  用已有的那个，丢弃新建的（plan 471 的 `forgetSession` 依赖队列对象同一性）；
  ② 重拿锁后若 `state.phase == Finished`，按既有语义返回 `false`，不要复活已结束的 run。
- 读侧：确认 `c.mu → state.mu` 的嵌套是否也一并解除（把快照与取字段分成两段），
  **两种做法都可以，但改完后必须不存在任何嵌套**，并写一条并发用例 +
  `-race` 证明。
- **不要**用「换一把大锁」或「加超时」绕过——那会把死锁换成饥饿或掩盖问题。

**C. Windows 测试门禁。**
先**查清 `windows-tests` 今天的真实状态**（读 CI 最近的运行结果或本地能拿到的证据）：
- 若它**已经全绿** → 删掉 `continue-on-error: true`，让它成为阻塞门禁。
- 若它**因既有、非本计划原因红**（plan 467 记录过 `pkg/process` 的 libtokenizers 链接缺陷）
  → **STOP 并报告**，不要在本计划里顺手修那个链接缺陷（超出范围），也不要把它变成阻塞门禁
  把所有 PR 卡死。owner 需要在「先修红再开硬门禁」与「保持咨询」之间拍板。

## Files to change

| 文件 | 改动 |
|---|---|
| `pkg/run/subagent.go` | A：所有 early return 路径 `detach()`（优先 `defer`＋所有权标志） |
| `pkg/run/controller.go` | B：`track` 解除 `state.mu → c.mu` 嵌套；读侧解除 `c.mu → state.mu` 嵌套 |
| `.github/workflows/ci.yml` | C：`windows-tests` 的 `continue-on-error`（**取决于 Step 3 的查证结果**） |
| `pkg/run/subagent_test.go` | A 的泄漏回归用例 |
| `pkg/run/controller_test.go` | B 的并发用例 |

**不改**：`pkg/tui/*`、`pkg/turn/*`、`pkg/process/*`、`pkg/peer/*`、`pkg/agent/*`、
`LiveSubagents`/`liveSubagentChannel`/`subagentChannelFor` 的签名与语义、
`Controller` 的导出 API 形状。

## Verification

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins        # 必须无输出
CGO_ENABLED=1 go vet -tags fts5 ./...       # 必须无输出
CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/run -race -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/turn ./pkg/tui -count=1
```

> B 是并发改动，`-race` 是**必过**门禁，不是可选项。

## Steps

**Step 0 — 基线与负证。** 跑 Verification（`-race` 较慢，耐心等）。再确认：
```bash
grep -n 'TrackChild' pkg/run/subagent.go                       # 定位注册点
sed -n '/ensureSubagentSession(baseCtx, fac, entry)/,+3p' pkg/run/subagent.go   # 确认错误路径没有 detach()
grep -n 'continue-on-error' .github/workflows/ci.yml           # 确认 windows-tests 带它
```

**Step 1 — 缺陷 A。** 按 Approach A 改，并**逐条列出** `TrackChild` 与成功 `return` 之间的
全部 early return，报告每条改前改后的样子。
验证：新增用例——`ensureSubagentSession` 失败后，`LiveRuns()` 不含该 child run、
`c.inputs` 不含该 worker session 的队列（用 `Controller` 的内部断言或 `LiveRuns()` 观测）。

**Step 2 — 缺陷 B。** 按 Approach B 改。**改完逐个函数确认不存在 `c.mu`/`state.mu` 嵌套**
（把每个取锁点与其持锁区间列出来）。
验证：新增并发用例——多个 goroutine 同时 `track`/`TrackChild` 与 `Find`/`LiveRuns`/`Get`
对同一 controller 压测，`-race` 下无 race、无死锁（用例要有超时，**死锁必须表现为测试失败而不是挂住**）。

**Step 3 — 缺陷 C 查证。** 查清 `windows-tests` 今天的状态（证据贴进报告）。
绿 → 删 `continue-on-error`；红 → **STOP**（见 STOP conditions）。

**Step 4 — 全量门禁。** 重跑 Verification 全部命令。

## Test plan

1. A：派发在 `ensureSubagentSession` 失败时，不留 child run、不留 worker session 队列。
2. A：其余每条 early return 同样不留（逐条覆盖或用表驱动）。
3. A：成功路径不受影响——正常派发的 child run 仍在 `LiveRuns()` 里、仍可被 `Finish`。
4. B：并发压测（`track`/`TrackChild` × `Find`/`LiveRuns`/`Get`），无死锁、无 race。
5. B：同一 session 只产生一个队列对象（保住 plan 471 `forgetSession` 的前提）。
6. B：已 `Finished` 的 run 不会被 `track` 复活（既有语义不变）。
7. C：`windows-tests` 状态查证的证据。

## Done criteria

- `gofmt`/`vet` 空；`pkg/run`、`pkg/process`、`pkg/turn`、`pkg/tui` 全绿；**`pkg/run -race` 全绿**。
- Step 1 列出 `TrackChild` 之后的**全部** early return 及各自的处置。
- Step 2 列出所有取锁点，并证明**不存在 `c.mu`/`state.mu` 嵌套**（任一方向）。
- Test plan 第 1、4、5、6 条通过。
- Step 3 的查证证据贴进报告；若 `windows-tests` 今天红，则本计划的 C 部分**未完成并已 STOP 报告**。
- 只改「Files to change」列出的文件。

## STOP conditions

- Drift check 不通过。
- Step 2 无法在不改变 `Controller` 导出 API 形状的前提下解除嵌套——停下报告，不要为了解锁
  去改 `LiveRuns`/`Find`/`Current` 的签名（468–471 都依赖它们）。
- Step 2 的并发用例在改前**并不死锁**、改后也看不出差别——停下报告：这说明倒置在当前代码里
  不可触发，需要重新评估这是否真是一个缺陷，而不是为了「看起来干净」改锁。
- Step 3 查证发现 `windows-tests` 今天是红的——停下报告红的原因与证据，
  **不要**在本计划里顺手修链接缺陷，也**不要**把它变成阻塞门禁把 PR 全卡死。
- 需要改 `pkg/agent/*`（ledger）或 `pkg/process/*` 才能完成 A——停下报告。

## Maintenance

- A 的教训：`TrackChild` 与成功 `return` 之间**新增任何 early return 都必须 `detach()`**。
  实现用 `defer`＋所有权标志就是为了让「忘记」不可能发生——不要为了少一个 defer 改回手写。
- B 的锁序规则：**`c.mu` 与 `state.mu` 永不嵌套**。任何新增的 `Controller` 方法都要遵守；
  review 时把取锁点列出来核对。
- C：`windows-tests` 的门禁状态是三平台规则的落地口。改 `ci.yml` 前先确认它今天绿不绿。
- 与 472 的关系：472 改 `pkg/tui/*`，本计划改 `pkg/run/*` 与 `ci.yml`，**零文件交集**，可并行。

## Implementation Status

**VERDICT: A + B APPROVE；C 按计划 STOP（`ci.yml` 未改，需 owner 拍板）**

- **Worktree**：`.worktrees/473-preexisting-defects`，分支同名，基线 `fe87b9f8` →
  `1141e7f0`（缺陷 A）＋ `1fc0e363`（缺陷 B）。**未合并、未 push**；dev 仍 `fe87b9f8`（我复核）。
- **执行器**：`minimax-mcode/MiniMax-M3.1-Flash`（`llm-fdf39314-…`），reasoning_effort `max`。
- **改动范围**：4 文件 +308/−41，全在清单内。**`.github/workflows/ci.yml` 零改动**（C 按 STOP）。

### 我本人复跑的验证

| 判据 | 我的实跑结果 |
|---|---|
| `gofmt -l cmd pkg third_party plugins` | **空** |
| `CGO_ENABLED=1 go vet -tags fts5 ./...` | **exit 0** |
| **`go test -tags fts5 ./pkg/run -race -count=1`**（计划定为必过） | **exit 0**：`ok 92.496s` |
| 锁序（读代码逐点核对） | `track`：`c.mu`→放→`state.mu`→放→`c.sessionQueue`→放→`state.mu`，**取队列时未持 `state.mu`**；`LiveRuns`：`c.mu` 下快照 → 放锁 → 在锁外读字段。**两个方向都无嵌套** |
| 工作树 / dev | `git status --porcelain` 空；dev 仍 `fe87b9f8` |

### A：派发失败泄漏 —— APPROVE

`TrackChild`（`:2172`）与成功 `return`（`:2307`）之间**只有 1 条** early return
（`ensureSubagentSession` 失败），执行器逐条审计后报告了全部 8 条 earlier return 的位置
（均在 `TrackChild` 之前，无需释放）。
修法：`defer` + `handedOver` 所有权标志——正是计划要的「让忘记不可能发生」而非手写。
反向对照三组：整段回退 → FAIL「left 1 runs registered」；删队列释放 → FAIL「left 1 queues behind」；完整修复 → ok。

**执行器补上一个计划没写对的细节**（判定接受）：单靠 `Finish(childRunID)` 并不释放队列——
`forgetSessionLocked` 会保留仍挂 runtime 的队列，而注册时挂的占位 runtime 不能删
（gateway 在 `Track` 后立刻读 `q.Runtime()`）。故失败路径额外 `q.Detach()` 先摘占位 runtime。

### B：锁序倒置 —— APPROVE，且死锁已被实证

计划的 STOP 条件要求「并发用例在改前并不死锁就停下」——**执行器实证了它确实死锁**：
原 `controller.go` 下新用例分别以 60s／15s／5s 超时复现，5s 内即死锁；
修复后同一用例 **0.56s 通过**。`-race` 92.5s 全绿。
用例超时设 60s 且**死锁表现为失败而非挂住**，符合计划要求。

一处必要的设计变更（判定接受）：`RunState.SessionID` 的守护锁从 run 自身锁移到 controller 锁
（字段名/类型不变，21 个导出方法签名逐一比对无变化）。理由：它是 controller 各表的键，
若仍由 `state.mu` 守护，`forgetSessionLocked` 的「检查+删除」原子性就要求同时持两把锁，
会**重新引入嵌套**。

### C：Windows 测试门禁 —— 按计划 STOP，证据确凿，需 owner 拍板

`gh run view 48219365931`（dev 最近一次 CI）：作业「Windows test suite (non-blocking)」
→ **conclusion: failure**，28 个包失败（12 个 `[build failed]` + 16 个测试失败）；
阻塞作业「Windows peer and process tests」**也是红的**；只有「Windows build test (CGO)」绿。
构建失败原因（日志原话）：「go test runs every package's binary from a temporary directory,
where the loader cannot see third_party/pdfium/windows_amd64/bin … The export is bash-local
so the POSIX spelling never reaches a cmd/pwsh step.」

执行器按计划**未删 `continue-on-error`、未顺手修链接缺陷**。这是正确处置：
删掉会把**所有 PR 卡死**，而红的原因是既有的 Windows 装载/环境问题，不属本计划范围。

**owner 需在两者之间拍板**：① 先修 Windows 装载缺陷、让作业转绿后再删 `continue-on-error`
变成硬门禁（另立计划）；② 保持咨询性、接受三平台规则在 Windows 测试上仍有缺口。
