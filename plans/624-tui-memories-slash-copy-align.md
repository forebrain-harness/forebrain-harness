# Plan 624: 对齐 /memories 命令目录描述与执行器遗留回复文案（F33）

- **Generated and delivered by**: qkey/deepseek-flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (第 1 轮冷读 APPROVE；CR624-01/02/03 文档级 MINOR 已修)

> **Executor instructions**: 按 `## Steps` 逐步执行，一步做完再做下一步；每条 `**Verify**` 都要看到计划写的预期输出（含 PASS 计数、无 `no tests to run`、exit code 0）才进入下一步。任一步的 Verify 与预期不符、或触发 `## STOP conditions` 任一条，立即停止并在回复里附完整命令与输出，不得自行猜测、扩范围或"顺手修"。**不要改 `plans/README.md`，不要改本计划文件**（两者由 reviewer 维护）。`## Owner decisions` 里的文案是逐字定稿，不得改字、不得改写、不得"优化"。

> **Drift check (run first)**:
> ```bash
> git status --porcelain -- pkg/turn/slash.go pkg/turn/slash_test.go pkg/tui/chat_slash.go pkg/tui/chat_slash_test.go
> ```
> 干净（无输出）是预期。再把 `## Current state` 里的每段逐字摘录与工作区对应文件对照（只看**内容**，不看行号；行号会因前置计划与主树未提交的 Excerpt 修复移动）：
> - `Depends on` 的 616 已合入：`pkg/tui/chat_slash.go` 里 `ListMemoryFiles` 已是全量分页（存在 `listAllMemoryFiles`），属**预期**；本计划不碰它。
> - 从 `7d193fea` 切出的干净 worktree 不含主树当时未提交的 Excerpt 修复（`pkg/memory/recall.go`、`pkg/tui/recall_panel.go`、前端 `memoryRecall.ts`），属**预期**；本计划 4 个 In scope 文件与那些文件零交集，`Current state` 摘录也不涉及 `excerptOf` 段。
> - `pkg/tui/chat_slash.go` 的 `HandleMemoriesSlash` 六行、`pkg/turn/slash.go` 的 `memories` 那行、两份测试文件的末尾函数摘录，**必须与 `Current state` 逐字一致**；不一致（内容变了，不是行号变了）触发 `STOP 1`。

## Status

- **Priority**: P2
- **Effort**: S
- **Risk**: LOW（只改一条内置命令的目录描述字符串、一个 slash handler 的两句返回文案，加 2 个断言测试；不动任何接口签名、不动 `pkg/memory`、不写库、不迁移、不碰 UI 绘制；回滚 = 回退该提交）
- **Depends on**: `plans/616-tui-memory-panel-input-list-hit.md`（已 APPROVE；其最终 19 块已回放在本计划作者的基线树里，`pkg/tui/chat_slash.go` 的 `ListMemoryFiles` 全量分页是预期状态，本计划不改它）
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树含 616 前置补丁与主树未提交的 Excerpt 修复——与本计划 4 个 In scope 文件零交集）

## Owner decisions

本计划不留二选一，以下 5 条逐字定死：

1. `pkg/turn/slash.go` 内置命令表里 `/memories` 的 `Description` 改为：

   ```
   view and manage memory files
   ```

   即那一行变成 `{Name: "memories", Description: "view and manage memory files", ...}`，其余字段（`AllowedSurfaces`/`SupportsInlineArgs`/`Visibility`/`SubagentView`）**一字不动**。风格依据：同表邻居都是小写短语无句号（`manage MCP servers: status, tools, authentication`、`run, add, create, improve, and toggle skills`、`browse and edit the installed configuration, section by section`）。

2. `pkg/tui/chat_slash.go` 的 `ChatSession.HandleMemoriesSlash` 无参数回复改为：

   ```
   Open the memory panel to view and manage memory files.
   ```

   （带句号；与上一条描述同义，与 `pkg/gateway/memories_api.go` 那句 `Open memory settings to configure memory use and generation.` 的句式平行。）

3. `ChatSession.HandleMemoriesSlash` 带参数回复：**不自造第三句 usage**，改为复用引擎唯一的无参命令拒绝句 `turn.InlineArgsRefusal("memories", args)`，实际输出逐字为：

   ```
   /memories does not accept inline arguments. Type just /memories.
   ```

   即"一条命令只有一种拒绝句"。不得再写 `memories: usage /memories`。

4. **不碰 `pkg/gateway/memories_api.go`**：它的 `Server.HandleMemoriesSlash` 是同名接口的 web 面实现，回复 `"Open memory settings to configure memory use and generation."`——web 面确有 settings 页，且该文件不在本计划 In scope（属 plan 620 的文件）。

5. 文案禁用词（本计划涉及的字符串里不得出现）：`configure memory use and generation`、`memory settings`、`switch memory on or off`、中点分隔符、任何内部字段/JSON/工具名、说教句。理由：`/memories` 命令**不打开任何设置页**，面板里也**没有记忆开关**（开关在 `features.memories` 配置项与 web settings 页，见 `pkg/tui/config_panel_schema.go` 与 plan 628）。

## Why this matters

用户在 TUI 里按 `/` 看到的 `/memories` 那句描述是 `configure memory use and generation`，而这条命令打开的是**记忆面板**：按 Project / Global 两个 scope 浏览记忆文件，可以新建笔记、编辑、清空内容、删除笔记、按范围重置（`Reset memory`）——没有"使用与生成"的配置页，面板里也没有开关。描述失实意味着用户按描述去找一个不存在的东西，而真正有的"看文件、改文件、清空"反而没说出来。

第二处：引擎路径上 `/memories` 的两句遗留回复同样是假的——无参数说 `Open memory settings to switch memory on or off.`（指向不存在的设置页，且把命令缩窄成"开关"）；带参数说 `memories: usage /memories`，这既是全仓第三套 usage 风格，又与引擎自己给无参命令的唯一拒绝句 `/memories does not accept inline arguments. Type just /memories.`（`pkg/turn/slash.go` 的 `InlineArgsRefusal`）互相矛盾。

修后：目录描述、目录消费者（`/` 目录、补全、`UnknownCommandReply`）、引擎回复三者说同一件事，`/memories` 只有一句拒绝句，用户看到什么就去哪做什么。

## Root cause and evidence

### 链路 A：触发 → 目录描述失实（F33 主症状）

1. **描述写死在命令表**：`pkg/turn/slash.go` 的 `var commands = []Command{...}` 中 `/memories` 一项（基线 `slash.go:96`）写着 `Description: "configure memory use and generation"`。这是该命令描述的唯一一份数据。
2. **这份数据就是用户看到的那句话**：`pkg/turn/executor.go` 的 `CommandCatalog`（基线 `executor.go:235` 起）把每个可见命令渲染成 `/name — description`，`/`（`pkg/tui/run.go:1540` 与 `executor.go:52` 的 bare-`/` 分支）与 `/help` 的目录输出都走它；补全走 `FilterWithOptions`/`VisibleWithOptions`（同文件 `pkg/turn/slash.go`）；打错命令名的建议走 `UnknownCommandReply`。**没有第二处**描述字体：`grep -rn 'configure memory use and generation' --include=*.go .` 只有 2 行命中——`pkg/turn/slash.go:96`（本计划改）与 `pkg/gateway/memories_api.go:219`（web 面回复，不在 scope）。
3. **真实入口是面板，不是设置页**：TUI 的 slash 分派器 `pkg/tui/run.go` 的 `dispatchStreamSlashCommand` 里 `case "memories":`（基线 `run.go:1591-1596`）在 `refuseDuringRun(...)` 之后调用 `cmds.handleMemories(state.sessionID)`（`pkg/tui/commands.go:2485`），后者调用 `selector.SelectMemoryLibrary(library)` 打开记忆库面板。面板具备的动作见 `pkg/tui/memory_panel.go`：scope 标签 `Project`/`Global`（基线 `:796`）、列表（无文件时 `No memory files yet`，`:803`）、`New note`/`Edit`/`Clear content`/`Delete note`（`:149-166`、`:234-291`）、`Reset memory`（`:1002-1029`）。面板里既无"generation"配置，也无记忆开关。
4. **症状复现**：在 TUI 打 `/`（或 `/help`）看到的那行是 `/memories — configure memory use and generation`；打 `/memories` 打开的是记忆文件面板。

### 链路 B：触发 → 执行器遗留回复（F33 第二症状）

1. **接口与两侧实现**：`pkg/turn/model.go:419` 声明 `HandleMemoriesSlash(ctx, sessionID, channel string, args []string) (reply string, handled bool)`；TUI 侧实现在 `pkg/tui/chat_slash.go:1418-1426`，由 `pkg/tui/chat_session.go:3185`（`slashContext` 里 `Memories: s`）接进 `turn.Context`；引擎侧 `pkg/turn/executor.go:1366-1372` 的 `execMemories` 原样把 handler 的 reply 当 `Result.Reply` 返回。
2. **可达性（实读结论）**：交互 TUI 的 `/memories` **到不了** `HandleMemoriesSlash`——分派器 `case "memories":` 在 `refuseDuringRun` 之后**无条件** `return true, ...`（`run.go:1591-1596`），所以分派器末尾的 `ExecuteSurfaceSlash` fallthrough（`run.go:1665`）与 `dispatchSurfaceContent` → `slashCommandResult`（`pkg/tui/chat_surface.go:267`）都轮不到它；带参数的行更早被 `turn.InlineArgsRefusal` 拒在 `run.go:1534`。因此 `HandleMemoriesSlash` 是一句**兜底遗留回复**：只有在 `/memories` 没经过 TUI 分派器而走 `turn.Execute` → `execMemories` 的 TUI 面 slash 路径上才会显示，而且 `len(args) > 0` 分支在引擎路径上永远不可达（`executor.go:83` 的 `InlineArgsRefusal` 先返回）。
3. **症状**：无参数返回 `Open memory settings to switch memory on or off.`（TUI 没有 "memory settings" 页，面板没有开关）；有参数返回 `memories: usage /memories`（与 `InlineArgsRefusal` 的句子 —— `pkg/turn/slash.go:247`，`fmt.Sprintf("/%s does not accept inline arguments. Type just /%s.", ...)` —— 互相矛盾）。
4. **为什么能长期漂移**：`pkg/tui/chat_slash_test.go` 里**没有任何 `/memories` 测试**（`grep -c 'ListMemoryFiles\|memories' pkg/tui/chat_slash_test.go` = `0`），`pkg/turn/slash_test.go` 里**没有任何 description 断言**（`grep -c 'configure memory use and generation' pkg/turn/slash_test.go` = `0`）——两句文案都没有断言钉住，所以它们在面板改造后没有被同步。

### 竞争解释（已排除）

- **"该指向 `/config` 的 memories 段"**：否。`/config` 是另一个命令（分派器 `case "config":` → `handleConfig`，本计划不动），它编辑的配置段在 `pkg/tui/config_panel_schema.go:288-293`（检索与保留参数）与 `features.memories`（`config_panel_schema.go:317`）；`/memories` 与这些没有调用关系。
- **"git 网关面也看这句话"**：否。web 面有独立实现 `pkg/gateway/memories_api.go:212-220`，它自己的回复与目录描述是另一条链（见 Owner decisions 4）。
- **"改描述会打破某个 golden"**：否。全仓（Go/TS/Vue/JSON/MD）里该字面只有 2 处命中（上面第 2 条）；命令目录没有快照测试，`pkg/turn/slash_test.go` 里只有名字层面的表测试。

## Current state

目标文件角色：`pkg/turn/slash.go` 是内置 slash 命令表与参数形状契约（`commands`、`InlineArgsRefusal`）；`pkg/tui/chat_slash.go` 是 `ChatSession` 的全部 slash 命令实现；两个 `*_test.go` 是它们的配对测试文件。以下都是作者在基线树实读的逐字摘录（行号为基线位置，仅作参考）。

**`pkg/turn/slash.go` — `/memories` 那一行（`var commands = []Command{` 内，上一行是 `context`，下一行是 `plan`）**：

```go
	{Name: "memories", Description: "configure memory use and generation", AllowedSurfaces: []Surface{SurfaceTUI}, SupportsInlineArgs: false, Visibility: VisibilityPublic, SubagentView: SubagentViewGlobal},
```

**`pkg/turn/slash.go` — 唯一的无参命令拒绝句（基线 `:239-248`）**，本计划复用、不修改：

```go
func InlineArgsRefusal(name string, args []string) (reply string, refuse bool) {
	if len(args) == 0 {
		return "", false
	}
	cmd, ok := Find(name)
	if !ok || cmd.SupportsInlineArgs {
		return "", false
	}
	return fmt.Sprintf("/%s does not accept inline arguments. Type just /%s.", cmd.Name, cmd.Name), true
}
```

**`pkg/tui/chat_slash.go` — 要改的整个函数（基线 `:1418-1426`）**：

```go
func (s *ChatSession) HandleMemoriesSlash(ctx context.Context, sessionID, channel string, args []string) (string, bool) {
	_ = ctx
	_ = sessionID
	_ = channel
	if len(args) > 0 {
		return "memories: usage /memories", true
	}
	return "Open memory settings to switch memory on or off.", true
}
```

**`pkg/tui/run.go` — 分派器拦截（只读参考，本计划不改，基线 `:1591-1596`）**：

```go
	case "memories":
		if refuseDuringRun(renderer, cmd, busy) {
			return true, false, ComposerSubmission{}, false
		}
		_ = cmds.handleMemories(state.sessionID)
		return true, false, ComposerSubmission{}, false
```

**`pkg/turn/executor.go` — 引擎侧原样转发（只读参考，本计划不改，基线 `:1366-1372`）**：

```go
func execMemories(ctx Context, toks []string) Result {
	if ctx.Memories == nil {
		return Result{Handled: true, Reply: "memories: unavailable"}
	}
	reply, handled := ctx.Memories.HandleMemoriesSlash(context.Background(), ctx.SessionID, ctx.Channel, toks[1:])
	return Result{Handled: handled, Reply: reply}
}
```

**`pkg/turn/slash_test.go` 末尾那个函数（Step 1 的 Find 锚点，基线 `:563-578`）**：

```go
// /processes is the terminal's processes panel (plan 520): offered on the TUI,
// never on the web chat, where the processes page is the panel itself.
func TestProcessesCommandIsTerminalOnly(t *testing.T) {
	listed := func(surface Surface) bool {
		for _, cmd := range VisibleWithOptions(surface, DiscoveryOptions{}) {
			if cmd.Name == "processes" {
				return true
			}
		}
		return false
	}
	if !listed(SurfaceTUI) {
		t.Fatal("the TUI does not offer /processes")
	}
	if listed(SurfaceWebChat) {
		t.Fatal("the web chat offers /processes; the processes page is its panel there")
	}
}
```

**`pkg/tui/chat_slash_test.go` 末尾那个函数（Step 1 的 Find 锚点，基线 `:1337-1358`，全文 1358 行）**：

```go
// A failed install still has to close its card: the running card is the same
// block, and leaving it unfinished would animate forever.
func TestInstallSkillPackageAsyncReportsFailure(t *testing.T) {
	home := t.TempDir()
	s := sessionEnv{Home: home}.session()
	done := make(chan SkillInstallDoneMsg, 1)
	s.PrependUINotify(func(msg any) {
		if finished, ok := msg.(SkillInstallDoneMsg); ok {
			select {
			case done <- finished:
			default:
			}
		}
	})
	s.InstallSkillPackageAsync(context.Background(), fileSourceRef(filepath.Join(home, "missing-repo")), "workspace")
	select {
	case finished := <-done:
		require.Error(t, finished.Err)
	case <-time.After(30 * time.Second):
		t.Fatal("failed install never reported completion")
	}
}
```

**测试用到的真实 helper / 约定（已实读）**：

- `sessionEnv{...}.session()`：`pkg/tui` 测试造真实 `*ChatSession` 的夹具（`pkg/tui/chat_slash_test.go:32` `sessionEnv{Home: t.TempDir()}.session()`、`:1063` `TestHandleSandboxSlashStatus` 用零值 `sessionEnv{}.session()`，本计划新测试照后者）。同族命名：`TestHandleMCPSlashRendersInventory`（`:351`）、`TestHandleSandboxSlashStatus`（`:1063`）→ 新测试名 `TestHandleMemoriesSlashReplyMatchesThePanel`。
- `pkg/tui/chat_slash_test.go` 已 import：`context`、`strings`、`testing`、`pkg/turn`、`github.com/stretchr/testify/require`（新测试只需这些，**不需要改 import 块**）。
- `pkg/turn/slash_test.go` 已 import：`context`、`reflect`、`slices`、`strings`、`testing`、`require`（新测试只用 `Find`/`CommandCatalog`/`DiscoveryOptions`/`SurfaceTUI`/`require`，**不需要改 import 块**）。
- `pkg/turn/slash_test.go` 现有描述相关测试：`TestArgumentHintsMatchParsers`（`SupportsInlineArgs` 与 `ArgumentHint` 必须互斥）、`TestNoArgCommandsRefuseAnyArgument`（无参命令带参必须是拒绝句；其 `bare` 分支只禁 `usage` 前缀/`: usage` 子串）、`TestEveryBuiltinCommandHasASubagentViewScope`（`want` 表里 `"memories": SubagentViewGlobal`）、`TestSubagentViewHidesConversationCommands`——**都不看 `Description` 文本**，本计划不改 `SupportsInlineArgs`/`SubagentView`，所以它们不受影响。
- 基线实跑计数（供 Step 0 对照，均在基线树上跑过）：`grep -c 'Name: "memories"' pkg/turn/slash.go` = `1`；`grep -c 'Description: "configure memory use and generation"' pkg/turn/slash.go` = `1`；`grep -rn 'configure memory use and generation' --include=*.go .` = `2` 行（`pkg/turn/slash.go:1`、`pkg/gateway/memories_api.go:1`）；`grep -c 'memories: usage /memories' pkg/tui/chat_slash.go` = `1`；`grep -c 'Open memory settings to switch memory on or off' pkg/tui/chat_slash.go` = `1`；`grep -c 'HandleMemoriesSlash' pkg/tui/chat_slash.go` = `1`；`grep -rn 'HandleMemoriesSlash' --include=*.go .` = `5` 行；`grep -c 'ListMemoryFiles\|memories' pkg/tui/chat_slash_test.go` = `0`；`grep -rn 'view and manage memory files' --include=*.go .` = `0`；两个新测试名全仓 `0` 命中；`grep -c 'case "memories":' pkg/tui/run.go` = `1`；`grep -c 'func execMemories' pkg/turn/executor.go` = `1`；`grep -c 'func (c \*commandController) handleMemories' pkg/tui/commands.go` = `1`。
- 项目约定：`gofmt` 干净；Conventional Commits；`git commit -s`（DCO）+ footer `Executed-by: <UI footer 模型显示名>@<effort>`；用户可见文案英文短句、不用中点分隔符、不暴露内部字段/JSON/工具名、不说教；本改动是纯字符串与一处函数体，**无平台分支**（macOS/Windows/Linux 输出一致）。

## Commands you will need

设 `WT` 为你的 worktree 根（例如 `.worktrees/plan-624`），`MAIN_CHECKOUT` 为主检出路径（**由派发方告知；命令里不要写死本机主检出的绝对路径**）。

```bash
# worktree 准备（只在缺件时做一次）：go:embed 要 pkg/gateway/dist；third_party 下取回件是 gitignored 软链。
# 本计划不碰前端，不需要 node_modules。
WT=$PWD
MAIN_CHECKOUT=<派发方告知的主检出路径>
cp -R "$MAIN_CHECKOUT/pkg/gateway/dist/." "$WT/pkg/gateway/dist/"     # 缺它 ./pkg/architecture 的 TestWebBuildLoadsNoExternalAsset 会红
for n in libtokenizers pdfium; do [ -e "$WT/third_party/$n" ] || ln -sfn "$MAIN_CHECKOUT/third_party/$n" "$WT/third_party/$n"; done

# 所有 go 命令的环境前缀（在 worktree 根执行）
export PKG_CONFIG_PATH="$WT/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export FOREBRAIN_HOME="$(mktemp -d)"
```

**`-run` 正则统一放这里（表格里只引用变量，禁止把裸 `|` 写进表格）**：

```bash
R_TURN_FOCUS='^TestMemoriesCommandDescriptionMatchesItsPanel$'
R_TUI_FOCUS='^TestHandleMemoriesSlashReplyMatchesThePanel$'
R_TUI_REG='^TestMemoriesPanel|^TestChatSession'
```

| Purpose | Command | Expected on success |
| --- | --- | --- |
| 格式 | `gofmt -l pkg/turn/slash.go pkg/turn/slash_test.go pkg/tui/chat_slash.go pkg/tui/chat_slash_test.go` | 无输出（exit 0） |
| 静态检查 | `go vet -tags fts5 ./pkg/turn ./pkg/tui` | 无输出（exit 0） |
| 新增测试（turn，钉目录描述） | `go test -tags fts5 ./pkg/turn -run "$R_TURN_FOCUS" -count=1 -v > /tmp/p624-turn.log 2>&1; echo exit=$?; grep -c '^--- PASS:' /tmp/p624-turn.log; grep -c 'no tests to run' /tmp/p624-turn.log; grep -c '^--- FAIL' /tmp/p624-turn.log` | `exit=0`，`1` 个 `--- PASS:`，`0` 个 `no tests to run`，`0` 个 `--- FAIL` |
| 新增测试（tui，钉两句回复） | `go test -tags fts5 ./pkg/tui -run "$R_TUI_FOCUS" -count=1 -v > /tmp/p624-tui.log 2>&1; echo exit=$?; grep -c '^--- PASS:' /tmp/p624-tui.log; grep -c 'no tests to run' /tmp/p624-tui.log; grep -c '^--- FAIL' /tmp/p624-tui.log` | `exit=0`，`1` 个 `--- PASS:`，`0` 个 `no tests to run`，`0` 个 `--- FAIL` |
| 回归：turn 全包 | `go test -tags fts5 ./pkg/turn -count=1 -v > /tmp/p624-turn-full.log 2>&1; echo exit=$?; grep -c '^--- PASS:' /tmp/p624-turn-full.log; grep -c '^--- FAIL' /tmp/p624-turn-full.log` | `exit=0`，`491` 个 `--- PASS:`，`0` 个 `--- FAIL` |
| 回归：tui 面板与会话 | `go test -tags fts5 ./pkg/tui -run "$R_TUI_REG" -count=1 -v > /tmp/p624-tui-reg.log 2>&1; echo exit=$?; grep -c '^--- PASS:' /tmp/p624-tui-reg.log; grep -c '^--- FAIL' /tmp/p624-tui-reg.log; grep -c 'no tests to run' /tmp/p624-tui-reg.log` | `exit=0`，`33` 个 `--- PASS:`，`0` 个 `--- FAIL`，`0` 个 `no tests to run` |
| 架构门禁 | `go test -tags fts5 ./pkg/architecture -count=1 -v > /tmp/p624-arch.log 2>&1; echo exit=$?; grep -c '^--- PASS:' /tmp/p624-arch.log; grep -c '^--- FAIL' /tmp/p624-arch.log` | `exit=0`，`53` 个 `--- PASS:`，`0` 个 `--- FAIL` |

**Step 0 的 grep 计数命令**（在 worktree 根执行，逐条核对 `## Current state` 的基线计数）：

```bash
grep -c 'Name: "memories"' pkg/turn/slash.go                       # 1
grep -c 'Description: "configure memory use and generation"' pkg/turn/slash.go   # 1
grep -rn 'configure memory use and generation' --include=*.go . | wc -l          # 2（slash.go + gateway/memories_api.go）
grep -c 'memories: usage /memories' pkg/tui/chat_slash.go          # 1
grep -c 'Open memory settings to switch memory on or off' pkg/tui/chat_slash.go # 1
grep -c 'HandleMemoriesSlash' pkg/tui/chat_slash.go                # 1
grep -rn 'HandleMemoriesSlash' --include=*.go . | wc -l            # 5
grep -c 'ListMemoryFiles\|memories' pkg/tui/chat_slash_test.go     # 0
grep -rn 'view and manage memory files' --include=*.go . | wc -l   # 0
grep -rln 'TestMemoriesCommandDescriptionMatchesItsPanel\|TestHandleMemoriesSlashReplyMatchesThePanel' . | wc -l  # 0
grep -c 'case "memories":' pkg/tui/run.go                          # 1
grep -c 'func execMemories' pkg/turn/executor.go                   # 1
grep -c 'func (c \*commandController) handleMemories' pkg/tui/commands.go        # 1
```

## Scope

**In scope**（只许修改这 4 个文件）：

- `pkg/turn/slash.go`
- `pkg/turn/slash_test.go`
- `pkg/tui/chat_slash.go`
- `pkg/tui/chat_slash_test.go`

**Out of scope**（不要碰）：

- `plans/README.md` 与本计划文件（由 reviewer 维护）
- `pkg/gateway/memories_api.go`（web 面的同名实现；属 plan 620）
- `pkg/tui/memory_panel.go`（`/memories` 面板本体；属 plan 616/623）
- `pkg/tui/recall_panel.go`（属 plan 625/629）
- `pkg/tui/run.go`、`pkg/tui/render.go`、`pkg/tui/reducer.go`、`pkg/tui/commands.go`（含 `/memories` 的分派器与 mode/preset 相关代码；属 plan 617/625/629）
- `pkg/turn/executor.go`、`pkg/turn/model.go`（接口与 `execMemories` 原样转发，本计划不改签名）
- `pkg/tui/chat_slash.go` 里 616 建立的语义：`ListMemoryFiles`/`listAllMemoryFiles`/`readMemoryFile` 等的取数与收窄，**一个字都不要动**
- `frontend/**`、`editors/**`（plan 621/622/628）
- `pkg/memory/**`、`pkg/state/**`、`pkg/architecture/testdata/sqlite_sql_snapshot.json`（本计划不写库、不改 SQL）

## Git workflow

在派发方提供的 worktree（形如 `.worktrees/plan-624`）内工作，不要自己创建 worktree。按逻辑单元提交（Conventional Commits），例如：

```
fix(tui): align the /memories catalogue entry with the panel it opens

The catalogue said "configure memory use and generation" and the engine's
fallback reply pointed at memory settings that do not exist; /memories opens
the memory panel, where memory files are viewed and managed.

Executed-by: <你的 UI footer 模型显示名>@<effort>
```

提交用 `git commit -s`（DCO）并带 footer `Executed-by: <UI footer 模型显示名>@<effort>`（必须能通过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。**永不 push、永不 merge 到用户分支**。若派发简报要求留工作区不提交，则按简报执行。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

1. 漂移：
   ```bash
   git status --porcelain -- pkg/turn/slash.go pkg/turn/slash_test.go pkg/tui/chat_slash.go pkg/tui/chat_slash_test.go
   ```
   预期：**无输出**（这 4 个文件在本计划开始前没有未提交改动）。
2. 逐条跑 `## Commands you will need` 末尾的 grep 计数命令，与每条后面的期望数字逐一对照（`1/1/2/1/1/1/5/0/0/0/1/1/1`）。
3. 把 `## Current state` 里 6 段摘录与工作区对应文件逐字对照（只看内容，行号可变）。`Depends on` 的 616 已合入（`pkg/tui/chat_slash.go` 里 `listAllMemoryFiles` 存在）属预期。

**Verify**: 第 1 步无输出；第 2 步 13 个计数与期望一致；第 3 步 6 段摘录逐字一致。任一不符 → `STOP 1`（前置缺失 → `STOP 2`）。

**派发前提（必须写进派发 checklist）**：执行 worktree 的起点必须已含 616 的改动（`grep -c 'func listAllMemoryFiles' pkg/tui/chat_slash.go` = `1`）——当前 dev tip（`d8c3e842`）尚未含 616（该计数为 `0`，616 改动只存在于基线树 `for-624`）；派发方须先叠加 616 的 3 个文件（`pkg/tui/memory_panel.go`/`memory_panel_test.go`/`chat_slash.go` 或其已合入提交）再派发，否则本步会按 `STOP 2` 停下（属派发前置缺失，不是执行器错误）。

### Step 1: 新增回归测试并先红（此步不改生产代码）

本步只有两个**测试**补丁块。**本步结束后累计补丁块数 = 2（K_red = 2）**；用 `python3 /tmp/memory-plans-gen/replay.py --plan plans/624-tui-memories-slash-copy-align.md --tree <你的/tmp 副本树> --upto-block 2` 回放到 2 块时，测试必须失败在断言上（不是编译失败、不是 `no tests to run`）。

**块 1 —— 在 `pkg/turn/slash_test.go` 末尾追加 `/memories` 目录描述的断言**：

<!-- EDIT pkg/turn/slash_test.go -->
Find:
```go
	if listed(SurfaceWebChat) {
		t.Fatal("the web chat offers /processes; the processes page is its panel there")
	}
}
```
Replace:
```go
	if listed(SurfaceWebChat) {
		t.Fatal("the web chat offers /processes; the processes page is its panel there")
	}
}

// /memories opens the terminal's memory panel, where memory files are viewed
// and managed, so its entry says that instead of naming a configuration screen
// the command never opens.
func TestMemoriesCommandDescriptionMatchesItsPanel(t *testing.T) {
	cmd, ok := Find("memories")
	require.True(t, ok, "/memories must be a builtin command")
	require.Equal(t, "view and manage memory files", cmd.Description)
	require.False(t, cmd.SupportsInlineArgs, "/memories opens a panel and takes no inline arguments")
	require.Equal(t, []Surface{SurfaceTUI}, cmd.AllowedSurfaces)
	require.Contains(t, CommandCatalog(SurfaceTUI, DiscoveryOptions{}), "/memories — view and manage memory files")
}
```

**块 2 —— 在 `pkg/tui/chat_slash_test.go` 末尾追加 `HandleMemoriesSlash` 两句回复的断言**：

<!-- EDIT pkg/tui/chat_slash_test.go -->
Find:
```go
	case <-time.After(30 * time.Second):
		t.Fatal("failed install never reported completion")
	}
}
```
Replace:
```go
	case <-time.After(30 * time.Second):
		t.Fatal("failed install never reported completion")
	}
}

// /memories opens the memory panel, where memory files are viewed and managed.
// The engine's own answer to the line — the one the terminal never shows,
// because its dispatcher opens the panel first — has to say the same thing,
// and an argument gets the refusal every no-argument command is given.
func TestHandleMemoriesSlashReplyMatchesThePanel(t *testing.T) {
	s := sessionEnv{}.session()
	reply, handled := s.HandleMemoriesSlash(context.Background(), "s1", "tui", nil)
	require.True(t, handled)
	require.Equal(t, "Open the memory panel to view and manage memory files.", reply)

	reply, handled = s.HandleMemoriesSlash(context.Background(), "s1", "tui", []string{"an-arg"})
	require.True(t, handled)
	require.Equal(t, "/memories does not accept inline arguments. Type just /memories.", reply)
}
```

**Verify**（此步必须**红**，且红在断言上）：

```bash
go test -tags fts5 ./pkg/turn -run "$R_TURN_FOCUS" -count=1 -v > /tmp/p624-turn-red.log 2>&1; echo exit=$?
# 预期：exit 非 0；日志里有
#   --- FAIL: TestMemoriesCommandDescriptionMatchesItsPanel
#   expected: "view and manage memory files"
#   actual  : "configure memory use and generation"
go test -tags fts5 ./pkg/tui -run "$R_TUI_FOCUS" -count=1 -v > /tmp/p624-tui-red.log 2>&1; echo exit=$?
# 预期：exit 非 0；日志里有
#   --- FAIL: TestHandleMemoriesSlashReplyMatchesThePanel
#   expected: "Open the memory panel to view and manage memory files."
#   actual  : "Open memory settings to switch memory on or off."
grep -c 'no tests to run' /tmp/p624-turn-red.log /tmp/p624-tui-red.log   # 两个文件都是 0
```
两个包都必须编译成功（没有 `build failed` / `undefined:`）并且真的跑到测试（`no tests to run` 为 0）。若看到编译错误 → 你改坏了块 1/块 2 的文本（补丁文本/锚点不符），按 `STOP 1` 停下并附完整输出。

### Step 2: 改 `pkg/turn/slash.go` 的目录描述（块 3）

只改一个字符串；同一行其余字段一字不动。

<!-- EDIT pkg/turn/slash.go -->
Find:
```go
	{Name: "memories", Description: "configure memory use and generation", AllowedSurfaces: []Surface{SurfaceTUI}, SupportsInlineArgs: false, Visibility: VisibilityPublic, SubagentView: SubagentViewGlobal},
```
Replace:
```go
	{Name: "memories", Description: "view and manage memory files", AllowedSurfaces: []Surface{SurfaceTUI}, SupportsInlineArgs: false, Visibility: VisibilityPublic, SubagentView: SubagentViewGlobal},
```

**Verify**:

```bash
gofmt -l pkg/turn/slash.go pkg/turn/slash_test.go            # 无输出
grep -c 'Description: "view and manage memory files"' pkg/turn/slash.go   # 1
go test -tags fts5 ./pkg/turn -run "$R_TURN_FOCUS" -count=1 -v > /tmp/p624-turn.log 2>&1; echo exit=$?
grep -c '^--- PASS:' /tmp/p624-turn.log      # 1
grep -c 'no tests to run' /tmp/p624-turn.log # 0
go test -tags fts5 ./pkg/turn -count=1 -v > /tmp/p624-turn-full.log 2>&1; echo exit=$?
grep -c '^--- PASS:' /tmp/p624-turn-full.log # 491
grep -c '^--- FAIL' /tmp/p624-turn-full.log  # 0
```

### Step 3: 改 `pkg/tui/chat_slash.go` 的 `HandleMemoriesSlash` 回复（块 4）

无参数回复改为定稿句；带参数分支改为复用 `turn.InlineArgsRefusal`（`chat_slash.go` 已经 import 了 `pkg/turn`，不改 import）。**本步结束后累计补丁块数 = 4（K_total = 4）**。

<!-- EDIT pkg/tui/chat_slash.go -->
Find:
```go
func (s *ChatSession) HandleMemoriesSlash(ctx context.Context, sessionID, channel string, args []string) (string, bool) {
	_ = ctx
	_ = sessionID
	_ = channel
	if len(args) > 0 {
		return "memories: usage /memories", true
	}
	return "Open memory settings to switch memory on or off.", true
}
```
Replace:
```go
// HandleMemoriesSlash answers /memories where the terminal's own dispatcher did
// not already open the memory panel. The command takes no inline arguments, so
// an argument gets the one sentence every no-argument command is refused with.
func (s *ChatSession) HandleMemoriesSlash(ctx context.Context, sessionID, channel string, args []string) (string, bool) {
	_ = ctx
	_ = sessionID
	_ = channel
	if reply, refuse := turn.InlineArgsRefusal("memories", args); refuse {
		return reply, true
	}
	return "Open the memory panel to view and manage memory files.", true
}
```

**Verify**:

```bash
gofmt -l pkg/tui/chat_slash.go pkg/tui/chat_slash_test.go     # 无输出
go vet -tags fts5 ./pkg/turn ./pkg/tui                        # 无输出
grep -c 'memories: usage /memories' pkg/tui/chat_slash.go    # 0
grep -c 'Open memory settings to switch memory on or off' pkg/tui/chat_slash.go   # 0
go test -tags fts5 ./pkg/tui -run "$R_TUI_FOCUS" -count=1 -v > /tmp/p624-tui.log 2>&1; echo exit=$?
grep -c '^--- PASS:' /tmp/p624-tui.log      # 1
grep -c 'no tests to run' /tmp/p624-tui.log # 0
go test -tags fts5 ./pkg/tui -run "$R_TUI_REG" -count=1 -v > /tmp/p624-tui-reg.log 2>&1; echo exit=$?
grep -c '^--- PASS:' /tmp/p624-tui-reg.log      # 33
grep -c '^--- FAIL' /tmp/p624-tui-reg.log       # 0
grep -c 'no tests to run' /tmp/p624-tui-reg.log # 0
go test -tags fts5 ./pkg/architecture -count=1 -v > /tmp/p624-arch.log 2>&1; echo exit=$?
grep -c '^--- PASS:' /tmp/p624-arch.log      # 53
grep -c '^--- FAIL' /tmp/p624-arch.log       # 0
```

### Step 4: 收尾核对（不改代码）

```bash
git status --porcelain -- pkg/turn/slash.go pkg/turn/slash_test.go pkg/tui/chat_slash.go pkg/tui/chat_slash_test.go
git diff --stat -- pkg/turn/slash.go pkg/turn/slash_test.go pkg/tui/chat_slash.go pkg/tui/chat_slash_test.go
grep -rn 'configure memory use and generation' --include=*.go . | wc -l   # 1（只剩 pkg/gateway/memories_api.go，属 plan 620）
grep -c 'memories: usage /memories' pkg/gateway/memories_api.go           # 1（gateway 面未改，预期）
```

**Verify**: 只这 4 个文件被改（`git diff --name-only -- <这 4 个文件>` 恰 4 行，且 `git status --porcelain` 无任何其他路径）；上面两个 grep 计数为 `1` 和 `1`。

## Test plan

| 测试 | 覆盖 |
| --- | --- |
| `TestMemoriesCommandDescriptionMatchesItsPanel`（`pkg/turn/slash_test.go`，新） | 缺陷回归 + 契约：`Find("memories")` 存在且 `Description` 逐字等于 `view and manage memory files`；`SupportsInlineArgs` 仍为 `false`、`AllowedSurfaces` 仍是 `[SurfaceTUI]`（描述变更不得顺手改契约）；目录输出 `CommandCatalog(SurfaceTUI, DiscoveryOptions{})` 真的渲染成 `/memories — view and manage memory files`（证明描述不是躺在表里没人用）。修复前该测试红在 `expected: "view and manage memory files" / actual: "configure memory use and generation"`。 |
| `TestHandleMemoriesSlashReplyMatchesThePanel`（`pkg/tui/chat_slash_test.go`，新） | 缺陷回归 + 边界：无参数调 `HandleMemoriesSlash(ctx,"s1","tui",nil)` 返回 `handled=true` 且逐字 `Open the memory panel to view and manage memory files.`；带一个参数调返回 `handled=true` 且逐字 `/memories does not accept inline arguments. Type just /memories.`（即引擎唯一的拒绝句，不再是 `memories: usage /memories`）。修复前第一个断言红在 `expected: "Open the memory panel to view and manage memory files." / actual: "Open memory settings to switch memory on or off."`，第二个断言红在 `expected: "/memories does not accept inline arguments. Type just /memories." / actual: "memories: usage /memories"`。 |

- 参照的现有测试模式：`pkg/turn/slash_test.go` 的 `TestProcessesCommandIsTerminalOnly`（命令表断言用 `Find`/`VisibleWithOptions` + `require`）与 `TestUnknownCommandSuggestionsAndBareSlashCatalog`（`CommandCatalog` 输出格式 `/name — description`）；`pkg/tui/chat_slash_test.go` 的 `TestHandleMCPSlashRendersInventory`、`TestHandleSandboxSlashStatus`（`sessionEnv{}.session()` + `require.True(t, handled)` + 逐字断言）。
- 回归包与预期：`./pkg/turn` 全包（491 PASS / 0 FAIL，含 `TestNoArgCommandsRefuseAnyArgument`、`TestArgumentHintsMatchParsers`、`TestEveryBuiltinCommandHasASubagentViewScope`、`TestSubagentViewHidesConversationCommands`）；`./pkg/tui` 的 `^TestMemoriesPanel|^TestChatSession`（33 PASS / 0 FAIL）；`./pkg/architecture`（53 PASS / 0 FAIL）。
- 未纳入的边界（如实声明）：`./pkg/tui` 全包（约 4 分钟，超出本计划必要回归范围；本计划只改一个 handler 的两句返回文案，被选中的 33 个用例是它在包内最相关的邻居）；`./pkg/gateway` 全包（本计划不碰该包，`grep` 只用来确认 gateway 面的旧文案未被误改）。

## Done criteria

- [ ] 改动恰为这 4 个 In scope 文件：提交前 `git diff --name-only -- pkg/turn/slash.go pkg/turn/slash_test.go pkg/tui/chat_slash.go pkg/tui/chat_slash_test.go | grep -c ''` = `4`（若已提交，用 `git show --name-only --format= HEAD | sort` 核对恰为这 4 条路径）；本计划不产生 In scope 之外的任何新增/未跟踪文件（允许 616 的 3 个前置文件以未提交/已提交形态存在，不计入本计划的越界）。
- [ ] `grep -c 'Description: "view and manage memory files"' pkg/turn/slash.go` = `1`，且 `grep -c 'configure memory use and generation' pkg/turn/slash.go` = `0`。
- [ ] `grep -c 'Open the memory panel to view and manage memory files.' pkg/tui/chat_slash.go` = `1`，且 `grep -c 'Open memory settings to switch memory on or off' pkg/tui/chat_slash.go` = `0`，`grep -c 'memories: usage /memories' pkg/tui/chat_slash.go` = `0`。
- [ ] `grep -c 'turn.InlineArgsRefusal("memories", args)' pkg/tui/chat_slash.go` = `1`。
- [ ] `gofmt -l pkg/turn/slash.go pkg/turn/slash_test.go pkg/tui/chat_slash.go pkg/tui/chat_slash_test.go` 无输出。
- [ ] `go vet -tags fts5 ./pkg/turn ./pkg/tui` 无输出、exit 0。
- [ ] `go test -tags fts5 ./pkg/turn -run "$R_TURN_FOCUS" -count=1 -v`：exit 0，`grep -c '^--- PASS:'` = `1`，`grep -c 'no tests to run'` = `0`。
- [ ] `go test -tags fts5 ./pkg/tui -run "$R_TUI_FOCUS" -count=1 -v`：exit 0，`grep -c '^--- PASS:'` = `1`，`grep -c 'no tests to run'` = `0`。
- [ ] `go test -tags fts5 ./pkg/turn -count=1 -v`：exit 0，`grep -c '^--- PASS:'` = `491`，`grep -c '^--- FAIL'` = `0`。
- [ ] `go test -tags fts5 ./pkg/tui -run "$R_TUI_REG" -count=1 -v`：exit 0，`grep -c '^--- PASS:'` = `33`，`grep -c '^--- FAIL'` = `0`，`grep -c 'no tests to run'` = `0`。
- [ ] `go test -tags fts5 ./pkg/architecture -count=1 -v`：exit 0，`grep -c '^--- PASS:'` = `53`，`grep -c '^--- FAIL'` = `0`。
- [ ] 只提交这 4 个文件（`git show --name-only --format= HEAD` 恰为这 4 条路径），提交信息为 Conventional Commits 且带 `-s` 与 `Executed-by:` footer。

## STOP conditions

1. Step 0 的内容锚点与 `## Current state` 对不上（`HandleMemoriesSlash` 六行、`memories` 那一行、两份测试文件末尾函数、`InlineArgsRefusal` 函数体——内容不同，不是行号移动）。
2. `Depends on` 的 616 契约符号缺失（`pkg/tui/chat_slash.go` 里找不到 `listAllMemoryFiles` / `ListMemoryFiles`），或 `pkg/turn/slash.go` 里找不到 `InlineArgsRefusal`。
3. 要达成契约必须改 `## Scope` 之外的文件（例如要动 `pkg/gateway/memories_api.go`、`pkg/tui/run.go`、`pkg/tui/commands.go`、`pkg/tui/memory_panel.go` 或 `pkg/turn/executor.go`）。
4. 架构门禁（`./pkg/architecture` 的 `fanOutBudgets`、分层、文件名、SQL 快照）报出与本次改动相关的失败，或需要新增状态库列/表/迁移才能继续。
5. 同一条 Verify 修一次后第二次仍失败（附两次完整输出）。
6. 回归失败落在非本计划改动的 peer 文件/测试上（原样上报，不修、不回退、不绕过）。
7. 发现 `## Owner decisions` 的定稿文案与仓库里某个既有断言/快照冲突（例如别的测试断言了旧文案），需要改别人的测试才能通过。

## Maintenance notes

- **文案与真实行为的一致性**：这次修的是"描述说的不是命令做的"。以后 `/memories` 面板加减能力（plan 616/623 正在改面板本体），`Description`（`pkg/turn/slash.go` 的 `commands` 表）与 `HandleMemoriesSlash` 的无参数句是同一件事的两种投影，两处都要跟着改；两个新测试就是这两处的钉子。若描述将来需要更长，注意 `CommandCatalog` 的渲染宽度（`/memories — <desc>` 一行）。
- **延迟 / 资源 / 并发**：零成本改动——一次字符串比较与一次 `turn.InlineArgsRefusal`（一次 `Find`，纯内存查表）；不新增 I/O、不新增 goroutine、不碰锁、不新增 SQL。无超时/取消语义变化。
- **健壮性**：`HandleMemoriesSlash` 不读写任何状态；`args` 为空走无参句、非空走拒绝句；`nil` 与非 `nil` 空切片都落无参分支（`InlineArgsRefusal` 只在 `len(args) == 0` 时返回 `false`）。
- **跨平台**：纯字符串，macOS / Windows / Linux 输出逐字一致；无路径分隔符、无 `$TMPDIR` 差异。
- **与兄弟计划的边界**：616/623 改 `pkg/tui/memory_panel.go` 与 `pkg/tui/chat_slash.go` 的取数函数（本计划不动这些函数，只在同一文件里替换 `HandleMemoriesSlash` 的函数体，块 4 的 Find 只锚定该函数本身，与 616 的改点不相邻）；617/625/629 改 `pkg/tui/render.go`、`pkg/tui/run.go`、`pkg/tui/recall_panel.go`、`pkg/tui/reducer.go`（本计划不碰）；620 改 `pkg/gateway/memories_api.go`（web 面那句 `Open memory settings to configure memory use and generation.` 仍留在那里，属 620 的范围）；628 改 web 端记忆开关与文案（TUI 面板里没有开关，是 628 的对照事实）。
- **刻意延后**：`pkg/gateway/memories_api.go` 的 `memories: usage /memories` 与 `Open memory settings to configure memory use and generation.` 没有一并收敛到 `turn.InlineArgsRefusal` / 面板语义——它不是本计划的 In scope，且 web 面那句指向的设置页在 web 端确实存在，是否统一留给 620 或后续判断。
- **回滚方式**：单一提交，`git revert <commit>` 即回到旧文案与旧分支（无状态、无迁移、无兼容层）。

## 评审记录

### 起草 dry-run 自验（作者实跑）

- **基线树**：作者各自建了两棵隔离树（同源 `python3 /tmp/memory-plans-gen/mktree.py <树> --from-tree /private/tmp/memory-plans-gen/base/for-624 --go`，`for-624` = `w1-src` + 616 最终 19 块）：红态 `/private/tmp/p624-replay`、绿态与 mutation `/private/tmp/p624-green`。Go 环境：`PKG_CONFIG_PATH="$TREE/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`、`CGO_ENABLED=1`、`FOREBRAIN_HOME="$TREE/.home"`、`GOTMPDIR="$TREE/.gotmp"`、默认共享 `GOCACHE`。**两棵树跑完即删**，不留任何临时树。
- **回放命令**：`python3 /tmp/memory-plans-gen/replay.py --plan <本计划绝对路径> --tree <树> --list-blocks` → 4 块，顺序 `pkg/turn/slash_test.go`（测试）、`pkg/tui/chat_slash_test.go`（测试）、`pkg/turn/slash.go`、`pkg/tui/chat_slash.go`；`K_red = 2`、`K_total = 4`。回放输出 `OK 624-tui-memories-slash-copy-align.md: edits=4 new_files=0`（红态那次是 `edits=2`）。
- **红态验证**（`--upto-block 2` 回放到测试步后跑测试）：
  - `TestMemoriesCommandDescriptionMatchesItsPanel`：`--- FAIL: TestMemoriesCommandDescriptionMatchesItsPanel`，断言原文 `expected: "view and manage memory files"` / `actual  : "configure memory use and generation"`（`Error Trace: <树>/pkg/turn/slash_test.go:586`，`Error: Not equal:`）。
  - `TestHandleMemoriesSlashReplyMatchesThePanel`：`--- FAIL: TestHandleMemoriesSlashReplyMatchesThePanel`，断言原文 `expected: "Open the memory panel to view and manage memory files."` / `actual  : "Open memory settings to switch memory on or off."`。
  - 两包都编译通过、都真跑到测试（`grep -c 'no tests to run'` = 0），不是 `build failed`。
  - 同时确认基线计数：`./pkg/turn` 全包在红态是 490 PASS / 1 FAIL（绿态变 491 PASS / 0 FAIL，新增 1 条通过）。
- **绿态验证**（全量回放 4 块后）：
  - `go test -tags fts5 ./pkg/turn -run '^TestMemoriesCommandDescriptionMatchesItsPanel$' -count=1 -v` → `--- PASS: TestMemoriesCommandDescriptionMatchesItsPanel (0.01s)`，`--- PASS:` 计数 1，`ok pkg/turn`。
  - `go test -tags fts5 ./pkg/tui -run '^TestHandleMemoriesSlashReplyMatchesThePanel$' -count=1 -v` → `--- PASS: TestHandleMemoriesSlashReplyMatchesThePanel (0.01s)`，`--- PASS:` 计数 1，`ok pkg/tui`。
  - 回归：`./pkg/turn` 全包 `-v` → 491 PASS / 0 FAIL；`./pkg/tui -run '^TestMemoriesPanel|^TestChatSession' -v` → 33 PASS / 0 FAIL；`./pkg/architecture -v` → 53 PASS / 0 FAIL。
  - `gofmt -l`（4 个文件）无输出；`go vet -tags fts5 ./pkg/turn ./pkg/tui` 无输出。
- **mutation 反证（三组，均在 `/tmp` 副本上改一处、复跑、再恢复）**：
  1. 把 `pkg/turn/slash.go` 的 `Description` 改回 `configure memory use and generation` → `TestMemoriesCommandDescriptionMatchesItsPanel` 变红：
     `Not equal: expected: "view and manage memory files" actual: "configure memory use and generation"`。
  2. 把 `pkg/tui/chat_slash.go` 的无参数回复改回 `Open memory settings to switch memory on or off.` → `TestHandleMemoriesSlashReplyMatchesThePanel` 变红：
     `Not equal: expected: "Open the memory panel to view and manage memory files." actual: "Open memory settings to switch memory on or off."`。
  3. 把带参数分支改回 `if len(args) > 0 { return "memories: usage /memories", true }`（无参数句保持定稿）→ 同一条测试在**第二个**断言变红：
     `Not equal: expected: "/memories does not accept inline arguments. Type just /memories." actual: "memories: usage /memories"`。
  三组都证明新断言真的钉住了它声称钉住的那一句，而不是碰巧通过。
- **测试片段三问自检**：
  1. helper 签名实读：`sessionEnv{}.session()`（`pkg/tui/chat_slash_test.go:1063` 已在用同型）返回真实 `*ChatSession`，本测试只在它上面调 `HandleMemoriesSlash`；`Find`/`CommandCatalog`/`DiscoveryOptions`/`SurfaceTUI` 均为 `pkg/turn` 包内符号，`require` 两个文件都已 import，无需改 import 块。
  2. fake / 触发前置：不用 fake；测试直接调 handler 与命令表，没有需要预置的状态、数据库或配置（`sessionEnv{}` 零值即可，实跑通过）。
  3. mount/stub 默认值不顶掉被测对象：没有 stub/mount；断言是逐字字符串比较，无默认值可覆盖。
- **未跑项及原因**：`go test ./...` 全仓全量（超范围、耗时，由主控统一跑）；`./pkg/tui` 全包（约 4 分钟，本计划只改一个 handler 的两句返回文案，已跑该文件最相关的 33 个用例，且全包只需在合并后补跑）；`./pkg/gateway` 全包（本计划不碰该包）；Windows / Linux 真机（改动为纯字符串比较，无平台分支，macOS arm64 实跑）；真实终端里敲 `/memories` 看目录与面板（目录文本由 `CommandCatalog` 的单测钉住，面板行为由 616 的测试覆盖）。

（后续冷读评审记录由 reviewer/advisor 追加）

### 第 1 轮独立冷读评审（VERDICT: APPROVE）

- **独立评审员（未参与起草）**：`VERDICT: APPROVE`，无 BLOCKER/MAJOR。实跑：4 块（1–2 测试在前 K_red=2、3–4 生产，K_total=4）目标 ⊆ 4 In scope；红 `--upto-block 2` 两包各 1 FAIL（`TestMemoriesCommandDescriptionMatchesItsPanel`：expected `view and manage memory files` / actual `configure memory use and generation`，`slash_test.go:586`；`TestHandleMemoriesSlashReplyMatchesThePanel`：expected `Open the memory panel to view and manage memory files.` / actual `Open memory settings to switch memory on or off.`，`chat_slash_test.go:1368`），均编译通过、no tests 0；`./pkg/turn` 全包红 490 PASS / 1 FAIL；绿全量 4 块：焦点 1+1 PASS、`./pkg/turn` 491 PASS、`./pkg/tui -run '^TestMemoriesPanel|^TestChatSession'` 33 PASS、`./pkg/architecture` 53 PASS、`gofmt` 空、`go vet` exit 0。
- **文案与可达性**：`InlineArgsRefusal`（`slash.go:239-248`）确为 `/memories does not accept inline arguments. Type just /memories.`（全仓唯一拒绝句）；`memory_panel.go` 能力（scope/New note/Edit/Clear/Delete/Reset）与 `view and manage memory files` 相符；旧 `configure memory use and generation` 全仓仅剩 `pkg/gateway/memories_api.go:219`（属 620）、`memories: usage /memories` 仅剩 gateway（未误改）；`HandleMemoriesSlash` 调用链核实为遗留兜底（TUI 交互走 `run.go` `handleMemories`→面板；`run.go:1534`/`executor.go:83` 先拒参），改法未新增防御分支、未删接口。
- **mutation**：A 描述改回旧串 → turn 焦点 1 FAIL；B 无参句改回旧串 → tui 焦点 1 FAIL；C 带参分支改回旧串 → 第二断言 FAIL。Step 0 13 计数全中；Done grep 全中；3 条 `-run in table` warning 核实为启发式误报（表格里只写 `$R_*` 变量，正则定义在围栏代码块）。
- **评审新增 MINOR（CR624-01/02/03，文档级，已全部修净）**：① CR624-01 Done 第 1 条改路径限定 diff（`git diff --name-only -- <4 文件> | grep -c ''` = 4 / 提交后 `git show --name-only --format= HEAD | sort` 核对）并明示允许 616 前置文件存在于树中；② CR624-02 Step 1 首次编译错误引用由 `STOP 5` 改指 `STOP 1`（与 STOP 5「修一次后第二次仍失败」语义对齐）；③ CR624-03 Step 0 增「派发前提」段：worktree 起点须已含 616（`listAllMemoryFiles`=1），当前 dev tip `d8c3e842` 尚无 616（计数 0），派发方须先叠加 616 再派，否则命中 `STOP 2`。
- **评审轮次**：full round = 1（首次冷读直接 APPROVE），无需闭环轮；3 条文档级 MINOR 已随收口编辑修净（不改任何回放块、不改红/绿数字）。未跑项：`./pkg/tui` 全包（计划已声明）、`./pkg/gateway` 全包、真机 TUI 敲 `/`（由 CommandCatalog 单测钉住）。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。两条焦点各 1 PASS、`pkg/tui -run '^TestMemoriesPanel|^TestChatSession'` 38 PASS、`pkg/turn` 整包 502 PASS、`pkg/architecture` 53 PASS，全 0 FAIL；grep 门全中（新描述 1 / 旧描述在 `slash.go` 0、新回复 1 / 旧回复 0、`memories: usage /memories` 在 TUI 0、`turn.InlineArgsRefusal("memories", args)` 1）。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-624-memories-slash-copy`，提交 `3adc2f0b`（`fix(tui): align the /memories catalogue entry with the panel it opens`）。
- **收口**：ff-only 落 dev `3adc2f0b`（未 push）；worktree/分支已删。
- **计数对账**：`pkg/turn` 491→502（区间新增 12 个 `func Test` 减本计划自己 1 个）、`pkg/tui` 33→38（623 新加 5 个 `TestMemoriesPanelEditor*`），均零失败。
