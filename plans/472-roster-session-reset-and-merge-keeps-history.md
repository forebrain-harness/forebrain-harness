# Plan 472: roster 的两个真 bug——切会话不清 reducer 导致子代理行泄漏、merge 丢弃历史子代理行

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, **add** the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you
> maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch pkg/tui/reducer.go
> pkg/tui/run.go pkg/tui/render.go pkg/tui/chat_slash.go`
> 成功后，跑 `git diff --stat 065c27fb -- <这四个文件>` 与 `git status --porcelain -- <这四个文件>`。
> 相对基线的差异必须**恰是 plan 468/469 已落入的那几处**
> （`chat_slash.go:810` 改 `tuiRunActiveFor`、`CancelAllAgents` 用 `LiveRuns`；
> `run.go` 的本地 slash 门与 `/peers` 分区）。
> 此外 `grep -c 'func (r \*Reducer) ResetSession' pkg/tui/reducer.go` 必须是 0。
> 任一不符即 STOP（行号漂移不算，内容不一致才算）。

## Status

- **Priority**: P1（两个独立的既有缺陷，与后台会话功能无关；owner 2026-12-09 要求本期一并修）
- **Effort**: S
- **Risk**: MED（动 roster 的合并与生命周期；roster 的 `Kind` 在多处硬编码）
- **Depends on**: 无硬依赖。可与 468 并行；**建议排在 469 之后**，因为 469 也改 `run.go`，
  先后执行可避免同文件冲突。
- **Category**: bugfix（tui）
- **Planned at**: commit `065c27fb`（dev），2026-12-09，工作树干净。下文行号均指该提交。

## Why this matters

owner 2026-12-09 裁决：本期**不做** composer roster 的「后台会话行」，
但「roster 的三个坑如果确认是 bug 或缺口，必须本期一并修复」。逐一核实后：
**两个是真 bug，第三个不是**（见文末「不修的那一个」）。

**Bug 1：切会话不清 reducer，旧会话的子代理行泄漏到新会话。**

`Reducer` 的 roster 存在两个字段里（`pkg/tui/reducer.go:384-385`）：
`agentRoster map[string]AgentRosterRow` + `agentRosterOrder []string`。
**全仓没有 `Reducer.Reset`**；`r.agentRoster` 只在 `upsertSubagentRoster`（`:2198-2200`）里惰性 `make`：

```go
// pkg/tui/reducer.go:2198-2203
	if r.agentRoster == nil {
		r.agentRoster = make(map[string]AgentRosterRow)
	}
	if _, seen := r.agentRoster[id]; !seen {
		r.agentRosterOrder = append(r.agentRosterOrder, id)
	}
```

`switchStreamSession`（`pkg/tui/run.go:2101-2221`）在 `:2181` 换了 session 快照
（`state.agentRoster = state.session.AgentRosterSnapshot(next)`），**但从不碰 reducer 的 roster**。
而下一次 `refreshAgentRoster`（`run.go:2423-2428`）会调
`mergeAgentRoster(s.agentRoster, reducer.AgentRosterSnapshot())`（`:2433-2448`），
把 reducer 的**全部**行并回来。

后果：切走之后，任何一条 `SubagentSpawnedMsg`/`SubagentEndedMsg`/`RunEndedMsg`
（刷新触发点 `run.go:397-432`）或 `cmds.afterReplay`（`:269-272`）都会把
**上一个会话遗留的子代理行**重新带进新会话的 roster。
而旧会话的 `SubagentEndedMsg` 被事件漏斗按 `uiSessionID` 丢弃
（`pkg/tui/chat_session.go:1404-1416` `notifyUIForSession`），**永远不会来删这些行**。
`removeSubagentRoster`（`reducer.go:745-758`）是唯一的删除点，只在收到 ended 消息时触发。

**Bug 2：`mergeAgentRoster` 丢弃 session 快照里的历史子代理行。**

```go
// pkg/tui/run.go:2433-2448
func mergeAgentRoster(current, fromReducer AgentRosterSnapshot) AgentRosterSnapshot {
	// Keep the primary row(s) from the current roster (set from session snapshot).
	primaryRows := make([]AgentRosterRow, 0, 1)
	for _, row := range current.Rows {
		if strings.EqualFold(strings.TrimSpace(row.Kind), "primary") {
			primaryRows = append(primaryRows, row)
		}
	}
	// Subagent rows come from the reducer (live status).
	out := AgentRosterSnapshot{...}
	out.Rows = append(out.Rows, primaryRows...)
	out.Rows = append(out.Rows, fromReducer.Rows...)
	return out
}
```

它**只保留 `Kind == "primary"`** 的 session 行。但 `AgentRosterSnapshot`
（`pkg/tui/chat_slash.go:788-847`）产三种行：
1. primary（`:803-815`）；
2. **`Kind: "subagent", Status: "available"` 的历史子会话行**（`:818-836`，
   来自 `sessStore().ListChildSessionsRecent(ctx, sessionID, 50)`）；
3. 进程内 live registry 行（`:838-844`，`streamSubagentRosterRow`）。

第 2 种**不在 reducer 里**（reducer 只跟踪本进程实时派发过的子代理），
所以每次 refresh 都被丢掉。后果：**`/resume` 回到一个有历史子代理的会话时，
那些子代理行在第一次 refresh 后就消失了**——用户看不到可以 Enter 进去的历史子会话。

去重键 `streamAgentRosterKey`（`chat_slash.go:1182-1192`）：subagent 有 RunID → `"subagent:run:"+RunID`，
否则 `Kind+":"+ID`。历史子会话行没有 RunID，所以键是 `"subagent:"+child.ID`，
与 registry 行（有 RunID）**不同键**，两者本来会并存——merge 却把前者整类丢掉。

## Current state

- `pkg/tui/reducer.go:384-385` roster 两字段；`:745-758` `removeSubagentRoster`；
  `:1545-1556` `AgentRosterSnapshot()`（按 order 输出）；`:2190-2225` `upsertSubagentRoster`；
  `:2227-2238` `updateSubagentStatus`。**无 Reset。**
- `pkg/tui/run.go:2423-2428` `refreshAgentRoster`；`:2433-2448` `mergeAgentRoster`；
  `:397-432` 刷新触发点；`:269-272` `afterReplay`；`:2181` 切换时换快照；`:2190` `tracker.Reset()`。
- `pkg/tui/chat_slash.go:788-847` `AgentRosterSnapshot`（三种行）；`:1182-1192` `streamAgentRosterKey`；
  `:1138-1168` `streamSubagentRosterRow`。
- `pkg/tui/render.go:6103-6114` `agentRosterHasLiveSubagent`（只认 `Kind=="subagent"` 且
  status ∈ {`running`,`paused`}）；`:6122-6124` `agentRosterOperable`；
  `reducer.go:4675` `rosterVisible := len(overlayRows)==0 && agentRosterHasLiveSubagent(roster)`。
- `pkg/tui/chat_session.go:1404-1416` `notifyUIForSession`（非查看会话事件不画）。

> **注意面板可见性**：`agentRosterHasLiveSubagent` 只认 `running`/`paused`。
> 历史子会话行的 `Status` 是 `"available"`，**本来就不会让面板显示**。
> 所以 Bug 2 的修复**不改变面板何时出现**，只改变「面板已因某个 live 子代理而显示时，
> 历史行是否还在列表里」。这一点必须写进用例，避免误以为修完面板会常驻。

## Approach

**A. 给 Reducer 加按会话重置。** 新增 `func (r *Reducer) ResetSession()`：
清空 `agentRoster` 与 `agentRosterOrder`（置 nil，让 `upsertSubagentRoster` 的惰性 make 重新生效）。
**只清 roster**，不动 reducer 的其它状态（卡片、transcript、viewport 等由
`renderer.ViewportResetSession()`（`run.go:2208`）与既有 replay 路径负责）。
在 `switchStreamSession` 里紧挨 `:2181` 换快照处调用。

> 命名用 `ResetSession` 而非 `Reset`：它只重置会话 scoped 的 roster，不是整个 reducer。
> 若执行时发现 reducer 还有**其它**会话 scoped 的状态也该一起清，**停下报告**（见 STOP），
> 不要在本计划里扩大范围。

**B. `mergeAgentRoster` 保留 session 快照的非 reducer 行。** 改为：
保留 `current` 里**所有**「reducer 没有的行」，而不仅是 primary。判据用**去重键**
（复用 `streamAgentRosterKey`，`chat_slash.go:1182`），不是 `Kind`：

```
reducerKeys := {streamAgentRosterKey(row) for row in fromReducer.Rows}
kept := [row for row in current.Rows if streamAgentRosterKey(row) not in reducerKeys]
out.Rows = kept + fromReducer.Rows
```

这样：primary 行保留（reducer 从不产 primary）；历史子会话行保留（键不同）；
registry 行若 reducer 已有同键的实时行，则由 reducer 那份覆盖（**保持今天的实时优先语义**）。
顺序：`current` 的保留行在前（primary 仍是第一行，`agentRosterIndexForView`
（`render.go:5946-5960`）依赖这一点），reducer 行在后。

**C. 不做的事。** 不新增 `Kind` 取值；不改 6+ 处 `Kind` 硬编码判定；
不改 `agentRosterHasLiveSubagent` 的 status 判据；不动 `AgentRosterRow` 的字段。

## Files to change

| 文件 | 改动 |
|---|---|
| `pkg/tui/reducer.go` | 新增 `ResetSession()`（只清 roster 两字段） |
| `pkg/tui/run.go` | `switchStreamSession` 调 `ResetSession()`；`mergeAgentRoster` 改按去重键保留 |
| `pkg/tui/reducer_test.go` | `ResetSession` 用例 |
| `pkg/tui/run_test.go` | `mergeAgentRoster` 用例；切换不泄漏用例 |

**不改**：`pkg/tui/chat_slash.go`（`streamAgentRosterKey` 复用，不改）、
`pkg/tui/render.go`、`pkg/tui/chat_session.go`、`pkg/run/*`、`pkg/turn/*`、`pkg/process/*`、`pkg/peer/*`。

## Verification

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins
CGO_ENABLED=1 go vet -tags fts5 ./...
CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1
```

> 三平台：本计划不新增平台分支，纯 Go 逻辑。`pkg/tui` 经 cgo 依赖无法交叉编译，
> Windows/Linux 运行期由既有 CI 覆盖。

## Steps

**Step 0 — 基线与负证（先看红）。** 跑 Verification。再写两个**会失败**的用例并确认它们红：
- Bug 1：reducer 里有会话 A 的子代理行 → 调 `switchStreamSession` 到 B → `refreshAgentRoster`
  → 断言 roster **不含** A 的行。**期望今天 FAIL**（行泄漏）。
- Bug 2：`current` 含一个 `Kind:"subagent", Status:"available", ID:"child-1"`（无 RunID）的行，
  `fromReducer` 为空 → `mergeAgentRoster` → 断言结果**仍含** child-1。**期望今天 FAIL**（行被丢）。
把两条的失败输出贴进报告。再确认：
```bash
grep -c 'func (r \*Reducer) ResetSession' pkg/tui/reducer.go   # 期望 0
grep -c 'func (r \*Reducer) Reset\b' pkg/tui/reducer.go        # 期望 0
```

**Step 1 — `ResetSession()`。** 只清两字段。
验证：单测——upsert 两行 → `ResetSession()` → `AgentRosterSnapshot()` 为空 →
再 upsert 一行能正常工作（惰性 make 生效）。

**Step 2 — 切换时调用。** 在 `run.go:2181` 附近调 `ResetSession()`。
验证：Step 0 的 Bug 1 用例**转绿**。

**Step 3 — `mergeAgentRoster` 按去重键保留。** 按 Approach B。
验证：Step 0 的 Bug 2 用例**转绿**；且新增用例——reducer 有同键实时行时**覆盖** session 那份
（实时优先语义不变）；primary 仍是第一行。

**Step 4 — 面板可见性不变。** 新增用例：只有 `Status:"available"` 的历史行时
`agentRosterHasLiveSubagent` 仍为 false（面板不因本修复而常驻）。
验证：该用例通过。

**Step 5 — 真机。** 起 TUI，在会话 A 派发一个子代理（让它跑着），`/new` 到 B：
(a) B 的 roster **不显示** A 的子代理行；
(b) `/resume` 回到一个有历史子会话的会话，触发一次 refresh（例如派发新子代理）后，
历史子代理行**仍在**列表里。
两条观察贴进报告。

**Step 6 — 全量门禁。** 重跑 Verification。

## Test plan

1. `ResetSession`：清空两字段；之后 upsert 正常。
2. Bug 1 回归：切换后 refresh 不带旧会话子代理行。
3. Bug 2 回归：`Status:"available"` 的历史子会话行在 merge 后保留。
4. 实时优先：reducer 有同去重键的行时覆盖 session 那份。
5. primary 仍是 `out.Rows[0]`（`agentRosterIndexForView` 依赖）。
6. 面板可见性：只有 `available` 行时 `agentRosterHasLiveSubagent` 为 false。
7. 既有 roster 用例全部仍通过（Enter 切视图、`x` 停止、光标移动）。

## Done criteria

- `gofmt`/`vet` 空；`pkg/tui` 全绿。
- Step 0 两条**先看红**的失败输出 + Step 2/3 转绿的结果都贴进报告。
- `grep -c 'func (r \*Reducer) ResetSession' pkg/tui/reducer.go` 输出 `1`。
- `mergeAgentRoster` 内**不再**按 `Kind == "primary"` 过滤（`git diff` 核对）。
- Test plan 第 4、5、6 条通过（实时优先、primary 首行、面板可见性不变）。
- Step 5 两条真机观察贴进报告。
- 只改「Files to change」列出的文件；**`AgentRosterRow` 字段与 `Kind` 取值零改动**。

## STOP conditions

- Drift check 不通过。
- Step 0 的任一用例**今天就是绿的**——停下报告，说明该 bug 的判断有误，不要继续改。
- Step 1 发现 reducer 还有其它会话 scoped 状态也该清（例如 cards/transcript 的会话标记）
  ——停下报告清单，不要在本计划里扩大范围。
- Step 3 之后既有 roster 用例失败（Enter/x/光标）——停下报告用例名，不要放宽断言。
- 需要改 `Kind` 取值或 `agentRosterHasLiveSubagent` 的判据——停下报告（超出本计划范围）。

## 不修的那一个（第三个「坑」）

**`Kind` 在 6+ 处硬编码**（`render.go:5950`/`5988`/`6085-6089`/`6105`、
`run.go:2395`/`3932`/`2437`/`3445`）**不是 bug，是设计约束**：
现有两种 Kind（`primary`/`subagent`）在每处都被正确处理，行为无缺陷。
它只在**新增第三种 Kind** 时才成为障碍——而 owner 2026-12-09 已裁决本期**不做**后台会话 roster 行。
故本计划不动它。若将来要做后台会话行，这 6+ 处是必改清单（届时另立计划）。

## Maintenance

- `ResetSession` 只清 roster。**任何新增的会话 scoped reducer 状态都必须加进它**，
  否则会重演 Bug 1（切会话后旧状态泄漏）。
- `mergeAgentRoster` 现在按**去重键**而非 `Kind` 判断保留。
  `streamAgentRosterKey`（`chat_slash.go:1182-1192`）的键规则若改动，这里会跟着变——
  两处必须一起看。
- 实时优先语义保持：同键时 reducer 那份覆盖 session 那份。
- 历史子会话行（`Status:"available"`）**不让面板显示**（`agentRosterHasLiveSubagent` 只认
  `running`/`paused`）。本修复只保证「面板已显示时它们在列表里」。
- 与 469 的关系：469 让 `/new` 在运行期可用，**使 Bug 1 更容易被触发**（切会话更频繁）。
  两者本期一并落地正好。

## Implementation Status

**VERDICT: APPROVE**（2026-12-09 实施完成；done criteria 由我本人在 worktree 内独立复跑通过）

- **Worktree**：`.worktrees/472-roster-session-reset`，分支同名，基线 `fe87b9f8` → HEAD `f0336e58`
  （单提交 `fix(tui): a roster row belongs to the conversation it came from`）。**未合并、未 push**；
  dev 仍 `fe87b9f8`（我复核）。
- **执行器**：`minimax-mcode/MiniMax-M3.1-Flash`（`llm-fdf39314-…`），reasoning_effort `max`。
- **改动范围**：4 文件 +248/−17，**全部在计划清单内，零越界**（`reducer.go`/`reducer_test.go`/
  `run.go`/`run_test.go`）。`pkg/tui/notify.go` 的 `git diff` **为空**——`AgentRosterRow` 结构体零改动。

### 我本人复跑的验证

| 判据 | 我的实跑结果 |
|---|---|
| `gofmt -l cmd pkg third_party plugins` | **空** |
| `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1` | **exit 0**：`ok 230.344s` |
| `grep -c 'func (r \*Reducer) ResetSession'` | **1** |
| `mergeAgentRoster` 内 `"primary"` 过滤 | **0**（已按去重键保留，不再按 Kind 过滤） |
| `AgentRosterRow` 结构体 | `git diff -- pkg/tui/notify.go` **空** |

**Step 0「先看红」执行器照做了**，两条失败输出：
`the roster of the new conversation carries a subagent of the old one`、
`the merge dropped the finished subagent the session still lists`。

### 执行器纠正了计划的两处（判定接受）

1. **计划的公式照抄会重复列行**（真实缺陷）：计划假设 reducer 行与 session registry 行共享
   `streamAgentRosterKey`，实际不共享——reducer 行从不带 run，键是 `subagent:<roster key>`，
   而 registry 行是 `subagent:run:<run id>`。执行器在真机上看到同一子代理列了两遍
   （`general-purpose bc34` + `general-purpose 0ce6`）。**根因修复**：`upsertSubagentRoster`
   取执行 id 填进**已存在的** `AgentRosterRow.RunID` 字段，两边键因此一致、公式按原样成立。
   未新增字段、未加 Kind 取值、未动 `chat_slash.go`/`render.go`。
2. **计划对 Bug 2 的前提部分不准**：`Status:"available"` 的行来自 `ListChildSessionsRecent`，
   其 SQL 排除 `source='subagent'`（`pkg/state/session_store.go:134`），所以子代理自己的 worker session
   **不在其中**——真实场景里那些行是会话的**fork 子会话**。merge 修复依然正确（它止住了每次 refresh
   都丢这些行），真机观察 (b) 用 fork 复现。

### 真机（执行器报告，我未复跑）

执行器用 `go build -overlay` 造了**修复前**的二进制做 A/B：
(a) A 有活子代理 → `/new` → 修复前 B 的 roster 出现泄漏行，修复后无；
(b) `/fork` 给 A 一个子会话 → `/resume` 回 A → 修复前子会话行被丢，修复后保留。
并额外验证同一子代理只列一行、`x` 仍能停掉活子代理。

### 新发现、未修（不属本计划范围）

`/subagents` 用同一个 `ListChildSessionsRecent` 查询，因此对一个确实派发过子代理的会话会报
"This chat has not started any subagents yet"。执行器按范围未动。

### Maintenance 补充

- `ResetSession` 只清 roster；reducer 无其它会话 scoped 标记字段（card 状态按执行 id 分键、
  由 replay 路径整体替换）。
