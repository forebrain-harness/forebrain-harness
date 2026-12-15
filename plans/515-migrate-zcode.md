# Plan 515: `/migrate` 新增 ZCode 来源——导入会话、子代理转录、记忆、技能、计划、用户/项目级 MCP 与输入历史（语义对齐 WorkBuddy）

> **执行器说明**：逐步照做。每一步末尾的 **Verify** 命令必须实跑并得到期望结果，再进下一步；任一 **STOP 条件**出现就停下来汇报，不要即兴发挥。全部完成后把 `plans/README.md` 里本计划的状态行改成 DONE（评审方派发你时明确说自己维护索引的除外）。
>
> **Drift check（先跑）**：基线 = dev `d0610d7f`。`git diff --stat d0610d7f -- <下方 Scope 列出的每个路径>` 与 `git status --porcelain -- <同一路径集>`。任一 in-scope 文件自本计划写成后变了（已提交或未提交），就把「Current state」里的摘录与现码逐字比对；**内容不一致 = STOP**（只有行号漂移不算）。

## Status

- **Priority**：P1（owner 2026-12-15 点名功能）
- **Effort**：L
- **Risk**：MED（读用户本机 `~/.zcode` 数据、写 `fb_sessions`/`fb_messages` 与 forebrain 配置；不碰 `~/.zcode` 任何文件、不碰 `~/.forebrain`）。要说在前面的四点：① 会话不在 jsonl 而在 **SQLite**（`cli/db/db.sqlite`，本机 55 MB），沿用 `openSQLiteSnapshot` 的「复制到临时目录再只读打开」做法——它保证不锁原库，但**不保证副本一致**：ZCode 正在写时拷 `-wal` 可能拷到半截；所以 ② **正在运行的会话本次不导**（owner 2026-12-15 裁决）：ZCode 是流式原地更新 part（真实库里全部 tool/reasoning part 与 932 个 text part 的 `time_updated > time_created`），而增量追加按 `message_id` 去重，半截内容一旦导入就不会被后续重跑修正——发现时读 `turn_usage.status='running'` 与 `session_runtime_presence` 两张表，命中及其子会话留给下一次，报告一句说明；真机验收的硬前置是 ZCode 已退出；③ ZCode 的消息有 **`semantics` 可见性模型**（界面显示什么 ≠ 模型看到什么），按 owner 裁决「模型看到什么导什么」映射；④ 本机 17 个插件全是 ZCode 自带（bundled），按 owner 裁决整体排除，所以真机上技能/MCP/计划/LSP 四类 **0 候选**，这四类以夹具单测 + 一个只有资产的夹具根验收。
- **Depends on**：none（plan 424 WorkBuddy 来源是范本与共享代码来源；plan 514 Qoder 来源是同类计划的前例）
- **Category**：migration（新来源 ×1）
- **Planned at**：commit `d0610d7f`（dev），2026-12-15，源码零改动

## Why this matters

owner 原话：「如截图所示，tui端的/migrate命令不支持从zcode客户端迁移会话、记忆、技能、MCP、LSP等数据，请参考和对齐workbuddy数据迁移的语义和功能，完整实现tui端通过/migrate命令迁移zcode客户端数据的功能，并以本机安装的zcode客户端做真机验证」。owner 另授权：「可以逆向本机安装的zcode客户端」。

本机装着 ZCode 桌面版 **4.2.0**（`/Applications/ZCode.app`，CLI runtime `Contents/Resources/glm/zcode.cjs`，会话行记录的 runtime 版本 0.16.9–0.18.4），数据根 `~/.zcode`：**28 个会话**（13 个交互会话 + 14 个子代理子会话 + 1 个选区侧聊）、3,080 条消息、11,401 个 part（其中 3,120 个工具调用）、3 次压缩、6 张用户图片、67 行输入历史、5 个项目记忆目录（21 份记忆事实文件）。今天 `/migrate` 的来源选择器里没有 ZCode 这一行，一个会话也导不进 forebrain。

ZCode 与已有四个来源都不同：会话与消息不是文件而是 **OpenCode 形状的 SQLite 表**（`session`/`message`/`part`），每条消息带 `semantics{origin,kind,uiVisibility,providerVisibility,transcriptVisibility}`；工具调用与结果在**同一个** part 里；用户图片是 `zcode-artifact://` 引用、字节在 `cli/artifacts/` 的 data-URL 文件里；记忆目录名是 `<项目名>-<sha256(项目路径)[:16]>`；用户级 MCP 在 `cli/config.json#mcp.servers`（`.agents/mcp.json` 兜底）、项目级在 `<cwd>/.zcode/config.json`；计划由 `ExitPlanMode` 写到 `<cwd>/.zcode/plans/plan-<会话id>.md`；插件开关在 `cli/config.json#plugins`。本计划让 `/migrate` 多出 **ZCode** 一行，走与 Claude/Codex/WorkBuddy/Qoder 相同的 picker 流程、增量账本、续聊不变量与报告。

## Current state

### A. ZCode 数据格式（2026-12-15 只读实测 + 逆向 `zcode.cjs`；【V】= 本人命令验证，【R】= 逆向 runtime 取证后本人用真实库复核，【I】= 推断）

**A0. 根目录**【R/V】：ZCode 桌面版数据根 `~/.zcode`（runtime `storage.dir` 默认 `~/.zcode`；环境变量 **`ZCODE_STORAGE_DIR`** 覆盖整个 `.zcode` 根——`zcode.cjs` 里 `Xae/Eal/d1r` 三处都是 `process.env.ZCODE_STORAGE_DIR?.trim() || join(homedir(), ".zcode")`；beta 另有 `.zcode-beta`，不认）。`ZCODE_DATA_BASE_DIR` 只改 `v2/` 下的 provider/凭据目录，不是数据根。子目录：`cli/`（agent runtime：`db/db.sqlite`、`memories/`、`config.json`〔本机不存在〕、`plugins/`、`artifacts/`、`exec/`、`image-cache/`、`agents/`、`rollout/`、`log/`）、`v2/`（桌面端：`setting.json`、`provider_config.json`、`credentials.json`、`tasks-index.sqlite`）、`workspace/`、`preinstalled-tools/`、`backup/`。`~/Library/Application Support/ZCode/` 只有 Chromium profile（Cookies/Cache/IndexedDB），无用户数据【V】。

**A1. 会话库 `cli/db/db.sqlite`**【V，`sqlite3 "file:…?mode=ro&immutable=1"` 打开；**直接 `sqlite3 <库>` 会在用户目录留下 `-shm`/`-wal` 伴生文件——本人调查时留下了四个，已删除；执行器一律用 `immutable=1` 或先复制再读**】。相关表：

```sql
session(id PK, project_id, parent_id, directory NOT NULL, title NOT NULL, title_source, task_type DEFAULT 'interactive', time_created/updated INTEGER/*毫秒*/, time_archived, time_deleted, permission JSON '{"mode":"yolo"}', version, …)
message(id PK, session_id→session, time_created/updated INTEGER, data TEXT/*JSON*/, sequence INTEGER)
part(id PK, message_id→message, session_id, time_created/updated INTEGER, data TEXT/*JSON*/, sequence INTEGER)
input_history(id PK, project_id, session_id, text NOT NULL, kind /*'prompt'|'steered_input'*/, time_created INTEGER, attachments)
session_purge(session_id PK, state 'deleting'|'deleted', …)
turn_usage(session_id, turn_id, status /*'running'|'completed'|'error'|'cancelled'*/, …)      -- 一轮一行；status 是普通列
session_runtime_presence(session_id, owner_id, process_id)                                   -- 正被某个 runtime 打开的会话
```
- **运行态**【R/V】：`turn_usage.status='running'` = 该会话有一轮正在进行（流式文本、思考、工具都在这一轮里原地更新）；`session_runtime_presence` 有行 = 该会话正被某个 runtime 持有。本机两者都为 0（ZCode 已退出）【V】。两列都是普通列，SQL 不需要 `json_extract`。
- **删除语义**【R】：`softDeleteSession` = `update session set time_deleted = coalesce(time_deleted, ?)`；列表 `listSessions` 过滤 `time_deleted is null` 与 `not exists(select 1 from session_purge …)`；硬删只在 `purgeSessions` 里。`task_type` 取值 `interactive | subagent_child | selection_side_chat | workflow_child | nested_workflow_child`，后四类都带 `parent_id`（父会话删除时级联）。本机 28 行：`interactive` 13、`subagent_child` 14、`selection_side_chat` 1；0 删除、0 purge【V】。
- **消息 `data`**（zod schema【R】+ 真实分布【V】）：`role: user|assistant`、`time{created,completed?}`（毫秒）、`synthetic?`、`source?`、`visibility?: 'user-visible'|'model-only'`、`semantics?{origin: real_user|agent_runtime|system|migration|import, kind: user_prompt|slash_command|system_reminder|background_notification|subagent_notification|todo_reminder|rewind_notice|fork_notice|timeline_event|compact_summary|shared_context|assistant_response, uiVisibility: visible|hidden|debug, providerVisibility: visible|hidden, transcriptVisibility: visible|hidden}`；assistant 另有 `parentID`、`modelId`/`providerId`、`model{providerId,modelId,options}`、`path{cwd,root}`、`tokens{total,input,output,reasoning,cache{read,write}}`、`finish`、`error?`；user 另有 `contextSnapshot.envInfo{cwd,gitBranch,…}`、`metadata`、`summary{title,body}`（仅 compact_summary）。
- **runtime 自己的分类函数**【R，`zcode.cjs` `function nw(e)`】：`kind==="compact_summary" || summary!==undefined` → `providerContextOnly`；`kind==="timeline_event" && uiVisibility!=="hidden"` → `timelineOnly`；`origin==="real_user" && !synthetic && visibility!=="model-only"` → `realUserInput`；assistant 且 `assistant_response` 且 ui/transcript 都 visible → `visibleAssistant`；`providerVisibility==="visible"` → `providerContextOnly`；`fork_notice` → `timelineOnly`；`origin==="agent_runtime" || hidden` → `hiddenSynthetic`。本机分布【V】：`visibleAssistant` 2,403；`realUserInput` 85；`providerContextOnly` = 全部 `visibility:"model-only"` 行（system_reminder 289、todo_reminder 208、background_notification 40、assistant 23、real_user 5、subagent_notification 2）+ compact_summary 3；`timelineOnly` 22（assistant `timeline_event`）；`hiddenSynthetic` 0。
- **part `data`**【R/V】（`type` 判别）：`text{text,synthetic?,ignored?}`、`reasoning{text}`、`file{mime,filename?,url,source?{path},metadata?{originalUrl}}`、`tool{callID,declarationIndex,tool,state{status: pending|running|completed|error,input,output,error?,title,metadata,time{start,end}}}`（**注意库里拼作 `callID`**，runtime 协议 schema 写的是 `callId`——两种都认）、`step-start`、`step-finish{reason,tokens,cost}`、`snapshot`、`patch`、`compaction{auto,trigger,phase,compactReason?,replace,timelineStatus,boundaryId?,summaryMessageId?,tail_start_id?,compactBoundary?{boundaryId,preservedSegment?{anchorMessageId,headMessageId,tailMessageId},…}}`、`timeline{timelineType: context_compaction|goal_verification|session_fork|model_change|worktree_creation}`、`subagent`、`agent`、`retry`。本机分布【V】：tool 3,120（completed **3,088**、error 32；**无 pending/running**）、step-start 2,426、step-finish 2,390、reasoning 2,146、text 1,284、timeline 22、compaction 7、file 6。**part 是流式原地更新的**【V】：`time_updated > time_created` 的 part 6,219 个——全部 3,120 个 tool、全部 2,146 个 reasoning、932 个 text（流式增长；tool 的最大更新跨度 609 秒）；`message` 同样 2,430/3,080 条被原地更新。所以「同一 part 的内容会变」是这个格式的常态，增量追加（按 `message_id` 去重）对**已导入后在原地变化的 part** 无能为力——这正是 §C 第 8 条「运行中的会话本次不导」的根据。工具名【V】：Bash 1,995、Read 637、Edit 202、Write 151、TodoWrite 99、Agent 14、Skill 9、SendMessage/TaskOutput/TaskStop 各 3、RespondToCoordinator 2、AskUserQuestion/webReader 各 1——`toolmap.go` 已覆盖 Bash/Read/Write/Edit/Agent/AskUserQuestion，其余按源名渲染（不加映射，沿 514 裁决 8）。
- **压缩**【V】：一次压缩 = 一条 assistant `timeline_event` 消息带 `timeline`/`compaction` part（`boundaryId`、`summaryMessageId`、`tail_start_id`、`replace:true`）+ 紧随的 user `compact_summary` 消息（`summary.body` 是摘要正文，其 `compaction` part 带 `compactBoundary.preservedSegment{anchor/head/tail}` 与 `compactReason:"context_limit"`、`trigger:"auto"`）。`timelineStatus:"interrupted"` 的压缩（本机 1 次）没有摘要消息。三次成功压缩都在 `sess_29dee288-…`。映射同 Claude：边界行（`Role: system`、`IsBoundary`、`ReplacementHistory = [CompactSummaryPrefix+body] + preservedSegment(head..tail 行)`）。
- **子会话标题**：`session.title` 就是 ZCode 自己显示的标题（`title_source: first_input`，如 `You are a read-only performance auditor…`）【V】；父会话 `Agent` 工具调用的 `input.description`（如 `Audit pkg/state schema/migration perf`）不出现在子会话上。子会话的 `directory` 与父相同【V】。

**A2. 图片与溢出输出**【R/V】：用户图片 part `file{url:"zcode-artifact://<session>/<id>", mime, source.path?, metadata.originalUrl?}`；artifact store【R，`NodeToolArtifactStore.readArtifactFile`] = `cli/artifacts/<Fae(sessionId)>/` 下**文件名包含 `<id>`** 的那个文件（`Fae` = 非 `[A-Za-z0-9._-]` 换成 `_`、截 120），内容是 `data:<mime>;base64,…` data URL【V，本机 6 个 file part 的 artifact 文件都在：`attachment-N-tool-result-<id>.txt`、`prompt-attachment-upload-…-tool-result-<id>.txt`】。`image-cache/<session>/image-<sha256(uri)[:32]>.<ext>` 是从 artifact 派生的缩放图【R】，不读。大输出旁路：`state.output` = `<persisted-output>\nOutput too large (…). Full output saved to: /Users/…/.zcode/cli/exec/<session>/<callId>-stdout.log\n\nPreview…`——与 WorkBuddy 同一标记，`workbuddyPersistedPath` 直接复用；文件只在 `<root>/cli/` 内内联（`spilledUnder` 的词法约束，与 Qoder 同款）。**本机 12 个命中里只有 4 个落在数据根内**（`~/.zcode/cli/exec/…`，内联），7 个在 `$TMPDIR/zcode-bash-*/…`（数据根外，按约束只保留预览——这是设计决定：转录是数据，不让它把导入器指到源目录之外），1 个文件已丢【V】。`state.metadata.serialization.truncated` 本机 0 命中【V】。

**A3. 记忆**【R/V】：`cli/memories/projects/<slug>-<16hex>/memory/*.md` + `MEMORY.md` 索引；目录名 = `<sanitize(basename) lowercase 截 48>-<sha256(workspaceIdentity 或 resolve(workspacePath)，win32 先 lowercase) 前 16 hex>`【R，`resolveProjectMemoryRoot`】。本机 5 个目录【V】：`forebrain-harness-5e450fba0f0992a7`（13 份 + MEMORY.md）、`chatibs_audit_agent-34d7c2504c542083`（7 + 索引）、`chatibs-6f04d4e8915277be`（1 + 索引；**该项目的目录 `/Users/doudou/workspace/hundsun/guangfa/chatibs` 已不存在**，但会话与记忆都还在，哈希就是身份，解析不能要求目录存在）、`photo-…`、`default-…`（空）；事实文件合计 21。sha256 本人逐个核对相等【V：`sha256("/Users/doudou/workspace/unionj-cloud/forebrain-harness")[:16] = 5e450fba0f0992a7`】。事实文件带 front matter `name/description/metadata{node_type,type,originSessionId}`，与 Claude 记忆同形，`importMemoryNote` 原样可用。没有全局记忆目录；用户级指令文件 `~/.zcode/AGENTS.md`（本机不存在）【R：docs「换电脑要复制的文件」表】。

**A4. 技能与插件**【R/V】：用户技能 `~/.zcode/skills/*/SKILL.md`（本机不存在）；ZCode 也扫 `~/.agents/skills`（forebrain 自己已原生发现，`pkg/skill/roots.go:40`；本机有 `improve`）；`cli/config.json#skills.roots[]` 可加根目录【R】。插件缓存 `cli/plugins/cache/<市场>/<插件>/<版本>/`（与 Claude 同形，`.zcode-plugin/plugin.json` 优先、兼容 `.claude-plugin/plugin.json`，`.mcp.json`，`skills/*/SKILL.md`），数据目录 `cli/plugins/data/<插件>@<市场>`（= `${CLAUDE_PLUGIN_DATA}`）。**开关**【R】：`cli/config.json#plugins.enabled`（默认 true）、`plugins.enabledPlugins{"<名>@<市场>": true}`（非内置插件只有显式 true 才启用）、`plugins.suppressedBuiltins[]`（内置插件默认启用，列在这里才关）；内置 = `cli/plugins/marketplaces/zcode-plugins-official/bundled-marketplace.json#manifest.plugins[]`（本机 17 个，与缓存目录一一对应【V】）。内置插件的 `.mcp.json` 用 `${ZCODE_BASE_URL}` + `zcode_official` JWT 鉴权【V】，搬不过来。

**A5. MCP**【R，zod schema `ODa/DDa/MDa`】：用户级 `cli/config.json#mcp.servers{<名>:{type:"stdio",command,args?,cwd?,env?}|{type:"http"|"sse",url,headers?,oauth?}，公共 `enabled?/timeoutMs?/protocolVersion?/isolation?/alwaysLoad?`}`；**同一作用域内 `.zcode` 只要有一条服务器，`.agents/mcp.json#mcpServers` 整体忽略**（用户级 `~/.agents/mcp.json`，项目级 `<cwd>/.agents/mcp.json`）；项目级 `<cwd>/.zcode/config.json` 或 `<cwd>/zcode.json` 同结构【R，docs MCP 页 + `CONFIGURATION.zh-CN.md`】；同名以工作区为准（两处都导，各自落各自的文件，不冲突）。`cwd`/`oauth`/`timeoutMs`/`protocolVersion` forebrain 无对应（`rawMCPServer` 也没有），不携带、不提。本机：`cli/config.json`、`~/.agents/mcp.json`、各项目 `.zcode/` 都不存在【V】。

**A6. 计划**【R】：`ExitPlanMode` 批准后写 `<workspaceRoot>/.zcode/plans/plan-<sanitize(sessionId)>.md`（`resolveApprovedPlanFilePath`，`sanitize` = 非 `[A-Za-z0-9._-]` 换 `-`）。一个会话至多一份、同名覆盖。本机各项目无 `.zcode/`【V】。

**A7. 输入历史**【R/V】：`input_history` 表，`kind` 只有 `prompt`（发起一轮）与 `steered_input`（轮次中途追加）两种【R，`sendInput`/`enqueueDeferredInput`】，都是用户亲手输入；本机 48 + 19 = 67 行，60 个不同文本【V】。

**A8. 不读的**：`v2/tasks-index.sqlite`（桌面端任务列表；删除态以 A1 的 `time_deleted`/`session_purge` 为准）、`v2/provider_config.json`（模型供应商与密钥）、`v2/credentials.json`、`cli/agents/`、`cli/exec/`（溢出文件除外）、`cli/image-cache/`、`cli/rollout/`（model-io 日志）、`cli/log/`、`v2/logs/`、`memory-diagnostics/`、`backup/`、`preinstalled-tools/`、`workspace/`；LSP（owner 裁决不导不提——ZCode v2 只登记插件的 `lspServers`、从不执行）；`plugins.dirs[]` 额外插件目录；`permission`/`hooks`/`command`（无 forebrain 对应）。

### B. forebrain `pkg/migrate` 现状（Layer 2；摘录为 dev `d0610d7f` 现码，行号本人 grep 核对）

**来源注册 `pkg/migrate/source.go`**
```go
// :25-26
KindQoderCN Kind = "qodercn"
KindQoder Kind = "qoder"
// :50
func DetectSources(claudeHome, codexHome, workbuddyHome, qoderCNHome, qoderHome string) []SourceInfo {
// :124 SourceRootPrompt   :142 DefaultSourceRoot（$CODEX_HOME/$WORKBUDDY_CONFIG_DIR/brand.configDirEnv/$CLAUDE_HOME）
// :203 sourceRootMarkers（任一 marker 存在即通过）  :244 sourceDisplayName（switch）  :259-271 *RootOverride 变量 + qoderRootOverrides
// :357 qoderRootAt(kind Kind, explicit string) string   // 显式(须存在) → override → $ENV(非空须存在) → ~/.dir(须存在)
```
调用点共 **10** 处：`pkg/tui/commands.go:3294` `migrate.DetectSources("", "", "", "", "")`；`source_test.go` 8 处（:150/:162/:172/:182/:192/:202/:222/:276）；**`qoder_test.go:490`**（`sources := DetectSources(roots["CLAUDE_HOME"], roots["CODEX_HOME"], roots["WORKBUDDY_CONFIG_DIR"], fixture.root, roots["QODER_CONFIG_DIR"])`，下一行断言 `len(sources) != 5` → fatal——改六参后不改它整个包编译失败）。

**SQLite 快照 `pkg/migrate/codex.go`**
```go
// :345
func openSQLiteSnapshot(path, prefix string) (*sql.DB, func(), error)   // 复制 -wal/-shm 到临时目录，state.OpenReadOnly 打开副本
// :610
var stateOpenReadOnly = state.OpenReadOnly
```
WorkBuddy/Qoder 读外来 SQLite 的语句都是可移植拼写（`COALESCE`/`?`），**不用 `json_extract`/`rowid`/`IFNULL`/`PRAGMA`**——`pkg/architecture/dialect_coverage.go` 的 `sqliteOnlyMarkers` 会把 `json_extract(` 判成 SQLite-only 而拒绝（`codex.go` 之外无豁免）。所以 JSON 字段过滤一律在 Go 里做。另：`TestSQLiteStatementsUnchanged` 只收 query 调用**参数位置上的字符串字面量**（`pkg/architecture/sqlite_sql.go:94-106`）——SQL 写成 `const` 再传变量不会被收进快照，Step 5.5 的「恰好多七条」就核对不上，所以七条 SQL 一律内联在 `QueryContext(ctx, "…", args)` 处。

**导入器 `pkg/migrate/sessions.go` / `parse.go` / `toolmap.go`**
```go
// sessions.go:173 type sessionUnit struct{ Path, TargetID, ParentID string; IsChild bool; Bytes, MtimeMs int64; Title, Cwd, GitBranch string; FirstSeen, LastSeen int64 }
// sessions.go:223 func importUnits(ctx, units []sessionUnit, parse sessionParser, opts, progress, ledger) ([]SessionOutcome, int, int64)   // 串行 for 循环（:252）
// sessions.go:240 func importUnitsCapture(…, capture map[string]*parsedSession, ledger) (…, map[string]*parsedSession)
// sessions.go:392 type sessionParser func(ctx context.Context, path, sessionID string, onBadLine func()) (*parsedSession, error)
// sessions.go:476 claudeSessionTarget(sid) = "cli-"+sid      :588 importProjectRoot(opts, cwd)（不要求目录存在）
// parse.go:25   type parsedSession struct{ SessionID; Rows []parsedRow; Aggregates; cancelledResults int; toolCalls; boundaries; byUUID … }
// parse.go:52   type Aggregates struct{ Title; FirstSeen; LastSeen int64; Cwd; GitBranch string; PromptTok; CompletionTok int64; CostUSD float64 }
// parse.go:66   type parsedRow struct{ Role; Content; MessageID; PartsJSON; Model; UsageJSON; ToolStepID; ToolMetaJSON string; CreatedAt int64; SourceUUID string; IsBoundary bool; boundary state.CompactBoundaryPart; toolIdent toolCallIdent }
// parse.go:290  spilledUnder(path, root string) string      // 词法约束：只内联 root 内的绝对路径
// parse.go:624  flushBoundary：ReplacementHistory = [UserMessage(CompactSummaryPrefix+summary)] + preservedMessages(head,tail)
// parse.go:661  preservedMessages：按 rows[i].SourceUUID == head/tail 取「最后一个匹配行」的范围——ZCode 一个消息多行，不能照搬（Step 3.3）
// parse.go:733  (s *parsedSession) finalizeInvariants()     // 首行用户、调用必有结果、去掉模型上下文会丢的角色
// parse.go:947  fallbackTitle(text, sessionID)   :1153 usageJSON(*claudeUsage)   :115 claudeUsage{InputTokens,OutputTokens,CacheCreationInputTokens,CacheReadInputTokens}
// toolmap.go:37 mapToolName   :50 buildToolMeta(sourceName, arguments json.RawMessage, agentID) (tool.ToolMeta, canonical string)   :130 firstLine   :140 marshalToolMeta
```
`fb_messages.message_id TEXT NOT NULL DEFAULT ''`、无唯一索引（`insertRowsFiltered` 纯 INSERT，sessions.go:919-951）；唯一性只是增量追加（`appendSessionDelta` 的 existing 集）去重的语义要求。

**WorkBuddy 资产（共享代码，直接复用、不改）**：`workbuddy.go:564 userSkillsIn(root)`、`:466 mcpServersFromFile(path, servers, disabled) bool`（只读顶层 `mcpServers` 键——喂 `plugin.json` 路径同样可用）、`:495 workbuddyBuiltinMarketplaces`（WorkBuddy 专用，不复用）、`:91 workbuddyData`、`:165 workbuddyPluginMCP{Plugin, InstallPath, Servers}`、`:97 claudePluginSkill` 在 claude.go；`workbuddy_assets.go:77 scopeUnitsToProject`、`:191 importMemoryEntries(ctx, root, entries []memoryEntry, origin, opts, progress)`、`:327 memoryEntryLabel`、`:297 importWorkBuddyGlobalInstructions`（范本）、`:352 importWorkBuddySkills`、`:377 copyPlanFiles(plans, owners map[string]planOwner, opts, progress)`（`:408` owner 存在时无条件 `writeExtractedPlan(workspace, ProjectRoot(owner.Cwd), ProjectKey(owner.Cwd), owner.TargetID, …)`——`TargetID==""` 且 `Cwd` 非空即按项目落）、`:359 planOwner{TargetID, Cwd}`、`:528 appendUserMCP(candidates []mcpCandidate, opts)`、`:483 mcpCandidate{name, server, disabled}`、`:595 expandWorkbuddyPluginRoot`（**只展开 `${CODEBUDDY_PLUGIN_ROOT}`**，ZCode 不复用）、`:624 importProjectMCPServers(serversByPath, disabledByPath, opts, progress)`；`workbuddy_parse.go:453 workbuddyBoundaryDetail(trigger)`、`:510 workbuddyPersistedPath(text)`；`claude.go:97 rawMCPServer{Type, Command, Args, Env, URL, Headers}`、`:90 claudePluginSkill{Name, Dir}`、`:46 claudePlan{Name, Path}`、`:85 claudeHistoryEntry{Display, Timestamp}`、`:421 highestPluginVersionDir`、`:440 pluginSkillsFor(cacheDir, marketplace, name)`；`assets.go:417 importSkillsFrom(candidates, opts, progress, notes func(*Options) []SkillOutcome)`、`:469 nativeSkillNotes`（只列 `.claude/skills`；**没有任何测试钉住它的输出**，调用点唯一 `:411`）、`:580 convertMCPServer`（`http`→`streamable_http`、`sse`/`stdio` 原样）、`:1132 globalInstructionsNote(kind, filename, root, body, now)`（产出一条 `MemoryOutcome{Written:1}`，`reportToPlan` 把它计入 `Memories`）、`:1209 mergeHistoryEntries(entries, sourceLines, opts, progress)`；`codex_assets.go:105 orderUnitsParentsFirst`、`:542 writeExtractedPlan`；`pkg/skill/roots.go:24/:38` 项目级与用户级都含 `{".agents","skills"}`（`~/.agents/skills` 是 forebrain 原生发现的）。

**编排 `pkg/migrate/plan.go`**：`RunSource`（:160）/`PlanSource`（:176）用规范化 `source` 分派；`PlanWorkBuddy`（:207）；`RunWorkBuddy`（:639）是编排范本（validate → root → `withPercentProgress` → discover → sessions/memories(+整合门槛)/skills/plans/mcp → `reportOrphanedMigratedSessions`）；`RunCodex`（:504）用 `importUnitsCapture` 收 `parsed` 以便统计 `stats.CancelledResults` 发 notice（:619 原文 `"%d interrupted tool calls were answered with a cancelled result so the sessions stay continuable"`）；`writeImportNotes`（:332）`:344 case KindWorkBuddy, KindQoderCN, KindQoder: what = "MCP servers"`；`Plan.Text`（:289）对 `HistoryLines==0` 不打印 Input history；`SessionOutcome.SourcePath` 只在失败/归属他人时打印（:902），`importUnitsCapture` 失败分支的进度行是 `filepath.Base(unit.Path)`（sessions.go:270）。`progress.go:155 qoderStageOrder`。`doc.go`：`:12` "Every source — Claude Code, Codex, WorkBuddy and the two Qoder editions"、`:34-68` 文件清单（`:59-63` 是 qoder 两行）。

**TUI**：`pkg/tui/commands.go:3297` 文案 `"No migratable agent found: none of Claude Code (~/.claude), Codex (~/.codex), WorkBuddy (~/.workbuddy), Qoder CN (~/.qoder-cn) or Qoder (~/.qoder) is installed on this machine."`；`pkg/tui/commands_test.go:5809 TestMigrateNoSourcesMessageNamesEverySource`（`t.Setenv("HOME","")` + 各 `*_CONFIG_DIR` 置空）。

**文档**：`README.md:58`（"Qoder CN or Qoder history — sessions you can keep chatting in…"）、`:115`（"Coming from Claude Code, Codex, WorkBuddy or Qoder? Run `/migrate`."）；`FOREBRAIN.md:158`。

**架构门禁**：`TestSQLiteStatementsUnchanged` 收集 `pkg/` 下所有 `Query/Exec/Prepare` 的首个字符串字面量，快照 `pkg/architecture/testdata/sqlite_sql_snapshot.json`——新增字面量要进快照（424/514 先例）；`TestStatementsHaveDialectArms` 对 migrate 只豁免 `codex.go`；文件名最多两个下划线；测试文件与生产文件同名配对。

**基线门禁（2026-12-15 本人在 `d0610d7f` 实跑，见 Step 0）**：`./pkg/migrate` ok、`./pkg/architecture` ok、`-run WorkBuddy` 22 PASS、`-run Qoder` 18 PASS。`third_party/libtokenizers/`、`third_party/pdfium/` 是 gitignored，新 worktree 里要先取依赖。

### C. owner 裁决（2026-12-15，本计划契约）

1. **合成上下文导入为 IsMeta 用户行**：ZCode 发给模型但界面不显示的 user 消息（system-reminder、todo 提醒、后台通知、子代理通知、model-only 用户提示，本机 544 条）按 `providerContextOnly` 分类逐条导成 `IsMeta=true` 的 user 行，正文原样——与 Claude 的 meta 行、WorkBuddy「保留 system-reminder 原文」同源。
2. **已取消/出错的 assistant 消息照常导入**（本机 23 条 `visibility:"model-only"` 的 assistant）：它们仍进入 ZCode 的模型上下文，工具也确实执行过。
3. **内置插件整体排除**：`bundled-marketplace.json` 列出的插件，其技能、MCP 一律不是候选、报告一字不提（与 WorkBuddy「内置市场不算」同款）。非内置的已启用插件按 WorkBuddy 规则导技能与 MCP。
4. **LSP 不导、不提**（与 Qoder 同款）。
5. **`MEMORY.md` 索引不导**：它是纯索引（每行指向同目录的一个记忆文件），搬过来链接失效、内容与各条记忆的 `description` 重复；记忆事实文件照导。
6. **真机验收用隔离 home**：读真实 `~/.zcode`（只读、快照打开），导入到 `FOREBRAIN_RUN_WORK` 下的隔离 home，不碰 `~/.forebrain`。
7. 其余沿 424/514 总则：续聊不变量、增量账本、记忆整合门槛、`Options.Only` 不接生产、`/migrate` 无 inline 参数；Plan/Report 只列已导入内容；工具名映射不扩；**不提交**（owner 手动提交）；测试与验收绝不继承环境里的 `FOREBRAIN_HOME`，对源目录只读。
8. **正在运行的会话本次不导**（评审提出、owner 2026-12-15 裁决）：发现时把 `turn_usage.status='running'` ∪ `session_runtime_presence` 的会话（连同它们的子会话）从候选里摘掉，报告里一句 notice 说明数量与标题、请用户退出 ZCode 后重跑 `/migrate`；不做按内容摘要重写旧行的机制（共享导入器语义不变）。

## Commands you will need

| 目的 | 命令 | 成功期望 |
|---|---|---|
| 格式 | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/migrate ./pkg/tui` | exit 0 |
| 定点测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/migrate -count=1 -run '<正则>'` | ok |
| 包测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/migrate -count=1` | ok |
| 计数 | `… -run 'ZCode' -v \| grep -E '^(--- PASS\|--- SKIP\|--- FAIL)'` | PASS ≥ 22、SKIP 0、FAIL 0 |
| 守卫 | `… -run 'WorkBuddy' -v \| grep -c '^--- PASS'`；同法 `'Qoder'` | 22；18（基线值，不许变） |
| 架构门禁 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | ok（新增 SQL 字面量按 Step 5 刷新快照后必须仍 ok） |
| TUI 子集 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -v -run 'Migrate' \| grep -c '^--- PASS'` | ≥ 1 |
| 构建 | `CGO_ENABLED=1 go build -tags fts5 -o ./build/bin/forebrain ./cmd/forebrain`（带 PKG_CONFIG_PATH） | exit 0 |
| 图谱 | `git status --porcelain pkg/architecture/testdata/graph.json` | 无变化 |
| 只读查真实库 | `sqlite3 "file:$HOME/.zcode/cli/db/db.sqlite?mode=ro&immutable=1" "<SQL>"` | 查后 `ls ~/.zcode/cli/db/` 仍只有 `db.sqlite` 一个文件 |

## Suggested executor toolkit

- run-forebrain 技能（**worktree 自己的** `.forebrain/skills/run-forebrain/driver.sh`：`REPO` 由脚本位置向上三级解析；`build/start/submit/key/wait/screen/db/reset/stop`；隔离 `FOREBRAIN_HOME` 与 `FOREBRAIN_PEERS_DIR`，**绝不**用 `~/.forebrain`；进程的 `HOME` 仍是真实家目录，所以 TUI 能发现真实的 `~/.zcode`）——仅 Step 8 真机验收用。
- 参考文件：`pkg/migrate/qoder.go`、`qoder_assets.go`、`qoder_test.go`、`qoder_assets_test.go`（同类来源全套范本）；`workbuddy_assets_test.go:30 buildFixtureWorkBuddyHome` + `:116 options`（目标库用 `state.OpenStateForTest`；外来 SQLite 夹具用 `sql.Open("sqlite3", path)` 建，`workbuddy_assets_test.go:77 writeWorkBuddyIndex` 是范本）。
- 本人调查脚本（只读，可复用）：`/tmp/zcode-re/ctx.py`（bundle 上下文搜索）、`/tmp/zcode-re/expected_rows.py`（按映射规则独立估算行数）。

## Scope

**In scope（只改这些）**：
- `pkg/migrate/source.go`（`KindZCode`、`zcodeRootAt` + 测试覆盖变量、`DetectSources` 六参、四个 switch 的新 case）
- `pkg/migrate/zcode.go`（**新建**：发现——会话库快照、记忆、技能/插件、MCP、计划、AGENTS.md、输入历史；文件头写 A0–A7 格式说明）
- `pkg/migrate/zcode_parse.go`（**新建**：消息/part → 行）
- `pkg/migrate/zcode_assets.go`（**新建**：units、解析入口、记忆、技能、计划、MCP、输入历史）
- `pkg/migrate/plan.go`（`RunZCode`/`PlanZCode`、分派、`writeImportNotes` 的 MCP-only 名词）、`pkg/migrate/progress.go`（`zcodeStageOrder`）、`pkg/migrate/doc.go`
- `pkg/migrate/assets.go`（**仅一处等价抽取**：`nativeSkillNotes` 参数化目录名，Claude 行为逐字节不变）+ `pkg/migrate/assets_test.go`（**新增一条**钉住 `nativeSkillNotes` 输出的测试——它今天没有任何测试）
- `pkg/migrate/source_test.go`（8 处调用点 + 屏蔽真实 `~/.zcode` + 新用例）、`pkg/migrate/qoder_test.go`（**仅 :490 一处**调用点补第六参）
- `pkg/migrate/zcode_test.go`、`zcode_parse_test.go`、`zcode_assets_test.go`（**新建**）
- `pkg/architecture/testdata/sqlite_sql_snapshot.json`（仅当 `TestSQLiteStatementsUnchanged` 因新增 SQL 字面量变红时，用 `go run ./scripts/sqlite-sql-snapshot -out …` 刷新）
- `pkg/tui/commands.go`（`DetectSources` 六参 + 无来源文案）、`pkg/tui/commands_test.go`（补一个名字）
- `README.md`（:58、:115）、`FOREBRAIN.md`（:158）
- `plans/README.md`（状态行——由评审方在主检出改，worktree 分支不碰它，见 Step 0.4）

**Out of scope（不要碰）**：
- `~/.zcode` 下任何文件（只读；**不得用默认读写模式打开任何 `.sqlite`**——会留下 `-shm`/`-wal`）；`~/.forebrain`（验收只用隔离 home）。
- 内置插件、LSP、`MEMORY.md`、`v2/`、`cli/agents|exec|image-cache|rollout|log`、`plugins.dirs`、`permission`/`hooks`、MCP 的 `cwd`/`oauth`/`timeoutMs`/`protocolVersion`（owner 裁决或无 forebrain 对应）、数据根之外的溢出文件（`$TMPDIR/zcode-bash-*`）。
- `pkg/state` schema、`fb_migration_units`（`source` 是自由文本）；web / VS Code 面（`/migrate` 是 TUI 专属）。
- Claude/Codex/WorkBuddy/Qoder 四条路径的行为：允许的变化只有 `nativeSkillNotes` 的参数化（由新增测试 + Claude 既有测试护住）；`workbuddy*.go` 一字不改。
- 主树里其他 agent 的未提交改动——你在 worktree 里工作，不要碰主 checkout。

## Git workflow

- 派发方在主 worktree 下建 `.worktrees/exec-515-zcode-migrate`（从 dev HEAD `d0610d7f` 或其后继）；你在里面工作。
- **不要 commit、不要 push、不要合并**（owner 手动提交）；改动留在工作区，报告列出改动文件清单与 `git diff --stat`。
- 不动其他 agent 的改动。

## Steps

### Step 0：worktree 依赖与基线门禁

1. drift check（见顶部）。若 `pkg/migrate/*.go`、`pkg/tui/commands.go`、`README.md`、`FOREBRAIN.md` 与 §B 摘录不一致 → STOP。
2. worktree 的原生依赖：`third_party/libtokenizers/` 与 `third_party/pdfium/` 不在 git 里，缺了任何一条 go 命令都会在 cgo 链接步失败。在 worktree 根跑 `scripts/fetch-libtokenizers.sh && scripts/fetch-pdfium.sh`（需要网络）；离线则从主检出复制 `cp -R <主检出>/third_party/libtokenizers <主检出>/third_party/pdfium third_party/`。`pkg/gateway/dist`（gitignored）同样从主检出复制，否则 `./pkg/architecture` 基线必红（514 偏差记录）。
3. 跑 Commands 表的「包测试」「架构门禁」「守卫」各一次，记下输出（期望 ok / ok / 22 与 18）。基线红 → STOP。
4. 本计划文件与 `plans/README.md` 的状态行由评审方在**主检出**维护（它们在 dev 上未提交，worktree 分支里没有）；你不在 worktree 里改 `plans/`。

**Verify**：三条命令结果与 §B 基线一致。

### Step 1：来源常量与根解析（`source.go` + `source_test.go` + `qoder_test.go` 一处 + `pkg/tui/commands.go` 一处调用点）

1. `source.go`：
   - `:26` 之后加 `KindZCode Kind = "zcode"`（注释：ZCode 桌面版 `~/.zcode`）。
   - `var zcodeRootOverride string`（测试夹具）+ `zcodeRootAt(explicit string) string`：显式目录（须存在）→ `zcodeRootOverride` → `$ZCODE_STORAGE_DIR`（非空则须存在，不存在返回 `""`）→ `~/.zcode`（须存在）——与 `workbuddyRootAt`（:325）同形。
   - `DetectSources(claudeHome, codexHome, workbuddyHome, qoderCNHome, qoderHome, zcodeHome string)`：在 Qoder 行之后追加 `SourceInfo{Kind: KindZCode, Title: "ZCode", Detected: true, Available: true, Description: sourceSummary(root, zcodeSourceCounts)}`（顺序 Claude → Codex → WorkBuddy → Qoder CN → Qoder → ZCode）；`:43-49` 的 doc comment 同步列出 `$ZCODE_STORAGE_DIR or ~/.zcode`。
   - `SourceRootPrompt`：`"ZCode home (ZCODE_STORAGE_DIR) — leave empty for the default directory"`；`DefaultSourceRoot`：`$ZCODE_STORAGE_DIR` → `~/.zcode`；`sourceRootMarkers` → `{"cli/db/db.sqlite", "cli/memories", "cli/config.json", "v2/setting.json"}`；`sourceDisplayName` → `"ZCode"`。
2. `source_test.go`：8 处 `DetectSources` 调用补第六个参数；`TestDetectSourcesWithOverrides` 加 `t.Setenv("ZCODE_STORAGE_DIR", filepath.Join(dir, "missing"))`（**本机真实 `~/.zcode` 在，不屏蔽会让「恰好 N 行」的断言红**）与 ZCode 夹具根、「六个覆盖 → 6 行、顺序 … → ZCode」断言；`TestDetectSourcesCountsEveryHomeAlike` 扩成六个夹具（ZCode 行断 `session`/`memor`/`input-history line`），末尾「空 home」段同样屏蔽 `ZCODE_STORAGE_DIR`。
3. `qoder_test.go:490`：第六参传 `filepath.Join(t.TempDir(), "no-zcode")`（不存在的目录），保持下一行 `len(sources) != 5` 的断言不变；该文件其它一字不改。
4. `pkg/tui/commands.go:3294`：`migrate.DetectSources("", "", "", "", "", "")`——**本步就改**，否则 Step 1–5 之间 `go build ./...` 红、违反「步间可用」；无来源文案与 `commands_test.go` 留到 Step 6。

**Verify**：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/migrate -count=1 -run 'Source|Detect|WorkBuddyRoot|QoderRoot|Qoder'` → ok（此时 `zcodeSourceCounts` 尚未存在，本步先在 `zcode.go` 里加最小占位 `func zcodeSourceCounts(root string) (sourceCounts, error) { return sourceCounts{}, nil }`，Step 2 替换）；`CGO_ENABLED=1 go build -tags fts5 ./...` → exit 0；`gofmt -l pkg/migrate pkg/tui` 无输出。

### Step 2：发现（新建 `zcode.go` + `zcode_test.go`）

文件头注释写明 A0–A7（给后来者的唯一参考；特别写明：`callID` 两种拼法、`semantics` 分类规则、删除语义、artifact 定位规则、记忆目录哈希、MCP 的 `.zcode` 优先于 `.agents`、内置插件整体排除、`tasks-index.sqlite` 不读）。内容：

- `type zcodeSession struct{ ID, ParentID, Directory, Title, TaskType string; CreatedAt, UpdatedAt int64 /*毫秒*/ }`
- `type zcodeData struct { Root string; DB *sql.DB /*会话库快照，nil = 无库*/; cleanup func(); Degraded []string; Sessions []zcodeSession /*活的、有消息、不在运行，按 time_created,id*/; SkippedRunning []zcodeSession /*正在运行而被摘掉的（含其子会话），按同序*/; Sizes map[string]int64 /*id → ΣLENGTH(message.data)+ΣLENGTH(part.data)*/; UserSkills, PluginSkills []claudePluginSkill; PluginMCP []workbuddyPluginMCP; UserMCP map[string]rawMCPServer; UserMCPDisabled map[string]bool; ProjectMCP map[string]map[string]rawMCPServer; ProjectMCPDisabled map[string]map[string]bool; Memories []memoryEntry; Plans []claudePlan; PlanOwners map[string]planOwner; History []claudeHistoryEntry; HistoryLines int; GlobalInstructionsPath string }`；`func (d *zcodeData) close()`。
- `discoverZCode(root string) (*zcodeData, error)`，顺序固定、全部排序；**任何一个返回 `err` 的出口都先 `data.close()`**（`RunZCode` 的 defer 只覆盖成功返回的 data）：
  a. **会话库**：`openSQLiteSnapshot(filepath.Join(root, "cli", "db", "db.sqlite"), "zcode")`；文件不存在或打不开 → `DB == nil`、`Degraded` 记一句、其余步骤照跑（与 WorkBuddy 读不到索引同一语义）。打开后（六条 SQL 都内联在 `QueryContext` 参数处，见 §B 的字面量扫描说明）：
     - `SELECT s.id, COALESCE(s.parent_id,''), COALESCE(s.directory,''), COALESCE(s.title,''), COALESCE(s.task_type,'interactive'), COALESCE(s.time_created,0), COALESCE(s.time_updated,0) FROM session s WHERE s.time_deleted IS NULL AND NOT EXISTS (SELECT 1 FROM session_purge p WHERE p.session_id = s.id) ORDER BY s.time_created, s.id`
     - `SELECT session_id, COALESCE(SUM(LENGTH(data)),0) FROM message GROUP BY session_id`；`SELECT session_id, COALESCE(SUM(LENGTH(data)),0) FROM part GROUP BY session_id` → `Sizes`（`LENGTH` 数的是字符数，作指纹够用）。**没有消息的会话不是候选**（打开过没提示过，与 WorkBuddy 的 `sid-0004` 同款）。父被删的子会话当作独立父会话（`ParentID` 清空）。
     - **运行态**（owner 裁决 8）：`SELECT DISTINCT session_id FROM turn_usage WHERE status = 'running'` ∪ `SELECT DISTINCT session_id FROM session_runtime_presence` → `running` 集；候选里 `id ∈ running` 或 `parent_id ∈ running` 的会话**摘掉**进 `SkippedRunning`（一次快照里它们正在流式原地更新 part，半截内容导入后不会被后续重跑修正——见 §A1）。两张表不存在（旧版本库）→ 当作空集。
     - `SELECT COALESCE(text,''), COALESCE(time_created,0) FROM input_history ORDER BY time_created, id` → 非空文本进 `History`（`Timestamp = time_created/1000`），`HistoryLines` = 非空行数。**快照保持打开**（解析时按会话流式读），`RunZCode` 结束时 `close()`。
  b. **项目路径候选**：`Sessions[].Directory` ∪ `v2/setting.json` 的 `recentProjects[]` 与 `lastWorkspaceSession[].workspacePath`（文件不存在跳过）。**候选不要求目录存在**：`/Users/doudou/workspace/hundsun/guangfa/chatibs` 已不在盘上，但它的会话与记忆都还在，记忆目录哈希就是身份，缺失目录照样匹配。
  c. **记忆**：`cli/memories/projects/*/memory/*.md`，**跳过 `MEMORY.md`**（owner 裁决 5）；目录名拆成 `<slug>-<16hex>`，在 b 的候选里找 `sha256(path)[:16] == hex`（win32 对 path 先 `ToLower` 再哈希，与 runtime 一致）且 slug 相等的一个 → `ProjectRoot`；找不到 → `ProjectRoot: ""`（`importMemoryEntries` 会以「project path unresolved; note written to the global scope」落到全局）。条目 `{Path, ProjectRoot, Scope: "project", Label: 相对 root 的路径}`。
  d. **技能**：`UserSkills = userSkillsIn(root)` + `cli/config.json#skills.roots[]` 每个根下 `*/SKILL.md`（目录须存在）。
  e. **插件**：`enabled := zcodeEnabledPlugins(root)`（读 `cli/config.json`：`plugins.enabled` 缺省 true，false 则一个都不算；`plugins.enabledPlugins[id] == true`）；`builtin := zcodeBundledPlugins(root)`（`cli/plugins/marketplaces/zcode-plugins-official/bundled-marketplace.json#manifest.plugins[].name`）。对 `plugins/cache/<市场>/<插件>/` 每个目录：`builtin[插件] && 市场 == "zcode-plugins-official"` → 整个跳过（owner 裁决 3）；否则仅当 `enabled["<插件>@<市场>"]` 为 true 才是候选：`PluginSkills += pluginSkillsFor(cacheDir, 市场, 插件)`；`dir := highestPluginVersionDir(...)`；服务器来源按序：`.mcp.json` → 没有就把 `.zcode-plugin/plugin.json`（再没有则 `.claude-plugin/plugin.json`）直接喂 `mcpServersFromFile`（它只读顶层 `mcpServers` 键）；有服务器 → `PluginMCP = append(…, workbuddyPluginMCP{Plugin, InstallPath: dir, Servers})`。
  f. **用户 MCP**：`cli/config.json#mcp.servers`（新解码 `zcodeMCPServersInto(path, servers, disabled) (count int, ok bool)`：`type` 决定 `rawMCPServer{Type, Command, Args, Env}` 或 `{Type, URL, Headers}`；`enabled:false` → disabled；`type` 缺省按 command/url 推断）；**该文件一条都没有时**才读 `~/.agents/mcp.json#mcpServers`（`mcpServersFromFile`，`os.UserHomeDir()`）。
  g. **项目 MCP**：对 b 的候选（去重排序、仅本机路径、**目录须存在**——读不到文件自然跳过）依次读 `<cwd>/.zcode/config.json#mcp.servers` → `<cwd>/zcode.json#mcp.servers` → `<cwd>/.agents/mcp.json#mcpServers`，**第一个有服务器的赢**（`.zcode` 优先规则）；进 `ProjectMCP[cwd]`/`ProjectMCPDisabled[cwd]`。
  h. **计划**：对每个候选项目（目录须存在）`<cwd>/.zcode/plans/plan-<id>.md` → `claudePlan{Name: "plan-<id>", Path}`，`PlanOwners[name] = planOwner{TargetID: claudeSessionTarget(id) 若该会话是活会话否则 "", Cwd: cwd}`。
  i. `<root>/AGENTS.md` 存在且非空 → `GlobalInstructionsPath`。
- `zcodeSourceCounts(root)`：`Sessions` = 父会话数、`Subagents` = 子会话数、`Memories = len(Memories)`、`HistoryLines`、`MCPServers = len(UserMCP) + Σ ProjectMCP + Σ PluginMCP`；读完 `close()`。
- 测试 `zcode_test.go`（夹具 `buildFixtureZCodeHome(t) *fixtureZCodeHome` 全部在 `t.TempDir()` 里程序化构造——根 `<tmp>/zcode-home`、项目 `<tmp>/proj`、`<tmp>/other`、假家目录 `<tmp>/home`：
  - `cli/db/db.sqlite` 用 `sql.Open("sqlite3", path)` 建 A1 列名的 `session`/`message`/`part`/`input_history`/`session_purge`/`turn_usage`/`session_runtime_presence` 七张表（后两张只建列名：`turn_usage(session_id, turn_id, status)`、`session_runtime_presence(session_id, owner_id, process_id)`；不建触发器），插：`sess-a`（interactive，dir proj，title「修复面板布局」）、`sess-b`（interactive，dir other，title「第二个会话」）、`sess-c`（interactive，`time_deleted` 非空）、`sess-d`（subagent_child，parent sess-a，title「You are the executor…」）、`sess-e`（selection_side_chat，parent sess-a，title「Selection side chat」）、`sess-f`（interactive，在 `session_purge` 里）、`sess-empty`（interactive，0 消息）、`sess-run`（interactive，dir proj，title「正在跑」，1 条 user + 1 条 assistant，`turn_usage` 里一行 `status='running'`）、`sess-run-child`（subagent_child，parent sess-run，1 条 user，`session_runtime_presence` 里一行）；消息与 part 内容见 Step 3 夹具；`input_history` 4 行（prompt、prompt、steered_input、一行空白文本）。
  - 记忆：`cli/memories/projects/proj-<sha256(proj)[:16]>/memory/{MEMORY.md, note.md}`、`other-<hash>/memory/n.md`、`unknown-0123456789abcdef/memory/x.md`。
  - 技能：`skills/zskill/SKILL.md`；`cli/config.json` = `{"mcp":{"servers":{…Step 4 的三条}},"plugins":{"enabledPlugins":{"p1@ext-mk":true,"github@zcode-plugins-official":true}},"skills":{"roots":["<root>/extra-skills"]}}`，`extra-skills/xskill/SKILL.md`；`plugins/marketplaces/zcode-plugins-official/bundled-marketplace.json` 列 `docx`；`plugins/cache/zcode-plugins-official/docx/9.0.0/skills/s9/SKILL.md`（不导）、`plugins/cache/zcode-plugins-official/github/0.1.4/{skills/gh/SKILL.md,.zcode-plugin/plugin.json}`（`plugin.json` 内联 `mcpServers:{"gh_server":{"type":"stdio","command":"gh"}}`、没有 `.mcp.json`——证明 manifest 内联这条路径）、`plugins/cache/ext-mk/p1/1.0.0/{skills/s1/SKILL.md,.mcp.json}`（`.mcp.json` 两条：`p1_server` 用 `${CLAUDE_PLUGIN_ROOT}` 与 `${CLAUDE_PLUGIN_DATA}`，`p1_proj` 用 `${CLAUDE_PROJECT_DIR}`——forebrain 提供不了的占位符）、`plugins/cache/ext-mk/p2/1.1.0/skills/s2/SKILL.md`（未启用，不导）。
  - 项目 MCP：`proj/.zcode/config.json` 一条；`other/.agents/mcp.json` 一条（兜底）。计划：`proj/.zcode/plans/plan-sess-a.md`、`other/.zcode/plans/plan-sess-zz.md`（未知会话）。`AGENTS.md`。
  - 用例：`TestZCodeRootAtPrefersOverrideAndEnv`（显式 > 覆盖 > 环境变量 > 默认；环境变量指向不存在的目录 → `""`）、`TestValidateSourceRootZCode`、`TestSourceRootPromptZCode`、`TestDiscoverZCodeReadsSessionsMemoriesPluginsAndMCP`（`Sessions` 恰 4 个：sess-a、sess-b、sess-d、sess-e，sess-c/sess-f/sess-empty 不在；`SkippedRunning` 恰 2 个（`sess-run`、`sess-run-child`）且顺序稳定；`Sizes` 非零、`History` 3 条 `HistoryLines` 3、记忆 3 条（无 MEMORY.md）且 `proj`/`other` 解析到项目路径、`unknown-…` 的 `ProjectRoot==""`、`UserSkills` = zskill + xskill、`PluginSkills` = s1 + gh（无 s9/s2）、`PluginMCP` 2 条（p1 的 2 个服务器来自 `.mcp.json`、github 的 1 个来自 manifest 内联）、`UserMCP` 3 条含 disabled、`ProjectMCP[proj]` 1 条 `ProjectMCP[other]` 1 条、`Plans` 2 个且 `PlanOwners["plan-sess-a"].TargetID=="cli-sess-a"`、`PlanOwners["plan-sess-zz"].TargetID==""`、AGENTS.md 路径）、`TestDiscoverZCodeWithoutDatabaseStillListsAssets`（删掉 `db.sqlite`：`DB==nil`、`Degraded` 一句、技能/MCP/记忆照常）、`TestZCodeRunningSessionsReturnOnceZCodeIsIdle`（`zcodeUnits` 不含 sess-run/sess-run-child；用 `sql.Open` 把 `turn_usage` 那行改成 `completed`、删掉 `session_runtime_presence` 那行后重新发现 → 两者都成为 unit，`sess-run-child` 的 `ParentID=="cli-sess-run"`；旧库没有这两张表时 → 用 `sql.Open` 建一个只有五张表的库，发现照常、`SkippedRunning` 为空、不报错）、`TestZCodeUserMCPFallsBackToAgentsFileOnlyWhenZCodeHasNone`（`t.Setenv("HOME", <tmp>/home)`：config.json 有服务器时 `<home>/.agents/mcp.json` 被忽略；删掉 `mcp` 段后它被读）、`TestZCodeSourceCountsMatchesFixture`（`2 sessions 2 subagent transcripts 3 memories 3 input-history lines 8 MCP servers`）。

**Verify**：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/migrate -count=1 -run 'ZCode|Source|Detect'` → ok；`gofmt -l pkg/migrate` 无输出。

### Step 3：消息 → 行（新建 `zcode_parse.go` + `zcode_parse_test.go`）

1. 记录类型（只声明用到的字段，未知字段忽略；内层匿名结构体都带自己的 tag，拼法照 A1 的真实键名）：
   ```go
   type zcodeSemantics struct {
       Origin              string `json:"origin"`
       Kind                string `json:"kind"`
       UIVisibility        string `json:"uiVisibility"`
       ProviderVisibility  string `json:"providerVisibility"`
       TranscriptVisibility string `json:"transcriptVisibility"`
   }
   type zcodeMessageInfo struct {
       Role            string          `json:"role"`
       Time            struct{ Created, Completed int64 } `json:"time"`
       ModelID         string          `json:"modelId"`
       Model           *struct {
           ProviderID string `json:"providerId"`
           ModelID    string `json:"modelId"`
       } `json:"model"`
       Synthetic       bool            `json:"synthetic"`
       Visibility      string          `json:"visibility"`
       Summary         *struct{ Title, Body string } `json:"summary"`
       Tokens          *struct {
           Total, Input, Output, Reasoning int
           Cache struct{ Read, Write int } `json:"cache"`
       } `json:"tokens"`
       ContextSnapshot *struct {
           EnvInfo struct{ Cwd, GitBranch string } `json:"envInfo"`
       } `json:"contextSnapshot"`
       Semantics *zcodeSemantics `json:"semantics"`
   }
   type zcodeToolState struct {
       Status string          `json:"status"`
       Input  json.RawMessage `json:"input"`
       Output string          `json:"output"`
       Error  string          `json:"error"`
       Time   struct{ Start, End int64 } `json:"time"`
   }
   type zcodePart struct {
       Type            string         `json:"type"`
       ID              string         `json:"-"`   // 由查询列 p.id 提供
       Text            string         `json:"text"`
       CallID          string         `json:"callID"`
       CallIDAlt       string         `json:"callId"`
       Tool            string         `json:"tool"`
       State           *zcodeToolState `json:"state"`
       MIME            string         `json:"mime"`
       URL             string         `json:"url"`
       Source          *struct{ Path string } `json:"source"`
       Metadata        *struct{ OriginalURL string `json:"originalUrl"` } `json:"metadata"`
       Trigger         string         `json:"trigger"`
       CompactReason   string         `json:"compactReason"`
       TimelineStatus  string         `json:"timelineStatus"`
       CompactBoundary *struct {
           PreservedSegment *struct {
               AnchorMessageID string `json:"anchorMessageId"`
               HeadMessageID   string `json:"headMessageId"`
               TailMessageID   string `json:"tailMessageId"`
           } `json:"preservedSegment"`
       } `json:"compactBoundary"`
   }
   ```
   （`Tokens` 的四个计数字段 `total/input/output/reasoning` 与 Go 字段同名，`encoding/json` 大小写不敏感地匹配，不必再写 tag；`json.RawMessage` 为 nil 或 `null` 时 `buildToolMeta` 当 `{}`。）
2. `zcodeParser(data *zcodeData) sessionParser`：`return func(ctx, _, sessionID string, onBadLine func()) { return parseZCodeSession(ctx, data, sessionID, onBadLine) }`——`path` 参数不用（unit.Path 只是报告里的定位串 `<root>/cli/db/db.sqlite#<id>`）。
3. `parseZCodeSession`：一条流式查询（内联在 `QueryContext(ctx, "…", sessionID)` 参数处的字符串字面量；可移植拼写，无 `json_extract`）：
   ```sql
   SELECT m.id, m.time_created, m.data, p.id, p.data
     FROM message m LEFT JOIN part p ON p.message_id = m.id
    WHERE m.session_id = ?
    ORDER BY COALESCE(m.sequence, 0), m.time_created, m.id, p.sequence, p.time_created, p.id
   ```
   逐行迭代（`p.id`/`p.data` 扫进 `sql.NullString`——`LEFT JOIN` 下无 part 的消息这两列为 NULL；`m.data` 解析进 `zcodeMessageInfo` 时把 `m.id` 填进 `ID`），`m.id` 变化即结束上一条消息；每行先 `ctx.Err()`；`m.data`/`p.data` 解析失败 → `onBadLine()`（nil 则忽略）并跳过该行。解析器另外维护一个与 `Rows` 等长的并行切片 `rowMessageID []string`（每行来自哪条 ZCode 消息），只给规则 3 的 preservedSegment 用——`parsedRow` 不加字段。消息分类在 Go 里按 `nw()` 的规则：
   - **user + compact_summary**（`Summary != nil` 或 `semantics.kind == "compact_summary"`）：在该消息的 part 里找 `compactBoundary`（没有 → 整条跳过，对应 `timelineStatus:"interrupted"`）；有 → 边界行 `parsedRow{Role: llm.RoleSystem, Content: zcodeBoundaryDetail(trigger, compactReason), MessageID: m.id, SourceUUID: m.id, CreatedAt: ts, IsBoundary: true}`，`ReplacementHistory = [llm.UserMessage(llm.Text(state.CompactSummaryPrefix+"\n\n"+Summary.Body))]` + `preservedRows(head, tail)`；`state.CompactBoundaryPart{Trigger, Strategy: "migrated", SummarySource: "migrated", ReplacementHistory}`；`PartsJSON = state.PartsJSONWithCompactPart(...)`。这条消息自己的 part 不再出行。
     **`preservedRows` 不能照搬 Claude 的 `preservedMessages`**：ZCode 的 head/tail 是**消息 id**，而一个 assistant 消息映射成多行（reasoning、text、每个工具调用两行）且各行的 `SourceUUID` 是 part id；本机三个边界的 head 全是 assistant 消息（两个 head == tail，第三个的 tail 是一条 IsMeta 用户行）。所以范围按 `rowMessageID` 取：`start` = head 消息的**第一行**、`end` = tail 消息的**最后一行**（不能取「最后一个匹配行」——head == tail 的 assistant 会只剩 `…-result` 一行，再被 `repairMessageSegment` 当孤儿结果丢掉）；范围内的行照 Claude 规则还原（跳过边界与 system 行，reasoning 以 assistant 身份，`state.ParseMessage`），得到 `[reasoning→assistant, assistant tool_call, tool result, …]` 这样一段可续聊的原文——这正是 ZCode 压缩后仍发给模型的尾部（runtime `selectPersistedCompactTail`：head..tail 之间**全部消息的所有 part**）。
   - **user + 真实输入**（`semantics.origin == "real_user" && !synthetic && visibility != "model-only"`；无 `semantics` 时 `visibility != "model-only" && !synthetic`）：一条消息一行，`MessageID = SourceUUID = m.id`（**必须非空**：`appendSessionDelta` 只把 `MessageID != ""` 且不在已导入集合里的行当新行——空了就永远追加不进来），`IsMeta=false`，`PartsJSON = state.MessagePartsJSON(msg, content)`，正文 = 全部 `text` part 按 `\n` 拼接，`file` part → 图片（规则 4）；`firstUserText` 只记这类消息。
   - **user + 其余 `providerContextOnly`**（`visibility == "model-only"`，或 `semantics.providerVisibility == "visible"`）：同样出行（`MessageID = SourceUUID = m.id`）但 `msg.IsMeta = true`（owner 裁决 1）；没有文本也没有图片的跳过。
   - **user + 其它**（`timeline_event`、`fork_notice`、`hiddenSynthetic`）：不出行。
   - **assistant + `semantics.kind == "timeline_event"`**：不出行（timeline part 没有对话意义）。
   - **assistant 其余**（含 `visibility:"model-only"` 的已取消回复，owner 裁决 2）：逐 part——`text` 非空 → assistant 行（`MessageID = part.id`）；`reasoning` 非空 → reasoning 行；`tool` → 调用行 + 结果行（规则 5）；`step-start/step-finish/snapshot/patch/compaction/timeline/subagent/agent/retry` → 不出行。每个 assistant/reasoning/调用行带 `Model`（`ModelID`，空则 `Model.ModelID`）与 `UsageJSON`（`usageJSON(&claudeUsage{InputTokens: Tokens.Input, OutputTokens: Tokens.Output, CacheCreationInputTokens: Cache.Write, CacheReadInputTokens: Cache.Read})`）。
   - 时间：行的 `CreatedAt = message.time.created/1000`（毫秒 → 秒；≤0 时沿用上一条 +1 秒，WorkBuddy 同款单调修正）。工具行的两个时间同样是毫秒：`State.Time.Start/1000`、`State.Time.End/1000`。
   - 聚合：`FirstSeen/LastSeen` 取消息时间；**`Cwd` 不设**（留给 `applyDefaults` 用 unit 的 `session.directory`——assistant 的 `path.cwd` 在同一会话里会漂到子目录，`sess_29dee288` 后半段是 `…/frontend`、`…/pkg/skill`，绑到子目录会让 `/resume` 按项目过滤时找不到它）；`GitBranch` 取 user `contextSnapshot.envInfo.gitBranch`（首个非空）；`PromptTok += Input+Cache.Read+Cache.Write`、`CompletionTok += Output`。
4. **图片**（`file` part）：`url` 形如 `zcode-artifact://<session>/<id>` → 在 `<root>/cli/artifacts/<Fae(session)>/` 里找文件名包含 `<id>` 的文件（每个会话只 `ReadDir` 一次，结果缓存在解析器里）→ 读出 `data:<mime>;base64,<payload>` → `llm.ImageBase64(mime, payload)`；没有 artifact 时退而读 `source.path`/`metadata.originalUrl`（须存在且 `mime` 以 `image/` 开头）→ `llm.ImageBase64(mime, base64(body))`；都没有 → 该 part 不嵌图，消息文本照常。`Fae` = `zcodeSanitizeSegment`（非 `[A-Za-z0-9._-]` → `_`，截 120）。
5. **工具调用与结果**（一个 part 两行）：`stepID = firstNonEmptyStr(CallID, CallIDAlt)`（空 → 跳过）；`meta, canonical := buildToolMeta(Tool, State.Input, "")`；`State.Status == "error"` → `meta.Status = "failed"`。调用行：`parsedRow{Role: llm.RoleAssistant, MessageID: part.id, SourceUUID: part.id, PartsJSON: MessagePartsJSON(AssistantMessage(nil, ToolCall{ID: stepID, Type: function, Function{Name: mapToolName(Tool), Arguments: canonical}}), ""), Model, UsageJSON, ToolStepID: stepID, ToolMetaJSON: marshalToolMeta(meta), CreatedAt: State.Time.Start/1000 或 ts, toolIdent: toolCallIdent{Name: Tool, Arguments: State.Input}}`；`parsed.toolCalls[stepID]` 同步。结果行（`completed`/`error`）：正文 = `State.Output`；为空且 `error` → 正文 = `State.Error`；正文含 `Full output saved to:` → `workbuddyPersistedPath` + `spilledUnder(path, data.Root)` 非空则读文件整体替换正文（WorkBuddy「显示用预览、模型用全文」同款：`Content`/`PartsJSON` 全文，`ToolDisplay.Body` 保留预览原文；数据根之外的路径如 `$TMPDIR/zcode-bash-*/…` 保持预览）；`parsedRow{Role: llm.RoleTool, MessageID: part.id+"-result", SourceUUID: 同, PartsJSON: MessagePartsJSON(ToolResultMessage(stepID, Text(body)) + ToolDisplay{Body: preview, Summary: firstLine(preview), ToolMetaJSON}), ToolStepID, ToolMetaJSON, CreatedAt: State.Time.End/1000 或 ts}`。`pending`/`running` → 只有调用行，`finalizeInvariants` 会补「已取消」结果（MessageID `cancelled-<callID>`）并在 `cancelledResults` 计数。
6. 收尾同 WorkBuddy：`finalizeInvariants()` → `rebuildIndexes()` → `applyWindows()`；标题兜底 `fallbackTitle(firstUserText, sessionID)`（unit 的 `Title` 之后由 `applyDefaults` 覆盖）。
7. 测试 `zcode_parse_test.go`（用 Step 2 的夹具，消息/part 内容在这一步补进 `buildFixtureZCodeHome`）：`sess-a` 的消息序列 = ① user 真实提示「把这个按钮改成蓝色」+ `contextSnapshot.gitBranch:"dev"` + 一个 `file` part（artifact 存在，1×1 PNG data URL）+ 一个 `file` part（artifact 缺失、`source.path` 指向夹具里真实存在的 PNG）；② assistant：`reasoning`「想想」、`text`「好的」、`tool` Bash completed（output 带 `<persisted-output>` 指向 `<root>/cli/exec/sess-a/call_1-stdout.log`，60 行）、`tool` Read error（`error:"ENOENT"`）、`step-start`/`step-finish`；③ user `system_reminder` model-only synthetic「<system-reminder>…」；④ assistant `visibility:"model-only"` + `error` + `text`「半截」；⑤ assistant `timeline_event` + `timeline` part；⑥ assistant `timeline_event` + `compaction` part（`boundaryId`，无 `compactBoundary`）；⑦ user `compact_summary`（`summary.body`「Summary…」+ `compaction` part 带 `compactBoundary.preservedSegment{head:②, tail:③}`——head 是多行的 assistant、tail 是 IsMeta 用户行，正是真机三例的形状）；⑧ user 真实提示「继续」；⑨ assistant `text`「继续完成」+ `tool` Bash `running`（无结果）；`sess-d`/`sess-e` 各 1 条 user 真实提示 + 1 条 assistant text；`sess-b` 1 条 user 真实提示；`sess-c`/`sess-f` 各 1 条 user。用例：`TestParseZCodeSessionMapsRowsAndVisibility`（角色计数：user 行 = ① ⑧ 两行真实 + ③ 一行 IsMeta；assistant 文本行 = 「好的」「半截」「继续完成」；reasoning 1；tool 行 3 = Bash completed 结果 + Read error 结果（正文 = `ENOENT`）+ ⑨ 的 running 调用由不变量补的 `migratedCancelledNote`；调用行 3；`cancelledResults == 1`；timeline 消息 ⑤⑥ 零行；边界行恰 1、`Trigger == "auto"`、`Content` 含 `context_limit`；⑨ 之后没有其它行）、`TestParseZCodeSessionPreservesMultiRowTailInBoundary`（边界行 `ReplacementHistory` 恰 8 条：`[0]` 是含 `state.CompactSummaryPrefix` 的 user；`[1]` 是 ② 的 reasoning 还原成的 assistant；中间含 ② 的 assistant 文本与两组「assistant tool_call → tool」相邻成对；`[7]` 是 ③ 还原成的 `IsMeta` user；`repairMessageSegment` 没有删掉其中任何一条——`cancelledResults == 1` 仍只来自 ⑨）、`TestParseZCodeSessionEmbedsImagesFromArtifacts`（① 的 `PartsJSON` 含 2 个 image part，base64 解码各等于 PNG 字节：一个来自 artifact data URL，一个来自 `source.path`；`sess-e` 里一个 artifact 与路径都不存在的 `file` part → 不含 image part 但文本在）、`TestParseZCodeSessionInlinesSpilledOutputOnlyUnderRoot`（Bash completed 的 tool 行 `Content` = `call_1-stdout.log` 全文、`ToolDisplay.Body` 仍是 `<persisted-output>` 预览；把路径改成 `<root>/../outside.txt`（存在）→ 正文保持预览）、`TestParseZCodeSessionRecordsModelUsageAndBranch`（assistant 行 `Model == "GLM-5.3-Flash"`、`UsageJSON` 含 `cache_read_input_tokens`；`GitBranch == "dev"`；`Cwd == ""`——项目由 unit 的 `session.directory` 提供；工具行 `CreatedAt` 是秒级十位数）、`TestParseZCodeSessionIgnoresBadRows`（往 `part.data` 塞一行非 JSON → `onBadLine` 被调 1 次、其余行照常）。

**Verify**：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/migrate -count=1 -run 'ZCode'` → ok；`gofmt -l pkg/migrate` 无输出。

### Step 4：units、资产写入与端到端（新建 `zcode_assets.go` + `zcode_assets_test.go` + `assets.go` 一处等价抽取 + `assets_test.go` 一条新测试）

1. `zcodeUnits(data *zcodeData, opts *Options) []sessionUnit`：范本 `qoderUnits`（:19-60）——父会话：`Path: filepath.Join(data.Root, "cli", "db", "db.sqlite") + "#" + id`（只是报告里的定位串：失败分支的进度行会打印 `db.sqlite#sess-… failed`，`SourcePath` 只在失败/归属他人时出现——不要再造别的形状）、`TargetID: claudeSessionTarget(id)`、`Bytes: data.Sizes[id]`、`MtimeMs: UpdatedAt`、`Title: Title`（ZCode 自己的标题，父与子都用它）、`Cwd: Directory`、`FirstSeen/LastSeen: CreatedAt/1000, UpdatedAt/1000`；子会话：`ParentID: claudeSessionTarget(ParentID)`、`IsChild: true`、`Cwd: 父的 Directory`；结尾 `scopeUnitsToProject(units, opts)`。**账本指纹 = `Bytes`（消息+part 的字符数）与 `MtimeMs`（`session.time_updated`）**，会话增长时两者都会变；`ledger.go` 只存不比 `unit.Path`，不做 `os.Stat`。
2. `importZCodeMemories(ctx, data, opts, progress)` = `importMemoryEntries(ctx, data.Root, data.Memories, "zcode", opts, progress)`；`importZCodeGlobalInstructions(data, opts)` 照抄 `importQoderGlobalInstructions`（`globalInstructionsNote("zcode", "AGENTS.md", data.Root, …)`）。
3. `importZCodeSkills(data, opts, progress)` = `importSkillsFrom(append(UserSkills, PluginSkills…), opts, progress, zcodeSkillNotes)`；`zcodeSkillNotes(opts)` = 下面的 `nativeSkillNotesIn(opts, ".agents")`。
4. **`assets.go` 等价抽取**：`nativeSkillNotes(opts)` 变为一行 `return nativeSkillNotesIn(opts, ".claude")`；`nativeSkillNotesIn(opts *Options, dirName string)` 是原函数体，两处 `.claude` 改成 `dirName`。Claude 的 outcome 逐字节不变——但它今天**没有任何测试**，所以在 `assets_test.go` 新增 `TestNativeSkillNotesListsOnlyTheAskedRoot`：`t.Setenv("HOME", <tmp>)`，建 `<tmp>/.claude/skills/x/SKILL.md`、`<CurrentProjectRoot>/.claude/skills/y/SKILL.md`、`<tmp>/.agents/skills/z/SKILL.md` → `nativeSkillNotes` 恰 2 条（x、y，`Status=="native"`），不含 z；`nativeSkillNotesIn(opts, ".agents")` 恰 1 条（z）。
5. `importZCodePlans(data, opts, progress)` = `copyPlanFiles(data.Plans, data.PlanOwners, opts, progress)`；`copyPlanFiles` 对 `TargetID == ""` 的 owner 走 `writeExtractedPlan(workspace, ProjectRoot(owner.Cwd), ProjectKey(owner.Cwd), "", …)`——核对现码 :408 确实把非空 `Cwd` 的 owner 落到项目计划目录（是，`planOwner.Cwd` 非空即按项目落），不改。
6. `importZCodeUserMCP(data, opts)`：候选 = `UserMCP` 按名排序（`disabled = UserMCPDisabled[name]`）+ `PluginMCP` 各自按名排序（`InstallPath != ""` 时先 `expandZCodePluginRoot`，展开后仍含 `${…}` 的按规则 7 报 skipped）→ `appendUserMCP`；`importZCodeProjectMCP` = `importProjectMCPServers(data.ProjectMCP, data.ProjectMCPDisabled, opts, progress)`。
7. **插件根展开是 ZCode 本地的**（`workbuddy_assets.go` 一字不改：它的 `expandWorkbuddyPluginRoot` 只认 `${CODEBUDDY_PLUGIN_ROOT}`，而 ZCode 插件用的是 Claude 的拼法）：新建 `expandZCodePluginRoot(server rawMCPServer, installPath, dataDir string) rawMCPServer`，对 command/args/env 三处把 `${CLAUDE_PLUGIN_ROOT}` 换成 `installPath`、`${CLAUDE_PLUGIN_DATA}` 换成 `dataDir`（= `filepath.Join(data.Root, "cli", "plugins", "data", plugin+"@"+marketplace)`）。展开后 command/args/env/headers/url 里**仍含 `${…}`** 的条目（本机内置插件的 `${CLAUDE_PROJECT_DIR}`、`${ZCODE_BASE_URL}` 就是这种）不是候选：在 `importZCodeUserMCP` 里以 `MCPOutcome{Name, Scope: "global", Status: "skipped", Detail: "uses <标记>, which forebrain does not provide"}` 报告（照 `lsp.go:361` 的同款措辞），不写进配置。
8. `importZCodeHistory(data, opts, progress)` = `mergeHistoryEntries(data.History, data.HistoryLines, opts, progress)`。
9. 测试 `zcode_assets_test.go`（`options(t, dryRun)` 范本 `workbuddy_assets_test.go:116`；`stubZCodeRoot` 设 `zcodeRootOverride`；`t.Setenv("HOME", <tmp>/home)` 让 `~/.agents` 解析可控）：
   - `TestZCodeUnitsParentsFirstDeletedExcludedAndScoped`（4 个 unit：`cli-sess-a`、`cli-sess-b` 父先，`cli-sess-d`、`cli-sess-e` 子后且 `ParentID=="cli-sess-a"`、`Cwd` 继承；sess-c/sess-f/sess-empty 不在；`Bytes == Sizes[id]`、`MtimeMs == UpdatedAt`；`OnlyProject` 只剩 `proj` 的 3 个且无悬空 `ParentID`）。
   - `TestImportZCodeMemoriesWritesProjectNotesAndSkipsTheIndex`（dry-run 零写；真跑后 `proj` 项目根 1 个（note.md）、`other` 1 个（n.md）、全局 1 个带 `project path unresolved` 原因（x.md）；`MEMORY.md` 不在任何 outcome 里；库行无关；再跑全部 skipped）。
   - `TestImportZCodeSkillsCopiesUserRootsAndExternalPluginsOnly`（`<Home>/skills/` 出现 zskill、xskill、s1、gh；没有 s9/s2；outcome 的 native 行有 `improve`？——不，夹具 `HOME` 下没有 `.agents/skills`，所以 native 行 0 条；另在 `<home>/.agents/skills/n1/SKILL.md` 放一个后 native 行恰 1 条 `n1`）。
   - `TestImportZCodePlansAttributeToTheirSessionOrProject`（`plan-sess-a` 落 `state.PlanDir(proj, workspace)`、`SessionID=="cli-sess-a"`；`plan-sess-zz` 落 `other` 的项目计划目录、`SessionID==""`；再跑全部 `up-to-date`、文件总数不变）。
   - `TestImportZCodeMCPWritesUserPluginAndProjectEntries`（dry-run 零写；真跑后 `agents` 段 5 条：stdio、http（`Transport=="streamable_http"`）、disabled 条目 `Enabled!=nil && !*Enabled`、p1_server（command/args/env 里的 `${CLAUDE_PLUGIN_ROOT}` 展开成缓存目录、`${CLAUDE_PLUGIN_DATA}` 展开成 `cli/plugins/data/p1@ext-mk`）、gh_server（来自 manifest 内联）；`proj/.forebrain/mcp_servers.yaml` 与 `other/.forebrain/mcp_servers.yaml` 各 1 条；`report.Projects` 恰 2 项）。
   - `TestImportZCodeMCPSkipsPluginServersWithForeignPlaceholders`（p1 的 `.mcp.json` 里那条用 `${CLAUDE_PROJECT_DIR}` 的 `p1_proj` → outcome `Status=="skipped"`、Detail 含 `${CLAUDE_PROJECT_DIR}`，`agents` 段里没有它；其余照写）。
   - `TestImportZCodeHistoryMergesLines`（`cli-input-history.txt` 3 行，空白行不算；再跑 `Added==0`、`Skipped==3`、`SourceLines==3`）。
   - `TestRunSourceDispatchesZCode`（`RunSource/PlanSource` 对 `"zcode"`、`" ZCode "` 不再 unknown，`report.Source == KindZCode`）。
   - `TestRunZCodeImportsEverythingAndIsIdempotent`（范本 `TestRunWorkBuddyImportsEverythingAndIsIdempotent`）：dry-run 零写（`fb_sessions` 0 行、`<Home>/skills` 不存在、`agents` 段无 `z_stdio`、计划目录不存在、输入历史文件不存在）；真跑：`origin='migrated'` 4 行、`project_id is null` 0、`fb_migration_units where source='zcode'` 4、`fb_messages` 行数 = `report.MessageRows`、`cli-sess-d.parent_session_id == "cli-sess-a"`、`Consolidate` 被调 1 次、`report.Notices` 含 `2 conversations are running in ZCode right now and were left out — quit ZCode and run /migrate again: 正在跑, …`（§C 第 8 条；预览 `plan.Text()` 的 Notes 段同样含它）、`report.Notices` 含「1 interrupted tool calls were answered with a cancelled result so the sessions stay continuable」（与 Codex 同一句，复数拼法照现码）；再跑全部 `StatusSkipped && Reason==reasonUnchangedSinceLastRun`、`MessageRows==0`、计划全部 `up-to-date`、整合 `not run — no new notes`；**增量**：用 `sql.Open("sqlite3", <fixture db>)` 给 `sess-b` 追加一条 user 消息后重跑 → 该会话 `StatusUpdated`、`Messages==1`，其余 fast path，`fb_migration_units` 的字节数更新。
   - `TestRunZCodeReportMentionsOnlyImported`（`report.Text()`/`plan.Text()` 不含 `Language servers`、`plugin`、`s9`、`s2`、`p2`、`docx`、`MEMORY.md`、`cwd`、`oauth`、`timeout`；用结构性断言（outcome 的 `Name`/`Source`）+ 渲染形状的针（`"s9 —"`、`"docx"`），不用裸短针——514 修订 1 的教训）。
   - `TestRunZCodeProjectFilesNoteOmitsPermissionRules`（`plan.Text()` 含 `ZCode's MCP servers would be copied into a .forebrain folder`、`report.Text()` 含 `ZCode's MCP servers are copied into a .forebrain folder`，两者都不含 `permission rules`）。

**Verify**：包测试 ok；`-run 'ZCode' -v | grep -E '^(--- PASS|--- SKIP|--- FAIL)'` → PASS ≥ 22、SKIP 0、FAIL 0；`-run 'NativeSkillNotes' -v | grep -c '^--- PASS'` = 1；`-run 'WorkBuddy' -v | grep -c '^--- PASS'` = 22；`git diff --stat -- pkg/migrate/workbuddy.go pkg/migrate/workbuddy_assets.go pkg/migrate/workbuddy_parse.go pkg/migrate/workbuddy_test.go pkg/migrate/workbuddy_assets_test.go pkg/migrate/workbuddy_parse_test.go pkg/migrate/qoder*.go` **无输出**；`gofmt -l pkg/migrate` 无输出。

### Step 5：编排、分派、进度、快照（`plan.go`、`progress.go`、`doc.go`）

1. `progress.go`：`zcodeStageOrder(opts)` = `enabledStages(opts, []string{"sessions","memories","consolidating","skills","plans","mcp","history"})`。
2. `plan.go`：`RunSource`/`PlanSource` 加 `case KindZCode: return RunZCode(ctx, opts, progress)` / `PlanZCode(ctx, opts, progress)`；`PlanZCode` 同 `PlanWorkBuddy`（:207）的 DryRun 包装；`RunZCode`：`validate` → `root := zcodeRootAt(opts.SourceRoot)`，空则 `fmt.Errorf("ZCode's data directory (~/.zcode or $ZCODE_STORAGE_DIR) was not found")` → `withPercentProgress(progress, zcodeStageOrder(opts))` → `discoverZCode(root)`，**`defer data.close()`** → `report := &Report{Source: KindZCode, SourceRoot: root, DryRun: opts.DryRun}`、`SkippedCategories` 同 stage order、`report.Notices = append(…, data.Degraded…)`；`len(data.SkippedRunning) > 0` 时再追加一条 notice：`fmt.Sprintf("%d conversations are running in ZCode right now and were left out — quit ZCode and run /migrate again: %s", n, strings.Join(titles, ", "))`（titles 按 `SkippedRunning` 顺序取 `Title`，§C 第 8 条；`Plan.Text()` 的 Notes 段经 `reportToPlan` 自然带上它，所以预览帧就能看到）→ sessions：`importUnitsCapture(ctx, zcodeUnits(data, opts), zcodeParser(data), opts, progress, parsed, newUnitLedger(ctx, opts, string(KindZCode)))`，统计 `Σ parsed[id].cancelledResults` → `>0` 时 notice `fmt.Sprintf("%d interrupted tool calls were answered with a cancelled result so the sessions stay continuable", n)`（与 Codex :619 同句）→ memories（`importZCodeMemories` + `GlobalInstructionsPath != ""` 时的 `importZCodeGlobalInstructions` + 整合门槛，照 :669-689）→ skills → plans → mcp（`importZCodeUserMCP` + `importZCodeProjectMCP`）→ history（`importZCodeHistory`，出错 notice `input-history merge failed: …`，`SourceLines` 为 0 时补 `data.HistoryLines`）→ `reportOrphanedMigratedSessions`。不追加任何关于未导入类别的 notice。
3. `writeImportNotes`：`:344` 的 case 加 `KindZCode`。
4. `doc.go`：`:12` 改成 "Claude Code, Codex, WorkBuddy, the two Qoder editions and ZCode"；文件清单加 `zcode.go`、`zcode_parse.go`、`zcode_assets.go` 三行（一句话各述其职）。
5. 架构快照：跑「架构门禁」；`TestSQLiteStatementsUnchanged` 会因新增字面量变红 → `go run ./scripts/sqlite-sql-snapshot -out pkg/architecture/testdata/sqlite_sql_snapshot.json` 后重跑必须 ok。**快照 diff 恰好多七条**（`zcode.go` 六条：会话 select、两个 `SUM(LENGTH)`、`turn_usage` running、`session_runtime_presence`、`input_history` select；`zcode_parse.go` 一条：流式 `LEFT JOIN` select——全部内联字面量、全部可移植拼写）；多出别的 = STOP。不许往 `dialect_coverage.go` 的 allowlist 加条目。

**Verify**：包测试 + 架构门禁 → ok；`git diff -- pkg/architecture/testdata/sqlite_sql_snapshot.json | grep -c '^+  "'` = 7；`git status --porcelain pkg/architecture/testdata/graph.json` 无输出；`gofmt -l pkg/migrate` 无输出。

### Step 6：暴露给 picker、TUI 文案、文档

1. `pkg/tui/commands.go:3297` 文案改为 `"No migratable agent found: none of Claude Code (~/.claude), Codex (~/.codex), WorkBuddy (~/.workbuddy), Qoder CN (~/.qoder-cn), Qoder (~/.qoder) or ZCode (~/.zcode) is installed on this machine."`（`:3294` 的六参调用点已在 Step 1 改好）。
2. `pkg/tui/commands_test.go:5809`：`want` 列表加 `ZCode (~/.zcode)`；`t.Setenv` 加 `ZCODE_STORAGE_DIR` 置空。
3. 文档：`README.md:58` → "Qoder CN, Qoder or ZCode history — sessions you can keep chatting in…"；`:115` → "Coming from Claude Code, Codex, WorkBuddy, Qoder or ZCode? Run `/migrate`."；`FOREBRAIN.md:158` 首句改为 "imports Claude Code's, Codex's, WorkBuddy's, Qoder's (the CN and the international edition) or ZCode's on-disk history"，段末加一句差异：ZCode（`~/.zcode`，或 `$ZCODE_STORAGE_DIR`）的会话不在文件而在 OpenCode 形状的 SQLite 库 `cli/db/db.sqlite`（`pkg/migrate/zcode.go` 文件头有格式与可见性模型说明），模型看到但界面不显示的上下文消息导成 `IsMeta` 用户行，子代理子会话与选区侧聊作为子转录，图片从 `cli/artifacts/` 的 data-URL 文件内嵌，记忆来自 `cli/memories/projects/<项目>-<hash>/memory/`（跳过 `MEMORY.md` 索引），技能读 `~/.zcode/skills`、`skills.roots` 与已启用的非内置插件（ZCode 自带插件整体不导、不提），MCP 读 `cli/config.json#mcp.servers`（`.agents/mcp.json` 兜底）、项目级 `<cwd>/.zcode/config.json` 与插件 `.mcp.json`，计划读 `<cwd>/.zcode/plans/plan-<会话>.md`，输入历史来自 `input_history` 表；LSP 不导。

**Verify**：`… ./pkg/migrate -count=1 -run 'Detect|Source'` → ok；`… ./pkg/tui -count=1 -v -run 'Migrate' | grep -c '^--- PASS'` → ≥ 1；`grep -n "ZCode" README.md FOREBRAIN.md pkg/migrate/doc.go` 各 ≥ 1；`gofmt -l cmd pkg third_party plugins` 无输出。

### Step 7：全量门禁

**Verify**：Commands 表全部行（gofmt、vet、包测试、ZCode 计数 ≥ 22、WorkBuddy 守卫 = 22、Qoder 守卫 = 18、架构门禁、TUI 子集、构建、图谱）→ 全部期望结果；`git status --porcelain` 的文件集 ⊆ Scope 的 In scope 列表。

### Step 8：真机验收（本机真实 `~/.zcode`，只读；forebrain 侧用隔离 home）

**硬前置**：`pgrep -fl ZCode` 必须为空——ZCode 运行时自己会写 `db.sqlite-wal/-shm`、日志、`telemetry-state.json`，零写入检查无法区分；**先请 owner 退出 ZCode，owner 不退就停下汇报**（不要自己 kill 它）。然后 `touch /tmp/fb-515-start`；记录 `ls ~/.zcode/cli/db` 与 `find ~/.zcode -type f | wc -l`。验收后：

```bash
find ~/.zcode -newer /tmp/fb-515-start | wc -l     # 期望 0
ls ~/.zcode/cli/db/                                 # 期望只有 db.sqlite
```

1. 读 `.forebrain/skills/run-forebrain/SKILL.md`，用 **worktree 里**的 `driver.sh`：`export FOREBRAIN_RUN_WORK="$TMPDIR/fb-515-run"; D=.forebrain/skills/run-forebrain/driver.sh; $D build && $D start reply`。
2. `/migrate`（`$D submit '/migrate'` 后 `$D screen`）→ picker 六行，最后一行（**延迟记录**：`time ($D submit '/migrate' && $D wait 'ZCode' 15)`——picker 帧在六个来源的发现全部返回后才画出来，其中 ZCode 要复制一次 55 MB 快照；把实测秒数写进报告，期望 < 5 s，与 WorkBuddy/Qoder 读索引同量级；一次完整 `/migrate` 共复制三次〔picker 计数、预览、真跑〕，与它们同款，不另做复用）。ZCode 已退出，所以预览与报告都**没有**「running in ZCode」的 notice：
   - `ZCode` 行描述 = `13 sessions 15 subagent transcripts 21 memories 67 input-history lines`（独立核对：`sqlite3 "file:$HOME/.zcode/cli/db/db.sqlite?mode=ro&immutable=1" "select count(*) from session where parent_id is null and time_deleted is null"` = 13；`… parent_id is not null …` = 15；`find ~/.zcode/cli/memories -name '*.md' -not -name MEMORY.md | wc -l` = 21；`… "select count(*) from input_history where trim(text)<>''"` = 67）。
3. 选 **ZCode** → 目录留空 → `All projects` → 预览帧：`From ZCode (/Users/doudou/.zcode)`、`  Conversations: 13, plus 15 subagent transcripts 9,604 messages`、`  Memories: 21 Skills: 0 Plans: 0`、`  MCP servers: 0 global 0 in projects`、`  Input history: 67 lines`、`  Database: grows by about …`、**没有** `Language servers` 行、没有 Project files 段 → Enter。
4. 报告帧：`Migrated from ZCode (/Users/doudou/.zcode)`、`  Conversations: 28 imported 0 already here 0 failed 0 belong to another agent`、`  Messages: 9,604`（与预览同一个数；独立估算 `python3 /tmp/zcode-re/expected_rows.py ~/.zcode/cli/db/db.sqlite` = 9,604——28 个活会话的首个可映射行全是 user、没有 pending/running 工具、调用行与结果行同 part 相邻，所以不变量修剪一行不删，这个数是**精确值**而不是上界；评审方按分类独立复算 629 user + 652 assistant 文本 + 2,080 reasoning + 6,240 tool + 3 边界 = 9,604）、`  Memories: 21 written 0 skipped`、`  Skills: 0 installed 0 up to date 0 changed on both sides 1 read natively`（`improve — already discovered by forebrain; no copy made`，来自 `~/.agents/skills`）、`  Input history: <added> added <skipped> already there, of 67 lines`（`added + skipped == 67`，`added ≤ 60`）、`  Memory consolidation: consolidated`、没有 interrupted-tool-calls 的 notice；「Imported conversations — /resume lists them」里 13 个父会话的标题是 `session.title`（如 `优化 schema 和数据迁移性能 <N> messages cli-sess_f42d28fb-f358-447a-9f10-5f852bdb17b8`），子行形如 `    ↳ You are a read-only performance auditor. Do NOT modify an… <N> messages cli-sess_subagent_agent_f13218bd-…`。
5. 库核对（`$D db "…"`，库 = `<FOREBRAIN_RUN_WORK>/home/state/forebrain.state.sqlite`）：
   - `select count(*) from fb_sessions where origin='migrated'` = 28；`… and project_id is null` = 0；`select count(*) from fb_migration_units where source='zcode'` = 28；`select count(*) from fb_sessions where parent_session_id is not null` = 15 且每条的 `parent_session_id` = `cli-<父 id>`；
   - `select count(*) from fb_messages where role='tool'` = **3,120**（= 真实库 `tool` part 数，每个恰一条结果行）；`role='reasoning'` = **2,080**（真实库非空 `reasoning` part 且不在 `timeline_event` 消息下的数——66 个空 reasoning part 不出行；独立核对 SQL：`select count(*) from part p join message m on m.id=p.message_id where json_extract(p.data,'$.type')='reasoning' and trim(coalesce(json_extract(p.data,'$.text'),''))<>'' and coalesce(json_extract(m.data,'$.semantics.kind'),'')<>'timeline_event'`）；`role='system'`（边界行）= **3**，全部在 `cli-sess_29dee288-f42b-43df-b0a0-65317a22ce30` 下、`parts` 含 `"trigger":"auto"`、**每条的 `replacement_history` 长度 > 1**（边界 1/2 = 摘要 + 1 条 assistant 消息的 reasoning→assistant、tool_call、tool result…；边界 3 = 摘要 + 1 条 assistant + 1 条 IsMeta 用户行；用 python 读 `parts` JSON 核对）；
   - 图片：用 python 读 `fb_messages`（`parts` 列）——image part 总数 = **6**，每个 part 的 base64 解码后与 `~/.zcode/cli/artifacts/<session>/` 里对应 data-URL 文件的载荷逐字节相等（6 个 file part 的 artifact 文件都在）；
   - 溢出输出：真实库 12 个 `state.output like '%Full output saved to:%'` 的 tool part → **4 个**在 `~/.zcode/cli/exec/…`（对应 tool 行 `length(content)` = 该文件 `wc -c`）、**7 个**在 `$TMPDIR/zcode-bash-*/…`（数据根外，对应 tool 行正文仍是 `<persisted-output>` 预览，`length(content)` < 文件大小）、**1 个**文件已丢（同前，保持预览）；
   - 抽查：`cli-sess_21ec61b9-…` 有 `model='GLM-5.3-Flash'` 的 assistant 行；`cli-sess_072dcf57-…`（3 行）的 `cwd` = `/Users/doudou/.zcode/workspace/default`；`cli-sess_29dee288-…` 的 `cwd` = `/Users/doudou/workspace/unionj-cloud/forebrain-harness`（不是它后半段的 `…/frontend` 子目录）；一条 IsMeta 用户行（`parts` 含 `"is_meta"`）正文以 `<system-reminder>` 开头；
   - 输入历史：`<workspace>/state/cli-input-history.txt` 行数 = `added`。
6. `/resume` 面板能看到导入会话（需在项目 cwd 下——`/resume` 按项目过滤；在 cwd = 仓库项目的 tmux 会话里验证，514 同款）并进入其一（标题是 `session.title`，`resumed <N> messages above`）；`/exit`。
7. 再跑一次 `/migrate` → ZCode：报告 `Conversations: 0 imported … 28 already here`、`Memories: 0 written 21 skipped`、`Input history: 0 added 67 already there`、`Memory consolidation: not run — no new notes`；库行数不变。
8. **零真实数据的类别用夹具根验**（在 `$TMPDIR/fb-515-fixture/` 造一个只有资产、没有会话库的 ZCode 数据根，不动任何真实目录；`export ZCODE_STORAGE_DIR=<夹具根>` 后 `$D reset && $D start reply`——driver 的输入框追加在预填值后面、退格无效，所以走环境变量而不在目录框里键入）：
   - `cli/config.json`：`mcp.servers` 三条（stdio `command: /bin/echo`、http `url: https://example.test/mcp`、一条 `enabled:false`）+ `plugins.enabledPlugins{"p1@ext-mk":true}`；`plugins/cache/ext-mk/p1/1.0.0/{.mcp.json,skills/s1/SKILL.md}`（`.mcp.json` 用 `${CLAUDE_PLUGIN_ROOT}`）；`plugins/marketplaces/zcode-plugins-official/bundled-marketplace.json` 列 `docx` + `plugins/cache/zcode-plugins-official/docx/9.0.0/skills/s9/SKILL.md`（证明内置不导）。
   - `skills/qskill/SKILL.md`、`AGENTS.md`、`v2/setting.json`（`{"recentProjects":["/Users/doudou/workspace/unionj-cloud/forebrain-harness"]}`——夹具根没有会话库，`live.md` 的哈希只能靠它解析到项目）、`cli/memories/projects/unknown-0123456789abcdef/memory/m.md`、`cli/memories/projects/forebrain-harness-5e450fba0f0992a7/memory/live.md`（真实项目的哈希）。
   - `/migrate` → ZCode（目录提示显示的就是夹具根）→ 预览 `Memories: 3 Skills: 2 Plans: 0`、`MCP servers: 4 global 0 in projects`、`Database: no new conversations to store` → 报告：`Memories: 3 written`（m.md 落全局并带 unresolved 原因、live.md 落 forebrain-harness 项目、AGENTS.md 注——预览与报告的 `Memories` 都把 AGENTS.md 注计进去）、`Skills: 2 installed`（qskill、s1；`docx`/`s9` 不出现）、`MCP servers: 4 written`（disabled 那条 Detail 带 `(disabled at the source)`；p1_server 的 command 已展开成缓存目录）、`Conversations: 0 imported`；`grep -rl 'origin: zcode memory' "$FOREBRAIN_RUN_WORK" --include='*.md' | wc -l` = 2。计划与项目级 MCP 只由 Step 4 的单测证明（不在真实仓库里造 `.zcode/`）。
9. 记录：picker / 预览 / 报告三帧文本、第 5/7/8 步 SQL 与脚本输出、`find -newer` 的 0，写进执行报告。`$D stop`。

**Verify**：第 2–9 步逐条成立；`~/.zcode` 零写入；`~/.zcode/cli/db/` 仍只有 `db.sqlite`。

## Test plan

- 新测试文件：`pkg/migrate/zcode_test.go`（8 条）、`zcode_parse_test.go`（6 条）、`zcode_assets_test.go`（11 条）；扩展 `source_test.go`（8 处调用点 + 屏蔽 + 夹具根 + 顺序断言）、`qoder_test.go`（:490 一处调用点）、`assets_test.go`（1 条钉住 `nativeSkillNotes`）、`pkg/tui/commands_test.go`（补一个名字）。ZCode 侧新测试名统一含 `ZCode`（`-run 'ZCode'` 全命中，= 25）。
- 结构范本：`qoder_test.go`/`qoder_assets_test.go`（同类来源全套）、`workbuddy_assets_test.go`（夹具 + 幂等/增量）、`workbuddy_parse_test.go`（行类型映射/边界）、`source_test.go`（覆盖与环境变量屏蔽）。
- 覆盖：正常路径、子会话父子绑定与标题、删除态/清洗态/空会话排除、无库回落、增量（未变 → fast path；增长 → 追加）、dry-run 零写、可见性模型四种分类、压缩边界与 preservedSegment、取消的工具调用补结果、artifact/原文件两路图片与缺文件不嵌、溢出输出内联与越界拒绝、错误工具结果正文、模型/用量/分支聚合、坏行计数、记忆三种落点（项目/另一项目/未解析→全局）与索引跳过、技能四来源（用户目录、`skills.roots`、非内置已启用插件、内置排除、未启用排除、`~/.agents/skills` 原生说明）、计划两种归属、用户级/插件/项目级 MCP 与禁用态、`.agents/mcp.json` 兜底条件、输入历史合并与幂等、报告只列已导入、项目文件导语不含权限规则、整合门槛、分派。
- 验证命令：Commands 表「包测试」「ZCode 计数」「守卫」「TUI 子集」「架构门禁」。

## Done criteria

- [ ] `gofmt -l cmd pkg third_party plugins` 无输出
- [ ] `CGO_ENABLED=1 go vet -tags fts5 ./pkg/migrate ./pkg/tui`（带 PKG_CONFIG_PATH）exit 0
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/migrate -count=1` ok；`-run 'ZCode' -v | grep -E '^(--- PASS|--- SKIP|--- FAIL)'` PASS ≥ 22、SKIP 0、FAIL 0；`-run 'NativeSkillNotes' -v | grep -c '^--- PASS'` = 1；`-run 'WorkBuddy' -v | grep -c '^--- PASS'` = 22；`-run 'Qoder' -v | grep -c '^--- PASS'` = 18
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` ok；`git status --porcelain pkg/architecture/testdata/graph.json` 无输出；`git diff -- pkg/architecture/testdata/sqlite_sql_snapshot.json | grep -c '^+  "'` = 7
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -v -run 'Migrate' | grep -c '^--- PASS'` ≥ 1
- [ ] `grep -n "ZCode" README.md FOREBRAIN.md pkg/migrate/doc.go pkg/tui/commands.go` 各 ≥ 1；`grep -rn "json_extract" pkg/migrate/zcode*.go` 无输出
- [ ] `git status --porcelain` 中改动文件集 ⊆ In scope 列表；零 commit（worktree 分支上 `git log d0610d7f..HEAD` 为空）
- [ ] Step 8 真机验收九条成立并附证据（三帧文本、SQL/脚本输出、`find -newer` = 0、`cli/db/` 仍只有 `db.sqlite`）
- [ ] `plans/README.md` 状态行已更新（评审方未接管索引时）

## STOP conditions

- Drift check 发现 `pkg/migrate/*.go`、`pkg/tui/commands.go`、`README.md`、`FOREBRAIN.md` 与 §B 摘录内容不一致。
- Step 0 基线门禁本身是红的（先排除原生依赖缺失这一假红）。
- 真机会话库里出现 §A 之外的 `role`/`type` 且承载对话内容：停下并报告样本（截断 400 字符）。`type` 在已知清单里的行按规则处理不是 STOP。
- `openSQLiteSnapshot` 打不开 `db.sqlite` 的副本：重试一次；仍失败则报告错误原文。
- `nativeSkillNotes` 参数化让任何一条 Claude 测试变红且不是由笔误引起；`git diff --stat -- pkg/migrate/workbuddy*.go pkg/migrate/qoder*.go` 有输出（它们一字不改）。
- `TestSQLiteStatementsUnchanged` 刷新快照后仍红，或刷新带出了 Step 5.5 所列七条以外的变化。
- Step 8 前置：owner 不退出 ZCode。
- 需要 `pkg/state` schema 变更、改 web/VS Code 面、导入内置插件/LSP/`MEMORY.md`/MCP `oauth`（owner 裁决不做），或改 Claude/Codex/WorkBuddy/Qoder 行为（`nativeSkillNotes` 的参数化除外）。
- 任一 Verify 两次合理修正后仍失败。
- **不是 STOP**：本机 ZCode 的技能（`~/.zcode/skills`）/用户 MCP/计划/LSP 全为 0 候选、17 个插件全是内置（这些类别以 Step 4 的夹具测试与 Step 8 第 8 条的夹具根为准，报告里写明「真机 0 候选」）。

## Maintenance notes

- **格式漂移**：ZCode 每次升级可能改 `message.data`/`part.data` 的形状（runtime 0.16→0.18 已经把 `callId` 写成 `callID`）。未知 `type` 静默跳过，所以漂移的表现是「对话行数变少」而非报错。复核命令：`sqlite3 "file:…?mode=ro&immutable=1" "select json_extract(data,'$.type'), count(*) from part group by 1"`，与 `zcode.go` 文件头的表比对。
- **`tasks-index.sqlite` 不读**：桌面端的任务列表（`archived`/`pinned`/`deleted` 列）不参与导入；删除以 runtime 的 `time_deleted`/`session_purge` 为准（逆向 `softDeleteSession`/`purgeSessions` 确认）。若将来发现桌面端删除只改自己的索引，在 A1 的会话 select 旁加一次对它的快照读即可。
- **可见性模型是导入语义的核心**：`IsMeta` 用户行与已取消的 assistant 回复会出现在 forebrain 的回放里（ZCode 界面不显示它们）——这是 owner 2026-12-15 的裁决（模型看到什么导什么）。若将来要「界面视图」，改 `parseZCodeSession` 的分类分支即可，行格式不变。
- **体量**：最大的会话 `sess_29dee288` 约 4,600 行；图片以 base64 内联进 `fb_messages.parts`（与 WorkBuddy/Qoder 同款取舍）；数据根内的溢出输出全文内联进 `content` + `parts`（最大的一条见 Step 8.5）。
- **Windows**：记忆目录哈希对路径先 `ToLower`（runtime 行为），本机 macOS 无从验证；路径分隔符按 runtime 是 `path.resolve` 后的原样。
- **`storage.dir` 搬迁**：`cli/config.json#storage.dir` 非默认时，会话库与记忆在 `<storage.dir>/cli/` 下而 `AGENTS.md`/`skills/` 仍在 `~/.zcode`——本期不跟随（文档写一句即可）。
- **评审重点**：① `parseZCodeSession` 的分类与 `nw()` 逐条对应（四种用户分类、assistant 的 timeline 跳过与 model-only 保留）；② 一个 tool part 两行且 `message_id` 唯一（part.id / part.id+"-result"），增量追加按它去重；③ 压缩边界的 `preservedRows` 按消息范围（`rowMessageID`）而不是 Claude 的 `SourceUUID` 行匹配——head == tail 的多行 assistant 必须整段进 `ReplacementHistory`；④ 账本指纹（`Bytes`/`MtimeMs`）在会话增长时确实变化（Step 4 增量测试）；⑤ SQL 字面量全部内联且可移植（无 `json_extract`/`rowid`/`IFNULL`）；⑥ `nativeSkillNotesIn` 对 Claude 逐字节无影响（新增测试 + Claude 既有测试）；`workbuddy*.go`/`qoder*.go` 零 diff；⑦ `writeImportNotes`、`Plan.Text`、`Report.Text`、`report.Notices` 没有从别处带入内置插件/LSP/`MEMORY.md`/MCP 丢弃字段的字样。
- **溢出输出的取舍**：ZCode 把 Bash 大输出写到两处——`<root>/cli/exec/<session>/` 与 `$TMPDIR/zcode-bash-*/<session>/`。只有前者被内联（`spilledUnder` 的词法约束，与 Qoder 同款）；本机 12 条里 7 条在 `$TMPDIR`，导入后只保留 `<persisted-output>` 预览正文。这是有意为之（转录是数据，不让它把导入器指到源目录之外）；owner 若要全文，另立裁决放开 `zcode-bash-*` 一个目录即可。
- **项目目录已不在盘上**：`chatibs` 这类目录缺失的项目，会话照常按 `session.directory` 绑定（`FindOrCreateByRoot` 容忍缺失路径），记忆按哈希照样解析到项目；只有项目级 MCP/计划（要读文件）自然跳过。
- **原地更新与增量**：ZCode 流式原地更新 part 是常态（§A1）。本计划靠「运行中的会话本次不导」避开半截内容，增量追加本身仍按 `message_id` 去重——一个**已导入后又被 ZCode 原地改写**的 part（已知场景：ZCode 的「编辑历史对话」rewind 是否改旧行未取证）不会被后续重跑修正；真要修只能按 `origin='migrated'` 删掉该会话重导。想根治需要按内容摘要重写旧行的通用机制（owner 2026-12-15 裁决本期不做）。
- **计划文件名**：`plan-<sanitize(sessionId)>.md` 的 sanitize 对本机会话 id（`sess_<uuid>`、`session_<hex>`，全在 `[A-Za-z0-9._-]` 内）是恒等映射；若将来出现含其它字符的 id，`PlanOwners` 反解会失配——那时计划照常按项目落，只是没有会话归属。
- **后续可立（本期刻意不做）**：`plugins.dirs[]` 额外插件目录；MCP `cwd`/`oauth`/`timeoutMs` 的 forebrain 对应；`storage.dir` 搬迁；`workflow_child`/`nested_workflow_child` 的区别对待（今天与 `subagent_child` 一样作子转录）；ZCode 自带插件的可移植子集。

## Implementation Status

- **Verdict**：**APPROVE**（2026-12-15，评审方本人在 worktree 复跑全部 done 判据并独立重做真机验收；一轮修订）。
- **Worktree**：曾在 `.worktrees/exec-515-zcode-migrate`，分支 `exec-515-zcode-migrate`，基线 dev `d0610d7f`；执行器 = `minimax-mcode/MiniMax-M3.1-Flash`（owner 指定），执行期间零 commit（首次派发因网络中断 3.5 分钟后 owner 令「网络恢复，继续」，同一子代理续跑）。**2026-12-15 owner 令「合并回主树 dev 分支，删除 worktree 和同名分支」→ 已落地 dev `4da84f44`（`feat(migrate): import ZCode history`，19 文件 +4249/−30，DCO 签名），主检出 `git merge --ff-only` 进 dev，worktree 与分支已删除，未 push。**
- **合并后门禁（主检出 dev `4da84f44`，评审方实跑）**：`gofmt -l cmd pkg third_party plugins` 无输出；`go vet -tags fts5 ./pkg/migrate ./pkg/tui` exit 0；`./pkg/migrate` ok（111.7 s，冷缓存）；`-run 'ZCode'` 26 PASS / 0 SKIP / 0 FAIL、`-run 'WorkBuddy'` 22、`-run 'Qoder'` 18、`-run 'NativeSkillNotes'` 1；`./pkg/architecture` ok；`./pkg/tui -run Migrate` 1 PASS；`go build -tags fts5 -o ./build/bin/forebrain ./cmd/forebrain` exit 0。主检出里只有 `plans/515-migrate-zcode.md` 与 `plans/README.md` 未提交（随后的 docs 提交入库）。
- **范围**：13 个已跟踪文件修改（`pkg/migrate/{source,plan,progress,doc,assets}.go`、`source_test.go`、`assets_test.go`、`qoder_test.go`（仅 :490 一处调用点）、`pkg/tui/commands.go`、`commands_test.go`、`pkg/architecture/testdata/sqlite_sql_snapshot.json`、`README.md`、`FOREBRAIN.md`）+ 新建 `pkg/migrate/zcode.go`、`zcode_parse.go`、`zcode_assets.go`、`zcode_test.go`、`zcode_parse_test.go`、`zcode_assets_test.go`，全部 ⊆ In scope；`workbuddy*.go`/`qoder*.go` 生产文件零 diff；`graph.json` 无变化；`plans/` 未在 worktree 里改。

### 评审方亲自复跑的 done 判据（修订后，worktree 内）

- `gofmt -l cmd pkg third_party plugins` 无输出；`go vet -tags fts5 ./pkg/migrate ./pkg/tui` exit 0；`go build -tags fts5 -o ./build/bin/forebrain ./cmd/forebrain` exit 0。
- `./pkg/migrate` ok（110.9 s，冷缓存）；`-run 'ZCode' -v` **26 PASS / 0 SKIP / 0 FAIL**；`-run 'WorkBuddy'` **22**；`-run 'Qoder'` **18**；`-run 'NativeSkillNotes'` **1**；`./pkg/architecture` ok；`./pkg/tui -run Migrate` 1 PASS。
- 快照 diff 恰好 +7（`zcode.go` 六条、`zcode_parse.go` 一条，全部内联可移植字面量）；`grep -rn json_extract pkg/migrate/zcode*.go` 无输出；`ZCode` 在 README.md（2）、FOREBRAIN.md（1）、doc.go（4）、commands.go（1）各有命中。
- 全量 diff 已读：分类逻辑与 `nw()` 逐条对应；一个 tool part 两行、`message_id` 用 `part.id` / `part.id+"-result"`；压缩边界 `preservedRows` 按 `rowMessageID` 取消息范围；`nativeSkillNotesIn` 对 Claude 逐字节等价（新增测试 + 既有测试）；`expandZCodePluginRoot` 是 ZCode 本地函数，WorkBuddy 文件未动。

### 真机验收（评审方独立重做；隔离 home `$TMPDIR/fb-515-review`，保留作证据，127 MB，可删）

- ZCode 已退出（`pgrep -fl ZCode` 空）；用 worktree 的 `build/bin/forebrain` + run-forebrain driver 启动；picker 3 s 内画出六行，`ZCode 13 sessions 15 subagent transcripts 21 memories 67 input-history lines`。
- 预览：`From ZCode (/Users/doudou/.zcode)`、`Conversations: 13, plus 15 subagent transcripts 9,604 messages`、`Memories: 21 Skills: 0 Plans: 0`、`MCP servers: 0 global 0 in projects`、`Input history: 67 lines`、`Database: grows by about 39.8 MB (31.9 MB of transcripts)`；无 Language servers 行、无 Project files 段。
- 报告：`Conversations: 28 imported 0 already here 0 failed 0 belong to another agent`、`Messages: 9,604`、`Memories: 21 written 0 skipped`、`Skills: 0 installed … 1 read natively`（improve）、`Input history: 60 added 7 already there, of 67 lines`、`Memory consolidation: consolidated`；无 running/interrupted notice；13 个父会话标题是 `session.title`，15 个子行形如 `↳ You are a read-only performance auditor…`。记忆 13 条落 forebrain-harness、7 条落 chatibs_audit_agent、1 条落已不在盘上的 chatibs（哈希解析）。
- 库核对（独立脚本）：`origin='migrated'` 28、`project_id is null` 0、`fb_migration_units source='zcode'` 28、子会话 15 且父 id 全部命中；`role='tool'` **3,120**、`role='reasoning'` **2,080**、`role='system'` **3**（全在 `cli-sess_29dee288-…`，`trigger:auto`，`replacement_history` 长度 7/6/5，第一条是摘要、其后 reasoning→assistant、text、成对的 tool_call→tool、第三条末尾是 IsMeta 用户行）；`role='user'` 629、IsMeta 行 544、`role='assistant'` 3,772（652 文本 + 3,120 调用）；占位行 0；image part 6 个，base64 载荷与 `cli/artifacts/` 的 data-URL 文件 sha256 逐个相等；溢出输出 4 条数据根内内联（字节长度 150668/30844/35523/39006 与文件相等）、7 条 `$TMPDIR/zcode-bash-*` 与 1 条文件已丢保持预览；`cli-sess_21ec61b9-…` 有 `model='GLM-5.3-Flash'`、`cli-sess_072dcf57-…` cwd `~/.zcode/workspace/default`、`cli-sess_29dee288-…` cwd 是仓库根而非 `frontend` 子目录；输入历史文件 61 行 = 60 added + TUI 自己的 `/migrate` 提交。
- 重跑：`0 imported 28 already here`、`0 written 21 skipped`、`0 added 67 already there`、`not run — no new notes`；无操作重跑约 5 s、dry-run < 1 s。
- `/resume`：在仓库目录启动才能列出（`/resume` 按项目过滤；在 worktree 目录列不到——那是另一个项目根），列出 14 个 ZCode 会话（标题为 `session.title`），进入其一正常回放。
- 夹具根（`ZCODE_STORAGE_DIR` 经 `tmux set-environment -g` 传入——driver 的启动命令不继承 shell 导出的变量，直接 export 无效）：picker `2 memories 4 MCP servers`；预览 `Memories: 3 Skills: 2 Plans: 0`、`MCP servers: 4 global 0 in projects`、`Database: no new conversations to store`，Notes 含 `session database unavailable … no conversations imported`；报告 `Memories: 3 written`（live.md → forebrain-harness 项目、m.md → 全局带 unresolved 原因、AGENTS.md）、`Skills: 2 installed`（qskill、s1；内置 docx/s9 不出现）、`MCP servers: 4 written`（`z_off (disabled at the source)`、p1_server 的 `${CLAUDE_PLUGIN_ROOT}`/`${CLAUDE_PLUGIN_DATA}` 已展开）；`grep -rl 'origin: zcode memory'` = 2。
- 零写入：`find ~/.zcode -newer /tmp/fb-515-review-start | wc -l` = 0；`~/.zcode/cli/db/` 仍只有 `db.sqlite`。

### 修订（一轮，2026-12-15）

1. **必须修**：`readZCodeSessions` 里「父被删的子会话独立成父」写的是 range 副本（`session.ParentID = ""` 对 `all[i]` 无效），悬空 `parent_session_id` 会落库。改为按索引写回；夹具加 `sess-orphan`（父 `sess-gone` 不在库），units/计数/端到端断言随之更新（`3 sessions 2 subagent transcripts`、5 unit、5 ledger、`parent_session_id IS NULL`）。
2. **应修**：`boundaryMessage` 把「没有 compactBoundary」（中断的压缩，应跳过）与「有 compactBoundary 但 preservedSegment 为空」混为一谈，后者会丢掉摘要边界。改为 `sawBoundary` 判定；新增 `TestParseZCodeSessionKeepsASummaryWithoutPreservedSegment`。
3. 执行器临时回退两处修复各跑一次 `-run ZCode`，恰有 4 条测试在缺陷处变红，证明两条新断言承重。

### 偏差与计划文本更正（已记录）

- 两处修复在本机真实数据上都不触发（父缺失的子会话 0 个、无 preservedSegment 的 compactBoundary 0 个），修订后未重做真机验收，上面的真机数字仍成立。
- 计划 Step 8.5 的抽查项「IsMeta 用户行正文以 `<system-reminder>` 开头」是计划写错：ZCode 库里 system_reminder 的 text part 不带 `<system-reminder>` 包裹（289 条里 0 条带），包裹在请求组装时才加；导入行与源逐字一致。
- 计划 Step 3.3 要求的 `PromptTok/CompletionTok` 累加未实现，也无效果：`fb_sessions` 没有 token 列，`insertSession` 只写 FirstSeen/LastSeen/GitBranch，这两个 Aggregates 字段对所有来源都不落库。
- 计划 Step 4.9 的「agents 段 5 条」把 disabled 条目也算进去：真跑 `appendUserMCP` 写 4 条 + 1 条 skipped（`p1_proj`），测试断言按实际写成 4 条 written + 1 条 skipped。
- 夹具根验收：driver 的 `start` 不继承 `ZCODE_STORAGE_DIR`，须 `tmux set-environment -g ZCODE_STORAGE_DIR <根>` 后再 `$D start`（或走目录输入框）。计划 Step 8.8 的措辞已按此理解。
- 评审方读 diff 时误判 `progress.go` 缺空行（压缩后的 diff 把空行吃掉了），执行器核实后未改，评审方复核确认空行在。
- 本机磁盘两次写满（数据卷 100%）：执行器按 `macos-disk-reclaim` 清了 go 构建缓存、三个编辑器更新包缓存与 `~/.forebrain/logs/2026-12-11..14`；评审方又清了一次 go 构建缓存。**这些是 owner 机器上项目目录之外的删除**，都是可再生缓存/历史日志，但 owner 应知情。Docker 与 `~/.forebrain/state` 未动。

### 未做 / 留给 owner

- 未 push（dev 停在本地 `4da84f44`）；合并、worktree 与分支清理已按 owner 指令完成。
- 评审证据目录 `$TMPDIR/fb-515-review`（隔离 home，127 MB）与 `/tmp/zcode-re/`（调查脚本）可删。
- 真机上技能/用户 MCP/项目级 MCP/计划四类是 0 候选（由夹具单测 + 夹具根验收证明），LSP 按 owner 裁决不导。
- 增量追加对「已导入后被 ZCode 原地改写」的 part 无能为力（已用「运行中的会话本次不导」避开主要场景）；ZCode「编辑历史对话」rewind 是否改旧行未取证。
