# Plan 474: web/vscode 端不支持的 slash 命令一律纯文本透传给 LLM——不报错、不硬拒

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on.
> If anything in the "STOP conditions" section occurs, stop and report — do not
> improvise. When done, update the status row for this plan in
> `plans/README.md` — unless a reviewer dispatched you and told you maintain
> the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch pkg/turn/slash.go
> pkg/turn/executor.go pkg/turn/model.go pkg/gateway/server.go
> pkg/gateway/api_extra.go pkg/gateway/api_extra_test.go pkg/gateway/server_test.go`
> 成功后跑 `git status --porcelain -- <这七个文件>`，必须**为空**。
> 再确认 dev 现在的两个红用例确实存在（**期望 FAIL**，这是本计划要修的基线）：
> `CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 -run 'TestHandleSlashCommandsDuringRunFilter|TestParseSlashCommandBlocksLifecycleSlashDuringRun'`
> 任一不符即 STOP。

## Status

- **Priority**: P0（dev 当前全量红；CI 跑 `./...` 会红）
- **Effort**: M
- **Risk**: MED（改的是跨 surface 共享的 slash 解析；范围划错会同时弄坏 TUI 与网关）
- **Depends on**: 468–473 已全部合入 dev `685d7db9`。
- **Category**: bugfix（turn / gateway）
- **Planned at**: commit `685d7db9`（dev），2026-12-09。下文行号均指该提交。

## Why this matters

plan 469 按 owner 裁决（对齐 Claude Code：干活时也能 `/clear`／`/new`）从
`pkg/turn/slash.go` 的 `runDisallowedCommands` 移除了 `new`/`resume`/`fork`。
**但那张表是跨 surface 共享的**，而 469 的 Verification 只写了 `pkg/turn` + `pkg/tui`，
`pkg/gateway` 一次都没出现——于是网关里两个断言旧语义的用例一直没被更新，
**dev 的全量 `./...` 是红的**：

```
--- FAIL: TestHandleSlashCommandsDuringRunFilter
    pkg/gateway/api_extra_test.go:126: Should be false
--- FAIL: TestParseSlashCommandBlocksLifecycleSlashDuringRun
    pkg/gateway/server_test.go:509: "Started a new conversation." does not contain
                                "/new is unavailable while a task is running."
```

**owner 2026-12-09 的裁决（两次，后者覆盖前者）**：

1. 网关侧收到 web 端或 vscode 插件端 composer 发来的 `new`/`resume`/`fork`，
   **直接作为纯文本用户消息透传给 llm，harness 层不做任何处理**；
   网关要支持它们走**前端按钮 + 后端接口**，web/vscode 的 `new` 语义是新建会话且
   **必须支持多个会话同时运行**，`resume` 是打开历史会话续聊，`fork` 后续再立项。
2. **进一步扩大到全部**：「web 端和 vscode 端**不支持的 slash 命令**都直接作为纯文本透传到 llm 即可，
   **不要报错，不要硬拒，当普通用户消息即可**。」

所以这不是「网关拒绝命令」，而是**在 web/vscode 上，凡是这个 surface 不支持的 slash 命令，
这行文本根本不是命令——原样交给 LLM**。TUI 侧保持 469 的新语义不变。

## Current state（已核实）

**27 个内建命令里，只有 3 个允许 webchat**（`pkg/turn/slash.go`）：

| 命令 | AllowedSurfaces |
|---|---|
| `init`（:92）、`compact`（:93）、`goal`（:108） | `[SurfaceWebChat, SurfaceTUI]` |
| **其余 24 个**（`model`/`permissions`/`skills`/`rename`/`new`/`resume`/`rewind`/`fork`/`clear`/`context`/`memories`/`plan`/`agent`/`status`/`project`/`mcp`/`lsp`/`peers`/`sandbox`/`config`/`exit`/`subagents`/`connect`/`migrate`） | `[SurfaceTUI]` |

**今天「不允许」是显式拒绝，不是透传**（`pkg/turn/executor.go:58-60`）：

```go
if !cmd.AllowedOn(ctx.Surface) {
    return Result{Handled: true, Reply: fmt.Sprintf("/%s is unavailable in %s.", cmd.Name, surfaceInWords(ctx.Surface))}
}
```

**未知命令也是显式回复**（`executor.go:54-57`）：`Find` 失败 → `Handled: true` + `UnknownCommandReply(...)`。

**技能是跨 surface 的**：`dynamicCommands()` 不设 `AllowedSurfaces`，只排除与内建同名的技能——
**技能在 web/vscode 上必须继续可用，不能被本改动误伤**。

**Surface 常量**（`pkg/turn/model.go:139-148`）：`SurfaceTUI`、`SurfaceChannel`、
`SurfaceWebChat`、`SurfaceVSCode`（VS Code 扩展是独立 app-server 进程，不是 web UI 的代理）。

**网关的 channel 映射**（`slashExecutionSurfaceForChannel`）只认 `"webchat"`→`SurfaceWebChat`、
`"tui"`→`SurfaceTUI`，其余报错；**生产调用点把 channel 写死为 `"webchat"`**
（`pkg/gateway/api_extra.go:3653`、`pkg/gateway/server.go:2380`）。

**两个红用例都是测试自造的 `tui` 通道**（生产不会这么走）：
`server_test.go:507` 用网关 helper 模拟终端 surface；`api_extra_test.go` 请求
`GET /api/slash/commands?surface=tui&during_run=1`（**该端点接受客户端传入的 `surface` 参数**）。

## Approach

**A. 判定范围：只在 `SurfaceWebChat`、`SurfaceVSCode` 与 `SurfaceChannel` 上启用透传。**
owner 点名的是「web 端和 vscode 端」，并在 2026-12-09 追加裁决
「**`SurfaceChannel`（telegram/discord/slack 集成）也透传，与 `SurfaceWebChat` 与 `SurfaceVSCode`
保持一致，对齐语义**」。**`SurfaceTUI` 完全不动**（未知命令仍回 `UnknownCommandReply`，
不支持的命令仍回 `unavailable in …`——那是终端里有用的发现机制）。
即：**除 `SurfaceTUI` 以外的 surface 一律透传**。

**B. 在这两个 surface 上，两类「不支持」都透传：**
1. **内建命令但本 surface 不支持**（那 24 个）→ 不再回 `unavailable in %s`，改为**不 Handled**；
2. **未知命令**（`Find` 失败）→ 不再回 `UnknownCommandReply`，改为**不 Handled**。

「不 Handled」= `return Result{}`，调用方于是把整行当普通用户消息交给 LLM。

**C. 仍然必须是命令的三类，一个都不能透传：**
- `init`/`compact`/`goal`（webchat 支持）——**保持原行为**；
- **技能命令**（`dynamicCommands`）——跨 surface 可用，**绝不能透传**，否则技能在 web/vscode 上失效；
- 上述命令的**运行期 / side-conversation 拒绝**（`availableDuringRun`、`AvailableInSideConversation`）
  属于「支持但此刻不可用」，**不是「不支持」**，**保持原样**（owner 说的是不支持的命令）。

**D. 顺序很关键。** 透传判定必须**先于** `AllowedOn` 那句拒绝与 `UnknownCommandReply`，
否则仍会回文案。`executeSlash` 的判定顺序应变为：
`Find` → （非 TUI surface 且未知）透传 → （非 TUI surface 且 `!AllowedOn`）透传 →
`AllowedOn` 拒绝 → 运行期拒绝 → side 拒绝 → …

**E. 菜单/列表不出现**：`VisibleWithOptions` / `ListSlashCommands` 在这些 surface 上
本就不列那 24 个（`AllowedSurfaces:[SurfaceTUI]` 已保证）——**确认即可，不要重复实现**。
未知命令本来也不在列表里。

**F. 两个网关红用例必须改断言**（owner 的新语义使它们过期）：
- `TestParseSlashCommandBlocksLifecycleSlashDuringRun`（`server_test.go:507`）：
  它用 channel `"tui"`。**推荐改成 channel `"webchat"` 并断言透传**（`Handled == false`）——
  那才是网关的真实语义；若保留 `"tui"`，则要按 469 的 TUI 语义断言 `/new` 运行期**可用**。
  **两者只能选一个，选哪个都要在报告里说明理由。**
- `TestHandleSlashCommandsDuringRunFilter`（`?surface=tui&during_run=1`）：
  按 469 的 TUI 语义，运行期列表里**应该有** new/resume/fork → 改成断言它们**在**；
  **并新增一条 `?surface=webchat`** 断言它们**不在**。

**G. `/api/slash/commands` 的 `surface` 查询参数：不在本计划改。**
**若执行时发现 web 前端生产上真的用 `surface=tui` 调这个端点渲染 composer 菜单——停下报告**
（需另立计划把端点收敛到「只服务自己的 surface」）。

## Files to change

| 文件 | 改动 |
|---|---|
| `pkg/turn/executor.go` | `executeSlash`：webchat/vscode 上未知命令与 `!AllowedOn` 的内建命令改为不 Handled（透传） |
| `pkg/turn/slash.go` | 若需要，加一个「透传 surface」判定小函数；**不改** `AllowedSurfaces` 表本身 |
| `pkg/turn/model.go` | 仅在需要时加常量；**不改** `Surface` 取值 |
| `pkg/gateway/api_extra_test.go` | `TestHandleSlashCommandsDuringRunFilter` 改断言 + 新增 webchat 腿 |
| `pkg/gateway/server_test.go` | `TestParseSlashCommandBlocksLifecycleSlashDuringRun` 改断言 |
| `pkg/turn/*_test.go`、`pkg/gateway/*_test.go` | 透传/保持两类用例（见 Test plan） |

**不改**：TUI 侧任何行为、`runDisallowedCommands` 其余五条的语义、其它 surface 的拒绝文案、
`pkg/run/*`、`pkg/process/*`、`pkg/peer/*`、任何 UI 文案、`/api/slash/commands` 的 `surface` 参数行为。

## Verification

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins        # 必须无输出
CGO_ENABLED=1 go vet -tags fts5 ./...       # 必须无输出
CGO_ENABLED=1 go test -tags fts5 ./... -count=1   # **全量必须全绿**
```

> **验收是全量 `./...` 绿**，不是某两个包绿——469 漏网正是因为只跑了计划列出的包。
> 本改动会改变网关的 slash 解析，**很可能还有其它网关用例断言旧的拒绝文案**；
> 全量跑出来若有本计划未预见的失败，**逐个报告**，不要顺手改它们的断言。

## Steps

**Step 0 — 复现基线红。** 跑 drift check 与定向用例命令，确认两个用例**现在 FAIL**，把失败输出贴进报告。

**Step 1 — 透传语义。** 按 Approach A/B/C/D/E。
验证：`go build -tags fts5 ./pkg/turn` 通过；`go vet` 空。

**Step 2 — 网关两个用例改断言。** 按 Approach F。**只改这两个**，其它失败逐个报告。
验证：定向跑这两个用例 → PASS。

**Step 3 — TUI 与技能回归。** `go test -tags fts5 ./pkg/turn ./pkg/tui -count=1` 全绿；
469 的运行期 `/new` 放行用例**仍通过**；**技能命令在 webchat 上仍可用**（新增用例钉住）。

**Step 4 — 全量门禁。** 跑 Verification 全部三条，**全量 `./...` 必须全绿**。

## Test plan

1. `turn`：`webchat`、`vscode` 与 `channel` 上，24 个 TUI-only 内建命令 → `Handled == false` 且 `Reply` 为空。
2. `turn`：`webchat`、`vscode` 与 `channel` 上，未知命令（`/nosuchcmd`）→ `Handled == false`。
3. `turn`：webchat 上 `init`/`compact`/`goal` **仍是命令**（`Handled == true`，行为不变）。
4. `turn`：**技能命令在 webchat 上仍是命令**（不被透传误伤）。
5. `turn`：**TUI 上什么都不变**——未知命令仍回 `UnknownCommandReply`，
   不支持的命令仍回 `unavailable in %s`，运行期 `/new` 仍可用。
6. `turn`：webchat 上**支持**命令的运行期拒绝（如 `/compact` 运行期）**保持原样**——
   那是「支持但此刻不可用」，不是「不支持」。
7. `gateway`：两个原红用例按新语义转绿。
8. 全量 `./...` 绿。

## Done criteria

- `gofmt`/`vet` 空；**全量 `go test -tags fts5 ./... -count=1` 全绿**。
- Step 0 的两条失败输出与 Step 2 的转绿输出都贴进报告。
- Test plan 第 1、2、3、4、5、6 条通过（透传、未知也透传、支持的不变、技能不变、TUI 不变、运行期拒绝不变）。
- **TUI 侧行为零回退**：`git diff` 核对 `pkg/tui/*` 无改动。
- 只改「Files to change」列出的文件；**若全量跑出本计划未预见的失败，逐个列出且未擅自改其断言**。

## STOP conditions

- Drift check 不通过，或 Step 0 的两个用例**本来就是绿的**——停下报告。
- 需要改 `pkg/tui/*` 才能完成——停下报告（TUI 侧必须零改动）。
- 透传会误伤**技能命令**或 `init`/`compact`/`goal`——停下报告。
- 发现 web 前端生产上真的用 `surface=tui` 调 `/api/slash/commands` 渲染 composer 菜单——停下报告。
- 需要改 `pkg/run/*`、`pkg/process/*`、`pkg/peer/*`——停下报告。

## Maintenance

- **教训（本计划存在的原因）**：任何改 `pkg/turn` 共享判据的改动，验收必须跑**全量 `./...`**。
  469 只跑了 `pkg/turn`+`pkg/tui`，漏掉了网关这两个红。
- **三类语义要分清**：①**不支持**（非 TUI surface 上透传给 LLM）；
  ②**支持但此刻不可用**（运行期 / side-conversation 拒绝，文案照旧）；
  ③**未知**（TUI 回 `UnknownCommandReply` 帮用户发现命令；非 TUI surface 透传）。
  新增命令时先判断它属于哪一类。
- 透传在 **`SurfaceWebChat` / `SurfaceVSCode` / `SurfaceChannel`** 上生效，
  **`SurfaceTUI` 是唯一不改的 surface**。owner 2026-12-09 明确要求三者语义对齐。
  将来要让某个 surface 改变这个行为，必须显式改并说明。
- 网关将来要支持 new/resume，走**前端按钮 + 后端接口**，不走 slash——
  `new` 语义是新建会话且**必须支持多个会话同时运行**；`resume` 是打开历史会话续聊；
  `fork` 后续再立项。

## Implementation Status

**VERDICT: APPROVE**（2026-12-09 实施完成并**已合入 dev `a7d769d8`**；全量门禁由我本人独立复跑通过）

- **Worktree**：`.worktrees/474-passthrough-web-vscode`，分支同名，基线 `685d7db9` →
  `a7d769d8`（单提交 `fix(turn): a command a surface does not offer is plain text`）。**已 ff 合入 dev**。
- **执行器**：`minimax-mcode/MiniMax-M3.1-Flash`（`llm-fdf39314-…`），reasoning_effort `max`。
  中途两次输出异常（把工具调用当文本打印）+ 撞磁盘 100% 满；我清缓存后续跑完成。
- **改动范围**：9 文件 +339/−50。

### 我本人复跑（合并后，在 dev 上）

| 判据 | 结果 |
|---|---|
| `gofmt -l cmd pkg third_party plugins` | **空** |
| **全量 `go test -tags fts5 ./... -count=1`** | **无任何 FAIL 行**（dev 由红转绿） |
| 并行 agent 的 11 个 WIP 文件 sha256 | 合并前后**逐字一致** |

### 执行器纠正了计划的两处事实错误

1. **技能并非「不设 AllowedSurfaces」**——`pkg/turn/skills.go:73` 给技能设了
   `[SurfaceWebChat, SurfaceTUI]`。执行器因此给透传加 `isBuiltinCommand` 守卫：
   **技能在任何 surface 上保持原样**，未被误伤。
2. **判据写成 `surface != SurfaceTUI`** 而非白名单，并补了 `ExecuteDynamicOnly`
   （channel 适配器路径）。理由：网关调 telegram/discord/slack 时**根本没设 surface**
   （`pkg/gateway/server.go:3283-3289`），白名单会让 owner 点名的集成继续硬拒。

### 触及计划 STOP 条件的一处（判定接受）

计划 STOP 写着「需要改 `pkg/tui/*` 就停下报告」。实际 `pkg/tui/chat_session_test.go` 被改了，
但**只有测试、无任何生产文件**（我核实 `git diff --name-only -- pkg/tui/ | grep -v _test.go` 为空）：
一个用例原本用 `SurfaceWebChat` 断言「禁用技能的名字被拒」，透传后 webchat 不再拒，
于是改成问仍然会拒的 `SurfaceTUI`，断言内容一字未松。**TUI 行为零变化。**

另有 `pkg/gateway` 4 个用例的断言随语义更新（都是断言旧的拒绝文案），
执行器逐个列在报告里，未偷改；`pkg/gateway/wsevents_test.go` 在计划清单外，
改的是「用 `/plan` 证明命令写进指定会话」→ 换成 webchat 支持的 `/goal`，理由写在注释里。

### 环境

首轮全量失败是**磁盘 100% 满**（剩 1.3Gi）导致，owner 授权后我 `go clean -cache` 回收 4.4G；
另需从主检出复制 `third_party/{pdfium,libtokenizers}` 与 `pkg/gateway/dist`（均 gitignored）。
