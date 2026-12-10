# Plan 468: Controller 可枚举 + 取消目标按会话确定化——后台会话的地基

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, **add** the status row for this plan
> in `plans/README.md`（本计划立时 README 尚无该行）— unless a reviewer
> dispatched you and told you maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch pkg/run/controller.go
> pkg/run/subagent.go pkg/tui/chat_session.go pkg/tui/chat_slash.go`
> 成功后，跑 `git diff --stat 065c27fb -- <这四个文件>` 与 `git status --porcelain -- <这四个文件>`。
> 两者都必须为空。此外 `grep -c 'func (c \*Controller) LiveRuns' pkg/run/controller.go` 必须是 0。
> 任一不符即 STOP（行号漂移不算，内容不一致才算）。
>
> **本计划不碰**：`pkg/run/supervisor.go`、`pkg/gateway/*`、`pkg/turn/*`、`pkg/process/*`。
> 测试文件（`controller_test.go`、`chat_session_test.go`、`chat_slash_test.go`）是新增用例的落点，
> 不列入 drift check（它们会被本计划改动）。

## Status

- **Priority**: P0（469/470/471/472 的硬前置；也是一处独立的正确性缺陷）
- **Effort**: M
- **Risk**: MED（动 run 生命周期核心；`CancelActiveRun`/`tuiRunActive` 今天会选错 run）
- **Depends on**: 无。必须最先执行。
- **Category**: bugfix + foundation（run / tui）
- **Planned at**: commit `065c27fb`（dev），2026-12-09，工作树干净。下文行号均指该提交。

## Why this matters

owner 裁决要「与 Claude Code 对齐：切走的会话继续跑，但必须可见可停」。要「可见」就要能**枚举**
本进程所有活着的 run；要「可停」就要能**确定地**停掉指定会话的那一个。两件今天都做不到。

**缺陷一：Controller 不能枚举。** `pkg/run/controller.go:115-121` 的 `runs map[string]*RunState` 私有，
导出面只有 `Active()`（计数，`:318`）、`Current()`（任取一个，`:329`）、`Find(sessionID)`（`:345`）、
`Get(runID)`（`:261`）。没有 API 能列出「本进程此刻有哪些会话在跑」。

**缺陷二：`Current()` 非确定性，且会选到子代理的 run。**

```go
// pkg/run/controller.go:329-342
func (c *Controller) Current() (runID, sessionID string, phase Phase, ok bool) {
	...
	for id, state := range c.runs {          // ← Go map 迭代顺序随机
		state.mu.Lock()
		sid, p := state.SessionID, state.phase
		state.mu.Unlock()
		return id, sid, p, true             // ← 取第一个就返回
	}
```

`c.runs` 同时装**前台轮次**与**所有活着的子代理 child run**：TUI 的 `tuiControl` 就是 `env.Control`
（`pkg/tui/notify.go:1711`），子代理在 `pkg/run/subagent.go:2029` 用
`own.Control.Track(childRunID, workerSessionID, cancel)` 注册进**同一个** Controller。

**`Controller.Current()` 的生产调用点恰好两处**（已 grep 核实，
`grep -rn '\.Current()' --include='*.go' pkg cmd | grep -v _test` 另外命中的
`pkg/llm/anthropic/agent_llm.go:414` 与 `pkg/llm/openai/responses_llm.go:1584` 是 `stream.Current()`，
**与 Controller 无关，不得改动**）：

- `pkg/tui/chat_session.go:1600`（`tuiRunIDLocked("")` 分支）→ `CancelActiveRun()`（`:1648`）用它。
  **用户按 Esc/Ctrl+C 或 roster 主行按 `x`，可能取消某个子代理的 child run。**
- `pkg/tui/chat_session.go:1680`（`tuiRunActive()`）→ 喂 `turn.Context.DuringRun`（`:2165`），
  而 `DuringRun` 决定 `/compact`、`/rewind`、`/migrate` 是否被拒
  （`pkg/turn/slash.go:113-128`、`pkg/turn/executor.go:61-63`）。**这道保护可能随机失效。**

**缺陷三：`Track` 分不清主轮次与子代理 child run。** 两者都进 `c.runs`，唯一区别是 `SessionID` 的含义
（主轮次＝会话 id；child run＝worker session id），没落在类型上。

**缺陷四：`CancelActiveRun` 的非 run 部分完全没有按会话隔离。**
`pkg/tui/chat_session.go:1642-1672` 除取消 run 外还取消：
`s.planReviewCancel`（`:1649`，**单个进程级字段**，声明在 `:218`）、
以及**遍历整个 `tuiUserShells` map**（`:1651-1657`，该 map 按会话分键，`:3055`）取消**所有会话**的用户 shell。
469 解禁 `/new` 之后，在新会话按 Esc 会杀掉后台会话的 shell 与 plan review。

**缺陷五：`tuiRunActive` 的三个调用点。** 除 `:2165` 外还有
`pkg/tui/chat_slash.go:810`（`AgentRosterSnapshot` 内，决定 `rows[0].Status`）与
`pkg/tui/chat_session.go:2922`（`runSurfaceUserShellCommand` 内，`sessionID` 在作用域里）。
注意 `AgentRosterSnapshot` **只有 `RunID` 那一行是确定性的**（`:813` 用 `tuiRunIDLocked(sessionID)`），
`Status` 那一行（`:810`）仍走 `Current()`。

## Current state

**Controller**（`pkg/run/controller.go`）

- `:115-121` 结构体：`mu` / `runs map[string]*RunState` / `sessions map[string]chan struct{}` /
  `inputs map[string]*InputQueue`。
- `:147-184` `Begin`：唯一获取 per-session 前台槽位的入口。
  **生产调用方为 0**（`grep -rn '\.Begin(' --include='*.go' pkg cmd | grep -v _test` **无命中**；
  测试里是 `controller_test.go:21` 与 `pkg/process/peers_test.go:549`）。
  故 `:479-486` `Finish` 的放锁分支永不触发，`c.sessions` 恒空。
- `:188-227` `Track`/`TrackRuntime`/`track`：**不取锁**；state 不存在时用 `context.Background()` 新建、
  `phase: Running`；`state.stop = func(error){ cancel() }`（`:217`，丢弃 cause）；
  **`:216-218` 会改写已存在 state 的 `SessionID`**。
- `:230-247` `Untrack`（无生产调用方）；`:261` `Get`；`:272` `Queue`；
  `:287-299` `SessionQueue`（**不存在则创建**）；`:301` `Release`；`:318` `Active`。
- `:329-342` `Current`（非确定性）；`:345-361` `Find`（线性扫，返回**首个** `SessionID` 匹配）。
- `:364` `WaitApproval`；`:367` `Resume`；`:371-393` `ClaimResume`（state 不存在时重建为 Running）。
- `:410-430` `Cancel`（幂等；phase→Finishing + `state.stop(cause)`；不删 `c.runs`、不放锁、不清 `input`）；
  `:440-460` `InterruptToSend`（不取消 run）；`:463-488` `Finish`；`:495` `Steer` / `:509` `FollowUp`。
- `RunState` **没有 kind / 父会话字段**。

> **`Find` 的确定性是有前提的**：它返回首个匹配，只有在「一个 sessionID 至多一个活 state」时才确定。
> 该不变量今天成立，因为 `workerSessionID` 每次派发唯一（`subagent.go:2003`）。
> 但 `track`（`:216-218`）能改写 `SessionID`、`ClaimResume`（`:371-393`）能为同一会话补一个 state。
> **469/470 都依赖这个不变量**，本计划把它写进 Maintenance，并在 `LiveRuns()` 的用例里钉住。

**三个生产 track 调用点**

| 调用点 | 方法 | `SessionID` 的含义 |
|---|---|---|
| `pkg/run/supervisor.go:132-140` `trackRun` | `TrackRuntime(runID, sessionID, stop, rt)` | 会话 id |
| `pkg/run/subagent.go:2029` | `Track(childRunID, workerSessionID, cancel)` | worker session id |
| `pkg/gateway/server.go:2727`、`pkg/gateway/run_control.go:1555` | `Track` | 会话 id |

> `supervisor.go:132-134`：`trackRun` 在 `cancel == nil` 时**直接 return**，该轮次永不进 `c.runs`。
> 这是 `LiveRuns()` 的一个已知盲区，写进 Maintenance（469 据此说明数据源边界）。

**`subagent.go:2029` 的父会话 id 从哪来**：该行位于
`prepareSubagentExecutionResolved`（起 `:1894`）内，**作用域里没有 `prep`**。
可用的局部量是 `sid`（`:1928-1931`，`llm.AgentSessionIDFromContext(baseCtx)`，空则 `"default"`）。

> **嵌套子代理的坑（已核实）**：在子代理自己的执行里，`sid` 是**worker 的** session id
> （`subagent.go:1687-1688` `llm.WithAgentSessionID(agentCtx, prep.workerSessionID)`）。
> 所以直接用 `sid` 会让孙代理的 `ParentSessionID` 指向其父子代理的 worker session，而不是会话 id。
> `tool.WithConversationSessionID(cctx, sid)`（`:1959`）用的是同一个值，**也帮不上**。
> 正确来源是 `tool.ConversationSessionIDFromContext(baseCtx)`——它在派发链上一直是会话 id。
> Step 2 必须用它，并加一条嵌套用例钉住。

**TUI 消费点**

- `pkg/tui/chat_session.go:1575-1582` `tuiControlLocked()`；`:1591-1605` `tuiRunIDLocked(sessionID)`。
- `:1633-1640` `tuiWait(runID)`：只做 `Running → Waiting`。**调用点在 RequiresAction 返回路径上**
  （`:2694`、`chat_turn.go:1028`），即审批 overlay **已关闭之后**。
- `:1642-1672` `CancelActiveRun()`；`:1674-1691` `tuiRunActive()`；`:2165` `DuringRun`（**没传 sessionID**，
  而 `slashContext`（`:2143`）手上有）。
- `:2922` `runSurfaceUserShellCommand` 内的 `tuiRunActive()`。
- `pkg/tui/chat_slash.go:810` `AgentRosterSnapshot` 内的 `tuiRunActive()`；`:813` `tuiRunIDLocked(sessionID)`。
- `pkg/tui/chat_slash.go:848-874` `CancelSubagent`（只碰 registry，不碰 Controller）；
  `:876-898` `CancelAllAgents`（先 `CancelActiveRun()` 并记 `out.Main = 1`，再遍历 registry）。

## Approach

**A. `RunState` 带 kind 与父会话。**

```go
type RunKind string
const (
    RunKindPrimary  RunKind = "primary"
    RunKindSubagent RunKind = "subagent"
)
```

`RunState` 加 `kind RunKind`、`parentSessionID string`。新增
`TrackChild(runID, workerSessionID, conversationSessionID string, cancel context.CancelFunc) bool`；
`Track`/`TrackRuntime` **签名不变**，等价于 `kind = RunKindPrimary`、`parentSessionID = ""`。
只有 `subagent.go:2029` 一处改用 `TrackChild`。

**B. `LiveRuns()`。** 快照切片，不暴露内部 map：

```go
type LiveRun struct {
    RunID           string
    SessionID       string  // primary: 会话 id；subagent: worker session id
    ParentSessionID string  // subagent 才有：派发它的**会话** id（不是父 worker session）
    Phase           Phase
    Kind            RunKind
}
func (c *Controller) LiveRuns() []LiveRun
```

顺序**按 `RunID` 升序**（确定），空 Controller 返回 nil。

**C. 按会话确定化，三个面都隔离。**
- `tuiRunActive()` → `tuiRunActiveFor(sessionID string) bool`：`Find(sessionID)` 且 `phase == run.Running`，
  或**该会话自己的** `tuiUserShells[sessionID]` 非空。三个调用点各自传入手上的 sessionID。
- `CancelActiveRun()`：run 用查看会话的 `Find`；`planReviewCancel` 与 user shells **只取消查看会话的**。
- 新增 `CancelSessionRun(sessionID string) bool`（469 的面板「停止」用）。
- `CancelAllAgents()`：改用 `LiveRuns()` 遍历**全部** primary run 逐个取消，`out.Main` 记实际取消数
  （今天恒 1，见 M7）。
- `Current()` **保留但改确定性**（优先 primary，同级按 RunID 升序）。

**D. `/compact` 守卫的取舍（必须显式记录）。** 今天 `tuiRunActive()` 在**任何** run 为 `Running` 时都真，
包括脱离父轮次的 async 子代理 child run（`spawnAsyncSubagent`，`subagent.go:2415-2430`，
child run 在 `c.runs` 里直到 `prep.detach()`（`:2427`））。改成只看查看会话后，
**`/compact` 在「本会话空闲但有脱离的子代理仍在写」时会放行**——这是守卫的**削弱**。
取舍：本计划接受它，因为「随机失效的守卫」比「范围明确但更窄的守卫」更坏；
469 的后台会话面板让那些子代理可见可停，是补偿。**这一条必须写进计划的 Decision 与代码注释。**

不做：不改 `Begin`/`Untrack` 的死代码状态；不做 `inputs`/`sessions` 回收（471）；
不改 `Cancel` 幂等语义；不引入持久化枚举；不动 `stream.Current()`。

## Files to change

| 文件 | 改动 |
|---|---|
| `pkg/run/controller.go` | `RunKind`、`RunState.kind`/`.parentSessionID`、`TrackChild`、`LiveRun`/`LiveRuns()`；`Current()` 确定性 |
| `pkg/run/subagent.go` | `:2029` 改 `TrackChild`，父会话取 `tool.ConversationSessionIDFromContext(baseCtx)` |
| `pkg/tui/chat_session.go` | `tuiRunActiveFor`；`CancelActiveRun` 三面按会话隔离；`CancelSessionRun`；`:2165`/`:2922` 传 sessionID |
| `pkg/tui/chat_slash.go` | `:810` 改 `tuiRunActiveFor(sessionID)`；`CancelAllAgents` 改用 `LiveRuns()` |
| `pkg/run/controller_test.go` | 新用例 |
| `pkg/tui/chat_session_test.go`、`pkg/tui/chat_slash_test.go` | 新用例 |

## Verification

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins        # 必须无输出
CGO_ENABLED=1 go vet -tags fts5 ./...       # 必须无输出
CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/tui -count=1
# 三平台一致（owner 2026-12-08 常设规则）：本机只交叉编译，运行期由 CI 证
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./pkg/run/... ./pkg/tui/... 2>&1 | head
GOOS=linux   GOARCH=amd64 CGO_ENABLED=0 go build ./pkg/run/... ./pkg/tui/... 2>&1 | head
```

> 交叉编译若因 CGO 依赖失败（`pkg/tui` 经 `pkg/pdf` 需要 cgo），**改为只编 `./pkg/run/...`**
> 并在报告里写明 `pkg/tui` 的 Windows/Linux 运行期由既有 CI 作业覆盖。不要为此改 build tag。

## Steps

**Step 0 — 基线与负证。** 跑 Verification。再确认：
```bash
grep -c 'func (c \*Controller) LiveRuns' pkg/run/controller.go   # 期望 0
grep -c 'TrackChild' pkg/run/subagent.go                          # 期望 0
grep -rn '\.Begin(' --include='*.go' pkg cmd | grep -v _test       # 期望无输出
```

**Step 1 — `RunKind` + `RunState` 字段。** 不接调用点。
验证：`gofmt -l pkg/run` 空；`go build -tags fts5 ./pkg/run` 通过。

**Step 2 — `TrackChild` + 改 `subagent.go:2029`。** 父会话用
`tool.ConversationSessionIDFromContext(baseCtx)`（**不是** `sid`，见 Current state 的嵌套坑）。
验证：`go test -tags fts5 ./pkg/run -run 'Subagent|Controller' -count=1` ok；
新增嵌套用例断言孙代理的 `ParentSessionID` 是**会话 id**。

**Step 3 — `LiveRun`/`LiveRuns()`。** `c.mu` 下快照，按 `RunID` 升序。
验证：单测断言顺序稳定、kind/parent 正确、`Finish` 后不再含该 run。

**Step 4 — `Current()` 确定性。** 优先 primary，同级 RunID 升序。
验证：单测「primary + child run 并存 → 返回 primary」。

**Step 5 — TUI 三面隔离。** 按 Approach C 改 `tuiRunActiveFor`、`CancelActiveRun`、
新增 `CancelSessionRun`、三个调用点传 sessionID。
验证：`go test -tags fts5 ./pkg/tui -run 'RunActive|CancelActive|CancelSession|Roster' -count=1` ok。

**Step 6 — `CancelAllAgents` 用 `LiveRuns()`。** `out.Main` 记实际取消数。
验证：单测「两个会话各有活 run → cancel-all 两个都停、`Main == 2`」。

**Step 7 — 全量门禁 + 三平台交叉编译。** 重跑 Verification。

## Test plan

1. `LiveRuns` 全部活 run、按 RunID 升序、kind/parent 正确；`Finish` 后消失。
2. `TrackChild` → `Kind == RunKindSubagent` 且 `ParentSessionID` 非空；`Track`/`TrackRuntime` → primary 且 parent 空。
3. **嵌套**：子代理再派发孙代理，孙代理的 `ParentSessionID` 是**会话 id**（不是父 worker session）。
4. `Current()` 在 primary 与 child run 并存时返回 primary。
5. `tuiRunActiveFor(sid)`：该会话有 `Running` → true；只有别的会话在跑 → false；
   该会话 `Waiting` → **false**（保持现有语义；`Waiting` 的处置是 469 的事）；
   该会话有 user shell → true；**别的会话**有 user shell → false。
6. `CancelSessionRun(sid)` 只停该会话；别的会话仍 `Running`。
7. `CancelActiveRun` **不**取消别的会话的 user shell、**不**取消别的会话的 plan review。
8. `CancelAllAgents` 停掉全部 primary run，`Main` 是实际数。
9. **`Find` 不变量**：同一 sessionID 不会同时有两个活 state（钉住 469/470 的前提）。

## Done criteria

- `gofmt`/`vet` 空；`pkg/run`、`pkg/tui` 全绿。
- `grep -c 'func (c \*Controller) LiveRuns' pkg/run/controller.go` 输出 `1`。
- `grep -rn '\.Current()' --include='*.go' pkg cmd | grep -v _test` 仍恰好命中 4 处：
  `chat_session.go:1600`、`:1680`（或已改 `Find`）、以及两处 `stream.Current()`（**必须未动**）。
- Test plan 第 3、7、9 条通过（嵌套 parent、跨会话隔离、Find 不变量）。
- Step 0 三条负证输出贴进报告。
- 只改「Files to change」列出的文件。

## STOP conditions

- Drift check 不通过。
- Step 2 `tool.ConversationSessionIDFromContext(baseCtx)` 在该处拿不到会话 id（返回空或 worker id）
  ——停下报告实际值，不要退回用 `sid`。
- Step 5 之后 `pkg/tui` 出现**既有**用例失败——停下报告用例名，不要放宽断言。
- 需要改 `supervisor.go` 或 `pkg/gateway/*` 的 `Track` 语义——停下报告。
- 交叉编译失败且原因不是 CGO 依赖——停下报告错误原文。

## Maintenance

- **`Find` 的确定性依赖「一 sessionID 一活 state」**。`track`（`:216-218`）能改写 `SessionID`、
  `ClaimResume`（`:371-393`）能补 state。任何改动若打破该不变量，469/470 的按会话聚合会错。
- **`LiveRuns()` 的已知盲区**：`supervisor.go:132-134` 在 `cancel == nil` 时不 track，
  那种轮次不在 `c.runs` 里。469 据此说明「后台会话」的数据边界。
- **`/compact` 守卫被削弱**（Approach D）：本会话空闲但有脱离的子代理在写时会放行。
  这是刻意取舍，补偿是 469 的可见可停面板。review 时重点看这条。
- `CancelSessionRun`（Controller）与 `CancelSubagent`（registry，`chat_slash.go:848`）**不是同一条路**。
  469 的「停止」两条都要接。
- `Begin`/`Untrack` 仍无生产调用方，`c.sessions` 恒空。471 只回收 `c.inputs`。
- 三平台：本计划不新增平台分支。Windows/Linux 运行期由既有 CI 覆盖，本机只交叉编译。

## Implementation Status

**VERDICT: APPROVE**（2026-12-09 实施完成，全部 done criteria 由我本人在 worktree 内独立复跑通过）

- **Worktree**：`.worktrees/468-controller-live-runs`，分支 `468-controller-live-runs`，
  基线 `065c27fb` → HEAD `eb9208ff`。**未合并、未 push**，dev 仍 `065c27fb`（我复核过）。
  worktree 与分支按规则保留。
- **执行器提交**（3 个）：`7e72bbf8` feat(run): a live run names what it is, and Current picks the turn
  → `2e6987bf` fix(tui): an interrupt stops the conversation on screen, not some other one
  → `eb9208ff` docs(run): name the registration that may re-tag a live run。
- **执行器**：`custom/qwen3.8-flash`，reasoning_effort `xhigh`（owner 审批的选择）。
  **注意 id 变更**：审批时的行 id `llm-5ef77a90-…` 已被 owner 删除重建，
  实际落地用的是重建后的同名同档位行 `llm-cf00bd13-2de0-4bc4-a3f6-cbb483ac09cc`。
- **改动范围**：7 文件 +646/−34，**与计划「Files to change」逐一对应，零越界**
  （`pkg/run/controller.go`、`pkg/run/subagent.go`、`pkg/tui/chat_session.go`、`pkg/tui/chat_slash.go`
  ＋测试 `controller_test.go`、`chat_session_test.go`、`chat_slash_test.go`〔后者原不存在，按计划新建〕）。
  `supervisor.go`/`pkg/gateway/*`/`pkg/turn/*`/`pkg/process/*`/`pkg/llm/*` 均未动（我 diff 核对）。

### 我本人复跑的验证（不采信执行器报告）

| 判据 | 我的实跑结果 |
|---|---|
| `gofmt -l cmd pkg third_party plugins` | **空**，exit 0 |
| `CGO_ENABLED=1 go vet -tags fts5 ./...` | **exit 0，无输出** |
| `go test -tags fts5 ./pkg/run ./pkg/tui -count=1` | **exit 0**：`ok pkg/run 48.431s`、`ok pkg/tui 229.596s`（ld 的 macOS 版本 warning 是既有噪声，非失败） |
| `grep -c 'func (c \*Controller) LiveRuns'` | **1** |
| `.Current()` 生产调用点 | **恰好 4 处**：`chat_session.go:1600`、`:1762` ＋两处 `stream.Current()`（`pkg/llm/anthropic/agent_llm.go:414`、`pkg/llm/openai/responses_llm.go:1584`）；`git diff -- pkg/llm/` **空**，确认未动 |
| 三平台交叉编译 | windows/linux 均失败，但错误**只落在 CGO 依赖**（tokenizers build constraints、`sqlite3.*` undefined、pdfium cgo）；`grep -cE '^pkg/(run|tui)/'` 两平台均 **0**。计划明示允许该回退，未改任何 build tag |
| 工作树 / dev | `git status --porcelain` **空**；`dev` 仍 `065c27fb` |

### 测试审计（读了断言，不是只看名字）

新增 10 个用例。计划列为 done criteria 的三条逐一核过：
- **Test plan 3（嵌套 parent）**`TestControllerDispatchTagsTheChildWithTheConversation`：
  走**真实** `prepareSubagentExecution`，ctx 构造成 `AgentSessionID=main:conv-1:agent-1:exec-1`
  且 `ConversationSessionID=conv-1`（正是嵌套形状），断言 `kind==subagent`、
  `parentSessionID=="conv-1"`、`SessionID==worker`，**并额外断言 worker≠conv-1**——
  这条使用例非空洞（否则两者相同时断言恒真）。
- **Test plan 7（跨会话隔离）**`TestCancelActiveRunLeavesOtherConversationsAlone`：
  用计数器分别计 run/shell/review 的取消次数，断言本会话 run=1/shell=1、
  后台会话 run=0/shell=0/review=0 且其 run 仍 `Running`；**并带正向对照**——
  换成属于本会话的 review 时 `reviewHere==1`，证明不是「一律不取消 review」。
- **Test plan 9（Find 不变量）**`TestControllerFindNamesOneLiveRunPerSession`：
  1 个会话 run + 2 个不同 worker session 的 child，断言 `Find` 返回会话自己的 run、
  `SessionID==s1` 的活 run **恰好 1**、`ParentSessionID==s1` 的 child **恰好 2**。
- `TestCancelAllAgentsStopsEveryLiveConversation`：`Main==2`、两个 run 都停、
  **child 未经 Controller 取消**（registry owns it）、再按一次 `Main==0`。

### 落地实现要点（与计划一致）

- `liveRunsLocked` 逐个 `state.mu` 取字段后排序，**与既有 `Find` 同一锁约定**，未引入新锁序类别。
- `track` 只在**创建**时定 kind，之后**仅 `TrackChild` 可标记 subagent**，
  `Track`/`TrackRuntime` 不会把 child 降级为 primary（签名与语义未变）。
- Approach D 的 `/compact` 守卫削弱取舍**已写进 `tuiRunActiveFor` 的文档注释**（我读了原文）。

### 已记录的偏差（均属最小且服务于计划意图，判定接受）

1. **空 sessionID 保留旧的宽语义**：`tuiRunActiveFor("")` 与未记录查看会话时的 `CancelActiveRun`
   走进程级旧判断。理由＝`TestCharacterizationCancelDuringLLMCall` 一类既有用例不调
   `SetViewingSession`，改窄会触发计划的 STOP 条件。**我核实了生产可达性**：
   `SetViewingSession` 的生产调用点是 `run.go:137`（启动、主循环之前）与 `run.go:2150`（每次切换），
   所以生产路径上查看会话恒有记录，宽语义只在未记录会话的夹具里可达。
2. **`planReviewCancel` 仍是进程级单槽**（写它的 `trackPlanReviewCancel` 在 `chat_surface.go`，不在 in-scope）。
   归属判定用既有 `peekPendingApproval().SessionID`：仅当门**明确属于别的会话**才不取消；
   门不存在时保持今天行为。两种情形都有用例。锁序上我先核实 `peekPendingApproval` 只取
   `approvalMu`、不取 `tuiRunMu`，且它在 `tuiRunMu` 之前读，无嵌套。
3. **`CancelSessionRun("")` 明确返回 false**（不回退 `Current()`），避免 469 面板传空 id 停错会话。
4. **环境**：新 worktree 缺 `third_party/pdfium`、`third_party/libtokenizers`，从主 checkout 复制
   （两者 gitignored，复制后 `git status` 仍空），未跑 fetch 脚本；go 用 `/usr/local/go/bin`。

### 未修、只报告的既有隐患（不属本计划范围）

- `controller.go` 存在**锁序倒置**：`track` 持 `state.mu` 再取 `c.mu`（经 `sessionQueue`），
  而 `Get`/`Find`/`Current`/新增 `LiveRuns` 持 `c.mu` 再取 `state.mu`。
  我 diff 核对：相关 `state.mu` 行是**上下文行、非本次改动**，确系既有问题，新增代码沿用既有那一类。
- **Windows 上 `pkg/tui` 的测试是非阻塞门禁**：`.github/workflows/ci.yml` 的 `windows-tests`
  作业带 `continue-on-error: true`（`windows` 的 build 作业是阻塞的）。这是三平台规则下唯一未被强门禁覆盖的口子。

###  earlier 派发失败的历史（已由 owner 重建模型行解决）

- **失败证据**（三次，均为同一错误）：
  1. `subagent_run` task `subagent-1d2a8fa8-aa0d-47a9-935d-dde23446cdc4`，ran_for **0.2s**，
     `Invalid API-key provided … (HTTP 401 Unauthorized)`（阿里云百炼 model-studio apikey-error）。
  2. owner 指示重试 → `subagent_continue` 同一 task_id、同一模型与档位，ran_for **0.3s**，
     **同一 401**。
  3. owner 再次指示重试 → `subagent_continue` 同一 task_id、同一模型与档位（附带 third_party／
     `PKG_CONFIG_PATH`／go 路径等环境说明），ran_for **0.3s**，**同一 401**。
  三次都在首次 API 调用即失败（0.2s／0.3s／0.3s），执行器未读到计划、未跑任何命令、未改任何文件；
  第三次派发后我复核 worktree 仍是 `065c27fb` + `git status --porcelain` 为空，
  `grep -c 'func (c \*Controller) LiveRuns'` 仍为 **0**。
  对照事实：同一 `custom` 提供方的另一行（`qwen4-max`，即本会话自己用的模型）工作正常，
  所以失效的是**那一行的凭据**，不是提供方整体。
- **根因**：owner 修 key 后仍 401，是因为**那一行被删除重建、id 变了**，而我一直对旧 id 派发。
  owner 指示重查 `list_usable_models` 后对比两次结果发现：旧 id `llm-5ef77a90-…`（带 `handed_off`）
  已消失，同名同档位的新行是 `llm-cf00bd13-…`。改用新 id 后立即跑通。
- **派发前检查（我本人实跑，全部通过）**：git 仓库 ✓；HEAD `065c27fb` 与基线一致 ✓；
  四个 in-scope 文件 `ls-files` 命中 ✓、`diff --stat 065c27fb` 空 ✓、`status --porcelain` 空 ✓；
  `LiveRuns` 计数 0 ✓、`TrackChild` 计数 0 ✓。主树未提交改动只在 `plans/`（不在 468 in-scope），
  故未就此询问 owner。
- **后续计划**：469/470/471/472 **待 468 合并后再派发**——它们分别依赖
  `LiveRuns()`/`CancelSessionRun`/`tuiRunActiveFor`，而新 worktree 从 HEAD 起，
  468 未合并进 dev 时这些 API 不存在。合并由 owner 决定，我不自行合并。

