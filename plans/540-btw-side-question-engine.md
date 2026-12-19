# Plan 540: 引擎支持 `/btw` 旁路提问，并提供 REST 接口

- **Generated and delivered by**: zcode-start-plan-global/GLM-5.4@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**: `git diff --stat d2164956..HEAD -- <in-scope
> paths>` 加 `git status --porcelain -- <in-scope paths>`，再逐条确认下面的
> 内容锚；**行号漂移不算，内容不一致才算 STOP**：
>
> ```bash
> grep -c 'suggestions \*suggester' pkg/turn/service.go                                              # 实测 1
> grep -c 'Memories         MemoriesSlashHandler' pkg/turn/model.go                                  # 实测 1
> grep -c '{Name: "connect", Description: "configure or switch LLM provider"' pkg/turn/slash.go      # 实测 1
> grep -c 'func execExit() Result {' pkg/turn/executor.go                                           # 实测 1
> grep -c 'chain.Execute(ctx, append(append(head, history...), instruction), headTools)' pkg/run/compaction.go  # 实测 1
> grep -c 'capture := run.PartialSessionCaptureFromContext(agBase)' pkg/process/run_executor.go      # 实测 1（只读锚，本计划不改它）
> grep -c 'chatSessions.Post("/:id/compact", s.batchReadOnly(s.handleSessionCompact))' pkg/gateway/api_routes.go  # 实测 1
> grep -c 'core.SetPromptSuggestions(gw.promptSuggestionConfig())' pkg/gateway/serve_run.go           # 实测 1
> grep -c 'turn.WithPromptSuggestions(s.promptSuggestionConfig(cfg.EffectiveFeatures().PromptSuggestions)),' pkg/tui/notify.go  # 实测 1
> ls pkg/run/side_question.go pkg/run/side_question_test.go pkg/turn/side_question.go pkg/turn/side_question_test.go pkg/process/side_question.go pkg/process/side_question_test.go pkg/gateway/btw_api.go pkg/gateway/btw_api_test.go pkg/tui/btw_fallback.go pkg/tui/btw_fallback_test.go 2>&1 | grep -c 'No such file'  # 实测 10（五个生产文件、五个测试文件都还不存在）
> ```

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED——改的是 slash 注册表、命令分发和每个 surface 的引擎装配；一个新
  内建命令会被五个枚举型测试抓住，`turn`/`run` 的形状棘轮也不许长。
- **Depends on**: none（`plans/541-btw-tui-panel.md` 与 `plans/542-btw-web-vscode-panel.md`
  依赖本计划）
- **Category**: direction
- **Planned at**: commit `d2164956`（dev），2026-12-19（review 1 后重钉基线）
- **Review 1（2026-12-19）修订**：把 Step 2 的 `Context` 字段前移，关掉输出上限续写，给请求加
  660 秒期限；修正文本＋工具调用分类、board 的 map 生命周期、历史中部／孤立工具消息投影、
  transcript 未修改断言；终端文本回退改走现成的可取消 dispatcher；删掉三条已经修复的 gateway
  豁免与两条 `\|` 假绿命令。**这些修订没有在工作区实施，下面的原稿 dry-run 不是修订稿的绿灯。**
- **Review 2（2026-12-19）修订**：`RunnerForSession` 改为普通 turn 共用的 `RunnerForTurn`，杜绝
  项目解析失败时回退 base runner；gateway 在精确 `/btw` 路径读取持久化 `fb_sessions.source`，
  Workshop 不再只靠前构造 Context 就声称安全；成功夹具改绑真实项目，并增加无项目、目录丢失、
  runner 构建失败三类 provider 零请求负例。
- **Review 3（2026-12-19，定点实跑 PASS）**：干净 `git archive d2164956` 上 30/30 编辑块全部应用；
  `gofmt`、`go build ./...`、`go vet ./...` 通过；process SideQuestion 6/6、gateway 2/2、四包
  `SideQuestion|Btw`、gateway 全包，以及 architecture/run/turn/process/appserver/tui 全量均通过。
  最后一轮只补了 `pkg/state` import、持久化项目绑定和 `SetConfig(nil)` 的确定性故障注入（随后恢复）。
- **原稿 dry run（2026-12-19，`git archive 69b3e3d5` 的干净导出树，零工作区写入；三份计划按文档
  顺序 540 → 541 → 542 回放后一起跑）**：`gofmt -l cmd pkg` 空；`go build -tags fts5 ./...`、
  `go vet -tags fts5 ./...` exit 0；`go test -tags fts5 -count=1 ./pkg/architecture ./pkg/run
  ./pkg/turn ./pkg/process ./pkg/appserver ./pkg/tui ./cmd/...` 全 ok（`./pkg/tui` 约 235 秒）；
  `./pkg/gateway` 只有三条**基线已有**的失败（见 Done criteria）。本计划新增的用例都在其中，
  包括经真实 OpenAI 兼容客户端发请求的 `TestSideQuestionAskerRunsTheQuestionOnTheConversationRunner`
  （计划 537 重写那个客户端，534 拆了 `api_extra.go`，535 拆了 TUI 的测试文件——都在 `69b3e3d5` 上重跑过）。四个红 Case（见 Test plan）各自让点名
  的用例失败。**没有跑的**：需要真实模型会话的端到端手工验证（见 Test plan 末尾）；MySQL /
  PostgreSQL 方言（本计划不改 schema，无关）。导出树要放在规范路径下再跑（macOS 上 `/tmp` 是
  `/private/tmp` 的符号链接，`cmd/forebrain` 的一个用例会比较工作目录的规范形式）。

## Why this matters

Claude Code 的 `/btw <问题>` 让人在 agent 干活的时候插一句"顺便问一下"：模型基于当前对话
上下文单独答一句，主对话不被打断，这段问答也不进对话历史。forebrain harness 现在没有
这个命令——`pkg/turn/slash.go` 的注册表里没有 `btw`，在终端输入 `/btw 为什么这样做` 会被
当成未知命令，在 web / VS Code 里则原样发给模型，变成一轮真正的对话。引擎里
`side_question` 这个 query source 早已出现在重试表和来源分类里，却没有任何代码产生它。

本计划把这件事做进共享引擎：一次独立的、不带工具执行的模型请求，复用对话自己的缓存
前缀；每个会话保留最近 20 条问答供追问；三端共用的结果分类；以及一组 REST 接口——web 页面
和 VS Code 面板都通过 `BuildCoreServer` 装配、在 turn 进行期间 chat socket 的收件箱是忙的，
所以旁路提问走 REST。落地之后，三端输入 `/btw 问题` 都能得到文本形式的回答（终端在面板
打不开时也走这条回退路径）；计划 541 和 542 再分别做终端面板和图形界面的面板。

## Claude Code `/btw` 的语义（逆向结论）

来源是本机安装的 Claude Code 2.1.322（npm 包里的 Mach-O 二进制；它内嵌的是未加壳的压缩
JS，可以直接读）。下面是我对它的归纳，用于对齐行为；**提示词原文没有抄进本仓库**，理由见
"有意不同的部分"。

命令是 `type: "local-jsx"`、`immediate: true`、`argumentHint: "[question]"`，描述是
"Ask a quick side question without interrupting the main conversation"。`immediate` 表示
一轮进行中也能立刻执行，不排进消息队列。

1. **一次独立的请求。** 带上对话的系统提示、历史和工具定义（这样才命中同一份缓存前缀），
   但任何工具调用都被拒绝，最多一轮；不写 transcript，不写缓存。
2. **上下文的缺口用占位补上。** 一轮进行中时，主对话里还没返回结果的工具调用各补一条
   "尚无结果"的占位 tool result，消息序列才是合法的；正在流式输出的那半条回复不在上下文里。
3. **提示词说清楚五件事**：这是用户的旁路问题；主 agent 没有被打断、也不会看到这段；
   没有工具、写出来的工具调用不会执行；只能依据已有上下文，不知道就说不知道；只有这一条
   回复。
4. **追问有记忆。** 每个会话保留最近 20 条问答；追问时之前的问答作为 user/assistant 对
   放在问题前面。
5. **结果分五类。** 正常答案；答案里出现"以文本写出的工具调用"时追加一句免责声明（之后
   回放时换成"已省略"的说明）；模型直接发起工具调用时给一句合成提示、不入历史；API
   错误给 `(API error: …)`；被输出上限截断时追加"可以重问"的说明、回放时省略；用户取消
   则不入历史。
6. **面板。** 显示问题、"Answering…"（含限速重试的进度）和答案；可以翻看更早的问答、
   滚动、复制、把这条问答带进一个 fork 继续对话、清空历史。**回答进行中由用户关闭面板
   （`esc`、回车、空格、Ctrl+C）就是撤回这条提问**——请求被中止，不入历史。面板不是因为
   用户的关闭而消失时（主对话需要这块区域、组件被卸载），问题交给后台继续跑，答案落地后：
   输入框空闲就自动重新打开面板，否则排一条通知，等本轮结束再打开。`/btw` 不带参数重新
   打开最后一条（或正在回答的那条）；没有历史时显示用法。
7. **瘦客户端走宿主。** VS Code 和远程会话把 `{question, history}` 作为 `side_question`
   control request 发给宿主执行，拿回 `{response, synthetic}`，宿主 660 秒超时。
8. **边界都说清楚。** 只读查看器、不支持该能力的远程连接会被明确拒绝；在子 agent 的
   transcript 视图里问的是该子 agent 的上下文。
9. **发现途径。** 忙碌超过 30 秒且从未用过时的 spinner 提示，以及输入框下的一行
   `/btw for side question`。

本计划对齐第 1–5 条（做进引擎）和第 7 条（REST 等价物）。第 6 条的面板和第 9 条的提示
属于计划 541（终端）与 542（web / VS Code）。

### 有意不同的部分

- **提示词是本仓库自己的文本。** House rule 要求到达模型的文本 provider-neutral、
  byte-stable；Claude Code 的那段文字是 Anthropic 的专有内容。本计划的 `SideQuestionPrompt`
  用自己的措辞承载同样五条约束。`pkg/assembly/suggestion.go` 的 `SuggestionPrompt` 选择过
  逐字移植，那是 owner 当时的另一个决定——如果想换成逐字移植，只改这一个常量。
- **上下文取自已落盘的对话，不取内存里的实时消息。** forebrain 的 turn 每结束一个 block
  就把会话写进 transcript（`pkg/run/transcript_progress.go` 的 `flush` →
  `AppendMessageSequenceForRun`，一个 IMMEDIATE 事务），所以"已落盘"和"实时"只差正在进行的
  那一个 block。这样请求与 compaction 的摘要请求走**完全相同**的路径，前缀字节稳定。曾经
  考虑过读 `PartialSessionCapture`：但那份消息列表已经被 chain 里靠上的 wrapper 塑过形，
  再过一遍 `summaryLLM` 会把 memory instruction 一类的注入**再做一次**
  （`pkg/memory/instruction.go` 的 `InjectDeveloperInstruction` 不去重），前缀从那一行起
  全部失效、整段历史重新计费；而且 chain 在 `summaryLLM` 之后还有四层 reminder wrapper，
  拿不到"恰好只少 orchestration"的那一层。所以不这么做。
- **一次一个问题。** 同一会话第二条被拒为 busy。Claude Code 允许堆叠多个、面板只显示最新
  一条；三端的面板都是独占的，堆叠没有可见的收益。
- **渠道适配器不提供 `/btw`。** 没有面板可以展示旁路回答；渠道里未提供的内建命令本来就
  作为纯文本透传给模型（`passesUnsupportedCommandsThrough`，owner 2026-12-09）。
- **Skill Workshop 不把 `/btw` 当旁路命令。** `turn.Context.SessionSource` 已经是
  `workshop`，`execBtw` 在这里返回 unhandled，让这行继续走 Workshop 原有的 skill turn；
  ChatView 与 VS Code 的 `webchat` 不受影响。
- **不在本批计划里**：`f` fork（需要三端共用的"把一段问答提升为会话分支"的引擎原语）、
  在子 agent 的视图里提问、VS Code 端把历史落盘、`btwUseCount` 与忙碌 30 秒的提示。都记在
  Maintenance notes。

## Current state

### 注册表与分发

`pkg/turn/slash.go:83` 的 `var commands = []Command{...}` 是终端、web 和 VS Code 共用的
唯一一张表。每个内建的 `SubagentView` 必填（`slash_test.go` 的
`TestEveryBuiltinCommandHasASubagentViewScope` 逐个核对）；`SupportsInlineArgs: true` 的
命令必须有具体的 `ArgumentHint`（`TestAllInlineArgsCommandsHaveExplicitArgumentHint`），
并在 `TestHintedCommandsAcceptTheirOwnHint` 的 examples 表里有一行；名字最多两个下划线
这条规则管的是文件名，不管命令名。`btw` 不在 `removedSlashCommandNames` 里（那里保留的
`side` 是早已退役的 `/side` 命令，与本计划无关），也不会被同名 skill 顶掉
（`isBuiltinCommand` 让内建保留自己的名字）。

一个命令只要不在 `runDisallowedCommands`（`slash.go:143`）里，turn 进行中就可
用——`availableDuringRun` 的默认值是"没被禁"。所以 `/btw` 天然可以在 agent 干活时使用。

分发在 `pkg/turn/executor.go:41` 的 `executeSlash`：取第一个 token、`Find`，然后依次是未知
命令、surface 不提供、turn 进行中被禁、side conversation 被禁、内联参数被拒，最后才进
`switch cmd.Name`。`AllowedSurfaces` 之外的内建命令在非终端 surface 上不是命令——那一行
是用户自己的文本，原样进模型。

`pkg/turn/model.go:446` 的 `turn.Context` 把每个 surface 的副作用放在窄接口后面
（`Compact`、`Clear`、`Status`……），`turn.Result` 带 `Handled` 与 `Reply`。
`pkg/turn/service.go:48` 的 `turn.Service` 是引擎自己持有的每会话状态：`suggestions
*suggester`（`pkg/turn/suggestion.go`）是现成的先例——引擎决定何时做、做什么状态机，真正
的模型请求由 surface 注入（`PromptSuggestionConfig.Generate`）。

### 一次"和对话自己的请求字节对齐"的模型请求

`pkg/run/compaction.go:464` 的 `conversationSummarizer` 是 compaction 摘要请求的发送方，
也是本计划照抄的路径：

```go
return func(ctx context.Context, instruction llm.Message) (*llm.Result, error) {
	ctx = llm.WithAgentSessionID(ctx, sessionID)
	ctx = r.conversationModelSelection(ctx, sessionID)
	// ...fork 的冻结系统提示分支...
	history, err := session.history(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	return chain.Execute(ctx, append(append(head, history...), instruction), headTools)
}
```

- `chain` 是 `r.summaryLLM`（`runner.go:243`，在 `:1035` 装配）：到"塑造请求前缀的
  wrapper"为止的链，`wrapNetworkRetryLLM(withImageHeal(llmClient), ...)`。它不执行工具。
- `conversationModelSelection`（`compaction.go:438`）把会话自己存的模型行注入 ctx：turn
  之外发出的请求否则会落到 agent 的默认模型上——另一个 provider，没有那份缓存前缀。
- `llm.WithMutedForegroundStream`（`pkg/llm/stream.go:225`）把 delta 一类回调静音，只留
  usage/end：内部的嵌套请求不能把文字写进前台 transcript。
- `run.WithQuerySource` / `foregroundRetrySources`（`pkg/run/llm_middleware.go:26`）里
  **已经有** `"side_question"`：529 重试按前台请求对待。
  `querySourceForRun`（`pkg/run/supervisor.go:352`）也把 `trigger == "side_question"` 归到
  `"side_question"`。全仓库没有任何生产者。
- `transcriptSession.history`（`pkg/run/transcript.go:162`）读之前会跑
  `RepairDanglingToolResults`——除非 ctx 里带着审批恢复状态。一个停在审批门上的会话在
  transcript 里留着一条没有结果的 `tool_calls` 行，恢复时的 replay 要靠它；旁路提问可能在
  这时候被问出来，所以**不能**走会做修复的读。

### 两条会咬人的架构守卫

- `TestRunnerOnlyShrinks`（`pkg/architecture/cache_test.go`）：`Runner` 最多 28 个字段、48 个
  导出方法，只数导出的。所以请求是包级函数 `run.AskSideQuestion`，不新增导出方法。
- Layer-3 的兄弟包互不 import（`turn` 不 import `run`，反之亦然）。所以端口是 `turn` 里的
  一个函数类型，`turn` 与 `run` 之间的翻译放在组合根 `pkg/process`。

还有几条对一个新文件生效的规则：文件名（含 `_test`）最多两个下划线；`X_test.go` 必须挨着
`X.go`；fan-out 棘轮（`turn` 12、`run` 14、`gateway` 19、`tui` 20）意味着新文件只能 import
本包已经 import 的包；`run`/`turn` 里有 ctx 参数的函数必须用 `slog.XxxContext`；surface
里不能出现 `Runner.Tools()`。

### Gateway：web 与 VS Code 共用的装配

`pkg/gateway/serve_run.go:89` 的 `BuildCoreServer` 是 web、VS Code app-server
（`pkg/appserver/appserver.go:108`）共用的装配点。`parseSlashCommandWithOptions`
（`pkg/gateway/server.go:3243`）把 `Server` 自己填进 `turn.Context` 的每一个 handler 端口。

chat socket 是串行的：一轮 turn 在读循环里同步跑完（`server.go` 的 `serveChatSocket`），所以
一件必须在 turn 进行期间得到回答的事走 REST。路由只在 `AttachExtraRoutes`
（`pkg/gateway/api_routes.go:3`）里注册——计划 534 把原来的 `api_extra.go` 拆成了按 API 面分的
文件，路由注册集中在这一个——会话一组在 `chatSessions := api.Group("/chat/sessions")`；
`pkg/gateway/processes_api.go` 是"小 REST 文件"的现成样子，`batchReadOnly`
（`run_control.go:118`）是批量会话只读的那层包装，`pathParam`、`writeJSON`、
`writeJSONStatus` 在 `api_extra_helpers.go`。

### 终端：只需要回退路径

`pkg/tui/notify.go:1809` 的 `s.Core = turn.New(...)` 是终端的装配；`chat_session.go:3093` 的
`slashContext` 构造 `turn.Context`；`ChatSession` 在 `chat_slash.go` 里实现那些 handler 端口。
本计划的 `/btw` 端口不放在那里：`chat_slash*.go` 被别的计划来回重排（计划 535 刚把
`pkg/tui/chat_session_test.go` 的三万五千行拆进按领域配对的测试文件），所以端口和它的测试各占
一个新文件 `pkg/tui/btw_fallback.go`、`btw_fallback_test.go`。
本计划只让终端的引擎回退路径成立——`/btw` 这一行在没有面板可开的时候（没有 viewport，或
一个模态正占着输入）由引擎以文本回答。面板是计划 541。

## Commands you will need

| Purpose   | Command                  | Expected on success |
|-----------|--------------------------|---------------------|
| Env       | `export FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"` | 无输出；**永远先做这一步**，见 STOP conditions |
| Build     | `go build -tags fts5 ./...` | exit 0（`ld: warning ... built for newer 'macOS' version` 是既有噪音） |
| Vet       | `go vet -tags fts5 ./...` | exit 0，无输出 |
| Format    | `gofmt -l cmd pkg` | 不打印任何文件 |
| Tests     | `go test -tags fts5 -count=1 ./pkg/run ./pkg/turn ./pkg/process ./pkg/gateway ./pkg/tui ./pkg/architecture ./pkg/appserver` | 全 ok |

含 alternation 的单测命令不放在 Markdown 表格里（避免 `\|` 被抄成字面竖线）：

```bash
go test -tags fts5 -count=1 ./pkg/turn -run 'SideQuestion|Btw' -v
```

预期新增用例逐条 `--- PASS`，没有 `[no tests to run]`。

## Scope

**In scope**（只改这些文件）：

- `pkg/run/side_question.go`（新建）、`pkg/run/side_question_test.go`（新建）
- `pkg/turn/side_question.go`（新建）、`pkg/turn/side_question_test.go`（新建）
- `pkg/turn/service.go`、`pkg/turn/model.go`、`pkg/turn/slash.go`、`pkg/turn/executor.go`、
  `pkg/turn/slash_test.go`
- `pkg/process/side_question.go`（新建）、`pkg/process/side_question_test.go`（新建）
- `pkg/process/worker_cli_test.go`（只给现有 scripted provider 增加可脚本化的 `finish_reason`）
- `pkg/gateway/btw_api.go`（新建）、`pkg/gateway/btw_api_test.go`（新建）、
  `pkg/gateway/api_routes.go`、`pkg/gateway/server.go`、`pkg/gateway/serve_run.go`
- `pkg/tui/notify.go`、`pkg/tui/chat_session.go`、`pkg/tui/run.go`
- `pkg/tui/btw_fallback.go`（新建）、`pkg/tui/btw_fallback_test.go`（新建）
- `plans/README.md`（状态行）

**Out of scope**（不要碰，哪怕看起来相关）：

- `pkg/run/compaction.go`、`pkg/run/transcript.go`、`pkg/run/orchestration_llm.go`——摘要请求
  与 transcript 的读是字节稳定路径，本计划只**照着写**，不改它们。
- `pkg/process/run_executor.go`、`pkg/process/open.go`——不登记 `PartialSessionCapture`（理由见
  "有意不同的部分"）。
- `pkg/run/memory_llm.go` 的 `memoryCaptureAllowedForSource`——不要把 `side_question` 加进排除
  表：捕获指令是前缀的一部分，排除它会让每个旁路提问的前缀从 memory instruction 那一行起
  失配、整段历史重新计费。旁路回答不会被任何流水线读取，带着这条指令没有副作用。
- `pkg/tui` 里任何面板、通知、键位相关的东西——计划 541。
- `frontend/`、`editors/vscode/`——计划 542。
- `pkg/turn/slash.go` 里别的命令，以及 `removedSlashCommandNames`。
- 新的 `pkg/...` import：五个新生产文件只能用各自包已经 import 的包。

## Git workflow

- Branch: `feat/540-btw-side-question-engine`
- Commit message style: Conventional Commits，例如
  `feat(turn): answer /btw beside the conversation without entering it`；正文按
  `.gitmessage` 的 `Why:` / `What:` / `Verification:`（只写真的跑过的命令），`git commit -s`。
- Do NOT push or open a PR unless the operator instructed it.

## Steps

### Step 1: `pkg/turn`——引擎的旁路问答记录

给 `turn.Service` 加一个字段，先加入 `turn.Context` 的端口和接口（Step 1 的测试字面量已经
使用它），再新建 `pkg/turn/side_question.go` 和它的测试。

<!-- BEGIN EDIT context-field pkg/turn/model.go -->
**Find**（在 `pkg/turn/model.go` 中恰好出现一次）：

```golang
	Agent            AgentSlashHandler
	Memories         MemoriesSlashHandler
}
```

**Replace with**：

```golang
	Agent            AgentSlashHandler
	Memories         MemoriesSlashHandler
	SideQuestion     SideQuestionHandler
}
```
<!-- END EDIT context-field -->

<!-- BEGIN EDIT handler-interface pkg/turn/model.go -->
**Find**（在 `pkg/turn/model.go` 中恰好出现一次）：

```golang
type MemoriesSlashHandler interface {
	HandleMemoriesSlash(ctx context.Context, sessionID, channel string, args []string) (reply string, handled bool)
}
```

**Replace with**：

```golang
type MemoriesSlashHandler interface {
	HandleMemoriesSlash(ctx context.Context, sessionID, channel string, args []string) (reply string, handled bool)
}

// SideQuestionHandler answers /btw: one question asked beside the
// conversation, answered from its context without entering it. It blocks until
// the answer lands; cancelling ctx withdraws the question.
type SideQuestionHandler interface {
	AskSideQuestion(ctx context.Context, sessionID, question string) SideQuestionOutcome
}
```
<!-- END EDIT handler-interface -->

<!-- BEGIN EDIT service-field pkg/turn/service.go -->
**Find**（在 `pkg/turn/service.go` 中恰好出现一次）：

```golang
	// suggestions offers the idle composer's next-step ghost text after a turn
	// ends (suggestion.go). Nil leaves every turn without an offer.
	suggestions *suggester
```

**Replace with**：

```golang
	// suggestions offers the idle composer's next-step ghost text after a turn
	// ends (suggestion.go). Nil leaves every turn without an offer.
	suggestions *suggester
	// sideQuestions keeps each conversation's side questions (/btw) and runs
	// the request one is answered by (side_question.go). Nil answers /btw with
	// the sentence that says it cannot run here.
	sideQuestions *sideQuestionBoard
```
<!-- END EDIT service-field -->

`pkg/turn/side_question.go` 是三端共用的规则：每会话最多 20 条问答、一次一个问题在途、
结果怎么分类、哪些留哪些不留。注释里的 "plan 540" 就是本计划。

<!-- BEGIN FILE pkg/turn/side_question.go -->
```golang
// Side questions (/btw): the engine's record of what a conversation was asked
// beside its turns, and the rules every surface shows the same way.
//
// A side question is answered by one request of its own (run.AskSideQuestion,
// injected here as Ask). It never enters the conversation: nothing is written
// to the transcript, no run starts, and the conversation's agent does not see
// it. What is kept is the exchange — the question and the answer — so the next
// side question of the same conversation reads the ones before it, and a
// surface can show them again.
package turn

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/google/uuid"
)

// sideQuestionHistoryLimit is how many exchanges a conversation keeps. The
// oldest leave first; an exchange that leaves is no longer read by a later
// side question.
const sideQuestionHistoryLimit = 20

// sideQuestionTimeout bounds one question even when its caller stays open.
// It is the same 660-second ceiling Claude Code gives its host-side request.
const sideQuestionTimeout = 660 * time.Second

// The sentences every surface shows, decided once here.
const (
	// SideQuestionUsage answers /btw with no question and nothing to show.
	SideQuestionUsage = "Usage: /btw <your question>"
	// SideQuestionNoService answers where no side-question service is installed.
	// It does not start with the command's name: a hinted example must never
	// read as a usage refusal (TestHintedCommandsAcceptTheirOwnHint).
	SideQuestionNoService = "Side questions cannot be answered here: this surface has no side-question service."
	// SideQuestionBusyReply answers a second question asked while the first is
	// still being answered.
	SideQuestionBusyReply = "A side question is already being answered. Run /btw to read it when it lands."
	// SideQuestionToolCallNotice replaces a response that asked for a tool.
	SideQuestionToolCallNotice = "(The model tried to call a tool instead of answering directly. Try rephrasing or ask in the main conversation.)"
	// SideQuestionNoResponse answers a response that said nothing.
	SideQuestionNoResponse = "No response received."
	// SideQuestionToolTextNotice follows an answer that wrote a tool call or
	// tool output as text: nothing in it was executed.
	SideQuestionToolTextNotice = "/btw cannot run tools: any tool calls or tool output shown above were not executed and may not reflect your actual files or data. Ask in the main conversation to check."
	// SideQuestionToolTextOmitted replaces, in a later side question's context,
	// an answer that wrote tool calls as text.
	SideQuestionToolTextOmitted = "(That answer wrote tool calls as text. Nothing was executed, so it is omitted here.)"
	// SideQuestionCutOffNote follows an answer the output budget ended early.
	SideQuestionCutOffNote = "(This answer was cut off before it finished. Ask again to retry.)"
)

// sideQuestionToolText matches a tool call or its output written as text —
// the markup of the function-calling protocols a provider may echo when it is
// asked to act and has no tool to call.
var sideQuestionToolText = regexp.MustCompile(`<(?:[A-Za-z_]+:)?(?:function_calls?>|invoke\b|tool_call\b|tool_use\b)|</(?:[A-Za-z_]+:)?(?:function_calls|invoke|tool_call|tool_use)>`)

// SideExchange is one side question a conversation kept, with its answer.
type SideExchange struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
	// Omitted marks an answer a later side question must not read again; its
	// Answer is what the surface showed.
	Omitted bool `json:"omitted,omitempty"`
}

// SideQuestionStatus is how one side question ended.
type SideQuestionStatus string

const (
	// SideQuestionAnswered is an answer the conversation keeps.
	SideQuestionAnswered SideQuestionStatus = "answered"
	// SideQuestionSynthetic is a notice about the answer, not an answer: the
	// model asked for a tool. It is shown and not kept.
	SideQuestionSynthetic SideQuestionStatus = "synthetic"
	// SideQuestionFailed is a request that came back with nothing to show for
	// itself; Response says why.
	SideQuestionFailed SideQuestionStatus = "failed"
	// SideQuestionCancelled is a question withdrawn before it was answered.
	SideQuestionCancelled SideQuestionStatus = "cancelled"
	// SideQuestionBusy refuses a question asked while another is in flight.
	SideQuestionBusy SideQuestionStatus = "busy"
)

// SideQuestionOutcome is how one side question ended and what there is to
// show for it. Response is the answer, or the sentence that stands in for
// one.
type SideQuestionOutcome struct {
	ID       string             `json:"id"`
	Status   SideQuestionStatus `json:"status"`
	Question string             `json:"question"`
	Response string             `json:"response"`
	// Kept says the exchange joined the conversation's history, to be read by
	// its next side question.
	Kept bool `json:"kept"`
	// ToolText says the answer wrote a tool call or tool output as text. It is
	// shown with the notice that nothing in it ran, and the next side question
	// reads the sentence that says so in its place.
	ToolText bool `json:"tool_text,omitempty"`
}

// SideQuestionInFlight is a side question still being answered.
type SideQuestionInFlight struct {
	ID       string `json:"id"`
	Question string `json:"question"`
}

// SideQuestionSnapshot is a conversation's side questions as they stand: the
// ones kept, oldest first, and the one still being answered.
type SideQuestionSnapshot struct {
	Exchanges []SideExchange        `json:"exchanges"`
	InFlight  *SideQuestionInFlight `json:"in_flight,omitempty"`
}

// SideQuestionReply is what one side-question request came back with.
type SideQuestionReply struct {
	// Answer is the model's text; empty when it wrote none.
	Answer string
	// ToolCalled reports a response that asked for a tool instead of answering.
	ToolCalled bool
	// CutOff reports an answer the output budget ended early.
	CutOff bool
}

// SideQuestionAskFunc sends one side question against a conversation's own
// context. prior are the conversation's earlier exchanges, already reduced to
// the text the next question may read. The context's cancellation is the
// question being withdrawn.
type SideQuestionAskFunc func(ctx context.Context, sessionID, question string, prior []SideExchange) (SideQuestionReply, error)

// SideQuestionConfig installs the side-question request on a Service. Ask is
// built by the composition root (process.Environment.SideQuestionAsker): the
// conversation's own request chain is not this package's to reach.
type SideQuestionConfig struct {
	Ask SideQuestionAskFunc
}

// WithSideQuestions installs the side-question request on a Service.
func WithSideQuestions(cfg SideQuestionConfig) Option {
	return func(s *Service) {
		if s != nil {
			s.SetSideQuestions(cfg)
		}
	}
}

// SetSideQuestions installs the side-question request after construction.
// A nil Ask leaves the service with none, which is how /btw answers that it
// cannot run here.
func (s *Service) SetSideQuestions(cfg SideQuestionConfig) {
	if s == nil {
		return
	}
	if cfg.Ask == nil {
		s.sideQuestions = nil
		return
	}
	s.sideQuestions = &sideQuestionBoard{ask: cfg.Ask, sessions: map[string]*sideQuestionState{}, timeout: sideQuestionTimeout}
}

// SideQuestions reports a conversation's side questions. Nil exchanges means
// none were kept.
func (s *Service) SideQuestions(sessionID string) SideQuestionSnapshot {
	if s == nil || s.sideQuestions == nil {
		return SideQuestionSnapshot{}
	}
	return s.sideQuestions.snapshot(strings.TrimSpace(sessionID))
}

// ClearSideQuestions drops a conversation's kept exchanges. A question still
// being answered keeps running; only what was kept is dropped.
func (s *Service) ClearSideQuestions(sessionID string) {
	if s == nil || s.sideQuestions == nil {
		return
	}
	s.sideQuestions.clear(strings.TrimSpace(sessionID))
}

// AskSideQuestion asks one side question and returns how it ended. It blocks
// until the answer lands, the request fails, or ctx is cancelled; cancelling
// ctx withdraws the question. A conversation answers one side question at a
// time — a second asked meanwhile is refused as busy — and the exchanges it
// kept are the context the next one reads.
func (s *Service) AskSideQuestion(ctx context.Context, sessionID, question string) SideQuestionOutcome {
	question = strings.TrimSpace(question)
	if strings.TrimSpace(sessionID) == "" || s == nil || s.sideQuestions == nil {
		return SideQuestionOutcome{Status: SideQuestionFailed, Question: question, Response: SideQuestionNoService}
	}
	if question == "" {
		return SideQuestionOutcome{Status: SideQuestionFailed, Response: SideQuestionUsage}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		// Asked into a context that is already done — a surface whose loop is
		// ending, a request withdrawn before it went out: the question is
		// withdrawn before it is asked, and nothing reaches the model.
		return SideQuestionOutcome{Status: SideQuestionCancelled, Question: question}
	}
	sessionID = strings.TrimSpace(sessionID)
	id, prior, busy := s.sideQuestions.begin(sessionID, question)
	if busy {
		return SideQuestionOutcome{Status: SideQuestionBusy, Question: question, Response: SideQuestionBusyReply}
	}
	out := s.sideQuestions.settle(id, question, ctx, sessionID, prior)
	return out
}

// sideQuestionBoard is the record, one state per conversation. Nothing here
// blocks: the request runs outside the lock, so a surface can read and clear a
// conversation's exchanges while a question is being answered.
type sideQuestionBoard struct {
	ask      SideQuestionAskFunc
	timeout  time.Duration
	mu       sync.Mutex
	sessions map[string]*sideQuestionState
}

type sideQuestionState struct {
	exchanges []SideExchange
	inFlight  *SideQuestionInFlight
}

func (b *sideQuestionBoard) stateLocked(sessionID string) *sideQuestionState {
	st, ok := b.sessions[sessionID]
	if !ok {
		st = &sideQuestionState{}
		b.sessions[sessionID] = st
	}
	return st
}

// begin registers question as the conversation's side question in flight and
// returns its id and the exchanges the next question reads. busy refuses a
// question asked while another is still being answered.
func (b *sideQuestionBoard) begin(sessionID, question string) (id string, prior []SideExchange, busy bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	st := b.stateLocked(sessionID)
	if st.inFlight != nil {
		return "", nil, true
	}
	id = uuid.NewString()
	st.inFlight = &SideQuestionInFlight{ID: id, Question: question}
	prior = replayableSideExchanges(st.exchanges)
	return id, prior, false
}

// replayableSideExchanges is what a later side question reads of the kept
// ones: an answer marked omitted is replaced by the sentence that says so.
func replayableSideExchanges(exchanges []SideExchange) []SideExchange {
	out := make([]SideExchange, 0, len(exchanges))
	for _, ex := range exchanges {
		if ex.Omitted {
			ex.Answer = SideQuestionToolTextOmitted
		}
		out = append(out, ex)
	}
	return out
}

// settle runs the request and records how it ended: the question leaves the
// in-flight slot whatever happens, and only an answer joins the history.
func (b *sideQuestionBoard) settle(id, question string, ctx context.Context, sessionID string, prior []SideExchange) SideQuestionOutcome {
	askCtx, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	out := settleSideQuestion(id, question, func() (SideQuestionReply, error) {
		return b.ask(askCtx, sessionID, question, prior)
	})
	b.mu.Lock()
	st := b.sessions[sessionID]
	if st.inFlight != nil && st.inFlight.ID == id {
		st.inFlight = nil
	}
	if out.Kept {
		st.exchanges = append(st.exchanges, SideExchange{Question: question, Answer: out.Response, Omitted: out.ToolText})
		if len(st.exchanges) > sideQuestionHistoryLimit {
			st.exchanges = append([]SideExchange(nil), st.exchanges[len(st.exchanges)-sideQuestionHistoryLimit:]...)
		}
	}
	if st.inFlight == nil && len(st.exchanges) == 0 {
		delete(b.sessions, sessionID)
	}
	b.mu.Unlock()
	return out
}

func (b *sideQuestionBoard) snapshot(sessionID string) SideQuestionSnapshot {
	b.mu.Lock()
	defer b.mu.Unlock()
	st := b.sessions[sessionID]
	out := SideQuestionSnapshot{}
	if st == nil {
		return out
	}
	if len(st.exchanges) > 0 {
		out.Exchanges = append([]SideExchange(nil), st.exchanges...)
	}
	if st.inFlight != nil {
		flight := *st.inFlight
		out.InFlight = &flight
	}
	return out
}

func (b *sideQuestionBoard) clear(sessionID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	st := b.sessions[sessionID]
	if st == nil {
		return
	}
	st.exchanges = nil
	if st.inFlight == nil {
		delete(b.sessions, sessionID)
	}
}

// settleSideQuestion turns one request's result into the outcome a surface
// shows. Only a real answer is kept: a withdrawn question, a failed request
// and a notice about the answer leave nothing behind.
func settleSideQuestion(id, question string, ask func() (SideQuestionReply, error)) SideQuestionOutcome {
	out := SideQuestionOutcome{ID: id, Question: question}
	reply, err := ask()
	switch {
	case errors.Is(err, context.Canceled):
		out.Status = SideQuestionCancelled
		return out
	case err != nil:
		out.Status = SideQuestionFailed
		out.Response = "(API error: " + llm.ExplainError(err) + ")"
		return out
	case reply.ToolCalled:
		// A provider may return prose and a real tool call in the same message.
		// The call makes the whole response synthetic; the prose is not an answer
		// and must not enter later side-question context.
		out.Status = SideQuestionSynthetic
		out.Response = SideQuestionToolCallNotice
		return out
	case strings.TrimSpace(reply.Answer) == "":
		out.Status = SideQuestionFailed
		out.Response = SideQuestionNoResponse
		return out
	}
	out.Status = SideQuestionAnswered
	out.Response = strings.TrimSpace(reply.Answer)
	// An answer the budget cut short is shown with the sentence that says so
	// and is not kept: a fragment misleads the next question more than it helps.
	if reply.CutOff {
		out.Response += "\n\n" + SideQuestionCutOffNote
		return out
	}
	out.Kept = true
	out.ToolText = sideQuestionToolText.MatchString(out.Response)
	if out.ToolText {
		out.Response += "\n\n" + SideQuestionToolTextNotice
	}
	return out
}
```
<!-- END FILE pkg/turn/side_question.go -->

<!-- BEGIN FILE pkg/turn/side_question_test.go -->
```golang
package turn

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// sideQuestionPortFunc adapts a function to the engine's side-question port.
type sideQuestionPortFunc func(ctx context.Context, sessionID, question string) SideQuestionOutcome

func (f sideQuestionPortFunc) AskSideQuestion(ctx context.Context, sessionID, question string) SideQuestionOutcome {
	return f(ctx, sessionID, question)
}

// askSpy is a scripted Ask: what it was asked, with which earlier exchanges,
// and what it answers.
type askSpy struct {
	mu      sync.Mutex
	asks    []string
	priors  [][]SideExchange
	reply   SideQuestionReply
	err     error
	unblock <-chan struct{}
}

func (a *askSpy) ask(ctx context.Context, _ string, question string, prior []SideExchange) (SideQuestionReply, error) {
	a.mu.Lock()
	a.asks = append(a.asks, question)
	a.priors = append(a.priors, append([]SideExchange(nil), prior...))
	a.mu.Unlock()
	if a.unblock != nil {
		// A blocked request ends when the test releases it, or when the
		// question is withdrawn — the way a real request reports its context.
		select {
		case <-a.unblock:
		case <-ctx.Done():
			return SideQuestionReply{}, ctx.Err()
		}
	}
	return a.reply, a.err
}

func (a *askSpy) asked() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.asks)
}

func newSideQuestionService(ask *askSpy) *Service {
	return New(WithSideQuestions(SideQuestionConfig{Ask: ask.ask}))
}

// TestAskSideQuestionKeepsAnAnswerAndReplaysIt: an answer is kept, shown as
// answered, and read by the conversation's next side question.
func TestAskSideQuestionKeepsAnAnswerAndReplaysIt(t *testing.T) {
	spy := &askSpy{reply: SideQuestionReply{Answer: "  a side answer\n"}}
	svc := newSideQuestionService(spy)
	first := svc.AskSideQuestion(context.Background(), "s1", "  why this approach?  ")
	if first.Status != SideQuestionAnswered || !first.Kept || first.Response != "a side answer" || first.Question != "why this approach?" || first.ID == "" {
		t.Fatalf("first outcome = %+v", first)
	}
	second := svc.AskSideQuestion(context.Background(), "s1", "and the second one?")
	if second.Status != SideQuestionAnswered || !second.Kept {
		t.Fatalf("second outcome = %+v", second)
	}
	if len(spy.asks) != 2 || spy.asks[0] != "why this approach?" || spy.asks[1] != "and the second one?" {
		t.Fatalf("questions asked = %q", spy.asks)
	}
	if len(spy.priors[0]) != 0 {
		t.Fatalf("a first question reads earlier exchanges: %+v", spy.priors[0])
	}
	if len(spy.priors[1]) != 1 || spy.priors[1][0] != (SideExchange{Question: "why this approach?", Answer: "a side answer"}) {
		t.Fatalf("the second question did not read the first exchange: %+v", spy.priors[1])
	}
	snap := svc.SideQuestions("s1")
	if len(snap.Exchanges) != 2 || snap.InFlight != nil {
		t.Fatalf("snapshot = %+v", snap)
	}
	// Another conversation's questions are its own.
	if other := svc.SideQuestions("s2"); len(other.Exchanges) != 0 || other.InFlight != nil {
		t.Fatalf("another conversation's snapshot = %+v", other)
	}
	// The wire shape a surface reads.
	raw, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"status":"answered"`, `"kept":true`, `"question":"why this approach?"`, `"response":"a side answer"`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("outcome JSON %s lacks %s", raw, want)
		}
	}
}

// TestAskSideQuestionRefusesASecondQuestionInFlight: one question at a time
// per conversation. The one in flight is reported while it runs and forgotten
// when it lands.
func TestAskSideQuestionRefusesASecondQuestionInFlight(t *testing.T) {
	unblock := make(chan struct{})
	spy := &askSpy{reply: SideQuestionReply{Answer: "the answer"}, unblock: unblock}
	svc := newSideQuestionService(spy)
	done := make(chan SideQuestionOutcome, 1)
	go func() { done <- svc.AskSideQuestion(context.Background(), "s1", "the first") }()
	deadline := time.After(5 * time.Second)
	for spy.asked() == 0 {
		select {
		case <-deadline:
			t.Fatal("the first question never reached the request")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	if snap := svc.SideQuestions("s1"); snap.InFlight == nil || snap.InFlight.Question != "the first" {
		t.Fatalf("in flight = %+v, want the first question", snap.InFlight)
	}
	busy := svc.AskSideQuestion(context.Background(), "s1", "the second")
	if busy.Status != SideQuestionBusy || busy.Kept || busy.Response != SideQuestionBusyReply {
		t.Fatalf("second outcome = %+v, want busy", busy)
	}
	if spy.asked() != 1 {
		t.Fatalf("a refused question reached the request: %d asks", spy.asked())
	}
	close(unblock)
	first := <-done
	if first.Status != SideQuestionAnswered || !first.Kept {
		t.Fatalf("first outcome = %+v", first)
	}
	if snap := svc.SideQuestions("s1"); snap.InFlight != nil || len(snap.Exchanges) != 1 {
		t.Fatalf("snapshot after the answer = %+v", snap)
	}
	// The conversation is free again.
	again := svc.AskSideQuestion(context.Background(), "s1", "the second")
	if again.Status != SideQuestionAnswered {
		t.Fatalf("third outcome = %+v", again)
	}
}

// TestAskSideQuestionKeepsOnlyAnswers: a failed request, a notice about the
// answer and a withdrawn question are shown and leave nothing behind.
func TestAskSideQuestionKeepsOnlyAnswers(t *testing.T) {
	cases := []struct {
		name   string
		spy    *askSpy
		cancel bool
		status SideQuestionStatus
		reply  string
	}{
		{name: "failed", spy: &askSpy{err: errors.New("provider down")}, status: SideQuestionFailed, reply: "(API error: provider down)"},
		{name: "tool call", spy: &askSpy{reply: SideQuestionReply{ToolCalled: true}}, status: SideQuestionSynthetic, reply: SideQuestionToolCallNotice},
		{name: "text and tool call", spy: &askSpy{reply: SideQuestionReply{Answer: "I will read it", ToolCalled: true}}, status: SideQuestionSynthetic, reply: SideQuestionToolCallNotice},
		{name: "silent", spy: &askSpy{}, status: SideQuestionFailed, reply: SideQuestionNoResponse},
		{name: "cancelled", spy: &askSpy{err: context.Canceled}, status: SideQuestionCancelled, reply: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := newSideQuestionService(tc.spy)
			out := svc.AskSideQuestion(context.Background(), "s", "why?")
			if out.Status != tc.status || out.Kept || out.Response != tc.reply {
				t.Fatalf("outcome = %+v, want (%s, %q)", out, tc.status, tc.reply)
			}
			if snap := svc.SideQuestions("s"); len(snap.Exchanges) != 0 || snap.InFlight != nil {
				t.Fatalf("a non-answer left something behind: %+v", snap)
			}
		})
	}
	// A question withdrawn through its context: the request reports the
	// cancellation and the outcome says so, with nothing kept.
	spy := &askSpy{reply: SideQuestionReply{Answer: "too late"}, unblock: make(chan struct{})}
	svc := newSideQuestionService(spy)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan SideQuestionOutcome, 1)
	go func() { done <- svc.AskSideQuestion(ctx, "s", "withdrawn?") }()
	for spy.asked() == 0 {
		time.Sleep(time.Millisecond)
	}
	cancel()
	out := <-done
	if out.Status != SideQuestionCancelled || out.Kept || out.Response != "" {
		t.Fatalf("withdrawn outcome = %+v", out)
	}
	if snap := svc.SideQuestions("s"); snap.InFlight != nil || len(snap.Exchanges) != 0 {
		t.Fatalf("a withdrawn question left something behind: %+v", snap)
	}
}

// TestAskSideQuestionMarksToolTextAndCutOffAnswers: an answer that wrote tool
// calls as text is shown with the notice and read back as omitted; a cut-off
// answer is shown with its note and not kept.
func TestAskSideQuestionMarksToolTextAndCutOffAnswers(t *testing.T) {
	spy := &askSpy{reply: SideQuestionReply{Answer: "Let me read it.\n<invoke name=\"read_file\">\n{\"path\":\"a.go\"}\n</invoke>"}}
	svc := newSideQuestionService(spy)
	toolText := svc.AskSideQuestion(context.Background(), "s", "what is in a.go?")
	if !toolText.Kept || !toolText.ToolText {
		t.Fatalf("tool-text outcome = %+v", toolText)
	}
	if !strings.HasPrefix(toolText.Response, "Let me read it.") || !strings.HasSuffix(toolText.Response, SideQuestionToolTextNotice) {
		t.Fatalf("tool-text response = %q", toolText.Response)
	}
	if snap := svc.SideQuestions("s"); len(snap.Exchanges) != 1 || !snap.Exchanges[0].Omitted {
		t.Fatalf("kept exchange = %+v", snap.Exchanges)
	}
	spy.reply = SideQuestionReply{Answer: "cut short", CutOff: true}
	cutOff := svc.AskSideQuestion(context.Background(), "s", "a long one please")
	if cutOff.Status != SideQuestionAnswered || cutOff.Kept || cutOff.Response != "cut short\n\n"+SideQuestionCutOffNote {
		t.Fatalf("cut-off outcome = %+v", cutOff)
	}
	// The next question reads the tool-text answer as omitted, and the cut-off
	// answer not at all.
	spy.reply = SideQuestionReply{Answer: "fine"}
	svc.AskSideQuestion(context.Background(), "s", "and now?")
	if len(spy.priors) != 3 {
		t.Fatalf("asks = %d", len(spy.priors))
	}
	prior := spy.priors[2]
	if len(prior) != 1 || prior[0].Answer != SideQuestionToolTextOmitted || prior[0].Question != "what is in a.go?" {
		t.Fatalf("the third question read %+v", prior)
	}
	if snap := svc.SideQuestions("s"); len(snap.Exchanges) != 2 {
		t.Fatalf("kept exchanges = %+v, want the tool-text answer and the fine one", snap.Exchanges)
	}
}

// TestSideQuestionHistoryKeepsTheLatestTwenty: the oldest exchange leaves.
func TestSideQuestionHistoryKeepsTheLatestTwenty(t *testing.T) {
	spy := &askSpy{reply: SideQuestionReply{Answer: "answer"}}
	svc := newSideQuestionService(spy)
	for i := 0; i < sideQuestionHistoryLimit+3; i++ {
		question := "q" + strings.Repeat("x", i)
		spy.reply = SideQuestionReply{Answer: "a" + strings.Repeat("y", i)}
		if out := svc.AskSideQuestion(context.Background(), "s", question); !out.Kept {
			t.Fatalf("question %d was not kept: %+v", i, out)
		}
	}
	snap := svc.SideQuestions("s")
	if len(snap.Exchanges) != sideQuestionHistoryLimit {
		t.Fatalf("kept %d exchanges, want %d", len(snap.Exchanges), sideQuestionHistoryLimit)
	}
	if snap.Exchanges[0].Question != "q"+strings.Repeat("x", 3) || snap.Exchanges[len(snap.Exchanges)-1].Question != "q"+strings.Repeat("x", sideQuestionHistoryLimit+2) {
		t.Fatalf("the wrong exchanges left: first %q, last %q", snap.Exchanges[0].Question, snap.Exchanges[len(snap.Exchanges)-1].Question)
	}
}

// TestClearSideQuestionsDropsTheKeptOnes: a surface's clear empties the
// history, and the next question starts with no earlier exchanges.
func TestClearSideQuestionsDropsTheKeptOnes(t *testing.T) {
	spy := &askSpy{reply: SideQuestionReply{Answer: "answer"}}
	svc := newSideQuestionService(spy)
	svc.AskSideQuestion(context.Background(), "s", "first?")
	svc.ClearSideQuestions("s")
	if snap := svc.SideQuestions("s"); len(snap.Exchanges) != 0 {
		t.Fatalf("exchanges survived the clear: %+v", snap.Exchanges)
	}
	svc.AskSideQuestion(context.Background(), "s", "second?")
	if len(spy.priors[1]) != 0 {
		t.Fatalf("the next question read the cleared exchanges: %+v", spy.priors[1])
	}
	// Clearing a conversation with none, and on a service with none, is a
	// no-op rather than a panic.
	svc.ClearSideQuestions("nobody")
	(*Service)(nil).ClearSideQuestions("s")
	if snap := (*Service)(nil).SideQuestions("s"); snap.Exchanges != nil || snap.InFlight != nil {
		t.Fatalf("a nil service answered %+v", snap)
	}
}

// TestServiceWithoutSideQuestionsSaysSo: /btw on a service that was given no
// request answers that it cannot run here, and asks nothing.
func TestServiceWithoutSideQuestionsSaysSo(t *testing.T) {
	out := New().AskSideQuestion(context.Background(), "s", "why?")
	if out.Status != SideQuestionFailed || out.Response != SideQuestionNoService {
		t.Fatalf("outcome = %+v", out)
	}
	if out := (*Service)(nil).AskSideQuestion(context.Background(), "s", "why?"); out.Response != SideQuestionNoService {
		t.Fatalf("nil service outcome = %+v", out)
	}
	spy := &askSpy{}
	svc := newSideQuestionService(spy)
	if out := svc.AskSideQuestion(context.Background(), "s", "   "); out.Status != SideQuestionFailed || out.Response != SideQuestionUsage {
		t.Fatalf("blank question outcome = %+v", out)
	}
	if out := svc.AskSideQuestion(context.Background(), "", "why?"); out.Response != SideQuestionNoService {
		t.Fatalf("no conversation outcome = %+v", out)
	}
	if spy.asked() != 0 {
		t.Fatalf("a refused question reached the request %d times", spy.asked())
	}
}

// TestAskSideQuestionIntoACancelledContextIsWithdrawn: a question asked into
// a context that is already done never reaches the request and is settled as
// withdrawn — the same outcome a question withdrawn on the way gets.
func TestAskSideQuestionIntoACancelledContextIsWithdrawn(t *testing.T) {
	spy := &askSpy{reply: SideQuestionReply{Answer: "never sent"}}
	svc := newSideQuestionService(spy)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out := svc.AskSideQuestion(ctx, "s", "too late?")
	if out.Status != SideQuestionCancelled || out.Kept || out.Response != "" || out.Question != "too late?" {
		t.Fatalf("outcome = %+v, want withdrawn with nothing kept", out)
	}
	if spy.asked() != 0 {
		t.Fatalf("a withdrawn question reached the request %d times", spy.asked())
	}
	if snap := svc.SideQuestions("s"); len(snap.Exchanges) != 0 || snap.InFlight != nil {
		t.Fatalf("a withdrawn question left something behind: %+v", snap)
	}
	// The conversation is free for the next question all the same.
	spy.reply = SideQuestionReply{Answer: "fine"}
	if again := svc.AskSideQuestion(context.Background(), "s", "and now?"); !again.Kept {
		t.Fatalf("the next question = %+v", again)
	}
}

// TestSideQuestionStateIsAllocatedOnlyWhileItHasSomethingToKeep: reads and
// clear do not allocate arbitrary session ids, and an empty settled state is
// removed instead of living for the rest of the process.
func TestSideQuestionStateIsAllocatedOnlyWhileItHasSomethingToKeep(t *testing.T) {
	spy := &askSpy{reply: SideQuestionReply{Answer: "answer"}}
	svc := newSideQuestionService(spy)
	svc.SideQuestions("random")
	svc.ClearSideQuestions("random")
	if len(svc.sideQuestions.sessions) != 0 {
		t.Fatalf("reads allocated sessions: %+v", svc.sideQuestions.sessions)
	}
	spy.err = errors.New("provider down")
	if out := svc.AskSideQuestion(context.Background(), "failed", "why?"); out.Status != SideQuestionFailed {
		t.Fatalf("failed outcome = %+v", out)
	}
	if len(svc.sideQuestions.sessions) != 0 {
		t.Fatalf("an empty failed session was retained: %+v", svc.sideQuestions.sessions)
	}
	spy.err = nil
	if out := svc.AskSideQuestion(context.Background(), "kept", "why?"); !out.Kept {
		t.Fatalf("kept outcome = %+v", out)
	}
	svc.ClearSideQuestions("kept")
	if len(svc.sideQuestions.sessions) != 0 {
		t.Fatalf("clear retained an empty session: %+v", svc.sideQuestions.sessions)
	}
}

// TestAskSideQuestionHasAFiniteDeadline: a caller that never closes cannot
// leave one question in flight forever. The request observes the deadline and
// the board becomes empty and ready for another question.
func TestAskSideQuestionHasAFiniteDeadline(t *testing.T) {
	spy := &askSpy{unblock: make(chan struct{})}
	svc := newSideQuestionService(spy)
	svc.sideQuestions.timeout = 10 * time.Millisecond
	done := make(chan SideQuestionOutcome, 1)
	go func() { done <- svc.AskSideQuestion(context.Background(), "s", "slow?") }()
	select {
	case out := <-done:
		if out.Status != SideQuestionFailed || out.Kept || !strings.Contains(out.Response, "context deadline exceeded") {
			t.Fatalf("deadline outcome = %+v", out)
		}
	case <-time.After(time.Second):
		t.Fatal("the side question did not end at its deadline")
	}
	if snap := svc.SideQuestions("s"); snap.InFlight != nil || len(snap.Exchanges) != 0 || len(svc.sideQuestions.sessions) != 0 {
		t.Fatalf("deadline left state behind: %+v", snap)
	}
}

// TestExecBtwAnswersThroughThePort is the baseline every surface has: a /btw
// line answered through the port the surface installed, with the question's
// inner spacing kept and nothing sent to the model.
func TestExecBtwAnswersThroughThePort(t *testing.T) {
	spy := &askSpy{reply: SideQuestionReply{Answer: "the answer"}}
	svc := newSideQuestionService(spy)
	ctx := Context{SessionID: "s1", SideQuestion: svc, Surface: SurfaceWebChat}
	res := Execute(ctx, "/btw why  this   approach?")
	if !res.Handled || res.Reply != "the answer" || res.ShouldContinueRun {
		t.Fatalf("result = %+v", res)
	}
	if spy.asks[0] != "why  this   approach?" {
		t.Fatalf("question asked = %q, want the line after the command with its spacing", spy.asks[0])
	}
	// No question is a usage line.
	if res := Execute(ctx, "/btw"); !res.Handled || res.Reply != SideQuestionUsage {
		t.Fatalf("bare result = %+v", res)
	}
	if res := Execute(ctx, "/btw   "); !res.Handled || res.Reply != SideQuestionUsage {
		t.Fatalf("blank result = %+v", res)
	}
	// No port, or no conversation, says so rather than reaching the model.
	if res := Execute(Context{SessionID: "s1", Surface: SurfaceWebChat}, "/btw why?"); !res.Handled || res.Reply != SideQuestionNoService {
		t.Fatalf("no-port result = %+v", res)
	}
	if res := Execute(Context{SideQuestion: svc, Surface: SurfaceWebChat}, "/btw why?"); !res.Handled || res.Reply != SideQuestionNoService {
		t.Fatalf("no-session result = %+v", res)
	}
	if spy.asked() != 1 {
		t.Fatalf("asks = %d, want 1", spy.asked())
	}
	// A withdrawn question has one sentence of its own.
	spy.err = context.Canceled
	if res := Execute(ctx, "/btw withdrawn?"); !res.Handled || res.Reply != "The side question was cancelled." {
		t.Fatalf("cancelled result = %+v", res)
	}
	// The question runs on the CommandContext the surface hands in: one
	// already cancelled withdraws the question before any answer.
	blocked := &askSpy{reply: SideQuestionReply{Answer: "never"}, unblock: make(chan struct{})}
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	res = Execute(Context{SessionID: "s1", SideQuestion: newSideQuestionService(blocked), Surface: SurfaceTUI, CommandContext: cctx}, "/btw too late?")
	if !res.Handled || res.Reply != "The side question was cancelled." {
		t.Fatalf("a cancelled command context result = %+v", res)
	}
}

// TestBtwCommandIsOfferedWhereAConversationIsTyped pins the registry: the
// terminal and the web chat (the VS Code panel's socket runs as the web
// chat), never a channel; usable while a turn runs; hidden in a subagent's
// own view.
func TestBtwCommandIsOfferedWhereAConversationIsTyped(t *testing.T) {
	cmd, ok := Find("btw")
	if !ok {
		t.Fatal("/btw is not a built-in command")
	}
	if !cmd.SupportsInlineArgs || cmd.ArgumentHint != "[question]" || cmd.Visibility != VisibilityPublic {
		t.Fatalf("registry entry = %+v", cmd)
	}
	if cmd.Category != "general" || cmd.ActionKind != "immediate" {
		t.Fatalf("category %q, action kind %q", cmd.Category, cmd.ActionKind)
	}
	listed := func(surface Surface, opts DiscoveryOptions) bool {
		for _, c := range VisibleWithOptions(surface, opts) {
			if c.Name == "btw" {
				return true
			}
		}
		return false
	}
	if !listed(SurfaceTUI, DiscoveryOptions{}) || !listed(SurfaceWebChat, DiscoveryOptions{}) {
		t.Fatal("/btw must be offered on the terminal and the web chat")
	}
	if !listed(SurfaceTUI, DiscoveryOptions{DuringRun: true}) || !listed(SurfaceWebChat, DiscoveryOptions{DuringRun: true}) {
		t.Fatal("/btw must stay offered while a turn runs")
	}
	if listed(SurfaceChannel, DiscoveryOptions{}) {
		t.Fatal("/btw must not be offered to a channel adapter")
	}
	if listed(SurfaceTUI, DiscoveryOptions{SubagentView: true}) {
		t.Fatal("/btw must be hidden in a subagent's own view")
	}
	if res := Execute(Context{Surface: SurfaceWebChat, SessionSource: state.SessionSourceWorkshop, SessionID: "s"}, "/btw why?"); res.Handled {
		t.Fatalf("Workshop handled /btw as a side question: %+v", res)
	}
	// On a channel it is not a command: the line is the user's own text.
	if res := Execute(Context{Surface: SurfaceChannel, SessionID: "s"}, "/btw why?"); res.Handled || res.Reply != "" {
		t.Fatalf("a channel result = %+v, want pass-through", res)
	}
	// Inline arguments are the question, so there is nothing to refuse.
	if _, refuse := InlineArgsRefusal("btw", []string{"why?"}); refuse {
		t.Fatal("/btw refused its own question")
	}
	if !IsBuiltinName("btw") {
		t.Fatal("a skill named btw must not take the name")
	}
}
```
<!-- END FILE pkg/turn/side_question_test.go -->

**Verify**:

```bash
gofmt -l pkg/turn                                   # 不打印任何文件
go vet -tags fts5 ./pkg/turn/                        # exit 0，无输出
go test -tags fts5 -count=1 ./pkg/turn -run 'SideQuestion|ServiceWithoutSideQuestions' -v | grep -E '^(--- |ok|FAIL)'
```

预期：`TestAskSideQuestionKeepsAnAnswerAndReplaysIt`、`…RefusesASecondQuestionInFlight`、
`…KeepsOnlyAnswers`、`…MarksToolTextAndCutOffAnswers`、`TestSideQuestionHistoryKeepsTheLatestTwenty`、
`TestClearSideQuestionsDropsTheKeptOnes`、`TestServiceWithoutSideQuestionsSaysSo`、
`TestAskSideQuestionIntoACancelledContextIsWithdrawn`、`TestSideQuestionStateIsAllocatedOnlyWhileItHasSomethingToKeep`、
`TestAskSideQuestionHasAFiniteDeadline` 十个顶层用例各自 `--- PASS`
（`KeepsOnlyAnswers` 下有五个子用例），最后一行 `ok`。

### Step 2: `pkg/turn`——注册命令、接上分发

再注册命令。放在 `connect` 之后：

<!-- BEGIN EDIT registry-entry pkg/turn/slash.go -->
**Find**（在 `pkg/turn/slash.go` 中恰好出现一次）：

```golang
	{Name: "connect", Description: "configure or switch LLM provider", AllowedSurfaces: []Surface{SurfaceTUI}, SupportsInlineArgs: false, Visibility: VisibilityPublic, SubagentView: SubagentViewGlobal},
```

**Replace with**：

```golang
	{Name: "connect", Description: "configure or switch LLM provider", AllowedSurfaces: []Surface{SurfaceTUI}, SupportsInlineArgs: false, Visibility: VisibilityPublic, SubagentView: SubagentViewGlobal},
	// /btw asks a quick side question without interrupting the main
	// conversation. It is offered wherever a conversation can be typed into —
	// the terminal, the web chat and the VS Code panel (whose socket runs as
	// the web chat) — and nowhere else: a channel has no surface to show a
	// side answer on. In a subagent's own view it is hidden: its context is
	// the conversation's, not the subagent's transcript.
	{Name: "btw", Description: "ask a quick side question without interrupting the main conversation", AllowedSurfaces: []Surface{SurfaceWebChat, SurfaceTUI}, SupportsInlineArgs: true, ArgumentHint: "[question]", Visibility: VisibilityPublic, SubagentView: SubagentViewHidden},
```
<!-- END EDIT registry-entry -->

`AllowedSurfaces` 只写 `SurfaceWebChat` 和 `SurfaceTUI`：VS Code 面板的 socket 在
`server.go:2379` 被硬编码为 `"webchat"` 渠道，它通过 web chat 这一列拿到命令；渠道适配器不在
列表里，于是 `/btw` 在渠道里不是命令。

然后把分发接上，并在 `execExit` 之后加 `execBtw`：

<!-- BEGIN EDIT dispatch-case pkg/turn/executor.go -->
**Find**（在 `pkg/turn/executor.go` 中恰好出现一次）：

```golang
	case "exit":
		return execExit()
	default:
		return Result{Handled: true, Reply: UnknownCommandReply(ctx.Surface, cmdName, discoveryOptionsOf(ctx))}
	}
}
```

**Replace with**：

```golang
	case "exit":
		return execExit()
	case "btw":
		return execBtw(ctx, line, toks)
	default:
		return Result{Handled: true, Reply: UnknownCommandReply(ctx.Surface, cmdName, discoveryOptionsOf(ctx))}
	}
}

// execBtw answers /btw <question> with the side-question port the surface
// installed. It is the baseline every surface has: one that draws its own
// panel calls the port itself and never reaches here. The question is the
// line after the command, its inner spacing kept. A surface with no port, or
// no conversation, says so instead of sending the line to the model.
func execBtw(ctx Context, line string, toks []string) Result {
	question := strings.TrimSpace(line[len(toks[0]):])
	if ctx.SessionSource == state.SessionSourceWorkshop {
		// Workshop's composer belongs to a skill request, not to a chat panel.
		// Leave the line unhandled so it keeps that original turn semantics.
		return Result{}
	}
	if question == "" {
		return Result{Handled: true, Reply: SideQuestionUsage}
	}
	if ctx.SideQuestion == nil || strings.TrimSpace(ctx.SessionID) == "" {
		return Result{Handled: true, Reply: SideQuestionNoService}
	}
	askCtx := ctx.CommandContext
	if askCtx == nil {
		askCtx = context.Background()
	}
	out := ctx.SideQuestion.AskSideQuestion(askCtx, ctx.SessionID, question)
	if out.Status == SideQuestionCancelled {
		return Result{Handled: true, Reply: "The side question was cancelled."}
	}
	return Result{Handled: true, Reply: out.Response}
}
```
<!-- END EDIT dispatch-case -->

`execBtw` 是**每个 surface 都有的基线**：没有自己面板的客户端（或面板打不开的终端）由引擎
以文本回答。它永远不把这一行发给模型。

最后更新三个逐个枚举内建命令的既有测试：

<!-- BEGIN EDIT subagent-view-table pkg/turn/slash_test.go -->
**Find**（在 `pkg/turn/slash_test.go` 中恰好出现一次）：

```golang
		"goal":   SubagentViewHidden,
	}
	for _, cmd := range commands {
		got, ok := want[cmd.Name]
```

**Replace with**：

```golang
		"goal":   SubagentViewHidden,
		// A side question's context is the conversation's, not the subagent's
		// transcript (plan 540).
		"btw": SubagentViewHidden,
	}
	for _, cmd := range commands {
		got, ok := want[cmd.Name]
```
<!-- END EDIT subagent-view-table -->

<!-- BEGIN EDIT hidden-list pkg/turn/slash_test.go -->
**Find**（在 `pkg/turn/slash_test.go` 中恰好出现一次）：

```golang
	for _, hidden := range []string{"new", "resume", "fork", "rename", "init", "clear", "plan", "agent", "model", "goal", "compact"} {
```

**Replace with**：

```golang
	for _, hidden := range []string{"new", "resume", "fork", "rename", "init", "clear", "plan", "agent", "model", "goal", "compact", "btw"} {
```
<!-- END EDIT hidden-list -->

<!-- BEGIN EDIT hint-examples pkg/turn/slash_test.go -->
**Find**（在 `pkg/turn/slash_test.go` 中恰好出现一次）：

```golang
		"config":      "/config memories",
	}
	for _, cmd := range commands {
		if !cmd.SupportsInlineArgs {
```

**Replace with**：

```golang
		"config":      "/config memories",
		"btw":         "/btw why this approach",
	}
	for _, cmd := range commands {
		if !cmd.SupportsInlineArgs {
```
<!-- END EDIT hint-examples -->

`pkg/turn/side_question_test.go`（Step 1 已经写入）的最后两个用例
（`TestExecBtwAnswersThroughThePort`、`TestBtwCommandIsOfferedWhereAConversationIsTyped`）在这一步
之后才通过——它们走 `Execute` 和 `Find`，而注册表里现在才有 `btw`。

**Verify**:

```bash
gofmt -l pkg/turn                                   # 不打印任何文件
go test -tags fts5 -count=1 ./pkg/turn              # ok
go test -tags fts5 -count=1 ./pkg/turn -run 'TestExecBtwAnswersThroughThePort|TestBtwCommandIsOfferedWhereAConversationIsTyped|TestEveryBuiltinCommandHasASubagentViewScope|TestHintedCommandsAcceptTheirOwnHint|TestSubagentViewHidesConversationCommands' -v | grep -E '^(--- |ok|FAIL)'
```

预期：整包 `ok`；五个点名用例各自 `--- PASS`。

### Step 3: `pkg/run`——请求本身

`pkg/run/side_question.go` 发送一次旁路提问，路径与 `conversationSummarizer` 相同；它**不改**
`compaction.go` 和 `transcript.go`，只是在同一个包里多一个不修悬空行的读
（`sideQuestionHistory`）和一个给未返回的调用补占位的纯函数
（`withSideQuestionPendingResults`）。

<!-- BEGIN FILE pkg/run/side_question.go -->
```golang
// Side questions (/btw): one question answered from a conversation's own
// context, sent the way that conversation's next request would have carried
// it, without entering the conversation. It is the engine's port of Claude
// Code's /btw — a separate lightweight exchange that shares the cached prefix
// and runs no tool.
package run

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

// SideQuestionSource is the query source a side question's request runs under:
// the retry policy treats it as a foreground request, and no ledger counts it
// as a turn of the conversation.
const SideQuestionSource = "side_question"

// SideExchange is one earlier side question of a conversation and the answer
// the next one reads back as context.
type SideExchange struct {
	Question string
	Answer   string
}

// SideQuestionPrompt is the instruction ahead of the question in a side
// question's request. Like every text that reaches the model it is a
// compile-time constant, provider-neutral and byte-stable: nothing in it names
// a model, a tool or a vendor.
const SideQuestionPrompt = `This is a side question from the user about the conversation above. Answer it directly, in this one response.

- This is a separate exchange. The work in the main conversation is not paused and will not see it: do not describe yourself as interrupted, and do not mention what you were doing before the question.
- You have no tools here, and nothing you write is executed. Do not write tool calls or tool output as text. If the answer would need a file read, a command or a search, say that it cannot be checked from a side question and suggest asking in the main conversation.
- Use only what the conversation above already says. If it does not say, answer that you do not know, and do not offer to look it up.
- This is a single reply with no follow-up turns: do not promise a later action.`

// sideQuestionPendingResult stands in, for this request only, for the result
// of a call the running turn has not finished yet — one still executing, or
// one waiting at an approval gate. The conversation's own messages are not
// touched: the placeholder is appended to the side question's copy.
const sideQuestionPendingResult = "[No result yet: this call is still running in the main conversation]"

// ErrSideQuestionNotLoaded reports a conversation whose request chain is not
// built — a runner that has not loaded, or has no transcript store.
var ErrSideQuestionNotLoaded = errors.New("side question: the conversation is not loaded")

// SideQuestionResult is what one side-question request came back with.
type SideQuestionResult struct {
	// Answer is the model's text, trimmed. Empty when it wrote none.
	Answer string
	// ToolCalled reports a response that asked for a tool instead of
	// answering. Nothing ran: the chain a side question rides executes no
	// tool, so the request is what the conversation's own tools made of it.
	ToolCalled bool
	// CutOff reports an answer the output budget ended early.
	CutOff bool
}

// AskSideQuestion sends one side question as the conversation's next request
// would be sent: its head and history, its tools, through the chain that
// shapes a request's prefix — the same bytes every turn of the conversation
// starts with, so the provider's cache answers for all but the question.
//
// The context is the stored conversation, which a running turn writes as each
// of its blocks ends — so a question asked while the turn is still working
// reads everything the turn has completed so far, and never the response
// still streaming. A call the turn has not answered yet — one still
// executing, or one waiting at an approval gate — gets a placeholder result
// in this request alone, so the provider accepts the message list.
//
// prior are the conversation's earlier side questions, replayed as their own
// user and assistant turns before the question, so a follow-up reads what was
// asked before. Nothing is written to the transcript and no run is started:
// the conversation's agent never sees the exchange.
func AskSideQuestion(ctx context.Context, r *Runner, sessionID, question string, prior []SideExchange) (SideQuestionResult, error) {
	question = strings.TrimSpace(question)
	if question == "" {
		return SideQuestionResult{}, errors.New("side question: the question is empty")
	}
	sessionID = strings.TrimSpace(sessionID)
	if r == nil || sessionID == "" {
		return SideQuestionResult{}, ErrSideQuestionNotLoaded
	}
	r.mu.load.RLock()
	main, transcript, chain := r.main, r.transcript, r.summaryLLM
	r.mu.load.RUnlock()
	if main == nil || chain == nil || transcript.store == nil {
		return SideQuestionResult{}, ErrSideQuestionNotLoaded
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// The conversation's own scope: its session, its stored model row (a
	// request sent outside a turn reaches the chain with no selection and
	// would fall through to the agent's default — another provider, with none
	// of the cached prefix), and the source the retry policy reads. The stream
	// is muted so nothing of this request reaches the foreground transcript.
	ctx = llm.WithAgentSessionID(ctx, sessionID)
	ctx = r.conversationModelSelection(ctx, sessionID)
	ctx = WithQuerySource(ctx, SideQuestionSource)
	ctx = llm.WithMutedForegroundStream(ctx)
	ctx = llm.WithoutOutputLimitContinuation(ctx)
	prefix, tools, err := r.sideQuestionPrefix(ctx, transcript, main.Tools(), sessionID)
	if err != nil {
		return SideQuestionResult{}, err
	}
	messages := sideQuestionMessages(prefix, question, prior)
	res, err := chain.Execute(ctx, messages, tools)
	if err != nil {
		slog.DebugContext(ctx, "side question failed", "session", sessionID, "err", err)
		return SideQuestionResult{}, err
	}
	if res == nil || res.Message == nil {
		return SideQuestionResult{}, nil
	}
	return SideQuestionResult{
		Answer:     strings.TrimSpace(res.Message.TextContent()),
		ToolCalled: len(res.Message.ToolCalls) > 0,
		CutOff:     llm.OutputLimitReached(res.StopReason),
	}, nil
}

// sideQuestionPrefix is the conversation a side question is asked beside,
// resolved the way a compaction's summary request resolves it
// (conversationSummarizer) so the request starts with the bytes the
// conversation's own requests start with.
func (r *Runner) sideQuestionPrefix(ctx context.Context, transcript transcriptSession, tools []*llm.Tool, sessionID string) ([]llm.Message, []*llm.Tool, error) {
	head := transcript.head(ctx)
	// A fork runs on the system frozen at its birth (decision D6), so its
	// head is that system and its tools are the fork runtime's — the same
	// prefix its continuation replays.
	if frozen, ok, ferr := transcript.store.SessionPromptState(ctx, sessionID, forkSystemPromptKey); ferr == nil && ok && strings.TrimSpace(frozen) != "" {
		head = []llm.Message{llm.SystemMessage(frozen)}
		tools = r.LoadedTools()
		transcript = transcriptSession{store: transcript.store, systemPrompt: frozen, resolver: r.FileResolver}
	}
	history, err := transcript.sideQuestionHistory(ctx, sessionID)
	if err != nil {
		return nil, nil, err
	}
	prefix := make([]llm.Message, 0, len(head)+len(history)+1)
	prefix = append(prefix, head...)
	prefix = append(prefix, history...)
	return withSideQuestionPendingResults(prefix), tools, nil
}

// sideQuestionHistory is the stored conversation as history reads it, minus
// the repair. A side question may be asked while the conversation waits at an
// approval gate, and the dangling tool_calls row that wait persisted must
// survive for the replay that resumes it; the placeholder results the side
// request needs are appended to its own copy instead.
func (t transcriptSession) sideQuestionHistory(ctx context.Context, sessionID string) ([]llm.Message, error) {
	entries, err := t.store.ListTranscriptMessagesWithRefs(ctx, sessionID, 5000)
	if err != nil {
		return nil, err
	}
	transcript := rehydrateImageReferences(ctx, t.resolver, entries, t.mediaKindsFor(ctx, entries), t.pageCount)
	if len(transcript) == 0 {
		transcript = []llm.Message{}
	}
	return transcript, nil
}

// withSideQuestionPendingResults makes a provider-valid copy without repairing
// the stored transcript. For every assistant tool-call batch, answered results
// keep their place and each missing result is inserted before the next user or
// assistant message (or at the tail). This covers both a live call at the tail
// and a dangling call buried in an interrupted older turn. Orphan and duplicate
// tool results are omitted only from this copy: RepairDanglingToolResults would
// exclude them from a normal turn too, but this function never writes that
// repair back. A complete list reaches the model byte for byte unchanged.
func withSideQuestionPendingResults(messages []llm.Message) []llm.Message {
	if len(messages) == 0 {
		return messages
	}
	out := make([]llm.Message, 0, len(messages))
	for i := 0; i < len(messages); {
		msg := messages[i]
		if msg.Role != llm.RoleAssistant || len(msg.ToolCalls) == 0 {
			// A tool result is valid only inside the batch handled below. One
			// outside it is an orphan and stays out of the side request.
			if msg.Role != llm.RoleTool {
				out = append(out, msg)
			}
			i++
			continue
		}
		out = append(out, msg)
		answered := make(map[string]bool, len(msg.ToolCalls))
		j := i + 1
		for ; j < len(messages) && messages[j].Role == llm.RoleTool; j++ {
			result := messages[j]
			known := false
			for _, call := range msg.ToolCalls {
				if call.ID == result.ToolCallID {
					known = true
					break
				}
			}
			if !known || answered[result.ToolCallID] {
				continue
			}
			answered[result.ToolCallID] = true
			out = append(out, result)
		}
		for _, call := range msg.ToolCalls {
			if !answered[call.ID] {
				out = append(out, llm.ToolResultMessage(call.ID, llm.Text(sideQuestionPendingResult)))
			}
		}
		i = j
	}
	return out
}

// sideQuestionMessages is the whole request: the conversation, then each
// earlier exchange as a user turn and an assistant turn, then the question
// behind the instruction.
func sideQuestionMessages(prefix []llm.Message, question string, prior []SideExchange) []llm.Message {
	out := make([]llm.Message, 0, len(prefix)+2*len(prior)+1)
	out = append(out, prefix...)
	for _, ex := range prior {
		q := strings.TrimSpace(ex.Question)
		a := strings.TrimSpace(ex.Answer)
		if q == "" || a == "" {
			continue
		}
		out = append(out, llm.UserMessage(llm.Text(q)))
		out = append(out, llm.AssistantMessage([]llm.ContentPart{llm.Text(a)}))
	}
	out = append(out, llm.UserMessage(llm.Text(SideQuestionPrompt+"\n\n"+question)))
	return out
}
```
<!-- END FILE pkg/run/side_question.go -->

<!-- BEGIN FILE pkg/run/side_question_test.go -->
```golang
package run

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// sideQuestionScriptLLM answers each request from script and records what it
// was asked: the context, the messages and the tools.
type sideQuestionScriptLLM struct {
	mu       sync.Mutex
	requests []sideQuestionRecorded
	// reply answers request number n (0-based). Nil answers plain text.
	reply func(n int) *llm.Result
	// err fails every request when set.
	err error
}

type sideQuestionRecorded struct {
	ctx      context.Context
	messages []llm.Message
	tools    []*llm.Tool
}

func (m *sideQuestionScriptLLM) Execute(ctx context.Context, msgs []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	n := len(m.requests)
	m.requests = append(m.requests, sideQuestionRecorded{ctx: ctx, messages: append([]llm.Message(nil), msgs...), tools: tools})
	m.mu.Unlock()
	if m.err != nil {
		return nil, m.err
	}
	if m.reply != nil {
		return m.reply(n), nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("plain answer")})
	return &llm.Result{Message: &msg}, nil
}

func (m *sideQuestionScriptLLM) recorded(t *testing.T, n int) sideQuestionRecorded {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	if n >= len(m.requests) {
		t.Fatalf("request %d never reached the model: %d recorded", n, len(m.requests))
	}
	return m.requests[n]
}

func (m *sideQuestionScriptLLM) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.requests)
}

// newSideQuestionRunner loads a runner on model with two stored turns in sid,
// the shape TestConversationSummaryRequestStartsLikeTheConversation uses.
func newSideQuestionRunner(t *testing.T, model llm.LLM, sid string) (*Runner, *state.SessionStore) {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := state.NewSessionStore(db, "main")
	_, _ = sessions.Append(ctx, sid, "user", "what does the service do?")
	_, _ = sessions.Append(ctx, sid, "assistant", "it compacts conversations")
	restore := SetLLMOverrideForTest(model)
	t.Cleanup(restore)
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-main", APIKey: "k", BaseURL: "http://127.0.0.1:9/v1"}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {Primary: true, DefaultModel: "llm-1"},
	}}}
	r := &Runner{Deps: (&Deps{Home: home, AgentName: "main", SessionStore: sessions}).WithConfig(cfg), FileResolver: PathResolver{}}
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	return r, sessions
}

// TestSideQuestionRequestStartsLikeTheConversation pins why a side question
// reuses the provider's cache: it reaches the model as the conversation's own
// next request would — the same system prompt, injected context, history and
// tools, byte for byte — with the question behind the instruction where the
// next input would go. It also pins the two things that keep the exchange out
// of the conversation: nothing is written to the transcript, and the request
// runs muted under its own query source.
func TestSideQuestionRequestStartsLikeTheConversation(t *testing.T) {
	ctx := context.Background()
	const sid = "cli-btw-prefix"
	model := &sideQuestionScriptLLM{}
	r, sessions := newSideQuestionRunner(t, model, sid)

	// A turn of the conversation, through the whole chain.
	if _, err := RunText(r, llm.WithAgentSessionID(ctx, sid), "and how fast is it?"); err != nil {
		t.Fatal(err)
	}
	turn := model.recorded(t, 0)
	before, err := sessions.ListRecentMessages(ctx, sid, 50)
	if err != nil {
		t.Fatal(err)
	}

	// A foreground sink the side request must not reach, the way a surface's
	// turn installs one.
	deltas := 0
	askCtx := llm.WithStreamSink(ctx, &llm.StreamSink{OnDelta: func(string) { deltas++ }})
	res, err := AskSideQuestion(askCtx, r, sid, "why that approach?", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Answer != "plain answer" || res.ToolCalled || res.CutOff {
		t.Fatalf("result = %+v, want the plain text answer", res)
	}
	side := model.recorded(t, model.count()-1)

	// Everything the turn's request carried, the side request carries too. The
	// engine writes the turn's rows as each block ends, so the side request
	// carries the answer that turn produced after the turn's own request.
	if len(side.messages) != len(turn.messages)+2 {
		t.Fatalf("side request has %d messages, want the turn's %d plus the stored answer and the question", len(side.messages), len(turn.messages))
	}
	for i := 0; i < len(turn.messages); i++ {
		want, _ := json.Marshal(turn.messages[i])
		got, _ := json.Marshal(side.messages[i])
		if string(want) != string(got) {
			t.Fatalf("message %d differs:\nturn: %s\nside: %s", i, want, got)
		}
	}
	if answer := side.messages[len(turn.messages)]; answer.Role != llm.RoleAssistant || answer.TextContent() != "plain answer" {
		t.Fatalf("side request message %d = (%s, %q), want the turn's stored answer", len(turn.messages), answer.Role, answer.TextContent())
	}
	question := side.messages[len(side.messages)-1]
	if question.Role != llm.RoleUser || !strings.HasSuffix(question.TextContent(), "\n\nwhy that approach?") {
		t.Fatalf("the question must end the side request behind the instruction, got (%s) %q", question.Role, question.TextContent())
	}
	if !strings.HasPrefix(question.TextContent(), SideQuestionPrompt) {
		t.Fatal("the side request's last message does not start with the side-question instruction")
	}
	if strings.Join(toolNames(side.tools), ",") != strings.Join(toolNames(turn.tools), ",") || len(side.tools) == 0 {
		t.Fatalf("side tools %v differ from the turn's %v", toolNames(side.tools), toolNames(turn.tools))
	}
	// Out of the conversation: the transcript is what it was, the foreground
	// sink heard nothing, and the request ran as its own source.
	after, err := sessions.ListRecentMessages(ctx, sid, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("the side question wrote to the transcript: %d rows before, %d after", len(before), len(after))
	}
	if deltas != 0 {
		t.Fatalf("the side request reached the foreground sink %d times", deltas)
	}
	if got := QuerySourceFromContext(side.ctx); got != SideQuestionSource {
		t.Fatalf("query source = %q, want %q", got, SideQuestionSource)
	}
	if sink := llm.StreamSinkFrom(side.ctx); sink == nil || sink.OnDelta != nil {
		t.Fatalf("the side request's stream is not muted: %+v", sink)
	}
}

// TestSideQuestionReplaysEarlierExchangesBeforeTheQuestion pins a follow-up's
// context: each kept exchange is a user turn and an assistant turn right before
// the question.
func TestSideQuestionReplaysEarlierExchangesBeforeTheQuestion(t *testing.T) {
	ctx := context.Background()
	const sid = "cli-btw-history"
	model := &sideQuestionScriptLLM{}
	r, _ := newSideQuestionRunner(t, model, sid)
	prior := []SideExchange{{Question: "what is a btw?", Answer: "a side question"}, {Question: "  ", Answer: "dropped"}, {Question: "kept?", Answer: "  "}}
	if _, err := AskSideQuestion(ctx, r, sid, "and the second one?", prior); err != nil {
		t.Fatal(err)
	}
	side := model.recorded(t, 0)
	// The chain's own context sits ahead of the conversation; what this test
	// pins is the tail: the one complete exchange, then the question. An
	// exchange with a blank side is not replayed at all.
	tail := side.messages[len(side.messages)-3:]
	if ex := tail[0]; ex.Role != llm.RoleUser || ex.TextContent() != "what is a btw?" {
		t.Fatalf("exchange question = (%s) %q", ex.Role, ex.TextContent())
	}
	if ex := tail[1]; ex.Role != llm.RoleAssistant || ex.TextContent() != "a side question" {
		t.Fatalf("exchange answer = (%s) %q", ex.Role, ex.TextContent())
	}
	if last := tail[2]; last.Role != llm.RoleUser || !strings.HasSuffix(last.TextContent(), "\n\nand the second one?") {
		t.Fatalf("the question must be last, got (%s) %q", last.Role, last.TextContent())
	}
	for _, msg := range side.messages {
		if strings.Contains(msg.TextContent(), "dropped") || strings.Contains(msg.TextContent(), "kept?") {
			t.Fatalf("an exchange with a blank side was replayed: %q", msg.TextContent())
		}
	}
}

// TestSideQuestionAnswersAnUnansweredCallWithAPlaceholder pins a question
// asked while the conversation waits: a call stored without its result — one
// still executing, or one an approval gate is holding — gets a placeholder
// result in the side request alone, and the stored row is left alone for the
// replay that resumes it (no repair runs on this read).
func TestSideQuestionAnswersAnUnansweredCallWithAPlaceholder(t *testing.T) {
	ctx := context.Background()
	const sid = "cli-btw-pending"
	model := &sideQuestionScriptLLM{}
	r, sessions := newSideQuestionRunner(t, model, sid)
	pending := llm.AssistantMessage(nil,
		llm.ToolCall{ID: "call-done", Function: llm.FunctionCall{Name: "read_file", Arguments: "{}"}},
		llm.ToolCall{ID: "call-gated", Function: llm.FunctionCall{Name: "shell", Arguments: "{}"}})
	// A gate's snapshot is written without a run of its own.
	if err := sessions.AppendNewMessages(ctx, sid, "", []llm.Message{pending, llm.ToolResultMessage("call-done", llm.Text("file contents"))}, "", ""); err != nil {
		t.Fatal(err)
	}
	before, err := sessions.ListRecentMessages(ctx, sid, 50)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AskSideQuestion(ctx, r, sid, "why open a shell?", nil); err != nil {
		t.Fatal(err)
	}
	side := model.recorded(t, 0)
	// The chain's own context sits ahead of the conversation; what this test
	// pins is the tail: one placeholder for the gated call, then the question.
	tail := side.messages[len(side.messages)-2:]
	if ph := tail[0]; ph.Role != llm.RoleTool || ph.ToolCallID != "call-gated" || ph.TextContent() != sideQuestionPendingResult {
		t.Fatalf("placeholder = (%s, %s, %q)", ph.Role, ph.ToolCallID, ph.TextContent())
	}
	if last := tail[1]; !strings.HasSuffix(last.TextContent(), "why open a shell?") {
		t.Fatalf("the question must be last, got %q", last.TextContent())
	}
	after, err := sessions.ListRecentMessages(ctx, sid, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("the side question changed the stored conversation: %d rows before, %d after", len(before), len(after))
	}
	for i := range before {
		if after[i].RowID != before[i].RowID || after[i].Content != before[i].Content || after[i].PartsJSON != before[i].PartsJSON {
			t.Fatalf("stored message %d changed:\nbefore: %+v\nafter:  %+v", i, before[i], after[i])
		}
	}
}

// TestWithSideQuestionPendingResults is the pure half: missing results are
// inserted at their own batch's boundary, including mid-history, while orphan
// and duplicate results stay out of this request alone.
func TestWithSideQuestionPendingResults(t *testing.T) {
	calls := llm.AssistantMessage(nil, llm.ToolCall{ID: "a", Function: llm.FunctionCall{Name: "read_file"}}, llm.ToolCall{ID: "b", Function: llm.FunctionCall{Name: "shell"}})
	complete := []llm.Message{calls, llm.ToolResultMessage("a", llm.Text("1")), llm.ToolResultMessage("b", llm.Text("2"))}
	if got := withSideQuestionPendingResults(complete); len(got) != 3 {
		t.Fatalf("a complete list gained messages: %d", len(got))
	}
	if got := withSideQuestionPendingResults(nil); got != nil {
		t.Fatalf("nil became %+v", got)
	}
	plain := []llm.Message{llm.UserMessage(llm.Text("hi")), llm.AssistantMessage([]llm.ContentPart{llm.Text("hello")})}
	if got := withSideQuestionPendingResults(plain); len(got) != 2 {
		t.Fatalf("a list with no tool call gained messages: %d", len(got))
	}
	// Both calls unanswered: two placeholders, in the assistant's order.
	got := withSideQuestionPendingResults([]llm.Message{llm.UserMessage(llm.Text("hi")), calls})
	if len(got) != 4 || got[2].ToolCallID != "a" || got[3].ToolCallID != "b" {
		t.Fatalf("unanswered calls: %+v", got)
	}
	for _, msg := range got[2:] {
		if msg.Role != llm.RoleTool || msg.TextContent() != sideQuestionPendingResult {
			t.Fatalf("placeholder = (%s, %q)", msg.Role, msg.TextContent())
		}
	}
	buried := []llm.Message{
		calls,
		llm.ToolResultMessage("a", llm.Text("1")),
		llm.ToolResultMessage("orphan", llm.Text("not in this batch")),
		llm.ToolResultMessage("a", llm.Text("duplicate")),
		llm.UserMessage(llm.Text("next turn")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("later answer")}),
	}
	got = withSideQuestionPendingResults(buried)
	if len(got) != 5 || got[0].Role != llm.RoleAssistant || got[1].ToolCallID != "a" ||
		got[2].ToolCallID != "b" || got[2].TextContent() != sideQuestionPendingResult ||
		got[3].Role != llm.RoleUser || got[4].Role != llm.RoleAssistant {
		t.Fatalf("mid-history projection = %+v", got)
	}
}

// TestSideQuestionReportsToolCallAndCutOff pins what the engine's board decides
// on: a response that asked for a tool, and one the output budget ended.
func TestSideQuestionReportsToolCallAndCutOff(t *testing.T) {
	ctx := context.Background()
	const sid = "cli-btw-flags"
	model := &sideQuestionScriptLLM{reply: func(n int) *llm.Result {
		if n == 0 {
			msg := llm.AssistantMessage(nil, llm.ToolCall{ID: "c1", Function: llm.FunctionCall{Name: "read_file", Arguments: "{}"}})
			return &llm.Result{Message: &msg}
		}
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("cut shor")})
		return &llm.Result{Message: &msg, StopReason: llm.StopReasonOutputLimit}
	}}
	r, _ := newSideQuestionRunner(t, model, sid)
	toolCalled, err := AskSideQuestion(ctx, r, sid, "read the file?", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !toolCalled.ToolCalled || toolCalled.Answer != "" || toolCalled.CutOff {
		t.Fatalf("tool-calling response = %+v", toolCalled)
	}
	cutOff, err := AskSideQuestion(ctx, r, sid, "long answer please", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !cutOff.CutOff || cutOff.Answer != "cut shor" || cutOff.ToolCalled {
		t.Fatalf("cut-off response = %+v", cutOff)
	}
}

// TestAskSideQuestionRefusesWhatItCannotAsk pins the refusals before any
// request is made.
func TestAskSideQuestionRefusesWhatItCannotAsk(t *testing.T) {
	ctx := context.Background()
	model := &sideQuestionScriptLLM{}
	r, _ := newSideQuestionRunner(t, model, "cli-btw-refuse")
	if _, err := AskSideQuestion(ctx, r, "cli-btw-refuse", "   ", nil); err == nil {
		t.Fatal("a blank question was sent")
	}
	if _, err := AskSideQuestion(ctx, r, "  ", "why?", nil); err == nil {
		t.Fatal("a question without a conversation was sent")
	}
	if _, err := AskSideQuestion(ctx, &Runner{}, "cli-btw-refuse", "why?", nil); !errors.Is(err, ErrSideQuestionNotLoaded) {
		t.Fatalf("an unloaded runner answered %v, want ErrSideQuestionNotLoaded", err)
	}
	if model.count() != 0 {
		t.Fatalf("a refused question reached the model %d times", model.count())
	}
	// A failed request is the request's own error.
	failing := &sideQuestionScriptLLM{err: errors.New("provider down")}
	loaded, _ := newSideQuestionRunner(t, failing, "cli-btw-fail")
	if _, err := AskSideQuestion(ctx, loaded, "cli-btw-fail", "why?", nil); err == nil || err.Error() != "provider down" {
		t.Fatalf("a failed request came back as %v", err)
	}
}
```
<!-- END FILE pkg/run/side_question_test.go -->

`pkg/run/side_question_test.go` 的 `newSideQuestionRunner` 照抄
`pkg/run/compaction_test.go` 的 `TestConversationSummaryRequestStartsLikeTheConversation` 的
夹具；`modelRowsForTest`、`SetLLMOverrideForTest`、`toolNames`、`PathResolver` 都是
`pkg/run` 测试里现成的。

`pkg/process/worker_cli_test.go` 的现有 `scriptedReply` 增加一个可选字段，供真实 OpenAI
兼容客户端的截断测试使用（不改默认行为）：

<!-- BEGIN EDIT scripted-finish-reason pkg/process/worker_cli_test.go -->
**Find**（在 `pkg/process/worker_cli_test.go` 中恰好出现一次）：

```golang
type scriptedReply struct {
	text     string
	toolName string
	toolArgs string
	fail     bool
}
```

**Replace with**：

```golang
type scriptedReply struct {
	text         string
	toolName     string
	toolArgs     string
	fail         bool
	finishReason string
}
```
<!-- END EDIT scripted-finish-reason -->

<!-- BEGIN EDIT scripted-finish-wire pkg/process/worker_cli_test.go -->
**Find**（在 `pkg/process/worker_cli_test.go` 中恰好出现一次）：

```golang
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-scripted", "object": "chat.completion", "created": 1, "model": "gpt-test",
			"choices": []map[string]any{{"index": 0, "message": msg, "finish_reason": "stop"}},
```

**Replace with**：

```golang
		finishReason := reply.finishReason
		if finishReason == "" {
			finishReason = "stop"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-scripted", "object": "chat.completion", "created": 1, "model": "gpt-test",
			"choices": []map[string]any{{"index": 0, "message": msg, "finish_reason": finishReason}},
```
<!-- END EDIT scripted-finish-wire -->

**Verify**:

```bash
gofmt -l pkg/run                                    # 不打印任何文件
go vet -tags fts5 ./pkg/run/                        # exit 0，无输出
go test -tags fts5 -count=1 ./pkg/run -run 'SideQuestion' -v | grep -E '^(--- |ok|FAIL)'
```

预期：`TestSideQuestionRequestStartsLikeTheConversation`、
`TestSideQuestionReplaysEarlierExchangesBeforeTheQuestion`、
`TestSideQuestionAnswersAnUnansweredCallWithAPlaceholder`、
`TestWithSideQuestionPendingResults`、`TestSideQuestionReportsToolCallAndCutOff`、
`TestAskSideQuestionRefusesWhatItCannotAsk` 六个 `--- PASS`，最后 `ok`。

### Step 4: `pkg/process`——组合根把两端接起来

`pkg/process/side_question.go` 是 surface 装到 `turn.Service` 上的那个函数：把 board 的问答
翻成 `run` 的形状，在会话自己的 runner 上发请求，再把结果翻回去。

<!-- BEGIN FILE pkg/process/side_question.go -->
```golang
// Side questions (/btw): the composition root's wiring between the engine's
// side-question board (turn.Service) and the conversation's own request chain
// (run.AskSideQuestion).
package process

import (
	"context"
	"errors"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// SideQuestionAsker is the side-question request a surface installs on its
// turn.Service (turn.SideQuestionConfig.Ask). The question rides the
// conversation's own runner — the pooled project runner when the conversation
// has one — so it starts with the same prefix that conversation's turns do.
//
// A conversation that has not run yet may sit on a runner nobody loaded — a
// fresh chat in the web or the panel, whose first turn would load it. The
// question loads it once, the way that turn would; a runner that stays
// unloaded is reported, never swapped for another.
func (env *Environment) SideQuestionAsker() turn.SideQuestionAskFunc {
	return func(ctx context.Context, sessionID, question string, prior []turn.SideExchange) (turn.SideQuestionReply, error) {
		if env == nil || env.Runner == nil {
			return turn.SideQuestionReply{}, errors.New("side question: no runner is loaded")
		}
		sessionID = strings.TrimSpace(sessionID)
		if sessionID == "" {
			return turn.SideQuestionReply{}, run.ErrSideQuestionNotLoaded
		}
		r, err := env.RunnerForTurn(ctx, sessionID)
		if err != nil {
			// A project runner that cannot be resolved is the same refusal a
			// normal turn gets. Never paper over it with the base runner.
			return turn.SideQuestionReply{}, err
		}
		res, err := run.AskSideQuestion(ctx, r, sessionID, question, sideExchangesForRun(prior))
		if errors.Is(err, run.ErrSideQuestionNotLoaded) && r != nil {
			if loadErr := r.Load(); loadErr != nil {
				return turn.SideQuestionReply{}, loadErr
			}
			res, err = run.AskSideQuestion(ctx, r, sessionID, question, sideExchangesForRun(prior))
		}
		if err != nil {
			return turn.SideQuestionReply{}, err
		}
		return turn.SideQuestionReply{Answer: res.Answer, ToolCalled: res.ToolCalled, CutOff: res.CutOff}, nil
	}
}

// sideExchangesForRun carries the board's exchanges into the request's own
// shape: the two packages are siblings and share no type.
func sideExchangesForRun(prior []turn.SideExchange) []run.SideExchange {
	out := make([]run.SideExchange, 0, len(prior))
	for _, ex := range prior {
		out = append(out, run.SideExchange{Question: ex.Question, Answer: ex.Answer})
	}
	return out
}
```
<!-- END FILE pkg/process/side_question.go -->

<!-- BEGIN FILE pkg/process/side_question_test.go -->
```golang
package process

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// The side-question request a surface installs (plan 540) runs the question on
// the conversation's own runner, through its real provider chain: the request
// the provider receives carries the earlier exchanges and the question, and
// the reply comes back in the engine's shape.
func TestSideQuestionAskerRunsTheQuestionOnTheConversationRunner(t *testing.T) {
	env, srv := envWithScriptedLLM(t, []scriptedReply{{text: "a side answer"}})
	ask := env.SideQuestionAsker()
	reply, err := ask(context.Background(), "s-btw", "why this approach?", []turn.SideExchange{{Question: "earlier?", Answer: "an earlier answer"}})
	if err != nil {
		t.Fatal(err)
	}
	if reply != (turn.SideQuestionReply{Answer: "a side answer"}) {
		t.Fatalf("reply = %+v", reply)
	}
	bodies := srv.requestBodies()
	if len(bodies) != 1 {
		t.Fatalf("the provider received %d requests, want 1", len(bodies))
	}
	for _, want := range []string{"earlier?", "an earlier answer", "why this approach?"} {
		if !strings.Contains(bodies[0], want) {
			t.Fatalf("the side request lacks %q:\n%s", want, bodies[0])
		}
	}
	// A second question reads the first one's exchange: the board keeps it,
	// and the asker carries it into the request.
	if _, err := ask(context.Background(), "s-btw", "and the second one?", []turn.SideExchange{{Question: "why this approach?", Answer: "a side answer"}}); err != nil {
		t.Fatal(err)
	}
	bodies = srv.requestBodies()
	if len(bodies) != 2 || !strings.Contains(bodies[1], "and the second one?") || !strings.Contains(bodies[1], "a side answer") {
		t.Fatalf("the second side request = %q", bodies)
	}
}

// TestSideQuestionAskerDoesNotContinueAfterAnOutputLimit goes through the
// real OpenAI-compatible client: finish_reason=length is the one response this
// side question wants, not the first of up to 100 continuation requests.
func TestSideQuestionAskerDoesNotContinueAfterAnOutputLimit(t *testing.T) {
	env, srv := envWithScriptedLLM(t, []scriptedReply{
		{text: "cut short", finishReason: "length"},
		{text: "this continuation must not be requested"},
	})
	reply, err := env.SideQuestionAsker()(context.Background(), "s-btw-length", "long answer please", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reply.CutOff || reply.Answer != "cut short" || reply.ToolCalled {
		t.Fatalf("reply = %+v", reply)
	}
	if bodies := srv.requestBodies(); len(bodies) != 1 {
		t.Fatalf("the provider received %d requests, want exactly 1: %q", len(bodies), bodies)
	}
}

// TestSideQuestionAskerRefusesWhatItCannotAsk: no environment, no runner and
// no conversation are reported, never answered from another runner.
func TestSideQuestionAskerRefusesWhatItCannotAsk(t *testing.T) {
	ask := (*Environment)(nil).SideQuestionAsker()
	if _, err := ask(context.Background(), "s", "why?", nil); err == nil || err.Error() != "side question: no runner is loaded" {
		t.Fatalf("no environment answered %v", err)
	}
	if _, err := (&Environment{}).SideQuestionAsker()(context.Background(), "s", "why?", nil); err == nil || err.Error() != "side question: no runner is loaded" {
		t.Fatalf("no runner answered %v", err)
	}
	// No conversation: refused before any runner is asked for.
	ask = (&Environment{Runner: &run.Runner{}}).SideQuestionAsker()
	if _, err := ask(context.Background(), "", "why?", nil); !errors.Is(err, run.ErrSideQuestionNotLoaded) {
		t.Fatalf("no conversation answered %v", err)
	}
	if got := sideExchangesForRun(nil); got == nil || len(got) != 0 {
		t.Fatalf("no exchanges became %#v, want an empty list", got)
	}
}

func bindSideQuestionProject(t *testing.T, env *Environment, sessionID, root string) {
	t.Helper()
	ctx := context.Background()
	if err := env.deps().SessionStore.Ensure(ctx, sessionID, sessionID); err != nil {
		t.Fatal(err)
	}
	projects := state.NewProjectStore(env.SQL, env.deps().AgentName)
	proj, err := projects.Create(ctx, state.CreateProjectInput{Name: "proj-" + sessionID, Root: root, ProjectKey: state.ProjectKeyForRoot(root)})
	if err != nil {
		t.Fatal(err)
	}
	// Bind at the store only: a bad root must reach RunnerForTurn, not be
	// rejected early by the pool's eager pre-build in this fixture.
	if err := projects.BindSession(ctx, sessionID, proj.ID); err != nil {
		t.Fatal(err)
	}
	env.EnsureRunnerPool()
}

func TestSideQuestionAskerRefusesAProjectlessGatewaySession(t *testing.T) {
	env, srv := envWithScriptedLLM(t, []scriptedReply{{text: "must not run"}})
	env.noLaunchProject = true
	if err := env.deps().SessionStore.Ensure(context.Background(), "s-no-project", "s-no-project"); err != nil {
		t.Fatal(err)
	}
	_, err := env.SideQuestionAsker()(context.Background(), "s-no-project", "why?", nil)
	if !errors.Is(err, ErrSessionHasNoProject) {
		t.Fatalf("error = %v, want ErrSessionHasNoProject", err)
	}
	if bodies := srv.requestBodies(); len(bodies) != 0 {
		t.Fatalf("provider was asked %d times: %q", len(bodies), bodies)
	}
}

func TestSideQuestionAskerRefusesAMissingProjectDirectory(t *testing.T) {
	env, srv := envWithScriptedLLM(t, []scriptedReply{{text: "must not run"}})
	root := t.TempDir()
	bindSideQuestionProject(t, env, "s-missing-dir", root)
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	_, err := env.SideQuestionAsker()(context.Background(), "s-missing-dir", "why?", nil)
	var missing ErrSessionDirectoryMissing
	if !errors.As(err, &missing) {
		t.Fatalf("error = %v, want ErrSessionDirectoryMissing", err)
	}
	if bodies := srv.requestBodies(); len(bodies) != 0 {
		t.Fatalf("provider was asked %d times: %q", len(bodies), bodies)
	}
}

func TestSideQuestionAskerRefusesABrokenProjectRunner(t *testing.T) {
	env, srv := envWithScriptedLLM(t, []scriptedReply{{text: "must not run"}})
	root := t.TempDir()
	bindSideQuestionProject(t, env, "s-broken-runner", root)
	// Force the real buildEntryLocked error branch instead of assuming a
	// regular-file root must fail (os.Stat accepts it).
	cfg := env.Deps.Config()
	env.Deps.SetConfig(nil)
	_, err := env.SideQuestionAsker()(context.Background(), "s-broken-runner", "why?", nil)
	env.Deps.SetConfig(cfg)
	if err == nil {
		t.Fatal("a project runner with no environment config answered the question")
	}
	if bodies := srv.requestBodies(); len(bodies) != 0 {
		t.Fatalf("provider was asked %d times: %q", len(bodies), bodies)
	}
}
```
<!-- END FILE pkg/process/side_question_test.go -->

测试用 `pkg/process/worker_cli_test.go` 里现成的 `envWithScriptedLLM`（一个真跑的 OpenAI
兼容假服务），所以这一步证明的是到 provider 的整条链，不是桩。

**Verify**:

```bash
gofmt -l pkg/process                                # 不打印任何文件
go vet -tags fts5 ./pkg/process/                    # exit 0，无输出
go test -tags fts5 -count=1 ./pkg/process -run 'SideQuestion' -v | grep -E '^(--- |ok|FAIL)'
```

预期：六个用例 `--- PASS`，`ok`。

### Step 5: `pkg/gateway`——REST 接口、slash 端口、装配

新建 REST 文件。文件名是 `btw_api.go` 而不是 `side_questions_api.go`：
`TestFileNamesHaveAtMostTwoUnderscores` 连 `_test` 一起数，`side_questions_api_test.go`
有三个下划线，dry run 时就是被这条守卫拦下的。

<!-- BEGIN FILE pkg/gateway/btw_api.go -->
```golang
// Side questions API (/btw, plan 540): ask one beside a conversation, read the
// ones it kept, and clear them. The web page and the VS Code panel both call
// these — a side question is asked while the conversation's turn may still be
// running, when the chat socket's inbox is busy for the whole run, so it rides
// REST.
//
// Authentication is the control plane's own (the /api prefix through
// ControlPlaneHTTPMiddleware); there is no second ACL here.
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

const (
	// sideQuestionBodyLimit bounds the ask request's body: a question of at
	// most sideQuestionMaxBytes plus its JSON framing.
	sideQuestionBodyLimit = 64 << 10
	// sideQuestionMaxBytes is the most a question may carry.
	sideQuestionMaxBytes = 16 << 10
)

// errSideQuestionRequired refuses a missing or blank question.
var errSideQuestionRequired = errors.New("question must not be blank")

// sideQuestionAPIReady answers the route's conversation id and the engine, or
// writes the refusal. The engine is nil only in a test that built none.
func (s *Server) sideQuestionAPIReady(w http.ResponseWriter, r *http.Request) (string, bool) {
	if s == nil || s.Core == nil {
		writeJSONStatus(w, http.StatusServiceUnavailable, map[string]any{
			"error": "engine_unavailable", "message": "the turn engine is not available",
		})
		return "", false
	}
	sid := pathParam(r, "id")
	if sid == "" {
		http.NotFound(w, r)
		return "", false
	}
	return sid, true
}

// handleSideQuestionAsk answers POST /api/chat/sessions/:id/side-questions with
// {"question": "…"}. It returns when the question is answered, fails or is
// withdrawn — a client abandons it by cancelling the request — with the
// outcome the engine settled on: status answered, synthetic, failed, cancelled
// or busy, and the text to show for it. A batch conversation's viewer is
// refused by the route (batchReadOnly).
func (s *Server) handleSideQuestionAsk(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid, ok := s.sideQuestionAPIReady(w, r)
	if !ok {
		return
	}
	question, err := readSideQuestion(w, r)
	if err != nil {
		code := "invalid_body"
		if errors.Is(err, errSideQuestionRequired) {
			code = "invalid_question"
		}
		writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": code, "message": err.Error()})
		return
	}
	writeJSON(w, s.Core.AskSideQuestion(r.Context(), sid, question))
}

// readSideQuestion decodes the ask body. question must be present, non-blank
// after trimming, and at most sideQuestionMaxBytes long.
func readSideQuestion(w http.ResponseWriter, r *http.Request) (string, error) {
	var body struct {
		Question *string `json:"question"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, sideQuestionBodyLimit))
	if err := dec.Decode(&body); err != nil {
		if errors.Is(err, io.EOF) {
			return "", errSideQuestionRequired
		}
		return "", fmt.Errorf("request body is not a JSON object: %v", err)
	}
	if body.Question == nil {
		return "", errSideQuestionRequired
	}
	question := strings.TrimSpace(*body.Question)
	if question == "" {
		return "", errSideQuestionRequired
	}
	if len(question) > sideQuestionMaxBytes {
		return "", fmt.Errorf("question is longer than %d bytes", sideQuestionMaxBytes)
	}
	return question, nil
}

// handleSideQuestionsList answers GET /api/chat/sessions/:id/side-questions
// with the conversation's kept exchanges — oldest first — and the question
// still being answered, if any: what a page that opens, or reopens, starts
// its panel from. exchanges is always a list.
func (s *Server) handleSideQuestionsList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid, ok := s.sideQuestionAPIReady(w, r)
	if !ok {
		return
	}
	snap := s.Core.SideQuestions(sid)
	if snap.Exchanges == nil {
		snap.Exchanges = []turn.SideExchange{}
	}
	writeJSON(w, snap)
}

// handleSideQuestionsClear answers DELETE /api/chat/sessions/:id/side-questions:
// the conversation's kept exchanges are dropped. A question still being
// answered is not touched; only what was kept is dropped.
func (s *Server) handleSideQuestionsClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid, ok := s.sideQuestionAPIReady(w, r)
	if !ok {
		return
	}
	s.Core.ClearSideQuestions(sid)
	writeJSON(w, map[string]any{"ok": true})
}

// AskSideQuestion is the side-question port the engine's /btw calls on this
// surface (turn.SideQuestionHandler): a /btw line that reached the chat
// socket as a message — a client with no panel of its own — is answered in
// its slash reply.
func (s *Server) AskSideQuestion(ctx context.Context, sessionID, question string) turn.SideQuestionOutcome {
	if s == nil || s.Core == nil {
		return turn.SideQuestionOutcome{Status: turn.SideQuestionFailed, Question: question, Response: turn.SideQuestionNoService}
	}
	return s.Core.AskSideQuestion(ctx, sessionID, question)
}
```
<!-- END FILE pkg/gateway/btw_api.go -->

在 compact 路由之后注册三条路由（路由注册集中在 `pkg/gateway/api_routes.go`）：

<!-- BEGIN EDIT routes pkg/gateway/api_routes.go -->
**Find**（在 `pkg/gateway/api_routes.go` 中恰好出现一次）：

```golang
	chatSessions.Post("/:id/compact", s.batchReadOnly(s.handleSessionCompact))
```

**Replace with**：

```golang
	chatSessions.Post("/:id/compact", s.batchReadOnly(s.handleSessionCompact))
	// Side questions (/btw, plan 540): asked over REST because the chat
	// socket's inbox is busy for the whole run a question is asked beside.
	// The page and the VS Code panel both read and clear the kept ones here.
	chatSessions.Post("/:id/side-questions", s.batchReadOnly(s.handleSideQuestionAsk))
	chatSessions.Get("/:id/side-questions", s.handleSideQuestionsList)
	chatSessions.Delete("/:id/side-questions", s.batchReadOnly(s.handleSideQuestionsClear))
```
<!-- END EDIT routes -->

让 chat socket 的 slash 路径带上端口（`Server` 自己实现了 `turn.SideQuestionHandler`）：

<!-- BEGIN EDIT gateway-slash-context-port pkg/gateway/server.go -->
**Find**（在 `pkg/gateway/server.go` 中恰好出现一次）：

```golang
		Agent:            s,
		Memories:         s,
	}
	surface, err := slashExecutionSurfaceForChannel(channel)
```

**Replace with**：

```golang
		Agent:            s,
		Memories:         s,
		SideQuestion:     s,
	}
	surface, err := slashExecutionSurfaceForChannel(channel)
```
<!-- END EDIT gateway-slash-context-port -->

让精确的 `/btw` 读取真实会话来源（其他 slash 不增加查询）。空来源仍是 webchat；
无会话行也按 webchat，读取失败则明确失败而不是猜：

<!-- BEGIN EDIT gateway-sql-import pkg/gateway/server.go -->
**Find**（在 `pkg/gateway/server.go` 中恰好出现一次）：

```golang
import (
	"context"
	"encoding/json"
```

**Replace with**：

```golang
import (
	"context"
	"database/sql"
	"encoding/json"
```
<!-- END EDIT gateway-sql-import -->

<!-- BEGIN EDIT gateway-session-source pkg/gateway/server.go -->
**Find**（在 `pkg/gateway/server.go` 中恰好出现一次）：

```golang
	surface, err := slashExecutionSurfaceForChannel(channel)
```

**Replace with**：

```golang
	if opts.SessionSource != "" {
		execCtx.SessionSource = opts.SessionSource
	}
	if opts.SessionSource == "" {
		fields := strings.Fields(content)
		if len(fields) > 0 && strings.EqualFold(fields[0], "/btw") {
			sourceCtx := opts.CommandContext
			if sourceCtx == nil {
				sourceCtx = context.Background()
			}
			source, sourceErr := s.sessionSource(sourceCtx, sessionID)
			if sourceErr != nil && !errors.Is(sourceErr, sql.ErrNoRows) {
				return slashCommandResult{Handled: true, Reply: "Could not read the conversation type: " + sourceErr.Error()}
			}
			if sourceErr == nil && strings.TrimSpace(source) != "" {
				execCtx.SessionSource = source
			}
		}
	}
	surface, err := slashExecutionSurfaceForChannel(channel)
```
<!-- END EDIT gateway-session-source -->

在 `BuildCoreServer` 里装配。装在这里，web 页面和 VS Code 面板同时得到：

<!-- BEGIN EDIT gateway-wiring pkg/gateway/serve_run.go -->
**Find**（在 `pkg/gateway/serve_run.go` 中恰好出现一次）：

```golang
	core.SetPromptSuggestions(gw.promptSuggestionConfig())
```

**Replace with**：

```golang
	core.SetPromptSuggestions(gw.promptSuggestionConfig())
	// /btw (plan 540): the engine keeps each conversation's side questions,
	// and the request one is answered by rides the conversation's own runner.
	// Installed here, the same wiring serves the web page and the VS Code
	// panel.
	core.SetSideQuestions(turn.SideQuestionConfig{Ask: h.SideQuestionAsker()})
```
<!-- END EDIT gateway-wiring -->

<!-- BEGIN FILE pkg/gateway/btw_api_test.go -->
```golang
// The side questions API (plan 540), end to end on the production wiring: the
// REST routes on the production route table, the engine's board behind them,
// the request on the conversation's own runner, and the slash port a /btw line
// reaches on the chat socket.
package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/mcp"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// gatewaySideQuestionModel is the provider a side question reaches in the
// wiring test: it answers from script and records each request.
type gatewaySideQuestionModel struct {
	mu       sync.Mutex
	requests [][]llm.Message
	answer   string
}

func (m *gatewaySideQuestionModel) Execute(_ context.Context, msgs []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	m.requests = append(m.requests, append([]llm.Message(nil), msgs...))
	m.mu.Unlock()
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text(m.answer)})
	return &llm.Result{Message: &msg}, nil
}

func TestBuildCoreServerServesSideQuestions(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", home)
	model := &gatewaySideQuestionModel{answer: "a side answer"}
	restore := run.SetLLMOverrideForTest(model)
	defer restore()
	// The production shape (the processes API fixture's): a model row in the
	// state table the agent's default_model names, and a process that serves
	// many projects — whose base runner stays unloaded until first used.
	cfgPath := filepath.Join(home, "forebrain.yaml")
	raw := "agents:\n  definitions:\n    main:\n      primary: true\n      default_model: llm-start\n"
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "state"), 0o755); err != nil {
		t.Fatal(err)
	}
	seedDB, err := state.OpenStateFromHome(ctx, home, "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = (&state.LLMModelStore{DB: seedDB}).Create(ctx, state.LLMModel{
		ID: "llm-start", Provider: "deepseek", Model: "deepseek-v4",
		APIKey: "sk-btw-test", BaseURL: "http://127.0.0.1:9/v1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := seedDB.Close(); err != nil {
		t.Fatal(err)
	}
	core, err := BuildCoreServer(ctx, CoreOptions{
		OpenOptions: process.OpenOptions{
			Home:            home,
			ConfigPath:      cfgPath,
			NoLaunchProject: true,
			SessionSource:   "webchat",
			ReplicaKind:     state.RunOwnerKindGateway,
		},
		TurnSessionSource: "web",
		RunSurface:        turn.SurfaceWebChat,
		ExecutorLabel:     "webchat",
		PeerKind:          "gateway",
	})
	if err != nil {
		t.Fatalf("BuildCoreServer: %v", err)
	}
	t.Cleanup(func() {
		core.Close()
		// Open installs process-wide handles over this home that outlive the
		// environment; clearing them keeps a later test in this binary from
		// resolving anything out of a home that is already gone.
		state.SetSectionValidator(nil)
		llm.SetModelOverrides(nil, nil)
		mcp.SetOAuthOverlayStore(nil)
	})
	// A served ordinary conversation needs a real project, just as it needs
	// one for a normal turn. The process still starts with no project of its own.
	projectRoot := t.TempDir()
	if err := core.Server.Sessions.Ensure(ctx, "s1", "s1"); err != nil {
		t.Fatal(err)
	}
	projects := state.NewProjectStore(core.Env.SQL, "main")
	proj, err := projects.Create(ctx, state.CreateProjectInput{Name: "btw-project", Root: projectRoot, ProjectKey: state.ProjectKeyForRoot(projectRoot)})
	if err != nil {
		t.Fatal(err)
	}
	core.Env.EnsureRunnerPool()
	if err := projects.BindSession(ctx, "s1", proj.ID); err != nil {
		t.Fatal(err)
	}
	srv := NewRestServer("")
	core.Server.AttachREST(srv)

	const path = "/api/chat/sessions/s1/side-questions"
	call := func(method, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		srv.Handler.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		return rec
	}
	askOn := func(sessionID string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		path := "/api/chat/sessions/" + sessionID + "/side-questions"
		srv.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"question":"why?"}`)))
		return rec
	}

	// The first question of a conversation nobody has run uses the same
	// bound project runner that its first turn would use.
	rec := call(http.MethodPost, `{"question":"why this approach?"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST = %d %q, want 200", rec.Code, rec.Body.String())
	}
	var out turn.SideQuestionOutcome
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Status != turn.SideQuestionAnswered || !out.Kept || out.Response != "a side answer" || out.Question != "why this approach?" || out.ID == "" {
		t.Fatalf("outcome = %+v", out)
	}

	// The kept exchange reads back, with nothing in flight.
	rec = call(http.MethodGet, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d %q", rec.Code, rec.Body.String())
	}
	var snap turn.SideQuestionSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Exchanges) != 1 || snap.Exchanges[0].Question != "why this approach?" || snap.InFlight != nil {
		t.Fatalf("snapshot = %+v", snap)
	}

	// A /btw line that reached the chat socket as a message is answered
	// through the same port, and its request reads the first exchange.
	// The gateway's own slash path — the one the chat socket runs a message
	// through — with the port the server installs itself.
	line := parseSlashCommandWithOptions(core.Server, "s1", "webchat", "/btw and the second one?", turn.Context{CommandContext: ctx}, nil)
	if !line.Handled || line.Reply != "a side answer" {
		t.Fatalf("slash line = %+v", line)
	}
	if len(model.requests) != 2 {
		t.Fatalf("the model received %d requests, want 2", len(model.requests))
	}
	tail := model.requests[1][len(model.requests[1])-3:]
	if tail[0].Role != llm.RoleUser || tail[0].TextContent() != "why this approach?" ||
		tail[1].Role != llm.RoleAssistant || tail[1].TextContent() != "a side answer" ||
		!strings.HasSuffix(tail[2].TextContent(), "\n\nand the second one?") {
		t.Fatalf("the second request's tail = %+v", tail)
	}

	// A surface's clear empties the history.
	if rec := call(http.MethodDelete, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("DELETE = %d %q", rec.Code, rec.Body.String())
	}
	rec = call(http.MethodGet, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"exchanges":[]`) {
		t.Fatalf("GET after the clear = %d %q", rec.Code, rec.Body.String())
	}

	// A persisted Workshop session reaches the production slash context with
	// its real source, so /btw stays an ordinary skill-turn input and never
	// reaches the side-question port.
	if err := core.Server.Sessions.EnsureAt(ctx, "s-workshop", "s-workshop", state.SessionBirth{Source: state.SessionSourceWorkshop}); err != nil {
		t.Fatal(err)
	}
	workshopLine := parseSlashCommandWithOptions(core.Server, "s-workshop", "webchat", "/btw why?", turn.Context{CommandContext: ctx}, nil)
	if workshopLine.Handled || len(model.requests) != 2 {
		t.Fatalf("Workshop line = %+v, provider requests = %d", workshopLine, len(model.requests))
	}

	// RunnerForTurn's refusal chain is shared, never bypassed with the base
	// runner: no project, a missing directory and a broken project runner all
	// fail before the provider.
	if err := core.Server.Sessions.Ensure(ctx, "s-no-project", "s-no-project"); err != nil {
		t.Fatal(err)
	}
	if rec := askOn("s-no-project"); !strings.Contains(rec.Body.String(), "project") || len(model.requests) != 2 {
		t.Fatalf("project-less POST = %d %q, requests = %d", rec.Code, rec.Body.String(), len(model.requests))
	}
	bind := func(sessionID, root string) {
		t.Helper()
		if err := core.Server.Sessions.Ensure(ctx, sessionID, sessionID); err != nil {
			t.Fatal(err)
		}
		project, createErr := projects.Create(ctx, state.CreateProjectInput{Name: "proj-" + sessionID, Root: root, ProjectKey: state.ProjectKeyForRoot(root)})
		if createErr != nil {
			t.Fatal(createErr)
		}
		if bindErr := projects.BindSession(ctx, sessionID, project.ID); bindErr != nil {
			t.Fatal(bindErr)
		}
	}
	missingRoot := t.TempDir()
	bind("s-missing-dir", missingRoot)
	if err := os.RemoveAll(missingRoot); err != nil {
		t.Fatal(err)
	}
	if rec := askOn("s-missing-dir"); !strings.Contains(rec.Body.String(), "session directory missing") || len(model.requests) != 2 {
		t.Fatalf("missing-directory POST = %d %q, requests = %d", rec.Code, rec.Body.String(), len(model.requests))
	}
	brokenRoot := t.TempDir()
	bind("s-broken-runner", brokenRoot)
	// Force buildEntryLocked's real no-config error, then restore before any
	// assertion or later use of the core.
	cfg := core.Env.Deps.Config()
	core.Env.Deps.SetConfig(nil)
	brokenRec := askOn("s-broken-runner")
	core.Env.Deps.SetConfig(cfg)
	if !strings.Contains(brokenRec.Body.String(), "API error") || len(model.requests) != 2 {
		t.Fatalf("broken-runner POST = %d %q, requests = %d", brokenRec.Code, brokenRec.Body.String(), len(model.requests))
	}

	// The refusals: a missing or blank question, a method the route lacks.
	for _, body := range []string{`{}`, `{"question":"   "}`, ``} {
		if rec := call(http.MethodPost, body); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"invalid_question"`) {
			t.Fatalf("POST %q = %d %q, want 400 invalid_question", body, rec.Code, rec.Body.String())
		}
	}
	if rec := call(http.MethodPut, `{"question":"why?"}`); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("PUT = %d, want 405", rec.Code)
	}
}

// TestSideQuestionsAPIWithoutAnEngine: a server with no turn engine answers
// 503 on every side-question route rather than panicking.
func TestSideQuestionsAPIWithoutAnEngine(t *testing.T) {
	s := &Server{}
	srv := NewRestServer("")
	s.AttachExtraRoutes(srv)
	for method, path := range map[string]string{
		http.MethodPost:   "/api/chat/sessions/s1/side-questions",
		http.MethodGet:    "/api/chat/sessions/s1/side-questions",
		http.MethodDelete: "/api/chat/sessions/s1/side-questions",
	} {
		rec := httptest.NewRecorder()
		srv.Handler.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(`{"question":"why?"}`)))
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "engine_unavailable") {
			t.Fatalf("%s = %d %q, want 503 engine_unavailable", method, rec.Code, rec.Body.String())
		}
	}
	// The slash port says the same thing a surface with no port says.
	out := s.AskSideQuestion(context.Background(), "s1", "why?")
	if out.Status != turn.SideQuestionFailed || out.Response != turn.SideQuestionNoService {
		t.Fatalf("outcome = %+v", out)
	}
}
```
<!-- END FILE pkg/gateway/btw_api_test.go -->

`TestBuildCoreServerServesSideQuestions` 的夹具形状抄 `pkg/gateway/processes_api_test.go`：
状态表里一行模型、`default_model` 指向它、`NoLaunchProject` 进程，另加真实项目绑定。它证明：
路由在生产路由表上；提问走会话自己的项目 runner；Workshop 的生产 `SessionSource` 不会误入
旁路；无项目／目录丢失／runner 构建失败都在 provider 之前拒绝；第二个请求读到第一条问答。

**Verify**:

```bash
gofmt -l pkg/gateway                                # 不打印任何文件
go build -tags fts5 ./...                           # exit 0
go test -tags fts5 -count=1 ./pkg/gateway -run 'SideQuestion' -v | grep -E '^(--- |ok|FAIL)'
```

预期：两个用例 `--- PASS`，`ok`。

### Step 6: `pkg/tui`——只让回退路径成立

先让文本回退复用 `/compact` 已有的可取消 dispatcher。原稿在
`dispatchStreamSlashCommand` 里同步等模型，agent 工作时会冻住绘制、输入和 Ctrl+C；
这些编辑让 `/btw` 与 `/compact` 一样在后台等，Esc/Ctrl+C 只撤回旁路问题：

<!-- BEGIN EDIT tui-cancelable-call pkg/tui/run.go -->
**Find**（在 `pkg/tui/run.go` 中恰好出现一次）：

```golang
			if cmd == "compact" {
				handled, continueRun, slashSubmission, exitRequested = dispatchCancelableStreamSlashCommand(
```

**Replace with**：

```golang
			if cmd == "compact" || cmd == "btw" {
				handled, continueRun, slashSubmission, exitRequested = dispatchCancelableStreamSlashCommand(
```
<!-- END EDIT tui-cancelable-call -->

<!-- BEGIN EDIT tui-cancelable-guard pkg/tui/run.go -->
**Find**（在 `pkg/tui/run.go` 中恰好出现一次）：

```golang
	if cmd != "compact" {
		return false, false, ComposerSubmission{}, false
	}
	// /compact is the one command that runs on its own dispatcher, so the
	// viewer's gate is asked here too rather than only in the shared one.
```

**Replace with**：

```golang
	if cmd != "compact" && cmd != "btw" {
		return false, false, ComposerSubmission{}, false
	}
	// /compact and the plan-540 text fallback for /btw run on this dispatcher,
	// so the viewer's gate is asked here too rather than only in the shared one.
	// Plan 541 makes this path panel-first before using the same fallback.
```
<!-- END EDIT tui-cancelable-guard -->

active-run 的 slash 不经过上面的 idle 调用点，而是在 `dispatchActiveRunInput` 直接调用
`handleActiveRunInput`。在同一个分发入口补上 `/btw`（这个函数已经持有 sig/events/notify
全部通道，不需要改 66 个现有测试调用的签名）：

<!-- BEGIN EDIT tui-active-cancelable pkg/tui/run.go -->
**Find**（在 `pkg/tui/run.go` 中恰好出现一次）：

```golang
	handleActiveRunInput(ctx, session, renderer, tracker, state, clipboard, ev, cmds)
}

// handleSubagentViewEsc is Esc's behavior in a subagent's view (D1): interrupt
```

**Replace with**：

```golang
	if ev.kind == inputEventLine && state != nil && cmds != nil {
		fields := strings.Fields(strings.TrimSpace(ev.line))
		if len(fields) > 0 && strings.EqualFold(strings.TrimSpace(fields[0]), "/btw") {
			// Plan 540's text fallback also runs during a turn. Build the draft
			// before clearing it, then use the same cancellable dispatcher as
			// the idle path; plan 541 makes this branch panel-first.
			state.composer.Text = ev.line
			draft, _ := state.submissionFromCurrentDraft()
			state.resetComposerForActiveRunDraft()
			renderComposerWithState(renderer, state)
			handled, _, _, _ := dispatchCancelableStreamSlashCommand(ctx, sigCh, events, notifyCh, processNotify, cmds, renderer, tracker, state, ev.line, draft)
			if handled {
				return
			}
			state.restoreDraftSubmission(draft)
		}
	}
	handleActiveRunInput(ctx, session, renderer, tracker, state, clipboard, ev, cmds)
}

// handleSubagentViewEsc is Esc's behavior in a subagent's view (D1): interrupt
```
<!-- END EDIT tui-active-cancelable -->

同时把 `dispatchCancelableStreamSlashCommand` 与 `handleBlockingSlashInput` 上方
“Only /compact / /compact is in flight”的注释改成“the blocking slash (/compact, or /btw
before plan 541)”。行为不变：通知继续处理，新的文字留在 composer，Esc/Ctrl+C 取消
`opCtx`，主 turn 不收到这个取消。

<!-- BEGIN EDIT tui-wiring pkg/tui/notify.go -->
**Find**（在 `pkg/tui/notify.go` 中恰好出现一次）：

```golang
		turn.WithPromptSuggestions(s.promptSuggestionConfig(cfg.EffectiveFeatures().PromptSuggestions)),
```

**Replace with**：

```golang
		turn.WithPromptSuggestions(s.promptSuggestionConfig(cfg.EffectiveFeatures().PromptSuggestions)),
		// /btw asks a quick side question beside the conversation (plan 540).
		// The engine keeps the exchanges and the composition root builds the
		// request on the conversation's own runner.
		turn.WithSideQuestions(turn.SideQuestionConfig{Ask: env.SideQuestionAsker()}),
```
<!-- END EDIT tui-wiring -->

<!-- BEGIN EDIT tui-slash-context-port pkg/tui/chat_session.go -->
**Find**（在 `pkg/tui/chat_session.go` 中恰好出现一次）：

```golang
		Agent:          s,
		Memories:       s,
	}, nil
}
```

**Replace with**：

```golang
		Agent:          s,
		Memories:       s,
		SideQuestion:   s,
	}, nil
}
```
<!-- END EDIT tui-slash-context-port -->

端口本身和它的测试放进**自己的配对文件**，不往 `chat_slash.go` / `chat_slash_test.go` 里加：
那两个文件正被别的计划重排（计划 535 刚把 `chat_session_test.go` 拆散），而仓库的规则是
`X_test.go` 必须挨着 `X.go`。

<!-- BEGIN FILE pkg/tui/btw_fallback.go -->
```golang
// The terminal's text fallback for /btw (plan 540): the engine's side-question
// port on this surface. The terminal's own panel is plan 541; this is the
// answer a /btw line gets when no panel can open, and the one a client of the
// terminal's channel gets from the gateway's slash path.
package tui

import (
	"context"

	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// AskSideQuestion is the side-question port the engine's /btw calls on this
// surface (turn.SideQuestionHandler). It blocks until the answer lands, as the
// engine's command path expects (see /compact).
func (s *ChatSession) AskSideQuestion(ctx context.Context, sessionID, question string) turn.SideQuestionOutcome {
	if s == nil || s.Core == nil {
		return turn.SideQuestionOutcome{Status: turn.SideQuestionFailed, Question: question, Response: turn.SideQuestionNoService}
	}
	return s.Core.AskSideQuestion(ctx, sessionID, question)
}
```
<!-- END FILE pkg/tui/btw_fallback.go -->

<!-- BEGIN FILE pkg/tui/btw_fallback_test.go -->
```golang
package tui

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// /btw on the terminal reaches the engine's side-question port when no panel
// can open (plan 540): the slash context carries the session as that port, and
// the port answers from the engine's board.
func TestBtwFallsBackToTheEngineSideQuestionPort(t *testing.T) {
	ctx := context.Background()
	cs := sessionEnv{Home: t.TempDir()}.session()
	asked := 0
	cs.Core = turn.New(turn.WithSideQuestions(turn.SideQuestionConfig{Ask: func(_ context.Context, sessionID, question string, _ []turn.SideExchange) (turn.SideQuestionReply, error) {
		asked++
		if sessionID != "s1" || question != "why  this?" {
			t.Fatalf("the port was asked (%q, %q)", sessionID, question)
		}
		return turn.SideQuestionReply{Answer: "a side answer"}, nil
	}}))
	slashCtx, err := cs.slashContext(ctx, "s1", "tui")
	if err != nil {
		t.Fatalf("slashContext: %v", err)
	}
	if slashCtx.SideQuestion != turn.SideQuestionHandler(cs) {
		t.Fatal("the slash context does not carry the session as its side-question port")
	}
	outcome, ok := cs.ExecuteSurfaceSlash(ctx, "s1", "/btw why  this?")
	if !ok || !outcome.Handled || outcome.Reply != "a side answer" {
		t.Fatalf("/btw = %+v, %v", outcome, ok)
	}
	if asked != 1 {
		t.Fatalf("the port was asked %d times", asked)
	}
	// No engine behind the session: the port says so.
	bare := &ChatSession{}
	if out := bare.AskSideQuestion(ctx, "s1", "why?"); out.Status != turn.SideQuestionFailed || out.Response != turn.SideQuestionNoService {
		t.Fatalf("a session with no engine answered %+v", out)
	}
	if out := (*ChatSession)(nil).AskSideQuestion(ctx, "s1", "why?"); out.Response != turn.SideQuestionNoService {
		t.Fatalf("a nil session answered %+v", out)
	}
}

// The plan-540 text fallback uses the same cancellable dispatcher as /compact:
// a notification is consumed while the request is blocked, and Ctrl+C cancels
// the request rather than the conversation's main turn.
func TestBtwFallbackKeepsNotificationsResponsiveAndCancelsHandler(t *testing.T) {
	notifyCh := make(chan any, 1)
	events := make(chan inputEvent, 1)
	processed := make(chan struct{})
	cancelObserved := make(chan struct{})
	session := &fakeSession{}
	session.streamSlashFn = func(ctx context.Context, sessionID, line string) (SlashOutcome, bool) {
		if sessionID != "s1" || line != "/btw why?" {
			t.Errorf("unexpected slash call session=%q line=%q", sessionID, line)
		}
		notifyCh <- "btw-tick"
		<-ctx.Done()
		close(cancelObserved)
		return SlashOutcome{Handled: true}, true
	}
	renderer := NewRenderer(io.Discard, io.Discard)
	state := &streamState{sessionID: "s1", session: session}
	cmds := &commandController{session: session, renderer: renderer}
	done := make(chan bool, 1)
	go func() {
		dispatchActiveRunInput(context.Background(), nil, events, notifyCh,
			func(msg any) {
				if msg == "btw-tick" {
					close(processed)
				}
			}, session, renderer, nil, state, nil,
			inputEvent{kind: inputEventLine, line: "/btw why?"}, cmds,
		)
		done <- true
	}()
	select {
	case <-processed:
	case <-time.After(time.Second):
		t.Fatal("the /btw notification was not processed while its handler was blocked")
	}
	events <- inputEvent{kind: inputEventHotkey, hotkey: hotkeyInterrupt}
	select {
	case <-cancelObserved:
	case <-time.After(time.Second):
		t.Fatal("Ctrl+C did not cancel the /btw handler")
	}
	select {
	case handled := <-done:
		if !handled {
			t.Fatal("a cancelled /btw must remain handled")
		}
	case <-time.After(time.Second):
		t.Fatal("the cancelled /btw dispatcher did not return")
	}
}
```
<!-- END FILE pkg/tui/btw_fallback_test.go -->

**Verify**:

```bash
gofmt -l pkg/tui                                    # 不打印任何文件
go test -tags fts5 -count=1 ./pkg/tui -run 'TestBtwFallsBackToTheEngineSideQuestionPort|TestBtwFallbackKeepsNotificationsResponsiveAndCancelsHandler' -v | grep -E '^(--- |ok|FAIL)'
```

预期：两个测试各自 `--- PASS`，`ok`。

### Step 7: 整体门禁

```bash
go build -tags fts5 ./... && go vet -tags fts5 ./... && gofmt -l cmd pkg   # 无输出，exit 0
go test -tags fts5 -count=1 ./pkg/architecture ./pkg/run ./pkg/turn ./pkg/process ./pkg/gateway ./pkg/tui ./pkg/appserver
```

`./pkg/tui` 全量约 4 分钟。不要并行跑第二个大型 Go 编译任务；任何失败都先按 STOP
conditions 处理，不设“允许失败”的白名单。

## Test plan

- 新增测试在上面六个文件里，覆盖：
  - **引擎记录**（`pkg/turn/side_question_test.go`）：答案留下并被下一次读到；在途时第二条
    被拒为 busy、另一个会话不受影响；失败 / 工具调用 / 空回答 / 取消四种都不留；写了
    工具调用文本的答案带声明、回放时换成省略说明；**文本和真实工具调用同时出现也归类为
    synthetic**；截断的答案不留；只留最近 20 条；清空；随机 GET/DELETE 不分配 map 条目、
    空状态删除；660 秒期限（测试把它缩到 10ms）；
    没装服务、空问题、空会话都给各自的句子；ctx 已取消时提问直接判为撤回、不碰请求、
    不留在途；`/btw` 经端口回答、保留问题里的空格、用法行、取消；注册表的三端可见性、
    turn 进行中可用、渠道透传。
  - **请求**（`pkg/run/side_question_test.go`）：和对话自己的请求逐条字节相同、工具相同、
    问题在最后；不写 transcript、不碰前台 sink、query source 是 `side_question`；追问回放；
    未返回的调用补占位且**不做修复**（逐行比较 RowID/Content/PartsJSON）；历史中部的占位、
    孤立／重复 tool result 只在请求副本中省略；工具调用与截断
    的旗标；空问题 / 空会话 / 未加载的 runner / 请求失败。
  - **组合根**（`pkg/process/side_question_test.go`）：经真实 provider 链的请求体带着早先
    的问答和问题；`finish_reason=length` 只发一个 HTTP 请求并返回 CutOff；没有环境 /
    runner / 会话时的拒绝。
  - **REST**（`pkg/gateway/btw_api_test.go`）：`BuildCoreServer` 端到端（POST / GET / DELETE、
    slash 路径、第二个请求读到第一条、400 / 405）；没有引擎时 503。
  - **终端回退**（`pkg/tui/btw_fallback_test.go`）：slash context 带着会话作为端口、经端口回答、
    没有引擎时说不行；阻塞时通知仍被处理，Ctrl+C 取消 handler。
- 结构上照抄的既有测试：`pkg/run/compaction_test.go` 的
  `TestConversationSummaryRequestStartsLikeTheConversation`、`pkg/turn/suggestion_test.go` 的
  状态机测试、`pkg/gateway/processes_api_test.go` 的夹具、`pkg/gateway/serve_run_test.go` 的
  `BuildCoreServer` 用法。
- 红Case（dry run 时各自验过，执行时不必重做）：把 `settleSideQuestion` 里的
  `out.Kept = true` 删掉 → `TestAskSideQuestionKeepsAnAnswerAndReplaysIt` 在第二次提问的
  prior 上失败；把 `sideQuestionHistory` 换成 `transcript.history`（会做修复的读）→
  `TestSideQuestionAnswersAnUnansweredCallWithAPlaceholder` 在 PartsJSON 变化上失败；去掉
  `llm.WithoutOutputLimitContinuation(ctx)` → `TestSideQuestionAskerDoesNotContinueAfterAnOutputLimit`
  收到第二个请求；去掉
  `AllowedSurfaces` 里的 `SurfaceWebChat` → `TestBtwCommandIsOfferedWhereAConversationIsTyped`
  失败；去掉 `core.SetSideQuestions(...)` → `TestBuildCoreServerServesSideQuestions` 得到
  `(API error: …)` 以外的 `Side questions cannot be answered here…`。
- 验证：`go test -tags fts5 -count=1 ./pkg/run ./pkg/turn ./pkg/process ./pkg/gateway ./pkg/tui
  ./pkg/architecture ./pkg/appserver` 全 ok。
- **手工验证（需要真实模型，dry run 没做）**：在终端起一个会跑一会儿的任务，agent 干活时
  输入 `/btw 你为什么先改这个文件`。预期：不打断那一轮；回答出现在一条系统消息里（计划
  541 之前是文本回退）；那一轮结束后 transcript 里没有这段问答；紧接着再问一句带指代的
  （"那第二种呢"），回答接得上。web 上同一操作在计划 542 之前得到一条 notice。

## Done criteria

ALL must hold:

- [ ] `go build -tags fts5 ./...`、`go vet -tags fts5 ./...` exit 0；`gofmt -l cmd pkg` 不打印任何文件
- [ ] `go test -tags fts5 -count=1 ./pkg/architecture ./pkg/run ./pkg/turn ./pkg/process ./pkg/appserver ./pkg/tui`
      全 ok
- [ ] `go test -tags fts5 -count=1 ./pkg/gateway` 全 ok（review 1 已在 `d2164956` 实跑原豁免的三项，
      三者均已修复并 PASS）
- [ ] `go test -tags fts5 -count=1 ./pkg/run ./pkg/turn ./pkg/process ./pkg/gateway -run 'SideQuestion|Btw'`
      全 ok（新增用例都在里面）
- [ ] `grep -c 'case "btw":' pkg/turn/executor.go` 输出 `1`
- [ ] `grep -c 'if cmd == "compact" || cmd == "btw" {' pkg/tui/run.go` 输出 `1`
- [ ] `grep -c 'side-questions' pkg/gateway/api_routes.go` 输出 `3`
- [ ] `grep -rn 'SideQuestionSource' pkg/run/side_question.go | grep -c '"side_question"'` 输出 `1`
- [ ] `git status --porcelain` 列出的文件都在 Scope 的 In scope 列表里
- [ ] `plans/README.md` 状态行已更新

## STOP conditions

遇到下面任何一种，停下来报告，不要自己想办法：

- Drift check 里任何一条内容锚对不上，或五个新生产文件、五个新测试文件里任何一个已经存在。
- 需要给 `Runner` 加导出方法或字段（`TestRunnerOnlyShrinks` 会失败），或者需要 `turn` 与
  `run` 互相 import。
- 需要改 `pkg/run/compaction.go`、`pkg/run/transcript.go`、`pkg/process/run_executor.go`、
  `pkg/process/open.go`、`pkg/run/memory_llm.go` 中的任何一个才能让测试通过——那说明对
  "已落盘的对话足够新"或"chain 不做二次注入"的判断错了，属于设计问题，不是执行问题。
- `go test ./pkg/gateway` 有用例失败。
- `./pkg/tui` 全量有任何用例失败。
- 任何一步的 Verify 失败两次（第一次可以按计划原文重做一遍；第二次还失败就停）。
- 环境里有一个不是你刚才 `mktemp -d` 出来的 `FOREBRAIN_HOME`：**不要**跑任何 go test，先
  报告。`pkg/tui` 和 `cmd/forebrain` 的 `TestMain` 会钉住自己的 home，但别的包不钉，一个
  指向真实安装的 home 会被迁移、会被写进多 GB 的备份。

## Maintenance notes

- **提示词是一个常量。** `run.SideQuestionPrompt` 到达模型，所以它必须保持 provider-neutral、
  byte-stable，并且是一个编译期常量；改动它不会破坏对话自己的缓存前缀（它只在请求的最
  末尾），但会改变每一次旁路回答的措辞。
- **请求路径的两条不变量**，review 时重点看：(1) 读 transcript 不做修复——`sideQuestionHistory`
  永远不能换成 `history`；(2) 占位结果只加在这份请求自己的拷贝上——`withSideQuestionPendingResults`
  不改传入的切片。
- **chain 的顺序变了要重新想一遍。** 如果以后有人在 `summaryLLM` 之上加一层会往请求头部
  注入消息的 wrapper，旁路请求不受影响（它在 `summaryLLM` 这一停）；如果加在
  `llmClient` 装配的最里层（memory instruction 那一层），旁路请求会跟着变，前缀仍然一致，
  因为它和对话的请求走同一条链。
- **`side_question` 这个来源的语义。** 它在 `foregroundRetrySources` 里（529 重试），
  不在 memory 捕获的排除表里（见 Out of scope 的理由），`querySourceForRun` 认识它但
  旁路提问不是 run、走不到那里。以后给旁路提问加 run 记账时从那里接。
- **一个会话同时只能有一个旁路问题在途**，由 `sideQuestionBoard.begin` 保证。如果哪天要
  允许堆叠（Claude Code 那样），改的是 board 的 `inFlight`（变成一个栈）和三端面板的
  "正在回答"显示，端口不变。
- **撤回一条提问的唯一途径是取消 ctx。** 端口 `AskSideQuestion(ctx, …)` 阻塞到答案落地、
  失败或 ctx 结束；三端的面板在用户关闭面板时取消自己交给端口的那个 ctx（计划 541 的
  `PanelAskSideQuestion` 返回 cancel，计划 542 的 store 中止自己的请求；gateway 的 handler
  把 HTTP 请求的 ctx 交给端口，所以客户端断开即撤回）。已经取消的 ctx 再提问会在进 board
  之前被判为撤回。
- **评审时盯这几处**：注册表那一行的 `AllowedSurfaces` 与 `SubagentView`；`execBtw` 在
  没有端口、没有会话、取消三种情况下的句子；REST 的三个状态码（400 / 405 / 503）；
  `batchReadOnly` 包着 POST 与 DELETE、没包 GET。
- **明确推迟的**（各是一份独立计划）：
  - **`f` fork / "把这条问答带进一个分支继续"**：需要一个三端共用的引擎原语（fork 会话并
    追加这段问答），涉及 `/fork` 的 replay 与终端的会话切换。
  - **在子 agent 的视图里提问**：上下文要是该子 agent 的 transcript；现在 `/btw` 在那个
    视图里是隐藏的（`SubagentViewHidden`）。
  - **历史落盘**：现在 board 在内存里，进程重启即失（Claude Code 的终端也是内存；它的
    VS Code 扩展把历史存在客户端）。web 页面刷新不丢（gateway 进程还在），重启会丢。
  - **渠道里的 `/btw`**：需要在渠道适配器里有一条回答的展示位。
  - **使用计数与忙碌提示**（Claude Code 的 `btwUseCount` 和 30 秒 spinner 提示）：等三端
    面板落地后再定。

## Implementation Status

- **Verdict**：**APPROVE**（2026-12-19；评审方在 worktree 复跑全部 done 判据、机械比对全部
  20 个计划块与 worktree 逐字节一致、读完整个 diff 与 26 条新测试、`-race` 复跑新用例；零修订轮）。
- **Worktree**：`.worktrees/exec-540-btw-engine`，分支 `exec-540-btw-engine`，基线 `d2164956`
  （= planned-at，in-scope 零漂移：10 条内容锚 1/1/1/1/1/1/1/1/1、10 个新文件不存在），提交
  `ea410e95`（22 文件 +2310/−17，DCO `Signed-off-by`，`Refs: plans/540-btw-side-question-engine.md`），
  **未 push**。执行器：会话默认模型（GLM-5.4）。
- **合并（2026-12-19，按 owner 2026-12-19 常设规则主动收口）**：主检出
  `git merge --ff-only exec-540-btw-engine` 进 `dev`（`d2164956..ea410e95`）；删 worktree 后
  `go clean -cache` 并复跑主检出门禁：`go build/vet -tags fts5 ./...` exit 0、`gofmt -l cmd pkg` 空、
  `./pkg/architecture ./pkg/turn` ok、`./pkg/run ./pkg/process ./pkg/gateway ./pkg/tui -run 'SideQuestion|Btw'`
  全 ok；worktree 与分支已删，**未 push**。
- **范围**：Scope In-scope 列表中的 22 个文件（10 新建 + 12 修改），无其他；worktree
  `git status --porcelain` 空。
- **偏差（已判合理）**：
  - fresh worktree 的 gitignored `pkg/gateway/dist` 只有 `.gitkeep`，`./pkg/architecture` 的
    `TestWebBuildLoadsNoExternalAsset` 报 "no documents were read"；执行器把主检出已构建的 dist
    拷进 worktree（gitignored、git 不可见；frontend 源码与 HEAD 逐字节相同）后重跑
    architecture/gateway/appserver ok。
  - Step 6 正文要求的两处注释改写（`dispatchCancelableStreamSlashCommand`、`handleBlockingSlashInput`
    上方）不在 EDIT 块里，措辞由执行器按计划给出的短语完成——`pkg/tui/run.go` 除 3 个 EDIT 块外
    的唯一残差，0 行非注释差异。
  - 环境事件：数据卷一度 100% 满（`ld: write() failed, errno=28`），`go clean -cache` 后按计划
    允许的一次重试通过；合并后 ~93%（余 16 GiB），owner 可能需要 `macos-disk-reclaim`。
- **没跑的**：需要真实模型的手工验证（Test plan 末尾）；四个红 Case 未重复（计划注明执行时不必重做）。

### 评审方复跑的 done 判据（worktree 内，HEAD `ea410e95`）

- 机械比对：10 个 `BEGIN FILE` 块与 worktree 逐字节一致；12 个只含 EDIT 的文件在基线 blob 上按
  计划顺序应用 Find/Replace 后与 worktree 整文件相等（`run.go` 仅余上述两处注释改写）。
- `go build -tags fts5 ./...`、`go vet -tags fts5 ./...` exit 0；`gofmt -l cmd pkg` 空。
- `go test -tags fts5 -count=1 ./pkg/architecture ./pkg/run ./pkg/turn ./pkg/process ./pkg/appserver ./pkg/gateway`
  全 ok（gateway 整包 ok——原豁免的三条基线失败在 `d2164956` 已修复）；`./pkg/tui` ok（231s）。
- `go test -tags fts5 -count=1 ./pkg/run ./pkg/turn ./pkg/process ./pkg/gateway -run 'SideQuestion|Btw' -v`
  → 26 个顶层 `--- PASS`（run 6、turn 12、process 6、gateway 2），无 `[no tests to run]`。
- `go test -race -tags fts5 -count=1 ./pkg/turn ./pkg/process ./pkg/tui -run 'SideQuestion|Btw'` → 全 ok，
  无 DATA RACE。
- grep：`case "btw":` executor.go=1；`if cmd == "compact" || cmd == "btw" {` run.go=1；
  `side-questions` api_routes.go=3；`SideQuestionSource … "side_question"`=1。
- 评审重点核对：`sideQuestionHistory` 不做修复读（未换成 `history`）；`withSideQuestionPendingResults`
  只在拷贝上补占位；`RunnerForTurn` 失败不回退 base runner；gateway handler 把 `r.Context()` 交给
  端口；`batchReadOnly` 包 POST/DELETE、不包 GET；状态码 400/405/503；注册表
  `AllowedSurfaces`=[WebChat, TUI]、`SubagentViewHidden`。
