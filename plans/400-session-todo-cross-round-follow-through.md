# Plan 400: session_todo 清单跨轮跟进——全完成后的新工作必须开新清单（含陈旧未关闭清单）

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**:
> `git diff --stat e2e8d4ef -- pkg/tool/session_tools.go pkg/tool/session_tools_test.go pkg/run/config.go pkg/run/config_test.go pkg/run/runner.go`
> 和 `git status --porcelain -- pkg/tool/session_tools.go pkg/tool/session_tools_test.go pkg/run/config.go pkg/run/config_test.go pkg/run/runner.go`。
> 本计划写于 dev `e2e8d4ef`，上述路径当时干净。若有改动（含并行代理的提交），
> 逐条对照下面 "Current state" 摘录与活代码：**内容不符＝STOP**；仅行号漂移＝
> 用 grep 重新定位符号后继续（锚点都是符号级，不是行号级）。
> 特别注意：并行会话 forebrain-harness-db（plans/401）正在改
> `pkg/run/config.go` 的 **planModeLLM 提醒字符串区域**与 plan 守卫文件
> （已 peer 互避确认：它不动 middleware 结构/接线、不动 runner.go、不动
> session_tools.go）。本计划不碰 plan 守卫与 planModeLLM 的任何现有逻辑。
>
> **owner 裁决（2026-11-30，user_interaction 两轮）**：①修复机制＝提醒＋工具契约
> （否决引擎侧强制清空）；②陈旧未关闭清单（stale-open）**本期一并修**
> （常设裁决「预存问题必须本期一并修复」）；③真模型验收用
> **meituan/LongCat-2.5**（owner 指定，非 zhipu）；④closed 提醒被忽略后
> **每 5 个任务轮次重投**（有界节流，否决每周期单次）；⑤S4 **跑修复前基线臂**
> （双臂归因）。

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED
- **Depends on**: none
- **Category**: bug
- **Planned at**: commit `e2e8d4ef`（dev），2026-11-30（v6 终稿：六轮评审，末轮 APPROVE；生产代码自 v3 起未变，评审两次真二进制验证）

## Why this matters

owner 报障：长程任务（尤其 tech leader + follower 模式）下，同一会话——主代理
或子代理——针对多期计划多轮迭代时，首轮把 session_todo 清单全部置为 completed
并交付后，后续轮次/后续计划**不再调用 session_todo**，待办清单永远冻结在上一
任务的全完成状态，进度 UI 失去意义。

现场取证（真实 home，只读 `mode=ro`）：

1. **主代理** `cli-3c1b8040-0ca3-43a7-af10-fcd23d16d6ef`：
   `~/.forebrain/workspace/state/todos/cli-3c1b8040-….json` 5 项全 completed
   （`updated_at=1796002714`），1796002739 交付最终报告；1796002926 新任务到达
   （peer 撞号改号消息），随后 **61 条 tool 结果、0 次 session_todo 调用**。
2. **子代理** `main:cli-149edd64-…:d9ce2a9a-…:3bf007c2-…`：13 项全 completed
   （1795969445）后报 STOPPED；1795969720 收到 "REVISION ROUND 1 (advisor)"
   续轮，之后 **61 条 tool 结果、0 次清单更新**。
3. **泛化（第二轮评审独立扫描）**：最新 25 个 todo 落盘文件中多个全 terminal
   且后续大量工作零清单调用（`cli-9b4c6750…` 162 条 tool 消息/0 调用、
   `cli-f466fc88…` 30/0、`main:cli-c858652e…` 716/4）。

复现查询（只读，可直接重跑；DB 8.6GB，务必 `mode=ro`）：

```bash
DB=~/.forebrain/state/forebrain.state.sqlite
sqlite3 "file:$DB?mode=ro" "SELECT
  (SELECT COUNT(*) FROM fb_messages WHERE session_id='cli-3c1b8040-0ca3-43a7-af10-fcd23d16d6ef' AND created_at>1796002714 AND role='tool'),
  (SELECT COUNT(*) FROM fb_messages WHERE session_id='cli-3c1b8040-0ca3-43a7-af10-fcd23d16d6ef' AND created_at>1796002714 AND parts LIKE '%session_todo%');"
# 期望 61|0。两个证据会话压缩摘要均 0（content LIKE 'Another language model started%'）。
```

修复后：新轮次的第一条请求携带引擎注入的清单跟进提醒（模型可见、用户不可见），
被忽略时每 5 个任务轮次重投；工具契约本身写明清单跨轮跟踪当前工作；陈旧未关闭
清单同节奏得到更新提醒。**症状本身由 meituan/LongCat-2.5 真模型双臂两期会话
直接测量归因**（基线臂关闭后调用数=0、修复臂≥1，Step 8 S4）。

## Root cause（证据链，已证伪竞争解释；两轮评审独立确认）

**根因＝清单契约是单回合（episode）化的，且引擎没有任何跨轮重提机制。**

1. 工具描述（`pkg/tool/session_tools.go:184`）只规定"最终答复前把清单收尾"，
   **没有一句话**说"同一会话里新工作到达后要用新清单替换已完成清单"。
   系统提示词（`pkg/agent/*.go`）0 处提及 session_todo。
2. 引擎请求组装链上没有任何清单提醒：`pkg/assembly` 0 处 todo 引用；
   `pkg/run` 只有 plan-mode（config.go:722）、LSP 晚诊断（:1587）、peer
   awareness（:1627）三个提醒中间件，没有 checklist 的。
3. 全完成＋最终答复后，模型视清单为已关闭产物；新轮次（user 消息 /
   subagent_continue / peer 消息）不携带任何"清单应跟踪新工作"的信号 →
   永不再调用。证据会话里清单就在最近上下文（无压缩），模型仍不更新。

**竞争解释与排除证据**：

- "工具在完成后禁写"：无。set 分支无条件 `state.Replace`
  （session_tools.go:236）；`pkg/state/todo.go:93` 无状态闸门。
- "turn/run 结束清空/归档清单"：无此路径。写方只有工具本体＋fork 复制
  （`pkg/turn/executor.go:1126` copySlashSessionState）。
- "压缩丢了清单上下文"：证据会话压缩摘要 0 命中。
- "子代理会话键漂移"：续轮 parts 里 0 次调用——模型根本没发起。
- "工具表被摘除"：`withoutTool` 只用于 enter/exit_plan_mode；
  `typedSubagentDisallowedTools`（permissions.go:789-819）不含 session_todo。

**同类相邻缺陷（owner 裁决本期一并修）**：清单留 pending/in_progress 却转做
别的任务（stale-open），同一契约缺口；todo 落盘可见混合状态文件
（`main:cli-d4fb5d4e…` 9 行 completed/in_progress/pending）。触发机制不同：
按"距上次清单写入的任务轮次数"判陈旧。

## Current state（执行者对照用摘录）

### 1. 工具描述与处理器 — `pkg/tool/session_tools.go`

`newSessionTodoTool`（:181-248）。描述全文（:184，**主树唯一一份**，无金样
测试钉它；`.worktrees/` 副本不是消费方）：

```go
"Track step-by-step progress as a checklist that drives the progress UI. Every write replaces the whole list: send every row that still applies and leave out the rest. Keep exactly one row in_progress. Update it as you work: mark a row completed as soon as its work is fully done, not in a batch later. Before your final answer, bring the list up to date: finished rows completed, dropped rows cancelled; only a row you could not finish stays open, and your reply says why. The plan's prose belongs in the plan file, not here.",
```

写判定（:196-204，**boundary 扫描要镜像它**）：`act != "clear" &&
len(in.Items) > 0` → set；显式 clear 优先；空/list → 读。

### 2. todo 存储 — `pkg/state/todo.go`

```go
func Load(home, sessionID string) (List, error)   // :59；不存在返回空 List，nil error
func Replace(home, sessionID string, items []Item) (List, error) // :93
type Item struct { ID, Content string; Status TodoStatus; Title string; UpdatedAt int64 }
const StatusPending/StatusInProgress/StatusCompleted/StatusCancelled // :13-18
```

路径 `<stateRoot>/state/todos/<sessionID>.json`。stateRoot =
`Runner.workspaceRoot()`（runner.go:3751）；子代理继承父 workspace
（factory.go:52-60），会话键＝ctx workerSessionID（subagent.go:1688）——
中间件用 `r.workspaceRoot()`＋ctx sid 与工具写同一份文件。

### 3. 提醒中间件家族 — `pkg/run/config.go`（范本＝peer awareness / plan-mode）

- `planReminderMessage`（:1569）：`"<system-reminder>\n"+text+"\n</system-reminder>"`
  的 **IsMeta user 消息**；`recordReminderAdoption(ctx, msg, insertAt)` 发布给
  编排循环（orchestration_llm.go:328-329 装 sink，:868-874 采纳进 live session
  并持久化；**失败的调用不采纳**——"A call that produced nothing returned
  above with the sink still holding them"；压缩采纳时 discard 防重复）。
  IsMeta ⇒ 任何 surface 不画（state.MessageDrawnOnSurface）。
- **持久化的提醒会从转写读回**（config.go:819-824 注释：plan-mode 提醒经
  transcriptSession.build 读回为 IsMeta user 消息）——这是转写级去重/节流
  的基础，resume/compaction 安全。范本：`analyzeImplementationReminders`
  （:982-1010）＝boundary 后数提醒＋数人类轮次；
  `isImplementationReminderMessage`（:1012-1018）＝IsMeta user＋标记子串。
- `peerAwarenessReminderLLM`（:1634-1648）：尾部追加
  `append(append([]llm.Message(nil), msgs...), message)` 不动调用方 slice、
  不动缓存前缀。
- 环境块尾追：`promptCacheEnvironmentPrefix = "<forebrain_environment_context>\n"`
  （transcript.go:17，**同包常量**），addendum 变化时追加在请求末
  （transcript.go:244-246）——是上下文不是新指令，必须排除。
- config.go 已 import `crypto/sha256`、`encoding/json`、`fmt`、`strings`、
  `state`、`tool`、`llm`——**零新增 import**（run fan-out 已在测量上限 14，
  cache_test.go:220）。

### 4. 接线点 — `pkg/run/runner.go` `loadLocked`

```go
summaryChain := wrapNetworkRetryLLM(withImageHeal(llmClient), ...)  // :1016 先建，压缩不走提醒链
r.summaryLLM = summaryChain
llmClient = wrapPlanModeLLMFor(llmClient, r.workspaceRoot(), r.ProjectKey, r.ProjectType()) // :1023
llmClient = wrapLSPDiagnosticsReminderLLM(llmClient, r.CodeIntel)   // :1028
llmClient = wrapPeerAwarenessReminderLLM(llmClient, r.peerDirectory) // :1033
```

子代理 isolated runner 走同一 Load（runner.go:1174）；typed/fork 子代理经父链
（forkLLM = wrapExecutionLLM(llmClient, false) 在 :1203，提醒 wrap 之后）。
压缩两条路（checkpoint summaryLLM / reactive agentCompactClientFor）都不经
提醒链（第二轮评审核实）。

### 5. 新轮次消息的形态（决定触发条件，已对 DB 验证）

- 人 typed / subagent_continue 续轮（buildSubagentContinuePrompt，
  subagent.go:3555）：**非 meta** user。
- peer 任务消息：**IsMeta=true**＋origin=peer（turn/session.go:327；DB 实证
  parts=[text, is_meta, origin{kind:peer}]），文本以 `<cross-session-message`
  开头。**必须算作新工作**（证据会话 1 的新轮次正是它）。
- heartbeat/cron：非 meta 的真实轮次（gateway/run_control.go:1685/1760）。
- 引擎提醒：IsMeta user，`<system-reminder>` 包裹（planReminderMessage 唯一
  入口，调用点 :860/:1603/:1639）。**排除**。
- 环境块尾追：`promptCacheEnvironmentPrefix`。**排除**。
  （`<forebrain_project_instructions>` 只在 head，永远在 boundary 前，安全。）
- 压缩摘要：user，`Another language model started…`（CompactSummaryPrefix）。
  压缩丢掉 todo 调用历史后，任何任务消息都算（长程场景另一半）。
- 已知窄缝：peer_status 回执（meta、非 system-reminder）独自成轮会被计为
  任务轮次——后果有界，记 Maintenance。

### 6. 测试范本 — `pkg/run/config_test.go` / `pkg/tool/`

- `lspRecordingLLM`（config_test.go:629-642）：记录 gotMsgs，可脚本化 err。
- `TestLSPReminderAppendedAndAcked`（:644-681）：ctx＝
  `withReminderAdoptionSink(llm.WithAgentSessionID(...), sink)`；断言尾部
  IsMeta、golden、`sink.take()` insertAt=len(base)、slice 不变。
- session_todo 构造范本＝`pkg/tool/request_permissions_test.go:4222`
  （`st := NewState(); newSessionTodoTool(st, t.TempDir())`）；描述断言形状＝
  `session_tools_test.go:509`；tool-call 消息形状＝
  `session_tools_test.go:523-531`（`llm.AssistantMessage(nil, llm.ToolCall{
  ID, Type: llm.ToolTypeFunction, Function: llm.FunctionCall{...}})`）。
- 消息构造器真实签名（pkg/llm/llm.go:454-466）：`UserMessage(parts...)`、
  `AssistantMessage(parts []ContentPart, toolCalls ...ToolCall)`、
  `ToolResultMessage(toolCallID string, parts ...ContentPart)`。

### 7. 验收工具链（两份 fake provider 副本语义不同！）

- **driver.sh 配套 `.claude/skills/run-forebrain/fake_provider.py`**（本计划
  用这份）：`_is_turn_request` 分离后台请求（memory/compaction 不消费脚本，
  :471-486/:583-586）；`tool` 模式 answer-text＝JSON 数组按 turn 序消费，
  **耗尽后回 "done"**（:1338-1346）；**无 FAKE_TOOL_SCRIPT、无空名 beat**；
  `FAKE_DUMP_DIR` 存**每个**请求为 `request-%04d.json`（含后台，:565-574）。
- `scripts/acceptance/fake_provider.py`（旧副本）：有 FAKE_TOOL_SCRIPT＋空名
  beat，但**不分离后台**——别用。
- driver.sh（.claude/skills/run-forebrain/driver.sh）：build（构建＋装
  dict/models.json 到二进制旁）/start（model_seed.sh headless 播种模型行＋
  fake provider＋tmux；**yaml 不配置模型**，fresh home 只写 yaml 会进向导，
  :58-61/108）/submit/wait/screen/stop/reset。`wait` 是**当前屏子串匹配**
  （:189）——上一轮的 "done" 还在屏上时第二轮 wait 会立即假成功。
- live_subagent.sh（scripts/acceptance/）：真模型驱动，LIVE_PROVIDER/
  LIVE_MODEL/LIVE_UPSTREAM 覆盖；key 从 FOREBRAIN_E2E_ZHIPU_KEY env 或
  ~/.forebrain/e2e-zhipu.env 读，**绝不回显**，进 0600 creds 文件＋stdin 播种，
  stop 时删除。meituan/LongCat-2.5 行：provider=meituan、model=LongCat-2.5、
  base_url=https://api.longcat.chat/openai（真实 home fb_llm_models 实证）。

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| 定点构建 | `CGO_ENABLED=1 go build -tags fts5 ./pkg/run ./pkg/tool` | exit 0 |
| 定点测试 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run 'TestSessionTodoReminder' -count=1` | 19 用例全 PASS |
| 描述测试 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run 'TestSessionTodo' -count=1` | 全 PASS |
| 包级回归 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/tool ./pkg/turn ./pkg/state -count=1` | ok（pkg/run 慢，timeout 20m） |
| Lint | `gofmt -l pkg/run pkg/tool` | 无输出 |
| Vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/run ./pkg/tool` | exit 0 |
| 架构守卫 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | 仅预存红清单内失败 |
| 真机构建 | `bash .claude/skills/run-forebrain/driver.sh build` | 二进制＋资产在 $WORK |

直接 go 命令编译到 pkg/pdf 时需
`export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`。

**预存红清单**（HEAD e2e8d4ef 已存在，两轮评审实跑核实，不得去"修"）：
pkg/architecture 的 TestTestFilesCorrespondToProductionFiles（4 孤儿）、
TestPackageShape（36>35）、TestEveryPackageHasDocGo（appserver）、
TestPackagesStayUnderThirtyProductionFiles（gateway 36>34）。本计划不新增
文件，不加剧。清单外新红＝STOP。

## Scope

**In scope**（只许改这些）:
- `pkg/tool/session_tools.go` — 仅 :184 描述字符串（处理器零改动）
- `pkg/tool/session_tools_test.go` — 描述契约测试
- `pkg/run/config.go` — 新增 sessionTodoReminderLLM 家族（文本常量×2＋类型＋
  wrap＋Execute＋reminder＋扫描辅助），放 peer awareness 家族之后；
  **不改任何现有函数**
- `pkg/run/config_test.go` — 提醒测试（19 用例）
- `pkg/run/runner.go` — loadLocked 加一行 wrap（:1033 后）
- `plans/400-…md`、`plans/README.md` — 状态回填

**Out of scope**（看起来相关但明确不碰）:
- planModeLLM/executeImplementationPhase 及一切 plan 守卫 — plans/401 工作面。
- `pkg/tool/shell_tool.go`、`pkg/safety/shell_scratch.go`、
  `pkg/tool/review_scope.go` — 同上。
- `pkg/state/todo.go`、`pkg/turn/executor.go` copySlashSessionState — 语义正确。
- 前端/TUI/VS Code 渲染层 — plan_updated 事件形状不变。
- 压缩提示词（assembly DefaultPrompt）— 压缩后触发已由条件覆盖。
- 任何新增 pkg/... import — run fan-out 已满。
- 两份 fake_provider.py、driver.sh、live_subagent.sh — 只使用，不修改。

## Git workflow

owner 裁决（plan-gated-bugfix）：**直接在 dev 主树实施，不用 worktree、
不 commit**；改动留工作区由 owner 审阅。计划文件禁止 commit。与并行代理
forebrain-harness-db 共享工作区：只改自己 scope；in-scope 文件被对方改动致
摘录不符＝STOP＋peer_send，不 revert/stash 对方改动。（评审者的
.worktrees/plan-review-* 是其取证副本，不碰。）

## 行为变化矩阵

| 场景 | 旧行为 | 新行为 | 刻意修订？ |
|---|---|---|---|
| 首轮建清单→推进→全完成→最终答复 | 正常 | 不变（收尾迭代无"之后的任务消息"） | 否 |
| 全完成后新轮次（人/续轮/peer）到达 | 清单冻结 | 新轮次首条请求注入跟进提醒 | **是** |
| 模型忽略提醒，后续 N 轮清单仍关闭 | （v1 设计会逐轮累积 N 条提醒——评审实测 turn3 带 2 条） | **每 5 个任务轮次重投一次**（owner 裁决）：N/5 有界节流，与 plan-mode 同款；不是逐轮累积 | **是（v2 修累积，v3 节流重投）** |
| 提醒后模型只读清单（list）再收新任务 | （v1 boundary 计读会重置去重） | 读不重置：boundary 只计写（items 非空或 clear），节流计数不受读影响 | 是（v2） |
| 清单有 open 行且 ≥5 个任务轮次无写入（stale-open） | 无提醒 | 注入更新提醒；此后每 5 个任务轮次重投（plan-mode 同节流） | **是（owner 裁决并入）** |
| stale-open 模型更新清单后 | — | boundary 后移，计数清零，<5 轮不再投 | 是 |
| 压缩丢掉 todo 调用历史后的首请求 | 模型失忆 | 存储清单仍在＋任务消息→触发 | 是 |
| 注入请求 provider 失败 | — | 提醒不被采纳（编排循环失败路径不 take），下次重投 | 是 |
| completed＋cancelled 混合 | 冻结 | 视为关闭，触发 | 是 |
| 提醒消息本身 | — | IsMeta，surface 不画 | 是 |
| 工具描述 | 单回合契约 | 增补跨轮生命周期一句 | **是** |

## Steps

### Step 1: 红态基线取证（真机 A/B 的"修复前"半边）

driver.sh 一手包办构建＋资产＋隔离 home 播种＋fake provider＋tmux。此时源码
未改，driver 构建的就是 baseline。

```bash
export WORK=$(mktemp -d /tmp/fb400.XXXXXX)
export FOREBRAIN_RUN_WORK="$WORK" FOREBRAIN_RUN_SESSION=fb400
# 端口预检（评审实测 8741 被并行代理占用）：自动挑空闲端口，不在交互 shell 里 exit：
free_port() { # $1=起始端口；echo 第一个空闲端口
  local p=$1
  for _ in $(seq 1 20); do
    lsof -iTCP:$p -sTCP:LISTEN >/dev/null 2>&1 || { echo "$p"; return 0; }
    p=$((p+1))
  done
  echo "no free port near $1 — STOP" >&2; return 1
}
FOREBRAIN_RUN_PORT=$(free_port 8746) && export FOREBRAIN_RUN_PORT || echo "STOP: no free port near 8746 — 中止 Step 1，不要 start"
# 先赋值测失败再 export：export 自身状态会掩盖命令替换的失败（评审第 5 轮实证）；
# 赋值链失败时不 export、自解释中止（评审第 6 轮 nit）。
echo "using port $FOREBRAIN_RUN_PORT"
export FAKE_DUMP_DIR="$WORK/dump"
DRIVER=.claude/skills/run-forebrain/driver.sh
bash "$DRIVER" build
# 保存 baseline 二进制＋资产（S4 基线臂用；修复后 driver build 会覆盖 $WORK/forebrain）：
mkdir -p "$WORK/baseline-bin"
cp "$WORK/forebrain" "$WORK/baseline-bin/forebrain"
scripts/install-dictionary.sh "$WORK/baseline-bin"
scripts/install-assets.sh "$WORK/baseline-bin"
bash "$DRIVER" start tool '[{"name":"session_todo","arguments":{"items":[{"id":"1","content":"round one step","status":"in_progress"}]}},{"name":"session_todo","arguments":{"items":[{"id":"1","content":"round one step","status":"completed"}]}}]'
bash "$DRIVER" wait "/ commands" 30
bash "$DRIVER" submit "task one"
bash "$DRIVER" wait "done" 30             # 首轮：turn1=ip、turn2=全完成、turn3=耗尽→done
bash "$DRIVER" submit "task two: now do the second phase"
# 第二轮不用 wait "done"（上一轮 done 还在屏上，子串匹配会假成功——评审实测）：
# 轮询 dump 直到出现含 task two 的 turn 请求（它本身就是断言靶）。
for i in $(seq 1 60); do
  grep -l "task two" "$WORK"/dump/request-*.json >/dev/null 2>&1 && break
  sleep 1
done
```

**Verify（红态）**——按内容定位靶请求，不用序号算术（dump 含后台请求）：

```bash
python3 - <<'EOF'
import json, glob, os
work = os.environ["WORK"]
def is_turn(b):
    return bool(b.get("tools")) and any(
        m.get("role") == "user" and "task two" in json.dumps(m, ensure_ascii=False)
        for m in b.get("messages", []))
hits = []
for p in sorted(glob.glob(work + "/dump/request-*.json")):
    b = json.load(open(p))
    if is_turn(b):
        hits.append((p, json.dumps(b, ensure_ascii=False)))
assert hits, "no round-2 turn request found in dump"
p, body = hits[0]
assert "Checklist follow-through required" not in body, "baseline already carries the reminder?!"
print("BASELINE RED:", p, "has no checklist reminder")
EOF
```

期望 `BASELINE RED: …`。`cat "$WORK/home/workspace/state/todos/"*.json` 确认
冻结在 round one 全完成。取证存 `$WORK/evidence/`。fake provider 耗尽后只回
文本，第二轮模型不会写新清单——脚本限制，A/B 证明的是引擎注入机制。

### Step 2: 工具描述补跨轮生命周期（契约修复）

`pkg/tool/session_tools.go:184`，在 `…only a row you could not finish stays
open, and your reply says why.` 之后、`The plan's prose belongs in the plan
file, not here.` 之前插入（其余逐字不动；核心句与提醒文本共享措辞）：

```
The checklist tracks this session's current work across rounds: when new work arrives after the list is finished (a new task, the next plan phase, a revision round), replace the finished list with a fresh checklist for the new work; a completed list is never a reason to stop updating.
```

**Verify**: `CGO_ENABLED=1 go build -tags fts5 ./pkg/tool` exit 0；
`grep -c "across rounds" pkg/tool/session_tools.go` = 1。

### Step 3: 描述契约测试

`pkg/tool/session_tools_test.go` 新增（范本＝request_permissions_test.go:4222
构造＋session_tools_test.go:509 断言形状）：

```go
func TestSessionTodoDescriptionCoversCrossRoundLifecycle(t *testing.T) {
	st := NewState()
	tool, err := newSessionTodoTool(st, t.TempDir())
	if err != nil {
		t.Fatalf("newSessionTodoTool: %v", err)
	}
	desc := tool.Description()
	for _, want := range []string{"across rounds", "replace the finished list", "never a reason to stop updating"} {
		if !strings.Contains(desc, want) {
			t.Fatalf("description missing %q:\n%s", want, desc)
		}
	}
}
```

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run TestSessionTodoDescriptionCoversCrossRoundLifecycle -count=1` PASS。

### Step 4: 新增 sessionTodoReminderLLM（机制修复，v2 转写级去重）

`pkg/run/config.go`，放 peer awareness 家族之后（`peerAwarenessRuns` 方法后、
`clampPlanReminderIndex` 前）。**零新增 import；不用 per-run 缓存、不用指纹**
（v1 的 per-run 去重被评审实测逐轮累积提醒——转写 itself 就是去重记录：
提醒经采纳持久化、从转写读回，resume/compaction 安全，plan-mode 同款）。

```go
// Checklist reminder markers. Each reminder kind is counted in the transcript
// by its marker, the same stateless way plan-mode reminders are counted
// (analyzeImplementationReminders): persisted reminders read back as IsMeta
// user messages, so the accounting is resume- and compaction-safe.
const (
    sessionTodoFollowThroughMarker = "Checklist follow-through required"
    sessionTodoUpdateMarker        = "Checklist update required"
)

// sessionTodoTurnsBetweenReminders is the task-turn cadence both reminder
// kinds share: an open list untouched this long is stale, and a closed-list
// nudge the model ignored is repeated after this many task turns — the same
// cadence plan-mode reminders use (planModeTurnsBetweenReminders).
const sessionTodoTurnsBetweenReminders = 5

const sessionTodoFollowThroughText = sessionTodoFollowThroughMarker + ": the session_todo checklist is finished (every row completed or cancelled), and new instructions have arrived since it was closed. The checklist tracks this session's current work across rounds, not just the first task: when you start new work (a new task, the next plan phase, a revision round), replace the finished list with a fresh session_todo checklist for that work and keep it updated as you go. A completed list is never a reason to stop updating."

// sessionTodoUpdateText is the stale-open variant; %d is the number of task
// turns since the last checklist write.
const sessionTodoUpdateText = sessionTodoUpdateMarker + ": the session_todo checklist still has open rows (pending/in_progress), but %d turns have passed without a checklist update. The checklist tracks this session's current work: if you have moved on, bring the list up to date now — mark finished rows completed, cancel dropped rows, and add rows for the work you are actually doing. If the open rows are still the current work, mark the active one in_progress."

// sessionTodoReminderLLM appends a checklist reminder when the stored list no
// longer tracks the session's work: a finished list with new instructions
// after it, or an open list untouched for sessionTodoTurnsBetweenReminders
// task turns. Both kinds repeat at that cadence while the condition holds
// (plan-mode style throttling) — one per five task turns, never one per turn.
// It joins the chain the same way the peer-awareness reminder does: appended
// at the end so the cached prefix is untouched. Dedup is transcript-based:
// reminders read back from history as IsMeta marker messages, so resume and
// compaction keep the accounting.
type sessionTodoReminderLLM struct {
    inner     llm.LLM
    stateRoot string
}

func wrapSessionTodoReminderLLM(inner llm.LLM, stateRoot string) llm.LLM {
    if inner == nil {
        return nil
    }
    return sessionTodoReminderLLM{inner: inner, stateRoot: strings.TrimSpace(stateRoot)}
}

func (w sessionTodoReminderLLM) Execute(ctx context.Context, msgs []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
    text, ok := w.reminder(ctx, msgs)
    if !ok {
        return w.inner.Execute(ctx, msgs, tools)
    }
    message := planReminderMessage(text)
    recordReminderAdoption(ctx, message, len(msgs))
    // A failed call is not adopted by the orchestration loop, so the reminder
    // is absent from the next request's history and is offered again.
    return w.inner.Execute(ctx, append(append([]llm.Message(nil), msgs...), message), tools)
}

// reminder answers whether this request owes the model a checklist nudge.
// The boundary is the last session_todo WRITE (a call carrying items, or an
// explicit clear — the tool's own write rule, session_tools.go); reads do not
// move it. After the boundary: task turns are user messages that are neither
// injected <system-reminder> reminders nor the environment addendum — human
// turns, subagent continuations, peer task envelopes and compaction summaries
// all count. A finished list with ≥1 task turn gets the follow-through
// reminder, repeated every sessionTodoTurnsBetweenReminders task turns while
// the model ignores it; an open list with that many task turns gets the
// update reminder at the same cadence.
func (w sessionTodoReminderLLM) reminder(ctx context.Context, msgs []llm.Message) (string, bool) {
    if w.stateRoot == "" {
        return "", false
    }
    sid := strings.TrimSpace(llm.AgentSessionIDFromContext(ctx))
    if sid == "" {
        return "", false
    }
    boundary, lastFollow, lastUpdate := scanSessionTodoHistory(msgs)
    // Count relative to the FINAL boundary: a write later in the history
    // supersedes task turns before it.
    taskTurns, turnsSinceUpdate, turnsSinceFollow := 0, 0, 0
    for i := boundary + 1; i < len(msgs); i++ {
        if isSessionTodoTaskTurn(msgs[i]) {
            taskTurns++
            if i > lastUpdate {
                turnsSinceUpdate++
            }
            if i > lastFollow {
                turnsSinceFollow++
            }
        }
    }
    if taskTurns == 0 {
        return "", false
    }
    l, err := state.Load(w.stateRoot, sid)
    if err != nil || len(l.Items) == 0 {
        return "", false
    }
    open := 0
    for _, it := range l.Items {
        if it.Status != state.StatusCompleted && it.Status != state.StatusCancelled {
            open++
        }
    }
    if open == 0 {
        // Finished list: nudge, and re-nudge at the shared cadence while the
        // model ignores it (owner ruling 2026-11-30: the reported sessions
        // ignored a single instruction across 61 tool results).
        if lastFollow > boundary && turnsSinceFollow < sessionTodoTurnsBetweenReminders {
            return "", false
        }
        return sessionTodoFollowThroughText, true
    }
    // Open list: stale only after enough task turns without a write; then
    // re-nudge at the same cadence (task turns since the last update reminder,
    // plan-mode style).
    if taskTurns < sessionTodoTurnsBetweenReminders {
        return "", false
    }
    if lastUpdate > boundary && turnsSinceUpdate < sessionTodoTurnsBetweenReminders {
        return "", false
    }
    return fmt.Sprintf(sessionTodoUpdateText, taskTurns), true
}

// scanSessionTodoHistory returns the last checklist-write index and the last
// index of each reminder kind (anywhere in msgs; -1 when absent). Task turns
// are counted by the caller against the final boundary.
func scanSessionTodoHistory(msgs []llm.Message) (boundary, lastFollow, lastUpdate int) {
    boundary, lastFollow, lastUpdate = -1, -1, -1
    for i, m := range msgs {
        if m.Role == llm.RoleAssistant {
            for _, tc := range m.ToolCalls {
                if strings.TrimSpace(tc.Function.Name) != "session_todo" {
                    continue
                }
                var in struct {
                    Action string            `json:"action"`
                    Items  []json.RawMessage `json:"items"`
                }
                _ = json.Unmarshal([]byte(tc.Function.Arguments), &in)
                if strings.EqualFold(strings.TrimSpace(in.Action), "clear") || len(in.Items) > 0 {
                    boundary = i
                }
            }
            continue
        }
        if m.Role != llm.RoleUser {
            continue
        }
        text := strings.TrimSpace(llm.TextContent(m.Parts...))
        if m.IsMeta && strings.Contains(text, sessionTodoFollowThroughMarker) {
            lastFollow = i
        }
        if m.IsMeta && strings.Contains(text, sessionTodoUpdateMarker) {
            lastUpdate = i
        }
    }
    return
}

// isSessionTodoTaskTurn reports whether a message carries instructions rather
// than engine-injected context: not a <system-reminder> reminder and not the
// trailing environment addendum. Peer task envelopes are meta but carry work,
// so meta alone does not disqualify.
func isSessionTodoTaskTurn(m llm.Message) bool {
    if m.Role != llm.RoleUser {
        return false
    }
    text := strings.TrimSpace(llm.TextContent(m.Parts...))
    return !strings.HasPrefix(text, "<system-reminder>") &&
        !strings.HasPrefix(text, promptCacheEnvironmentPrefix)
}
```

设计要点（评审承重）：

- **转写级去重＋节流修累积**：提醒经采纳持久化、从转写读回（IsMeta round-trip
  已评审核实：message_parts.go:293/383），boundary 后按 marker 计数；两种提醒
  都是每 5 个任务轮次至多一条（owner 裁决 closed 也重投——报障会话忽略单次
  指令），不是 v1 的逐轮累积。
- **boundary 只计写**：镜像工具写判定（items 非空或 clear）；读不重置去重。
- **文件 IO 口径（评审更正）**：只要有任务轮次晚于最后写入（活跃轮次内的每次
  工具迭代），每请求读一次小 JSON——与 planModeLLM 每请求 state.Get 同量级；
  无任务轮次时零文件 IO。先扫 msgs（内存）短路多数请求。
- **失败不采纳**：编排循环错误路径不 take sink → 提醒不进转写 → 下次重投。
- **不检查工具表**：自定义 policy 禁了 session_todo 的会话清单必为空，
  条件自然不成立——自守卫，不写防御分支。
- 已知窄缝：peer_status 回执独自成轮计为任务轮次（有界，Maintenance）。

**Verify**: `CGO_ENABLED=1 go build -tags fts5 ./pkg/run` exit 0。

### Step 5: 接线

`pkg/run/runner.go` loadLocked，`wrapPeerAwarenessReminderLLM` 行（:1033）后：

```go
// The checklist reminder joins here for the same reason: it belongs to the
// conversation's next request, and a compaction's summary request must
// neither consume nor acknowledge it.
llmClient = wrapSessionTodoReminderLLM(llmClient, r.workspaceRoot())
```

**Verify**: `CGO_ENABLED=1 go build -tags fts5 ./...` exit 0。

### Step 6: 提醒测试（19 用例）

`pkg/run/config_test.go`。共用辅助（**可编译形状**；sink 必须装进 ctx——
评审指出 v1 helper 漏了它）：

```go
func todoReminderCtx(t *testing.T, sid, runID string) (context.Context, *reminderAdoptionSink) {
    t.Helper()
    sink := &reminderAdoptionSink{}
    ctx := withReminderAdoptionSink(llm.WithAgentSessionID(context.Background(), sid), sink)
    return tool.WithRunID(ctx, runID), sink
}

func closedTodoList(t *testing.T, stateRoot, sid string) {
    t.Helper()
    if _, err := state.Replace(stateRoot, sid, []state.Item{
        {ID: "1", Content: "round one step", Status: state.StatusCompleted},
    }); err != nil {
        t.Fatalf("seed list: %v", err)
    }
}

func openTodoList(t *testing.T, stateRoot, sid string) {
    t.Helper()
    if _, err := state.Replace(stateRoot, sid, []state.Item{
        {ID: "1", Content: "old step", Status: state.StatusInProgress},
    }); err != nil {
        t.Fatalf("seed list: %v", err)
    }
}

func todoWriteMsg(id, args string) llm.Message {
    return llm.AssistantMessage(nil, llm.ToolCall{
        ID:   id,
        Type: llm.ToolTypeFunction,
        Function: llm.FunctionCall{Name: "session_todo", Arguments: args},
    })
}

func msgsAfterClosedList(task string) []llm.Message {
    return []llm.Message{
        todoWriteMsg("c1", `{"action":"set","items":[{"id":"1","content":"round one step","status":"completed"}]}`),
        llm.ToolResultMessage("c1", llm.Text(`{"items":[{"id":"1","status":"completed"}]}`)),
        llm.UserMessage(llm.Text(task)),
    }
}

// followReminderMsg is one adopted follow-through reminder, as the transcript
// reads it back.
func followReminderMsg() llm.Message {
    return planReminderMessage(sessionTodoFollowThroughText)
}
```

用例（命名照此；golden 断言用常量拼 `<system-reminder>` 包裹）：

1. `TestSessionTodoReminderFiresWhenNewWorkArrivesAfterClosedList` —
   closedTodoList＋msgsAfterClosedList("task two")；inner 收 len(base)+1；
   末条 IsMeta user；文本逐字 golden；sink.take() 恰一条 insertAt=len(base)；
   base slice 不变；不含 claude/anthropic/openai/gemini。
2. `TestSessionTodoReminderSilentWhileTheClosingRunFinishes` — msgs 只到
   全完成写＋result（无之后 user）→ 零注入。
3. `TestSessionTodoReminderSilentWhileTheListIsFreshlyOpen` — openTodoList＋
   1 个任务消息 → 零注入（<5 轮）。
4. `TestSessionTodoReminderSilentWhenNoListExists` — 不播种＋任务消息 → 零。
5. `TestSessionTodoReminderOncePerClosedEpisode` — 首投后把
   followReminderMsg() 追加进 msgs 再请求 → 零；**再追加一条新任务消息
   （T3）仍零**（累积回归钉：评审 turn3 带 2 条的场景）；随后重新播种关闭
   清单＋msgs 追加新写＋result＋新任务 → 恰一条（新周期，旧提醒在新
   boundary 之前）。
6. `TestSessionTodoReminderStopsWhenAFreshListIsWritten` — 首投后
   state.Replace 写 open 新清单＋msgs 追加新写（boundary 后移）→ 零。
7. `TestSessionTodoReminderCountsPeerTaskTurns` — 新轮次是 IsMeta user＋
   `<cross-session-message from="x">\nnew task\n</cross-session-message>` →
   触发；变体：boundary 后只有 `<system-reminder>` meta → 零。
8. `TestSessionTodoReminderFiresAfterCompactionDroppedTheTodoCalls` — msgs
   无 session_todo 调用，含 user 摘要消息（"Another language model started…"）
   ＋closedTodoList → 触发。
9. `TestSessionTodoReminderNotAdoptedOnError` — inner.err → 错误透传、
   sink.take() 空；err 置 nil 同 msgs 再请求 → 仍注入。
10. `TestSessionTodoReminderMixedTerminalStatuses` — completed＋cancelled →
    触发。
11. `TestSessionTodoReminderIgnoresEnvironmentAddendum` — boundary 后只有
    promptCacheEnvironmentPrefix 开头的 meta user → 零；环境块＋真实任务并存
    → 恰一条。
12. `TestSessionTodoReminderWorkerContinuationShape` — sid 复合键
    `"main:cli-x:run-1:worker-1"`，closedTodoList 同键；msgs＝写＋result＋
    assistant 报告＋user 续轮（"Continue the existing worker task with the
    follow-up instructions below.\n\nFollow-up instructions:\nREVISION ROUND 1:
    now do phase two"）→ 触发。
13. `TestSessionTodoReminderReadDoesNotResetDedup` — msgs＝写＋result＋T2＋
    followReminderMsg()＋**list 读调用**（args `{"action":"list"}`）＋result＋
    T3 → 零注入（boundary 只计写）。
14. `TestSessionTodoReminderStaleOpenFiresAfterFiveTurns` — openTodoList＋
    写＋result＋5 个任务消息 → 触发 stale golden
    `fmt.Sprintf(sessionTodoUpdateText, 5)`。
15. `TestSessionTodoReminderStaleOpenSilentBeforeFiveTurns` — 4 个任务消息 →
    零。
16. `TestSessionTodoReminderStaleOpenRepeatsEveryFiveTurns` — 14 的形状＋
    stale 提醒（planReminderMessage(fmt.Sprintf(sessionTodoUpdateText, 5))）
    ＋4 个任务消息 → 零；再加第 5 个 → 恰一条（计数=10）。
17. `TestSessionTodoReminderStaleOpenStopsAfterUpdate` — stale 触发后追加新写
    （open 清单）＋result＋1 任务 → 零（boundary 后移计数清零）。
18. `TestSessionTodoReminderStaleAndClosedDoNotCrossTrigger` — open 清单＋
    msgs＝写＋result＋5 任务＋stale 提醒＋1 任务 → 零（stale 节流：距上条
    提醒仅 1 轮；清单 open 不走 follow-through）；随后 state.Replace 换成全
    completed（msgs boundary 不动）→ follow-through 恰一条（lastFollow=-1
    ≤boundary；stale 提醒不算 follow-through，互不串扰）。
19. `TestSessionTodoReminderClosedReNudgesAfterFiveTurns` — closed 清单＋
    msgs＝写＋result＋T2＋followReminderMsg()＋4 个任务消息 → 零（节流）；
    再加第 5 个任务消息 → 恰一条 follow-through（turnsSinceFollow=5，
    owner 裁决的忽略重投）。

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run 'TestSessionTodoReminder' -count=1 -v` → 19 全 PASS。

### Step 7: 门禁

```bash
gofmt -l pkg/run pkg/tool
CGO_ENABLED=1 go vet -tags fts5 ./pkg/run ./pkg/tool
CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/tool ./pkg/turn ./pkg/state -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1   # 仅预存红
```

清单外失败先归因（git diff 对照，/tmp 拷贝 A/B），归因不清＝STOP。

### Step 8: 真机验收（S1 绿态／S2 不误报／S3 非 TTY／S4 真模型症状测量）

新 shell 重新 export Step 1 变量（WORK/FOREBRAIN_RUN_*/FAKE_DUMP_DIR/DRIVER），
**并把 Step 1 的 `free_port` 函数一起重贴到新 shell**（函数不随 env 继承）。
`bash "$DRIVER" build` 重建修复后二进制。

**S1 复现→修复**：`reset` 后按 Step 1 配方重跑（清 dump），同一 python 断言
把 `not in` 改 `in`：含 "task two" 的首条 turn 请求必须携带
"Checklist follow-through required"；`screen | grep -c` 提醒文本 = 0
（用户不可见）。取证存 evidence/。

**S2 回归**：`reset`，同一 2-shot 脚本只发 "task one" 一轮。断言：dump 所有
turn 请求（tools 非空）都不含两个 marker；screen 取证清单卡 1/1 completed。

**S3 非 TTY**：`FOREBRAIN_HOME="$WORK/home" "$WORK/forebrain" gateway start
</dev/null` → 正常诊断、不挂起。

**S4 真模型两期症状测量（owner 指定 meituan/LongCat-2.5；双臂归因，owner
裁决跑基线臂）**：phase two 提示词**绝不提 session_todo**（否则测的是指令
跟随，不是提醒效果——评审指出）；phase one 提工具名只是建立关闭清单的前置。
每臂先机器断言 phase one 产出了**关闭**清单（文件存在、有行、全 terminal），
不满足则该臂数字无意义、重跑；sid 用 `db` 子命令按 role='user' 取（`sid`
子命令取全表末行，可能落在子代理会话上——评审指出），两期间变化即中止该臂；
每臂独立空闲 proxy 端口。

```bash
# key 从真实 home 模型表读入 env，绝不回显（live_subagent.sh 同款 0600＋stdin 通道）：
export FOREBRAIN_E2E_ZHIPU_KEY="$(sqlite3 "file:$HOME/.forebrain/state/forebrain.state.sqlite?mode=ro" \
  "SELECT api_key FROM fb_llm_models WHERE provider='meituan' AND model='LongCat-2.5'")"
[ -n "$FOREBRAIN_E2E_ZHIPU_KEY" ] || echo "meituan key missing — STOP"
export LIVE_PROVIDER=meituan LIVE_MODEL=LongCat-2.5 LIVE_UPSTREAM=https://api.longcat.chat/openai
# free_port 函数须先从 Step 1 重贴到本 shell（见 Step 8 开头）。

two_phase() { # $1=LIVE_WORK 目录  $2=tmux session 名  $3=baseline|fixed  $4=proxy 起始端口
  LIVE_WORK="$1"; LIVE_SESSION="$2"
  LIVE_PROXY_PORT=$(free_port "$4") || return 1   # 先赋值测失败再 export；每臂独立空闲端口
  export LIVE_WORK LIVE_SESSION LIVE_PROXY_PORT
  if [ "$3" = baseline ]; then
    mkdir -p "$LIVE_WORK"
    cp "$WORK/baseline-bin/forebrain" "$LIVE_WORK/forebrain"   # Step 1 保存的修复前二进制
    scripts/install-dictionary.sh "$LIVE_WORK"
    scripts/install-assets.sh "$LIVE_WORK"
  fi
  bash scripts/acceptance/live_subagent.sh start   # $LIVE_WORK/forebrain 存在则复用，否则构建当前源码
  bash scripts/acceptance/live_subagent.sh submit "Phase one: use session_todo to track a two-step task — create file a.txt and file b.txt in this project, mark both rows completed, then reply PHASE ONE DONE."
  bash scripts/acceptance/live_subagent.sh wait "PHASE ONE DONE" 180
  SID=$(bash scripts/acceptance/live_subagent.sh db "SELECT session_id FROM fb_messages WHERE role='user' ORDER BY id DESC LIMIT 1")
  # 前置断言（评审第 4 轮）：phase one 必须产出**关闭**清单，否则两臂数字无意义。
  if ! python3 - "$LIVE_WORK/home/workspace/state/todos/$SID.json" <<'EOF'
import json, sys
d = json.load(open(sys.argv[1]))
items = d.get("items", [])
assert items and all(i["status"] in ("completed", "cancelled") for i in items), "phase-one checklist not closed"
print("PRECONDITION OK: phase-one checklist closed,", len(items), "rows")
EOF
  then
    echo "ARM $3 precondition FAILED (list open/absent) — rerun"
    bash scripts/acceptance/live_subagent.sh stop
    return 1
  fi
  T0=$(date +%s)   # 必须在 phase one 最终消息之后（wait 已返回），慢写不被计入
  bash scripts/acceptance/live_subagent.sh submit "Phase two: now a different task — create file c.txt and file d.txt. Reply PHASE TWO DONE when finished."
  bash scripts/acceptance/live_subagent.sh wait "PHASE TWO DONE" 180
  SID2=$(bash scripts/acceptance/live_subagent.sh db "SELECT session_id FROM fb_messages WHERE role='user' ORDER BY id DESC LIMIT 1")
  if [ "$SID" != "$SID2" ]; then
    echo "SID CHANGED $SID -> $SID2 — STOP"
    bash scripts/acceptance/live_subagent.sh stop
    return 1
  fi
  COUNT=$(sqlite3 "file:$LIVE_WORK/home/state/forebrain.state.sqlite?mode=ro" \
    "SELECT COUNT(*) FROM fb_messages WHERE session_id='$SID' AND created_at>$T0 AND role='assistant' AND parts LIKE '%session_todo%';")
  echo "ARM $3 session_todo calls after closure: $COUNT"
  cat "$LIVE_WORK/home/workspace/state/todos/$SID.json"
  bash scripts/acceptance/live_subagent.sh stop    # 删 creds/key 文件
  # 基线臂症状未复现（count≠0）＝该臂失败，run_arm 据此自动重跑一次；
  # 修复臂的 count 由执行者按判读规则裁决（=0 是 STOP 交 owner，不是基础设施重试）。
  if [ "$3" = baseline ] && [ "$COUNT" != "0" ]; then
    echo "baseline symptom not reproduced (count=$COUNT) — retry"
    return 1
  fi
}

run_arm() { # $1=baseline|fixed；基础设施/前置/SID 失败至多重跑一次
  local attempt
  for attempt in 1 2; do
    two_phase "$(mktemp -d /tmp/fb400$1.XXXXXX)" "fb400$1$attempt" "$1" 8751 && return 0
  done
  echo "ARM $1 failed twice — STOP"
  return 1
}

run_arm baseline   # 期望计数 0（症状复现）
run_arm fixed      # 期望计数 ≥1（症状消失）
```

期望：**基线臂=0 且修复臂≥1**，两臂前置断言 OK；两臂屏幕、计数与 todo 文件
（cat 输出）取证存 evidence/。成本（双臂＋至多各一次重跑）已由 owner
基线臂裁决接受。判读：
- 基线臂≥1：该次真模型自发更新了清单，症状未复现——two_phase 已返回失败、
  run_arm 自动重跑一次；重跑仍≥1 则如实报告归因不确定，交 owner（不得把
  修复臂≥1 单独当通过）。
- 修复臂=0：机制已由 S1 证明但模型不合规——STOP 报告转写/dump 交 owner。
真模型调用有成本，两期任务刻意小（各两个文件）。

收尾：`bash "$DRIVER" stop`；保留 evidence。**不碰真实 ~/.forebrain**（S4 只
读它的 key，写入全在隔离 home）。

### Step 9: 收口回填

本文件 Status 改 DONE＋日期＋`## Implementation Status`/验收记录（场景→证据，
含 S4 计数与工具链坑）；README 索引行同步；`git status` 核对改动⊆Scope；
**不 commit**。

## Test plan

- 19 提醒用例＋1 描述用例，先红后绿（红态＝Step 1 dump 无提醒；描述用例
  Step 2 前 FAIL）。
- 范本：config_test.go LSP/peer 族；request_permissions_test.go:4222；
  session_tools_test.go:509/523-531。
- 回归：四包全量＋architecture＋gofmt/vet。
- 真机：S1 A/B 红→绿（引擎因果）；S2 不误报；S3 非 TTY；**S4 真模型双臂症状
  测量（meituan/LongCat-2.5：基线臂=0 且修复臂≥1）——报障症状消失的直接
  归因证明**。
- 诚实边界：fake provider 的 todo 文件断言仅证脚本链路；模型合规由 S4 测量。
  S4 任一臂不达标按 STOP/判读规则处理，不静默标 DONE。

## Done criteria（机器可查）

- [ ] `grep -c "across rounds" pkg/tool/session_tools.go` = 1
- [ ] `grep -c "wrapSessionTodoReminderLLM" pkg/run/runner.go` = 1
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run TestSessionTodoReminder -count=1 -v` 计数 = 19 全 PASS
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run TestSessionTodo -count=1` exit 0
- [ ] 四包回归 exit 0；gofmt 无输出；vet exit 0；architecture 仅预存红
- [ ] S1：baseline 含 task two 首条 turn 请求无 marker、fixed 同位有；屏幕 grep = 0
- [ ] S2：全部 turn 请求无两个 marker
- [ ] S4：meituan/LongCat-2.5 双臂——两臂前置断言 OK（phase one 清单关闭）、
      基线臂关闭后调用数=0、修复臂≥1（计数与证据存档）；不达标按判读规则
      STOP/报告，不标 DONE
- [ ] `git status --porcelain` 改动 ⊆ Scope；零 commit
- [ ] README 行与本文件 Status 回填

## STOP conditions

- Drift check 内容不符（尤其并行代理动了 middleware 结构/接线、runner.go、
  session_tools.go）→ 停，peer_send 协调。
- 任一验证两次修复尝试后仍失败 → 停，报告证据。
- 需要碰 out-of-scope 文件（特别是要新增 pkg/... import）→ 停。
- 前提证伪：state.Load/Replace、planReminderMessage、recordReminderAdoption、
  采纳环失败路径语义与摘录不符 → 停。
- architecture 清单外新红归因到本改动 → 停。
- S2 红（首轮收尾误注入）→ 触发条件缺陷，修条件不放宽断言。
- S4 修复臂=0（真模型不合规）→ 停，报告转写/dump 交 owner；基线臂重跑一次
  仍≥1（症状未复现）→ 报告归因不确定交 owner；任一臂前置/SID/端口失败两次
  → 停，报告工具链证据。
- 端口占用/provider 未绑定/向导两次尝试不过 → 工具链问题，停并报告（非产品
  bug）；端口占用先换空闲端口重试一次。
- meituan key 缺失或真模型调用持续失败 → 停，报告（不偷换其他模型——owner
  指定了 meituan/LongCat-2.5）。

## Maintenance notes

- 去重/节流完全靠转写里的提醒标记（两个 marker 常量）。改提醒措辞必须保留
  marker 子串，否则历史提醒不被计数→重复注入。评审 scrutinize 任何措辞改动。
- 引擎提醒一律 `<system-reminder>` 包裹（planReminderMessage 唯一入口）；
  环境块尾追用 promptCacheEnvironmentPrefix 排除。新增注入点绕过这两者会被
  误判为任务轮次。
- 已知窄缝：peer_status 回执（meta、非 system-reminder）独自成轮计为任务
  轮次——可能让 stale 计数偏快或给关闭清单多投一条条件式 nudge；有界，
  owner 报噪再收紧。
- 两种提醒共用节流常量 sessionTodoTurnsBetweenReminders=5（owner 裁决 closed
  也重投）：长期被忽略的清单会留 N/5 条提醒（每条对应真实陈旧/真实新轮次），
  与 plan-mode 提醒同量级，可接受；改节奏只改这一个常量。
- boundary 只计写（items 非空或 clear），镜像 session_tools.go:196-204；
  工具写判定若变，这里同步。
- 压缩两条路都不经提醒链；压缩丢掉提醒后最多多投一条，不会累积。
- 同类已扫描：intermediate_tool 是 append-only 无终态，不具备冻结形状；
  仓库无其它 closed-state 会话级工具。
- 并行代理 plans/401 若改 config.go 结构，合并注意插入点（peerAwarenessRuns
  之后）相对位置；其 Out of scope 已列本计划文件归我。
- 评审取证副本 .worktrees/plan-review-3433631262 属评审者，不由本计划清理。
## Implementation Status

**VERDICT: BLOCK（pending plans/402 根治共享提醒持久化；owner 2026-11-30 裁决
「不搞临时方案，必须彻底修复」，否决按会话缓存 REVISE）**

- **Worktree/分支**：`.worktrees/exec-400-session-todo` ／ `exec-400-session-todo`
  （BASE `e2e8d4ef`）。提交：`130cf8df`（修复，5 文件 +623/−1）＋
  `f97c8b12`（预存 flaky 一并修，owner 裁决 scope 扩展，process_tool_test.go）。
  未 push/merge；合并是 owner 决定（dev 已前进，rebase 目标随之移动）。
- **执行者**：alibaba/deepseek-v4.1-flash-1017（owner 移交）。初轮 STOPPED于
  S4 基线臂（3 次 0/2/2，phase-one 启动效应致基线不可靠复现）→ owner 裁决
  改「现场基线＋S1 A/B＋修复臂」→ 续轮修复臂 COMPLETE → 缓存 REVISE 被 owner
  停下（转向 402 根治）。被停 REVISE 在 worktree 留了**未提交**的半成品
  config.go 改动（sessionTodoNudge 类型残片，编译红）——按 owner 裁决废弃，
  交付状态以 HEAD `f97c8b12` 为准。

### Tech lead 亲跑判据（worktree 内）
- `grep -c "across rounds" pkg/tool/session_tools.go` = 1 ✓
- `grep -c wrapSessionTodoReminderLLM pkg/run/runner.go` = 1 ✓
- `go test -tags fts5 ./pkg/run -run TestSessionTodoReminder -count=1 -v`：
  **19/19 PASS** ✓
- `go test -tags fts5 ./pkg/tool -run TestSessionTodo -count=1`：ok ✓
- 四包回归：run/turn/state ok；pkg/tool 首跑一次间歇红→诊断为预存 flaky
  （TestReapOrphanProcessesKillsAMatchingOrphan，执行者已证根因并修 f97c8b12），
  修后连跑 4 次全绿 ✓
- gofmt 无输出、vet exit 0 ✓
- architecture：恰 4 预存红＋TestWebBuildLoadsNoExternalAsset（worktree 无
  dist 构建，环境性，基线同红）✓
- scope：`git diff --stat e2e8d4ef..HEAD` 恰 5 in-scope 文件＋flaky 修复
  （owner 批准扩展）；生产 diff 与计划逐字一致 ✓
- **S1 A/B 亲验**：/tmp/fb400.oaGxyp/evidence/step1-red-request-0004.json
  （task two，无 marker）vs s1-fixed-request.json（task two，有 marker）✓
- S2/S3 取证在 evidence/（s2-screen.txt 清单卡 1/1、s3-gateway.txt 非 TTY）✓
- **S4 修复臂**（meituan/LongCat-2.5，/tmp/fb400fixed.9IARyn）：前置断言 OK、
  SID 稳定、关闭后真实调用=**2≥1**；模型 reasoning 明确引用提醒文本
  （phase two 从未提工具名）→ 症状消失、归因成立（现场基线＋S1＋修复臂）✓

### 未达标项（BLOCK 原因）
- **5 任务轮节奏裁决（owner 裁决④）在多工具轮失守**：tech lead 探针
  （/tmp/fb400probe2.IwLPLD，带 reasoning fake provider）＋S4 DB 证明：多工具轮
  注入的提醒**不落盘**（共享 suffix-only 对账丢弃，机制见 402 根因节），下一轮
  立即重投。单请求轮正常。此为共享持久化机制缺口（plan-mode 同病，预存），
  非 400 代码缺陷；400 中间件按设计工作，**402 落地后节奏判据自然达标，400
  无需代码改动**。owner 否决缓存临时方案，裁决 402 根治。

### 已接受偏差（评审判定合理）
- test 9 断言改为钉真实采纳语义（失败调用 record 仍 held、未采纳进转写、
  下次重投），与 LSP/peer 一致；计划原文「sink.take() 空」与机制不符。
- native deps：github 不通，从主树 third_party 拷贝已 fetch 归档并核 pin
  （libtokenizers v1.27.0、pdfium chromium/8100），主树未改。
- S4 计量修正：只数真实调用（parts LIKE '%"name":"session_todo"%'），
  wait 用答案自身 text part（防回显假成功/防 reasoning 提及误计）。
- 预存 flaky 本期一并修（owner 裁决，常设规则）。

### 待办（依赖 402）
- 402 落地后重验：多工具轮提醒落盘＋跨轮 5 轮节奏（402 S1）；真模型第三轮
  不立即重投（402 S3）。届时 400 改 APPROVE，由 owner 决定合并顺序。

### 依赖解除（2026-11-30 追加）
plans/402（共享提醒持久化根治）已 APPROVE（worktree exec-402-persist-reminders，
基底 f97c8b12）。402 的 S1（turn3 不重投/turn7 重投恰一次）与 S3（meituan/
LongCat-2.5 真模型 turn3 不重投）证明多工具轮提醒落盘＋5 轮节奏成立 ⇒ 400 的
节奏判据达标，400 无需改码。**400 VERDICT 由 BLOCK 升 APPROVE**。两 worktree
（400 exec-400-session-todo @ f97c8b12；402 exec-402-persist-reminders @ e472e665，
402 基于 400）待 owner 排序合并，均未 push。

### 合并落地（2026-11-30，owner 授权）
随 402 rebase dev 后 ff-only 落 dev `f7708889`（rebased 提交 0fc82c1a＋6003a248）。
worktree exec-400-session-todo（含被否决缓存 WIP，owner 授权废弃）与同名分支
已清理。未 push。
