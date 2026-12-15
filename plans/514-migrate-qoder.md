# Plan 514: `/migrate` 新增 Qoder CN 与 Qoder 两个来源——导入会话、子代理转录、记忆、技能、计划与用户级 MCP（语义对齐 WorkBuddy）

> **执行器说明**：逐步照做。每一步末尾的 **Verify** 命令必须实跑并得到期望结果，再进下一步；任一 **STOP 条件**出现就停下来汇报，不要即兴发挥。全部完成后把 `plans/README.md` 里本计划的状态行改成 DONE（评审方派发你时明确说自己维护索引的除外）。
>
> **Drift check（先跑）**：基线 = dev `a34af9d6`。`git diff --stat a34af9d6 -- <下方 Scope 列出的每个路径>` 与 `git status --porcelain -- <同一路径集>`。任一 in-scope 文件自本计划写成后变了（已提交或未提交），就把「Current state」里的摘录与现码逐字比对；**内容不一致 = STOP**（只有行号漂移不算）。

## Status

- **Priority**：P1（owner 2026-12-14 点名功能）
- **Effort**：L
- **Risk**：MED（读用户本机 Qoder 数据与 Electron 应用数据目录、写 fb_sessions/fb_messages 与 forebrain 配置；不碰 `~/.qoder-cn`、`~/.qoder`、`~/Library/Application Support/com.qoder*`）。两处要说在前面：① `pkg/migrate/parse.go` 的 Claude 解码器有一处行为修复，三条来源共同受益，但对**修复前已导入、之后又增长**的 Claude 会话有后果，§C-5 连同一个守卫一起处理；② picker 每次列出来源、预览、运行各做一次发现，每次把 `main.sqlite`（28.5 MB / 39 MB）复制到临时目录再只读打开——实测每次 61–80 ms、`memory.db` 约 10 ms，一次 `/migrate` 合计约 0.3 s，与 WorkBuddy 读 `workbuddy.db` 同款做法。
- **Depends on**：none（plan 424 的 WorkBuddy 来源已在 dev，是本计划的范本与共享代码来源）
- **Category**：migration（新来源 ×2）
- **Planned at**：commit `a34af9d6`（dev），2026-12-14，源码零改动

## Why this matters

owner 原话：「如截图所示，tui端的/migrate命令不支持从qoder cn客户端迁移会话、记忆、技能、MCP、LSP等数据，请参考和对齐workbuddy数据迁移的语义和功能，完整实现tui端通过/migrate命令迁移qoder cn客户端数据的功能，并以本机安装的qoder cn客户端做真机验证」。

本机装着 Qoder CN 0.6.9（agent 1.1.107-hotfix.5，数据根 `~/.qoder-cn`：18 个会话、16 份子代理转录、12,443 + 2,781 行），卸载后残留的国际版 Qoder（agent 1.1.86-hotfix.4，数据根 `~/.qoder`：24 个会话、24,828 行），今天 `/migrate` 一个都导不进 forebrain。两个来源的转录是 **Claude Code 行格式**（Qoder 的 agent 是 Claude Code 的分支），但其余全不同：会话索引与聊天图片在 Electron 应用数据目录的 `main.sqlite` 里而不在数据根；记忆在 `memories/db/memory.db` 与镜像目录；用户级 MCP 在 `settings.json` 的 `mcpServers`、项目级在 `<cwd>/.qoder/settings*.json`；没有输入历史、没有语言服务器。本计划让 `/migrate` 的来源选择器多出 **Qoder CN** 与 **Qoder** 两行，走与 Claude/Codex/WorkBuddy 相同的 picker 流程、增量账本、续聊不变量与报告，并修掉调查中用 Claude 解码器原样跑真实文件时复现的一个 **Claude 路径既有缺陷**：`toolUseResult` 不是对象的工具结果行被整行丢弃、再被补成「已取消」——本机真实 Claude 转录 54 个文件 191 行（列表形 38 文件 49 行 + 字符串形 45 文件 142 行），Qoder CN 7 行、国际版 136 行。

## Current state

### A. Qoder 数据格式（2026-12-14 只读逆向实测；【V】= 本人命令验证，【R】= 子代理逆向 runtime 取证后本人复核关键项，【I】= 推断）

**A0. 两个版本一张品牌表**。agent runtime 与 Electron 主进程各有一张编译期品牌表【R】；Electron 侧 `product.json`【V】：`/Applications/Qoder CN.app/Contents/Resources/product.json` = `{productId:"qoder-cn", channel:"stable", appId:"com.qodercn.app", dataDirectoryName:"com.qodercn.app.stable"}`。

| | Qoder CN | Qoder（国际版） |
|---|---|---|
| agent 数据根 | `~/.qoder-cn`【V】 | `~/.qoder`【V】 |
| 根目录环境变量 | `QODERCN_CONFIG_DIR`（app.asar 6 处命中【V】；runtime 解析顺序 = 显式 Symbol 覆盖 → `$QODERCN_CONFIG_DIR` → `$QODERCN_CLI_HOME｜homedir()` + `.qoder-cn`【R】） | `QODER_CONFIG_DIR`【I：按 CN 构建对称推断，国际版 runtime 已随 App 卸载不在盘上；`QODER_CONFIG_DIR` 在 CN 构建里是 Electron 拉起 agent 时**注入**的变量【V，app.asar 2 处】】 |
| Electron userData | `<appData>/com.qodercn.app.stable`【V 存在】 | `<appData>/com.qoder.app.stable`【V 存在】 |
| 本机数据 | 18 主转录 + 16 子代理；索引 18 行 0 删除 0 归档 | 24 主转录 + 0 子代理；索引 24 行 0 删除 0 归档 |

`<appData>` = Electron `app.getPath("appData")`【R】，与 Go `os.UserConfigDir()` 三平台同义（macOS `~/Library/Application Support`【V】、Windows `%APPDATA%`、Linux `$XDG_CONFIG_HOME`｜`~/.config`【I：两者的平台语义均为公开文档】）。Windows 用户可在设置里搬迁数据目录（`location.v1.json`，仅 win32【R】），搬迁后索引找不到 → 回落，见 Maintenance。

**A1. 转录 `projects/<编码cwd>/<sid>.jsonl`**【V】：Claude Code 行格式——`uuid/parentUuid/timestamp(ISO 字符串)/cwd/sessionId/userType/entrypoint/version/gitBranch/isSidechain`。CN 34 份文件全量普查 `type`：`active-leaf` 4663、`assistant` 6123、`user` 3714（主 2640 含 2538 个 `tool_result` 行 + 子 1074）、`attachment` 454、`file-history-snapshot` 61、`last-prompt` 56、`system` 23（全部 `subtype:"compact_boundary"` + `compactMetadata{trigger,preTokens,postTokens,durationMs[,preservedSegment{anchorUuid,headUuid,tailUuid}]}`，下一条非 `active-leaf` 记录 23/23 是 `user`+`isCompactSummary:true`）、`workspace-directories` 59、`runtime-config` 71。编码把 `_` 也换成 `-`（`chatibs_audit_copilot` → `chatibs-audit-copilot`），**解码有损**，真实路径必须取索引 `cwd` 或转录行 `cwd`。
- **用 Claude 解码器原样跑全部真实行**【V，复刻 `claudeRecord` 结构体逐行 `json.Unmarshal`】：失败行 = `active-leaf`（`timestamp` 是数字）4663、`runtime-config` 71——二者都不承载对话，走现有坏行路径静默跳过（`importUnitsCapture` 传的 `onBadLine` 是 nil，`sessions.go:253`）；**另有 `user` 行 7（CN）/ 136（国际版：列表 119 + 字符串 17）因 `toolUseResult` 不是对象而整行解码失败**——这些是 `tool_result` 行，今天会被丢弃并由不变量补一条合成「已取消」结果（`parse.go:639 migratedCancelledNote`、`:850 cancelledResultMessage`）。**同一缺陷在本机真实 Claude 转录里也在：`~/.claude/projects` 下 54 个文件 191 行**（`"toolUseResult":[` 38 文件 49 行，`"toolUseResult":"` 45 文件 142 行）【V】。
- 工具：`Bash/Read/Grep/Edit/Write/Glob/TaskCreate/TaskUpdate/TaskList/TaskGet/Agent/AskUserQuestion/WebSearch/WebFetch/mcp_call/mcp_get/mcp_list/SearchWorkspace/Skill/TaskStop`，`tool_use` 3,593 个全部有结果、无孤儿【V】；`call_<hex>` 形态的 id。
- 大输出旁路：`toolUseResult.persistedOutput{path, originalSizeBytes, savedSizeBytes, truncated, preview, tailPreview}`（**不是** Claude 的 `persistedOutputPath`），CN 20 行（主 18 + 子 2，子代理的溢出文件按父会话归档），`path` 指向 `~/.qoder-cn/tmp/<编码cwd>/tool-outputs/session-<sid>/<id>.output`，20/20 文件存在，31,909–367,213 字节；国际版最大 1,064,887 字节【V】。结果块正文只有 2,000 字符预览 + `Full output saved to:\n<绝对路径>`【V】。没有 `tool-results/` 目录。
- 图片：`image` 块全是 `source:{type:"url", url:"https://qoder-cn-vl-private.oss…?Signature=…"}`（会过期的签名地址），无 base64【V】。
- `isMeta` 14 行（11 行是注入的技能正文、3 行图片尺寸提示）；`isApiErrorMessage` 7 行（`model:"<synthetic>"`）。

**A2. 子代理转录** `<sid>/subagents/agent-a<类型>-<hex>.jsonl` + 同名 `.meta.json`（Claude 布局）【V】。行内 `sessionId` = **父**会话 id、`isSidechain:true`、首行 `user` + `isDelegatedTask:true`；`.meta.json` = `{agentType, toolUseId, description, invocationName, gitBranchObservation}`——现有 `subagentMeta`（sessions.go:444）读的正是 `description`/`agentType`。`task-a<hex>.json` 是每个子代理的任务侧车，不是转录。国际版有 16 次 `Agent` 调用但盘上 0 份子代理转录【V】。

**A3. 会话索引与图片资源：Electron `main.sqlite`**（WAL；Qoder 空闲时已 checkpoint、目录无 `-wal/-shm`，运行中则两个伴生文件都在）【V】。本人用 `state.OpenReadOnly` 走 `openSQLiteSnapshot` 的同款副本路径打开成功【V】：CN `chat_sessions` 18 行、附件映射 14 行；国际版 24 行。
```sql
chat_sessions(session_id PK, session_kind 'standard'|'sideChat'|'automationExecution', owner_session_id, title NOT NULL, cwd NOT NULL, model, permission_mode, git_branch, workspace_id, created_at INTEGER/*毫秒*/, updated_at INTEGER, archived INTEGER DEFAULT 0, deleted_at INTEGER NULL, extra_json …)
chat_attachment_assets(asset_id PK, file_name, mime_type, byte_length, created_at, last_used_run)
chat_message_attachment_assets(session_id, message_id /*= 转录 user 行 uuid*/, attachment_id, asset_id, created_at, PK(session_id,message_id,attachment_id))
```
资源文件 = `<userData>/chat-attachment-assets/v1/<asset_id>.bin`【V，两版同】。CN：7 条带图 user 行的图片块数与映射资源数**逐条相等**（2/2/1/4/1/2/1 = 13 块 13 资源，文件全在、大小 = `byte_length`）【V】；国际版：16 行 22 块，块数与资源数逐条相等，26 个资源文件全在、大小相等【V】。本机 `session_kind` 全 `standard`，0 删除、0 归档【V】。`mcp_connection_profiles` 0 行；没有任何输入历史表（`chat_session_input_receipts` 只有派发回执，无提示词文本）【V】。

**A4. 记忆**【V】：`memories/db/memory.db`（普通 SQLite3；含 `vec0`/fts5 虚表，缺少模块的读者查别的表不受影响——本人用 Python sqlite3 与 `state.OpenReadOnly` 各验一次）。**时间戳是 Unix 秒**（同库 `chat_session.created_at=1797234303`、绑定/锚点同量级，DDL 注释「Unix 整数秒」）；只有 A3 的 `main.sqlite` 是毫秒。两版 `long_term_memory` 0 行、`short_term_memory` 0 行；CN `memory_scope_binding` 4 行：`(scope uuid, anchor AGENT "QODER", mirror_path ~/.qoder-cn/memory)`、`(DIR /Users/doudou → ~/.qoder-cn/projects/-Users-doudou/memory)`、两条仓库 URL 作用域（无镜像）。表注释原文：`scope` = 「记忆生效范围，外部注入的自由字符串（工作区路径 / 'user' / 'default' 等）」。`long_term_memory(id, created_at, updated_at, title, content, keywords, category, source, scope, status 'active', quality_score, usage_scenario, timeliness, timeliness_time, retention_score, forget_count, content_updated_at)`，**CN 另有 `file_name`（镜像根内相对 .md 路径；空 = 未绑定）与 `hash` 两列，国际版没有**（`PRAGMA table_info` 实测）。镜像目录 `~/.qoder-cn/memory/`、`projects/<编码>/memory/` 本机都是空目录；`~/.qoder-cn/memory.md`（runtime 的 `getGlobalMemoryFilePath`【R】）、`~/.qoder-cn/AGENTS.md`（用户级指令文件【R】）都不存在。

**A5. 技能**【R】：用户级 `~/.qoder-cn/skills/*/SKILL.md`（本机不存在）；`~/.agents/skills` forebrain 自己已经原生发现（`pkg/skill/roots.go:40` `userSkillDirs` 含 `{".agents","skills"}`——本机 `improve` 技能就在这里）；插件技能在 `plugins/cache/<市场>/<插件>/<版本>/skills/`。

**A6. MCP**【R，runtime 自带 skill 原文】：「The only three valid targets」= user `~/.qoder-cn/settings.json`、project `<repo>/.qoder/settings.json`、local `<repo>/.qoder/settings.local.json` 的顶层 `mcpServers{}`；**不读** `.mcp.json`/`mcp.json`/`~/.claude.json`。项目级审批字段是 Qoder 自己的名字 `mcp:{enableAllProjectMcpServers, enabledProjectMcpServers[], disabledProjectMcpServers[]}`。本机 `settings.json` 只有 `enabledPlugins`，无 `mcpServers`；两个仓库都没有 `.qoder/`。

**A7. 计划**【R】：`~/.qoder-cn/plans/<slug>.md`，与会话的唯一关联是文件名出现在转录里；本机目录不存在。

**A8. LSP / 输入历史**：agent 侧没有任何语言服务器声明（插件 `plugin.json` 无 `lspServers`，语言服务器属于 Qoder IDE）；runtime 对 `history.jsonl` 0 命中【R】。两类都没有来源。

### B. forebrain `pkg/migrate` 现状（Layer 2；摘录为 dev `a34af9d6` 现码，行号本人 grep 核对）

**来源注册 `pkg/migrate/source.go`**
```go
// :22
KindWorkBuddy Kind = "workbuddy"
// :45
func DetectSources(claudeHome, codexHome, workbuddyHome string) []SourceInfo {
// :173 sourceRootMarkers  :212 sourceDisplayName（switch，含 WorkBuddy）
// :238-264 claudeRootAt    :284 workbuddyRootAt(explicit string) string   // 显式 → workbuddyRootOverride → $WORKBUDDY_CONFIG_DIR(须存在) → ~/.workbuddy(须存在)
```
调用点共 7 处：`pkg/tui/commands.go:3294` `sources := migrate.DetectSources("", "", "")`；`source_test.go` 6 处（:139/:151/:161/:171/:185/:230）。`sourceSummary`（:80-102）只拼计数、不带根路径。

**Claude 解码器 `pkg/migrate/parse.go`**
```go
// :104
ToolUseResult    *claudeToolUseResult       `json:"toolUseResult"`
// :121-128
type claudeToolUseResult struct {
	Stdout              string `json:"stdout"`
	…
	PersistedOutputPath string `json:"persistedOutputPath"`
// :163
func parseSessionFile(ctx context.Context, path, sessionID string, onBadLine func()) (*parsedSession, error) {
// :171
parser := &transcriptParser{session: parsed, sidecarRoot: sidecarRootFor(path)}
// :278 type transcriptParser struct { session, sidecarRoot, pendingBoundary, firstUserText }
// :374-383 userRecord 的 image 分支（只认 source.type == "base64"）
// :401 toolResultRow
body := blockText(block, p.sidecarRoot)
// :639
const migratedCancelledNote = "The user canceled this call before it ran."
```
`decodeRecord`（:247）对 `json.Unmarshal` 失败的行返回错误 → `parseSessionFile` 调 `onBadLine`（生产路径为 nil）后跳过整行。`finalizeInvariants`（:651 起）给没有结果的调用补一条 `Content == migratedCancelledNote` 的 tool 行。

**增量追加 `pkg/migrate/sessions.go`**
```go
// :26
migratedMessageIDsSelectSQL = dbx.SQL{SQLite: `SELECT DISTINCT message_id FROM fb_messages WHERE session_id=? AND message_id<>''`, MySQL: …, Postgres: …}
// :693 appendSessionDelta：existing = 库里已有的 message_id；newRows = 解析结果里 message_id 不在 existing 的行（不限尾部）；
//   :728 tx, err := dbx.BeginTx(ctx, opts.DB, nil) → :735 insertRowsFiltered(ctx, tx, unit.TargetID, newRows)（tx.PrepareContext(ctx, sql.For(tx.Dialect()))）
```
`fb_messages` 的列：`role IN ('user','assistant','tool','reasoning','system')`、`visibility IN ('visible','repaired','withdrawn','rewound')`、`content`、**`parts`**（不是 `parts_json`）、`message_id`、`model`、`tool_step_id`（`pkg/state/schema_migrations.go:443-459`）。

**WorkBuddy 资产 `pkg/migrate/workbuddy_assets.go`**（本计划抽取共享部分，行为逐字节不变）
```go
// :27   func workbuddyUnits(data *workbuddyData, opts *Options) []sessionUnit { … :71 OnlyProject 过滤 + 孤儿父修正 … :93 orderUnitsParentsFirst }
// :150  func importWorkBuddyMemories(ctx, data *workbuddyData, opts, progress) ([]MemoryOutcome, error)   // :194-228 profile 分支：文件名 workbuddyMemoryNoteName，正文组好后 AddAdHocNote；读文件失败 → Skipped(同名)
// :229  name, err := importMemoryNote(backend, scope, entry.Path, "workbuddy", opts.now())
// :316  func importWorkBuddyPlans(data *workbuddyData, opts *Options, progress func(Progress)) []PlanOutcome
// :390  func workbuddyPlanMentions(path string, names []string) []string          // 与行格式无关的字节搜索
// :426  func importWorkBuddyUserMCP(data *workbuddyData, opts *Options) ([]MCPOutcome, []string, error)   // :480 插件根仅在 installPath != "" 时展开
// :548  func importWorkBuddyProjectMCP(data *workbuddyData, opts *Options, progress func(Progress)) ([]MCPOutcome, []ProjectWrite)
// :596  func workbuddyProjectEntriesPresent(outcomes []MCPOutcome) bool
```
`pkg/migrate/workbuddy.go`：`:139 type workbuddyMemory struct{ Path, ProjectRoot, Scope string }`、`:286 readWorkBuddyIndex`（`openSQLiteSnapshot` 范本）、`:449 workbuddyMCPServersInto(path, servers, disabled) bool`（解 `mcpServers` + `disabled`，丢弃未知键）、`:501 discoverWorkBuddySkillsAndPlugins`（开头是用户技能目录循环）。三个 WorkBuddy 测试文件对将被改名/抽取的标识符零引用，只引用保留名的 `workbuddyUnits`【V】。

**其余复用点**：`openSQLiteSnapshot(path, prefix)`（codex.go:345）、`scanSessionHead`/`discoverSubagents`/`enabledClaudePlugins`（claude.go:232/:264/:373）、`subagentMeta`（sessions.go:444）、`importUnits`（sessions.go:212）、`importSkillsFrom`（assets.go:417）、`importMemoryNote(backend, scope, file, origin, now)`（assets.go:291）、`planMemoryNote`（:244）、`convertMCPServer`/`describeMCPServer`（assets.go:580/:605）、`globalInstructionsNote(kind, filename, root, body, now)`（:1132）、Claude 侧已有同名 `importProjectMCP(data *claudeData, …)`（assets.go:629——**抽出的函数不能叫这个名字**）、`writeExtractedPlan`（codex_assets.go:542）、`appendProjectMCPServer`/`projectUnloaded`（codex_assets.go:679/:734）、`sectionDryRun`/`updateConfigSection`（config_section.go:69/:45）。记忆注是文件：`<AgentWorkspace>/memories/<scope>/extensions/ad_hoc/notes/*.md`，不进 `fb_messages`。

**编排 `pkg/migrate/plan.go`**：`RunSource(ctx, source string, …)`（:160）用**规范化后的 `source` 参数**分派（`:162 switch Kind(strings.TrimSpace(strings.ToLower(source)))`；`opts.Source` 是另一个值），`PlanSource`（:174）同；`case KindWorkBuddy:` 各一处（:166/:181）；`RunWorkBuddy`（:618-688）是编排范本（validate → root → `withPercentProgress` → discover → sessions/memories(+整合门槛 :648-668)/skills/plans/mcp(:675-685) → `reportOrphanedMigratedSessions`）；`Plan.Text`（:272）对 `HistoryLines==0` 不打印 Input history、对 LSP 全零不打印，:308 调 `writeImportNotes(&b, p.Source, true, …)`（dry-run → "would be copied"）；`writeImportNotes`（:315）`:325 what := "MCP servers and permission rules"`，`:326 if source == KindWorkBuddy { what = "MCP servers" }`；`Report.Text`（:709）各类别行按非零条件打印，「Imported conversations」行格式 :809-811 `"%s%s %d messages %s"`（标题、消息数、TargetID；子行前缀 `"    ↳ "`）。`progress.go:147 workbuddyStageOrder` = `enabledStages(opts, []string{"sessions","memories","consolidating","skills","plans","mcp"})`。`doc.go` 有三处「three」（:12 "All three sources"、"apply to all three"、"orchestration for the three sources"）。

**TUI**：`pkg/tui/commands.go:3297` 文案 `"No migratable agent found: none of Claude Code (~/.claude), Codex (~/.codex) or WorkBuddy (~/.workbuddy) is installed on this machine."`；`pkg/tui/commands_test.go:5809 TestMigrateNoSourcesMessageNamesAllThree`（`t.Setenv("HOME","")` 让各根解析全部落空）。

**文档**：`README.md:57`（"imports your Claude Code, Codex or WorkBuddy"）、`:115`（"Coming from Claude Code, Codex or WorkBuddy? Run `/migrate`."）；`FOREBRAIN.md:158`。

**架构门禁**：`TestSQLiteStatementsUnchanged` 收集 `pkg/` 下所有 `Query/Exec/Prepare` 调用的首个字符串字面量与 `dbx.SQL{SQLite: …}` 的 SQLite 臂（`pkg/architecture/sqlite_sql.go:100-131`），快照 `pkg/architecture/testdata/sqlite_sql_snapshot.json:339` 收录着 WorkBuddy 的 `SELECT … FROM sessions`——新增字面量同样要进快照（424 的先例）。`TestStatementsHaveDialectArms` 对 migrate 只豁免 `codex.go`（`dialect_coverage.go:67`）：读外来 SQLite 的语句保持可移植拼写（`COALESCE`/`TRIM`/`?` 占位，不用 `PRAGMA`/`rowid`/`IFNULL(`），写本安装状态库的语句走 `dbx.SQL` 三方言臂。文件名整体最多两个下划线（`cache_test.go:1467-1489`；`qoder_cn_assets_test.go` 三个下划线会被拒，故文件名用 `qoder*.go`）。

**基线门禁（2026-12-14 本人在 `a34af9d6` 实跑）**【V】：`./pkg/migrate` ok 2.7s；`./pkg/architecture` ok 2.4s；`-run WorkBuddy -v` **22 PASS / 0 SKIP / 0 FAIL**；`-run 'Source|Detect|ParseSession' -v` 16 PASS。`third_party/libtokenizers/`、`third_party/pdfium/` 是 gitignored（`.gitignore:15/:19`），**新 worktree 里要先取依赖才链接得过**（`scripts/fetch-libtokenizers.sh`、`scripts/fetch-pdfium.sh`）。

### C. owner 裁决（2026-12-14，本计划契约）与必须遵守的约定

1. **两个来源一并做**：Qoder CN（`~/.qoder-cn`）与国际版 Qoder（`~/.qoder`），同一套代码一张品牌表，picker 两行。
2. **只导用户级，插件一律不碰**：技能只读 `<root>/skills/*/SKILL.md`；MCP 只读用户级 `settings.json` 与项目级 `<cwd>/.qoder/settings.json`/`settings.local.json`。已启用插件的技能与 MCP **不是候选，报告里一个字不提**（本机 6 个已启用插件——office-docx/office-excel/Presentations/qoder-context/qoder-memory/forge-team——全部不导）。
3. **读 Electron 应用数据目录**：`<appData>/<dataDirectoryName>/main.sqlite` 用作会话标题、删除态、cwd、图片映射；读不到就静默回落（标题取转录首条用户消息、cwd 取转录行、图片块丢弃但保留同消息文本）。
4. **LSP 不导、不提**（与 WorkBuddy 一致）；**输入历史没有来源**，同样不提。
5. **解码器既有缺陷一并修，并处理它的后果**：`claudeToolUseResult` 对非对象值宽容（列表/字符串 → 空结果，块正文照常成为结果），三条来源共同受益。后果：修复前导入的 Claude 会话里，那 191 行对应的调用已被补成 `migratedCancelledNote` 占位行；该会话**之后增长**触发 `appendSessionDelta` 时，真实结果行会被追加到会话末尾——同一 `tool_step_id` 两条可见 tool 行，下一次模型请求会被拒。**守卫**（Step 1.7）：增量追加在同一事务里先把被真实结果取代的占位行标成 `visibility='withdrawn'`（隐藏但不删除，状态库既有的语义），只动内容恰为 `migratedCancelledNote` 的 tool 行。
6. 包形状（`pkg/architecture` 强制）：测试文件与生产文件同名配对；不新增包依赖（`pkg/architecture/testdata/graph.json` 不得变化；新代码只用标准库 `bytes`、`database/sql`、`encoding/base64`、`encoding/json`、`os`、`path/filepath`、`sort`、`strings`、`time`）。
7. 续聊不变量、增量账本（指纹 = Bytes+MtimeMs）、记忆整合门槛（`writtenMemoryCount() > 0`）、`Options.Only` 永不接入生产、`/migrate` 无 inline 参数——全部沿用。
8. **总则（沿 424）**：Plan/Report 只列已导入、已迁移的内容；对未导入的类别或条目（插件、LSP、输入历史、`~/.agents/skills`、`short_term_memory`、forge 角色、todo 侧车）一个字都不提。工具名映射不扩：`mcp_call/mcp_get/mcp_list/SearchWorkspace/Skill/TaskStop` 按 `toolmap.go` 的既有规则以源名渲染成普通工具卡（与 Claude 的 `Grep`/`Glob` 同一处理），有意不加映射。
9. **不提交**：owner 手动提交（no-git-commits）；改动留在 worktree 工作区。
10. 测试与验收绝不继承环境里的 `FOREBRAIN_HOME`；对源目录只读。

## Commands you will need

| 目的 | 命令 | 成功期望 |
|---|---|---|
| 格式 | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/migrate ./pkg/tui` | exit 0 |
| 定点测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/migrate -count=1 -run '<正则>'` | ok |
| 包测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/migrate -count=1` | ok |
| 计数 | `… -run 'Qoder' -v \| grep -E '^(--- PASS\|--- SKIP\|--- FAIL)'` | PASS ≥ 18、SKIP 0、FAIL 0 |
| WorkBuddy 守卫 | `… -run 'WorkBuddy' -v \| grep -c '^--- PASS'` | 22（基线值，抽取共享代码后不许变） |
| 架构门禁 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | ok（基线 ok；新增 SQL 字面量按 Step 5 刷新快照后必须仍 ok） |
| TUI 子集 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -v -run 'Migrate' \| grep -c '^--- PASS'` | ≥ 1（整包约 200 s，不必全跑） |
| 构建 | `CGO_ENABLED=1 go build -tags fts5 -o ./build/bin/forebrain ./cmd/forebrain` | exit 0 |
| 图谱 | `git status --porcelain pkg/architecture/testdata/graph.json` | 无变化 |

## Suggested executor toolkit

- run-forebrain 技能（**worktree 自己的** `.forebrain/skills/run-forebrain/driver.sh`：`REPO` 由脚本位置向上三级解析，在 worktree 里跑才编译 worktree 的代码；`build/start/submit/key/wait/screen/db/reset/stop`；隔离 `FOREBRAIN_HOME` 与 `FOREBRAIN_PEERS_DIR`，**绝不**用 `~/.forebrain`；进程的 `HOME` 仍是真实家目录，所以 TUI 能发现真实的 Qoder 根）——仅 Step 8 真机验收用。
- 参考文件：`pkg/migrate/workbuddy.go`、`workbuddy_assets.go`、`workbuddy_test.go`、`workbuddy_assets_test.go`、`codex_test.go:26 buildFixtureCodexHome` + `:86 options`（目标库用 `state.OpenStateForTest`；外来 SQLite 夹具用 `sql.Open("sqlite3", path)`）。

## Scope

**In scope（只改这些）**：
- `pkg/migrate/source.go`（两个 Kind、品牌表驱动的根目录/标记/显示名/提示语、`DetectSources` 五参、测试覆盖表）
- `pkg/migrate/qoder.go`（新建：品牌表、数据结构、发现——索引与图片、项目、记忆库、MCP、用户技能、计划、AGENTS.md——与计数；文件头写 A1–A7 格式说明）
- `pkg/migrate/qoder_assets.go`（新建：units、解析入口、记忆、技能、计划、MCP）
- `pkg/migrate/parse.go`（三处：宽容的 `claudeToolUseResult.UnmarshalJSON`、`persistedOutput` 字段与内联、`imageResolver` 钩子与 `parseTranscript` 拆分）
- `pkg/migrate/sessions.go`（仅 `appendSessionDelta` 的占位行守卫 + 一条 `dbx.SQL` 语句）、`pkg/migrate/sessions_test.go`（一条测试）
- `pkg/migrate/workbuddy.go`、`workbuddy_assets.go`（**仅等价抽取/改名**：`memoryEntry`、`importMemoryEntries`、`scopeUnitsToProject`、`planOwner`/`copyPlanFiles`/`transcriptPlanMentions`、`mcpCandidate`/`appendUserMCP`、`importProjectMCPServers`/`projectEntriesPresent`、`mcpServersFromFile`、`userSkillsIn`；WorkBuddy 的测试文件不改一字）
- `pkg/migrate/plan.go`（`RunQoder`/`PlanQoder`、分派、`writeImportNotes` 的 MCP-only 名词）、`pkg/migrate/progress.go`（`qoderStageOrder`）、`pkg/migrate/doc.go`
- `pkg/migrate/parse_test.go`（一条回归测试）、`source_test.go`（调用点 + 屏蔽真实安装 + 新用例）
- `pkg/migrate/qoder_test.go`、`qoder_assets_test.go`（新建）、`pkg/migrate/testdata/qoder/**`（新建夹具）
- `pkg/architecture/testdata/sqlite_sql_snapshot.json`（仅当 `TestSQLiteStatementsUnchanged` 因新增 SQL 字面量变红时，用 `go run ./scripts/sqlite-sql-snapshot -out …` 刷新）
- `pkg/tui/commands.go`（`DetectSources` 五参 + 无来源文案）、`pkg/tui/commands_test.go`（改名并补两个名字）
- `README.md`（:57、:115）、`FOREBRAIN.md`（:158）
- `plans/README.md`（状态行）

**Out of scope（不要碰）**：
- `~/.qoder-cn`、`~/.qoder`、`~/Library/Application Support/com.qoder*` 下任何文件（只读）；`~/.forebrain`（验收只用隔离 home）。
- 已启用插件的技能与 MCP；`~/.agents/skills`；`short_term_memory`；`forge/roles/*.md`；`tasks/<sid>/N.json`（todo 侧车）；`file-history/`；`.models/`；`logs/`；`state.json`/`compression-v2`（加密状态）；输入历史；LSP；`QODERCN_CONFIG_DIR_NAME`/`QODERCN_CLI_HOME` 两个罕见覆盖；Windows 搬迁过的数据目录（`location.v1.json`）；一次性回填修复前已导入会话里的占位行（只在增量追加时守卫）。
- `pkg/state` schema、`fb_migration_units`（`source` 是自由文本）。
- web / VS Code 面（`/migrate` 是 `SurfaceTUI` 专属）。
- Claude/Codex/WorkBuddy 三条路径的行为：允许的变化只有两处——§C-5 的解码修复与占位行守卫（三条路径共同），以及 `workbuddy*.go` 里逐字节等价的抽取与改名（由 22 条 WorkBuddy 测试与既有 Claude 测试护住）。
- 主树里其他 agent 的未提交改动（`pkg/tui/setup.go`、`frontend/**`、`editors/vscode/**` 等）——你在 worktree 里工作，不要碰主 checkout。

## Git workflow

- 派发方在主 worktree 下建 `.worktrees/exec-514-qoder-migrate`（从 dev HEAD `a34af9d6` 或其后继）；你在里面工作。
- **不要 commit、不要 push、不要合并**（owner 手动提交）；改动留在工作区，报告列出改动文件清单与 `git diff --stat`。
- 不动其他 agent 的改动。

## Steps

### Step 0：worktree 依赖与基线门禁

1. drift check（见顶部）。若 `pkg/migrate/*.go`、`pkg/tui/commands.go`、`README.md`、`FOREBRAIN.md` 与 §B 摘录不一致 → STOP。
2. worktree 的原生依赖：`third_party/libtokenizers/` 与 `third_party/pdfium/` 不在 git 里，缺了任何一条 go 命令都会在 cgo 链接步失败（看起来像「基线红」）。在 worktree 根跑 `scripts/fetch-libtokenizers.sh && scripts/fetch-pdfium.sh`（需要网络）；离线则从主检出复制：`cp -R <主检出>/third_party/libtokenizers <主检出>/third_party/pdfium third_party/`。两者都是 gitignored，不影响范围检查。
3. 跑 Commands 表的「包测试」「架构门禁」「WorkBuddy 守卫」各一次，记下输出（期望 ok / ok / 22）。基线红 → STOP。

**Verify**：三条命令结果与 §B 基线一致。

### Step 1：Claude 解码器的三处改动与增量守卫（`parse.go` + `sessions.go` + 两个测试文件）

1. **宽容的 `toolUseResult`**（修 §C-5 的既有缺陷）：给 `claudeToolUseResult` 加
   ```go
   // UnmarshalJSON accepts the object Claude Code and Qoder write, and any
   // other shape as an empty result: some rows carry a list of content blocks
   // or a plain string there (mcp_call results, error text), and the block
   // body beside it is the display either way. Dropping the whole row used to
   // turn such a tool result into a cancelled answer.
   func (r *claudeToolUseResult) UnmarshalJSON(body []byte) error {
   	trimmed := bytes.TrimSpace(body)
   	if len(trimmed) == 0 || trimmed[0] != '{' {
   		return nil
   	}
   	type plain claudeToolUseResult
   	return json.Unmarshal(body, (*plain)(r))
   }
   ```
   （`bytes` 进 stdlib import 组，按字母序。encoding/json 对指针字段上的数组/字符串/数字/布尔值都会调用值类型的 `UnmarshalJSON`，`null` 与缺省仍得 nil——本人已用探针验证。）
2. **溢出输出的第二种拼法**：`claudeToolUseResult` 加 `PersistedOutput *struct{ Path string `json:"path"` } `json:"persistedOutput"``（Qoder 的拼法，Claude 写的是 `PersistedOutputPath`）。
3. **来源方言**：
   ```go
   // imageResolver maps a user row's image blocks to files the source kept
   // beside the transcript, for a source whose blocks carry a URL that
   // expires instead of bytes (Qoder). total is the row's image-block count.
   type imageResolver func(messageUUID string, index, total int) (path, mime string)

   // sourceDialect is what one Claude-format source does differently from
   // Claude Code itself. The zero value is Claude Code.
   type sourceDialect struct {
   	images    imageResolver
   	spillRoot string // toolUseResult.persistedOutput.path is inlined only under this directory
   }
   ```
   `transcriptParser` 加字段 `dialect sourceDialect`；`parseSessionFile` 保持签名不变、变为一行 `return parseTranscript(ctx, path, sessionID, onBadLine, sourceDialect{})`；原函数体搬进 `parseTranscript(ctx, path, sessionID string, onBadLine func(), dialect sourceDialect)`，`parser := &transcriptParser{session: parsed, sidecarRoot: sidecarRootFor(path), dialect: dialect}`。
4. `toolResultRow`（:401 之后）：
   ```go
   body := blockText(block, p.sidecarRoot)
   if result := rec.ToolUseResult; result != nil && result.PersistedOutput != nil && p.dialect.spillRoot != "" {
   	// Qoder spills a large output into its own tmp tree and keeps only a
   	// preview in the block; the file is read only from inside the source.
   	if path := spilledUnder(result.PersistedOutput.Path, p.dialect.spillRoot); path != "" {
   		if full, err := os.ReadFile(path); err == nil {
   			body = string(full)
   		}
   	}
   }
   ```
   新助手 `spilledUnder(path, root string) string`：`root` 与 `path` 都须是绝对路径（否则 `""`）；`rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))`；`err != nil`、`rel == "."`、`rel == ".."`、`strings.HasPrefix(rel, ".."+string(filepath.Separator))` → `""`；否则返回 `path`（转录是数据，不让它指到源目录之外去读文件；这是词法约束，不解析符号链接）。显示卡不变：`toolUseResultBody` 仍优先用 `stdout`（Qoder 截到 30,000 字符），只有模型上下文用的 `Content`/`PartsJSON` 是全文——与 WorkBuddy「显示用产品自渲染、正文用全文」一致。
5. `userRecord` 的 image 分支（:374-383）：循环前先数 `imageTotal`（`decodeBlocks` 对字符串 content 返回 nil，不会误计），循环里维护 `imageIndex`：
   ```go
   case "image":
   	switch {
   	case block.Source != nil && strings.EqualFold(block.Source.Type, "base64"):
   		msg.Parts = append(msg.Parts, llm.ImageBase64(block.Source.MediaType, block.Source.Data))
   	case p.dialect.images != nil:
   		if path, mime := p.dialect.images(rec.UUID, imageIndex, imageTotal); path != "" && strings.HasPrefix(mime, "image/") {
   			if body, err := os.ReadFile(path); err == nil {
   				msg.Parts = append(msg.Parts, llm.ImageBase64(mime, base64.StdEncoding.EncodeToString(body)))
   			}
   		}
   	}
   	imageIndex++
   ```
   （`encoding/base64` 进 stdlib import 组。）图片嵌不进去时该行照今天的行为保留（文本仍在；一条只有图片的 user 行会成为空内容的 user 行，Claude 路径对空文本 user 行也是这样）。零值 `sourceDialect{}` 下三处都不触发：Claude 路径除 §1 的解码修复外行为不变。
6. `parse_test.go` 加回归测试 `TestParseSessionKeepsToolResultsWithNonObjectToolUseResult`：用 `buildFixtureHome` 同款临时目录写一份转录——`user` 文本行、`assistant` 的 `tool_use`（`Read`，id `call_a`）、紧随的 `user` `tool_result` 行其 `"toolUseResult":[{"type":"text","text":"…"}]`、再一条字符串形 `"toolUseResult":"Error: …"` 的同类行（`call_b`）。断言：两条 `Role: llm.RoleTool` 行存在且 `ToolStepID` 各等于其 `tool_use_id`、`Content` 等于结果块正文；**不存在** `Content == migratedCancelledNote` 的 tool 行。**先写测试跑红再改代码**，把红输出记进报告。
7. **增量守卫**（`sessions.go`）：
   ```go
   // A tool result the earlier import could not read was answered with a
   // placeholder. When the real result is among the rows a delta appends, the
   // placeholder yields to it — left visible, the conversation would carry two
   // results for one call and the next model request would be refused.
   migratedPlaceholderWithdrawSQL = dbx.SQL{
   	SQLite:   `UPDATE fb_messages SET visibility='withdrawn' WHERE session_id=? AND role='tool' AND tool_step_id=? AND visibility='visible' AND content=?`,
   	MySQL:    `UPDATE fb_messages SET visibility='withdrawn' WHERE session_id=? AND role='tool' AND tool_step_id=? AND visibility='visible' AND content=?`,
   	Postgres: `UPDATE fb_messages SET visibility='withdrawn' WHERE session_id=$1 AND role='tool' AND tool_step_id=$2 AND visibility='visible' AND content=$3`,
   }
   ```
   `appendSessionDelta` 在 `:728` 开事务之后、`:735 insertRowsFiltered` 之前：对 `newRows` 里每个 `Role == llm.RoleTool && ToolStepID != ""` 的行执行一次 `tx.ExecContext(ctx, migratedPlaceholderWithdrawSQL.For(tx.Dialect()), unit.TargetID, row.ToolStepID, migratedCancelledNote)`（去重 step id）；出错 → 与插入失败同样处理（`StatusFailed` + 原错误，事务回滚）。dry-run 分支（`:722`）与 `countSessionDelta` 不动。
8. `sessions_test.go` 加 `TestAppendSessionDeltaWithdrawsThePlaceholderForARealResult`（范本：`plan_test.go:174 TestPlanAfterAnImportCountsWhatIsAlreadyHere` 的追加一行再跑）：首跑的转录里 `call_a` 没有结果行 → 库里该 step 只有一条 `content == migratedCancelledNote` 的 tool 行；给转录追加真实的 `tool_result` 行（新 uuid）并 `os.Chtimes` 后重跑 → 真实行可见、占位行 `visibility='withdrawn'`、该 step 的**可见** tool 行恰 1 条、outcome `StatusUpdated`。

**Verify**：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/migrate -count=1` → ok（含全部既有 Claude/Codex/WorkBuddy 测试；`TestSQLiteStatementsUnchanged` 此刻会因新 UPDATE 字面量变红，Step 5 统一刷新快照，本步不跑架构门禁）；`gofmt -l pkg/migrate` 无输出。

### Step 2：来源常量、品牌表与发现（`source.go` + 新建 `qoder.go` + `qoder_test.go`）

1. `source.go`：
   - `:22` 之后加 `KindQoderCN Kind = "qodercn"` 与 `KindQoder Kind = "qoder"`（注释：Qoder CN 桌面版 `~/.qoder-cn`；国际版 `~/.qoder`）。
   - 加测试覆盖表 `var qoderRootOverrides = map[Kind]string{}`（替代逐源 `*RootOverride` 变量；只给测试用）。
   - `qoderRootAt(kind Kind, explicit string) string`：显式目录（须存在）→ `qoderRootOverrides[kind]` → `$<brand.configDirEnv>`（非空则须存在，不存在返回 `""`）→ `~/.<brand.configDir>`（须存在）——与 `claudeRootAt`（:238-264）同形。
   - `DetectSources(claudeHome, codexHome, workbuddyHome, qoderCNHome, qoderHome string)`：在 WorkBuddy 行之后追加 `SourceInfo{Kind: KindQoderCN, Title: "Qoder CN", …, Description: sourceSummary(root, qoderCNSourceCounts)}` 与 `KindQoder`/"Qoder"（顺序 Claude → Codex → WorkBuddy → Qoder CN → Qoder）。`qoderCNSourceCounts(root)`/`qoderSourceCounts(root)` 是 `qoderSourceCountsAt(brand, root)` 的两个包装。
   - `SourceRootPrompt`：`"Qoder CN home (QODERCN_CONFIG_DIR) — leave empty for the default directory"` / `"Qoder home (QODER_CONFIG_DIR) — leave empty for the default directory"`；`DefaultSourceRoot`：`$QODERCN_CONFIG_DIR`/`$QODER_CONFIG_DIR` → `~/.qoder-cn`/`~/.qoder`；`sourceRootMarkers` 两 kind 都是 `{"projects", "settings.json", "plugins"}`；`sourceDisplayName` → `"Qoder CN"`/`"Qoder"`。四个 switch 都用 `qoderBrandFor(kind) (qoderBrand, bool)` 一处查表，不各写两遍。
2. 新建 `qoder.go`，文件头注释写明 A0–A7（给后来者的唯一参考；特别写明：`active-leaf`/`runtime-config` 因数字时间戳走坏行路径被跳过、`toolUseResult` 可能是列表或字符串、`persistedOutput.path` 只在数据根内内联、图片块是会过期的 URL 而字节在 Electron 资源目录、项目目录编码把 `_` 也换成 `-`、`memory.db` 的时间戳是秒而 `main.sqlite` 是毫秒、工具名有意不加映射）。内容：
   - `type qoderBrand struct{ kind Kind; label, display, configDir, configDirEnv, appDataDir string }`；`label` 是写进笔记标题与 `origin:` 尾注的拼法（`"qoder-cn"`/`"qoder"`）；`var qoderBrands = []qoderBrand{{KindQoderCN, "qoder-cn", "Qoder CN", ".qoder-cn", "QODERCN_CONFIG_DIR", "com.qodercn.app.stable"}, {KindQoder, "qoder", "Qoder", ".qoder", "QODER_CONFIG_DIR", "com.qoder.app.stable"}}`；`qoderBrandFor(kind)`。
   - `var qoderAppDataOverride string`（测试夹具）+ `qoderAppDataDir() string`（覆盖 → `os.UserConfigDir()`，出错返回 `""`）。
   - `type qoderData struct{ Root string; Brand qoderBrand; Projects []claudeProject; ProjectRoots map[string]string /* project.Dir → 真实路径 */; Index map[string]qoderSessionRow; Images map[string][]qoderImage /* user 行 uuid → 资源，按附加顺序 */; UserMCP map[string]rawMCPServer; UserMCPDisabled map[string]bool; ProjectMCP map[string]map[string]rawMCPServer; ProjectMCPDisabled map[string]map[string]bool; Memories []memoryEntry; UserSkills []claudePluginSkill; Plans []claudePlan; GlobalInstructionsPath string }`；`type qoderSessionRow struct{ Cwd, Title string; CreatedAt, UpdatedAt int64 /*毫秒*/; Deleted bool }`；`type qoderImage struct{ Path, MIME string /* Path 为空 = 资源文件已不在 */ }`。
   - `discoverQoder(brand qoderBrand, root string) (*qoderData, error)`，顺序固定、全部排序：
     a. `projects/<编码>/`：`<sid>.jsonl` → `claudeSession`（`scanSessionHead` 取 cwd；`discoverSubagents`），范本 workbuddy.go:191-227。
     b. 索引与图片：`readQoderIndex(brand)` 一次快照读两张表（见 c/d），库不存在/打不开/无表 → 空索引空图片，**不报错**。
     c. `SELECT session_id, COALESCE(cwd,''), COALESCE(title,''), COALESCE(created_at,0), COALESCE(updated_at,0), deleted_at FROM chat_sessions`；`deleted_at` 非空 → `Deleted`。
     d. `SELECT m.message_id, a.asset_id, COALESCE(a.mime_type,'') FROM chat_message_attachment_assets m JOIN chat_attachment_assets a ON a.asset_id = m.asset_id ORDER BY m.message_id, m.created_at, m.attachment_id` → `Images[message_id] = append(…, qoderImage{Path: <userData>/chat-attachment-assets/v1/<asset_id>.bin（存在才填；asset_id 须满足 filepath.Base(asset_id) == asset_id）, MIME})`。读完整本快照立刻 `Close()` + `cleanup()`。
     e. `ProjectRoots[project.Dir]`：索引里该目录任一会话的 `cwd` → 任一会话头部的 `cwd` → `existingDashCandidate(Encoded)`（assets.go:105）→ `""`。
     f. 用户技能：`UserSkills = userSkillsIn(root)`（Step 3 抽出的共享函数；`<root>/skills/*/SKILL.md`）。
     g. 用户 MCP：`mcpServersFromFile(<root>/settings.json, data.UserMCP, data.UserMCPDisabled)`。
     h. 项目 MCP：对索引 `cwd` ∪ 会话头部 `cwd`（`filepath.Clean` 后去重排序、目录须存在）依次读 `<cwd>/.qoder/settings.json` 再 `.qoder/settings.local.json`：**local 的同名条目整体替换 base 条目，连同它的 disabled 态**；条目 `disabled:true`，或名字出现在提供它的那份文件的 `mcp.disabledProjectMcpServers[]` → `ProjectMCPDisabled[cwd][name]=true`。两份文件用一个新的小解码 `qoderProjectSettings(path) (servers map[string]rawMCPServer, disabled map[string]bool, ok bool)`（`rawMCPServer` 内嵌 + `Disabled *bool` + `MCP *struct{ DisabledProjectMcpServers []string `json:"disabledProjectMcpServers"` } `json:"mcp"` `）。
     i. 记忆：`readQoderMemories(root, data)` → `data.Memories`，**跨全部步骤按绝对路径去重**（同一目录既是绑定镜像又是 `projects/<编码>/memory/` 时只列一次），顺序：`memory.md`、绑定镜像目录（按路径排序）、`projects/<编码>/memory/*.md`、库行：
        - `<root>/memory.md` 非空 → `{Path, Scope: "global", Label: "memory.md"}`。
        - 快照打开 `memories/db/memory.db`（`openSQLiteSnapshot(path, "qoder-memory")`，失败则跳过镜像与库行两段）：`SELECT b.scope, COALESCE(b.mirror_path,''), COALESCE(a.type,''), COALESCE(a.value,'') FROM memory_scope_binding b LEFT JOIN memory_anchor a ON a.anchor_id = b.anchor_id` → `bindings[scope]{Mirror, AnchorType, AnchorValue}`。每个非空 `Mirror`（目录存在、路径去重）下 `*.md` 非空文件 → 条目（`AnchorType=="DIR"` → `Scope:"project", ProjectRoot: AnchorValue`；否则 `Scope:"global"`；`Label` = 相对 root 的路径或绝对路径）。
        - `SELECT * FROM long_term_memory WHERE status = 'active' AND TRIM(content) <> '' ORDER BY updated_at, id`，用 `rows.Columns()` 定位列（国际版没有 `file_name`，缺则当空串）。若 `file_name != ""` 且 `bindings[row.scope].Mirror/<file_name>` 存在 → 该行已由镜像文件覆盖，**不列**；否则 → Body 条目 `{Scope（该行 scope 在 `bindings` 里：锚点 DIR → project/锚点值，否则 global；不在 `bindings` 里：形如绝对路径 → project/该路径，否则 global）, ProjectRoot, Body: "# Qoder memory: <title>\n\n<content>\n\n---\norigin: <brand.label> memory <id>\n", NoteName: firstNonEmpty(title, fallbackTitle(content, id)), NoteTime: time.Unix(updated_at, 0) /*秒*/, Label: "memory.db " + title}`。
        - `projects/<编码>/memory/*.md` → `{Path, Scope: "project", ProjectRoot: ProjectRoots[dir]（空则 global）, Label}`。
     j. `Plans = discoverPlans(root)`；`<root>/AGENTS.md` 存在且非空 → `GlobalInstructionsPath`。
   - `qoderSourceCountsAt(brand, root)`：Sessions = 非 Deleted 的主转录数（与 WorkBuddy 同口径：`workbuddy.go:155-178`）、Subagents、Memories = len(Memories)、HistoryLines = 0、MCPServers = len(UserMCP) + Σ ProjectMCP。
3. 测试 `source_test.go`：6 处 `DetectSources` 调用补两个参数；`TestDetectSourcesWithOverrides` 加 `t.Setenv("QODERCN_CONFIG_DIR", filepath.Join(dir, "missing"))` 与 `t.Setenv("QODER_CONFIG_DIR", …)`（**本机两个真实数据根都在，不屏蔽会让「恰好 N 行」的断言红**）、加 Qoder CN / Qoder 两个夹具根与「五个覆盖 → 5 行、顺序 Claude, Codex, WorkBuddy, Qoder CN, Qoder」断言；`TestDetectSourcesCountsEveryHomeAlike` 扩成五个夹具（Qoder 两行断 `session`/`memor`、不断 `input-history line`；国际版夹具无子代理则不断 `subagent transcript`），其末尾「空 home」段同样屏蔽两个环境变量。
4. 新建 `qoder_test.go`（夹具构造 `buildFixtureQoderHome(t, brand qoderBrand)`：根 = `t.TempDir()/.<brand.configDir>`，应用数据 = `t.TempDir()`，内容见下方「夹具」；`qoderRootOverrides[brand.kind] = root`、`qoderAppDataOverride = appData`，`t.Cleanup` 还原）：
   - `TestQoderRootAtPrefersOverrideAndEnv`（显式 > 覆盖 > 环境变量 > 默认；环境变量指向不存在的目录 → `""`；两个 kind 各验）。
   - `TestValidateSourceRootQoder`（含 `projects/` 通过；空目录报 `holds none of the markers of a Qoder CN install` / `… a Qoder install`）。
   - `TestSourceRootPromptQoder`（label 含 `Qoder CN home`+`QODERCN_CONFIG_DIR`、`Qoder home`+`QODER_CONFIG_DIR`；prefill = `DefaultSourceRoot`）。
   - `TestDetectSourcesListsEverySourceInPickerOrder`（五个覆盖 → 5 行、顺序、Qoder 两行的 Title）。
   - `TestDiscoverQoderReadsIndexImagesAndUserLevelConfig`（索引 4 行：标题、cwd、`sid-0003` Deleted；`Images` 只含两条消息且顺序 = `created_at`；资源文件缺失的条目 `Path==""`；`UserMCP` 3 条含 disabled；`ProjectMCP[<proj>]` 3 条、local 整体覆盖同名（含 disabled 态）、`disabledProjectMcpServers` 生效；`UserSkills` 只有 `qskill`——夹具里放一个已启用插件的技能，断言它不在；`Plans` 1 个；`AGENTS.md` 路径；`Memories` 顺序、作用域与路径去重）。再用 `KindQoder` 品牌跑一遍 `buildFixtureQoderHome(t, qoderBrands[1])`：`memory.db` 用国际版 DDL（无 `file_name`），断言库行照样列出、镜像覆盖判断不触发。
   - `TestQoderSourceCountsMatchesFixture`。

**夹具 `pkg/migrate/testdata/qoder/`**（手工按 A1 写，不复制用户真实数据；测试复制到 `t.TempDir()` 后把 `__ROOT__` 占位替换成复制后的根）：
```
projects/Users-tmp-proj/sid-0001.jsonl          # workspace-directories、runtime-config(数字时间戳)、user 文本、attachment、active-leaf、
                                                # assistant(text+thinking+tool_use Read call_a)、user tool_result(toolUseResult 为列表)、
                                                # assistant tool_use Bash call_b、user tool_result(persistedOutput.path=__ROOT__/tmp/…/call_b.output)、
                                                # system compact_boundary + user isCompactSummary、file-history-snapshot、last-prompt、
                                                # user [image(url)+text]（uuid = img-1）、user [image,image]（uuid = img-2，索引里只有 1 个资源）
projects/Users-tmp-proj/sid-0001/subagents/agent-aExplore-aaaa.jsonl + agent-aExplore-aaaa.meta.json   # meta.description "Map the repo"
projects/Users-tmp-proj/sid-0002.jsonl、sid-0003.jsonl（索引里 deleted）、memory/MEMORY.md
projects/Users-tmp-other/sid-0004.jsonl
tmp/Users-tmp-proj/tool-outputs/session-sid-0001/call_b.output   # 一段 60 行的文本，和一个 __ROOT__/outside.txt（越界，不该被内联）
memory/g.md  memory.md  AGENTS.md  skills/qskill/SKILL.md
settings.json                                   # mcpServers: stdio、sse、disabled:true 三条；enabledPlugins: {"p1@ext-mk": true}
plugins/cache/ext-mk/p1/1.0.0/skills/s1/SKILL.md  # 证明插件技能不是候选
plans/toasty-forging-babbage-Ab12Cd_E.md        # 文件名出现在 sid-0001 的一条 assistant 文本里
```
应用数据夹具（测试在 `t.TempDir()` 里建）：`<brand.appDataDir>/main.sqlite`（`sql.Open("sqlite3", path)`，只建读到的三张表、列名与 A3 一致；`chat_sessions` 4 行——`sid-0001`/`sid-0002` 的 `cwd` = 测试另建的**临时项目目录** `<proj>`，`sid-0003` `deleted_at` 非空，`sid-0009` 无转录；`chat_attachment_assets`/`chat_message_attachment_assets` 给 `img-1` 一个资源、`img-2` 两个资源但其中一个 `.bin` 不落盘、再给某条消息 2 块对 1 资源）与 `chat-attachment-assets/v1/<asset>.bin`（1×1 PNG 字节常量）；`memories/db/memory.db` 同法建 `long_term_memory`/`memory_scope_binding`/`memory_anchor` 三表（**列定义照抄 A4 的真实 DDL——CN 版与国际版各一份，测试按品牌选；不建虚表**），插：绑定 `DIR <proj>` 的行、绑定 `AGENT QODER` 的行、无绑定但 `scope` 是 `<proj>` 绝对路径的行、`scope='user'` 的行、`status='archived'` 的行、`file_name` 指向已存在镜像文件 `g.md` 的行（应被跳过）；`memory_scope_binding` 两行：AGENT → 镜像 `<root>/memory`、DIR `<proj>` → 镜像 `<root>/projects/Users-tmp-proj/memory`（与项目记忆目录同目录，用来验证路径去重）。

**Verify**：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/migrate -count=1 -run 'Qoder|Source|Detect|WorkBuddyRoot'` → ok；`gofmt -l pkg/migrate` 无输出。

### Step 3：从 WorkBuddy 侧抽出共享代码（`workbuddy.go`、`workbuddy_assets.go`，等价抽取；测试文件不改）

每一处都是「搬动 + 改名」，WorkBuddy 的对外行为（outcome 的顺序、文件名、正文、状态、Detail 文案）逐字节不变：

1. `workbuddyMemory` → `memoryEntry`，加字段 `Label, Body, NoteName string; NoteTime time.Time; Unreadable bool`（`Path` 为空 = 正文来自库行；`Unreadable` = 发现时读得到、导入时读不到的 profile）。`workbuddyMemoryLabel(data, entry)` → `memoryEntryLabel(root string, entry memoryEntry)`；`workbuddyMemoryNoteName(path, name, now)` → `memoryNoteName(at time.Time, name string)`（WorkBuddy 调用处传文件 mtime，`os.Stat` 失败时回退 `opts.now()`）。
2. `importWorkBuddyMemories` → 把 `:157-237` 的循环体抽成 `importMemoryEntries(ctx, root string, entries []memoryEntry, origin string, opts *Options, progress func(Progress)) ([]MemoryOutcome, error)`，每条：`progress.Detail = entry.Label`（Body 条目没有文件名，不能再用 `filepath.Base(entry.Path)`）→ `Unreadable` → 存在性检查 → dry-run → 写：`NoteName != ""` 走今天的 profile 分支（文件名 = `memoryNoteName(entry.NoteTime, entry.NoteName)`、正文 = `entry.Body`、`AddAdHocNote`），否则 `importMemoryNote(backend, scope, entry.Path, origin, opts.now())`。`importWorkBuddyMemories` 变成「把 `data.Memories` 映射成 `memoryEntry`（profile 条目在这里读文件组 Body；读失败置 `Unreadable`，结果与今天一样是同名 `Skipped`）→ `importMemoryEntries(ctx, data.Root, entries, "workbuddy", opts, progress)`」。
3. `workbuddyUnits` 的 `:71-93`（OnlyProject 过滤 + 孤儿父修正 + 排序）→ `scopeUnitsToProject(units []sessionUnit, opts *Options) []sessionUnit`；`workbuddyUnits` 末行改为 `return scopeUnitsToProject(units, opts)`。
4. `workbuddyPlanOwner` → `planOwner`；`importWorkBuddyPlans` 的 `:321-351`（workspace 为空的拒绝、逐计划读写、归属/未归属两条写路径、` (no conversation mentioned this plan)` 细节）→ `copyPlanFiles(plans []claudePlan, owners map[string]planOwner, opts *Options, progress func(Progress)) []PlanOutcome`；`importWorkBuddyPlans` = `copyPlanFiles(data.Plans, workbuddyPlanOwners(data), opts, progress)`；`workbuddyPlanMentions` → `transcriptPlanMentions`。
5. `importWorkBuddyUserMCP`：`:435-453` 候选构造保留在 WorkBuddy 侧，候选类型抽成 `type mcpCandidate struct{ name string; server rawMCPServer; disabled bool }`（插件条目**仅当 `installPath != ""`** 时用 `expandWorkBuddyPluginRoot` 先展开完，与今天 `:480` 的条件相同），`:454-519` → `appendUserMCP(candidates []mcpCandidate, opts *Options) ([]MCPOutcome, []string, error)`。
6. `importWorkBuddyProjectMCP` → `importProjectMCPServers(serversByPath map[string]map[string]rawMCPServer, disabledByPath map[string]map[string]bool, opts *Options, progress func(Progress)) ([]MCPOutcome, []ProjectWrite)`（`assets.go:629` 已有 Claude 的 `importProjectMCP`，不能重名）；`workbuddyProjectEntriesPresent` → `projectEntriesPresent`；`RunWorkBuddy` 的调用点（plan.go:682）改一行。
7. `workbuddyMCPServersInto` → `mcpServersFromFile`；`discoverWorkBuddySkillsAndPlugins` 开头的用户技能循环 → `userSkillsIn(root string) []claudePluginSkill`。

**Verify**：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/migrate -count=1` → ok；`-run 'WorkBuddy' -v | grep -c '^--- PASS'` = 22、SKIP 0；`git diff --stat -- pkg/migrate/workbuddy_test.go pkg/migrate/workbuddy_assets_test.go pkg/migrate/workbuddy_parse_test.go` **无输出**；`gofmt -l pkg/migrate` 无输出。

### Step 4：Qoder 的 units、解析入口与资产写入（新建 `qoder_assets.go` + `qoder_assets_test.go`）

1. `qoderUnits(data *qoderData, opts *Options) []sessionUnit`：范本 `workbuddyUnits`（:27-69）——`row := data.Index[sid]`，`Deleted` 的不是候选；父：`TargetID: claudeSessionTarget(sid)`、`Title: row.Title`、`Cwd: firstNonEmptyStr(row.Cwd, session.Cwd, data.ProjectRoots[project.Dir])`、`FirstSeen/LastSeen = row.CreatedAt/1000, row.UpdatedAt/1000`；子：`Title, _ = subagentMeta(sub)`（`.meta.json` 的 description，范本 `claudeUnits` sessions.go:421-436）、`Cwd` 继承父；结尾 `scopeUnitsToProject`。
2. `qoderParser(data *qoderData) sessionParser`：返回闭包 `func(ctx, path, sessionID, onBadLine) { return parseTranscript(ctx, path, sessionID, onBadLine, sourceDialect{images: qoderImageResolver(data.Images), spillRoot: data.Root}) }`。`qoderImageResolver(images)`：`assets := images[uuid]; if total != len(assets) { return "", "" }`（**一条消息的图片块数与资源数不等就整条不嵌**，宁缺勿错）；`assets[index].Path == ""` → 空。
3. `importQoderMemories(ctx, data, opts, progress)` = `importMemoryEntries(ctx, data.Root, data.Memories, data.Brand.label, opts, progress)`；`importQoderGlobalInstructions(data, opts)` 照抄 `importWorkBuddyGlobalInstructions`（:244-270），`globalInstructionsNote(data.Brand.label, "AGENTS.md", data.Root, …)`（产出 `# qoder-cn global instructions` 与 `…-qoder-cn-global-instructions.md`）。
4. `importQoderSkills(data, opts, progress)` = `importSkillsFrom(data.UserSkills, opts, progress, nil)`。
5. `importQoderPlans(data, opts, progress)` = `copyPlanFiles(data.Plans, qoderPlanOwners(data), opts, progress)`；`qoderPlanOwners` 照 `workbuddyPlanOwners`（:356-384）但读 `qoderData`（`Index[...].Deleted` 跳过、`cwd := firstNonEmptyStr(row.Cwd, session.Cwd, data.ProjectRoots[project.Dir])`、`transcriptPlanMentions`）。
6. `importQoderUserMCP(data, opts)`：候选 = `data.UserMCP` 按名排序（`disabled = data.UserMCPDisabled[name]`）→ `appendUserMCP`；`importQoderProjectMCP(data, opts, progress)` = `importProjectMCPServers(data.ProjectMCP, data.ProjectMCPDisabled, opts, progress)`。
7. 测试 `qoder_assets_test.go`（`buildFixtureQoderHome(t, qoderBrands[0])`；目标库 `state.OpenStateForTest(ctx, <tmp>/state.db)`，`Options{Home, AgentWorkspace, ConfigPath, DB, InputHistoryPath, Now}` 固定时钟，范本 `codex_test.go:86 options(t, dryRun)`）：
   - `TestQoderUnitsParentsFirstDeletedExcludedAndScoped`（父先子后；`TargetID` 形状 `cli-<sid>` / `cli-<sid>-agent-aExplore-aaaa`；子 `Title=="Map the repo"`；父 `Title=="<索引标题>"`；`sid-0003` 不在；`OnlyProject` 只剩 `<proj>` 的且无悬空 `ParentID`）。
   - `TestParseQoderTranscriptMapsRowsAndEmbedsWhatTheIndexResolves`（角色计数；`runtime-config`/`active-leaf`/`attachment`/`file-history-snapshot`/`last-prompt` 零行；`onBadLine` 被调的次数 = 文件里数字时间戳行数（钉住「走坏行路径」这一事实）；列表形 `toolUseResult` 的结果行存在且正文 = 块正文；`call_b` 的 tool 行 `Content` = `call_b.output` 全文；`outside.txt` 越界路径不被内联（该行正文仍是块正文）；恰 1 条 `IsBoundary`、`ReplacementHistory[0]` 含 `state.CompactSummaryPrefix`；`img-1` 行的 `PartsJSON` 含 image part 且 base64 解码 = PNG 字节；`img-2` 行不含 image part 但文本仍在；子代理文件首行 user、`parsedSession.SessionID` 等于传入参数）。
   - `TestQoderWithoutIndexFallsBackToTranscriptTitlesAndDropsImages`（`qoderAppDataOverride` 指向空目录：`Index`/`Images` 为空、`qoderUnits` 一个不少、`sid-0003` 也在、父 `Title==""` 由解析兜底成首条用户消息、`img-1` 不嵌图；再把 `main.sqlite` 写成乱字节：同样回落、不报错）。
   - `TestImportQoderMemoriesWritesGlobalProjectAndRowNotes`（dry-run 零写；真跑后 global 根 `extensions/ad_hoc/notes/` 多出 5 个：`memory.md`、镜像文件 `g.md`、AGENTS.md 注、绑定 AGENT 的库行注、scope `user` 的库行注；`<proj>` 项目根多出 3 个：`MEMORY.md`（既是 DIR 绑定的镜像文件又是项目记忆文件，只列一次）、绑定 DIR 的库行注、绝对路径作用域的库行注；归档行与被镜像文件覆盖的行**不出现**在 outcome 里；库行注尾注含 `origin: qoder-cn memory`，换 `KindQoder` 品牌时是 `origin: qoder memory`；`memories/db/memory.db` 缺表时只剩文件条目、不报错；再跑一次全部 skipped）。
   - `TestImportQoderSkillsCopiesOnlyUserSkills`（`<Home>/skills/` 出现 `qskill`，没有 `s1`；outcome 里没有 `s1`/`p1`）。
   - `TestImportQoderPlansAttributeByTranscriptMention`（计划落在 `state.PlanDir(<proj>, workspace)` 下、`SessionID=="cli-sid-0001"`——夹具里是 sid-0001 的一条 assistant 文本提到文件名；再调一次全部 `up-to-date`、`SessionID` 不变、计划目录文件总数不变）。
   - `TestImportQoderMCPWritesUserAndProjectEntries`（dry-run 零写；真跑后 `agents` 段 3 条：stdio、sse（`Transport=="sse"`）、disabled 条目 `Enabled!=nil && !*Enabled`；`<proj>/.forebrain/mcp_servers.yaml` 含 local 整体覆盖后的条目；`report.Projects` 恰 1 项）。

**Verify**：包测试 ok；`-run 'Qoder' -v | grep -E '^(--- PASS|--- SKIP|--- FAIL)'` → PASS = 13、SKIP 0、FAIL 0；`gofmt -l pkg/migrate` 无输出。

### Step 5：编排、分派、进度、端到端（`plan.go`、`progress.go`、`doc.go`、快照）

1. `progress.go`：`qoderStageOrder(opts)` = `enabledStages(opts, []string{"sessions","memories","consolidating","skills","plans","mcp"})`。
2. `plan.go`：`RunSource`/`PlanSource` 加 `case KindQoderCN, KindQoder: return RunQoder(ctx, Kind(strings.ToLower(strings.TrimSpace(source))), opts, progress)` / `PlanQoder(ctx, <同上 kind>, opts, progress)`——**品牌取自分派用的规范化 Kind，不取 `opts.Source`**（范本 `TestRunSourceDispatchesWorkBuddy` plan_test.go:360-379 的 `opts` 根本不设 Source）。`PlanQoder(ctx, kind Kind, opts, progress)` 同 `PlanWorkBuddy`（:203-211）的 DryRun 包装；`RunQoder(ctx, kind Kind, opts, progress)`：`validate` → `brand := qoderBrandFor(kind)`（不在表内 → `fmt.Errorf("unknown migration source %q", kind)`）→ `root := qoderRootAt(kind, opts.SourceRoot)`，空则 `fmt.Errorf("%s's data directory (~/.%s or $%s) was not found", brand.display, brand.configDir, brand.configDirEnv)` → `withPercentProgress(progress, qoderStageOrder(opts))` → `discoverQoder(brand, root)` → `report := &Report{Source: kind, SourceRoot: root, DryRun: opts.DryRun}` → `SkippedCategories` 类别表同 stage order → sessions：`importUnits(ctx, qoderUnits(data, opts), qoderParser(data), opts, progress, newUnitLedger(ctx, opts, string(kind)))`（不用 `importUnitsCapture`：计划归属不依赖解析结果）→ memories（`importQoderMemories` + `GlobalInstructionsPath != ""` 时的 `importQoderGlobalInstructions` + 整合门槛，照 :648-668）→ skills → plans → mcp（`importQoderUserMCP` + `importQoderProjectMCP`）→ `reportOrphanedMigratedSessions`。不追加任何关于未导入类别的 notice。
3. `writeImportNotes`：`:326` 的条件改为 `if source == KindWorkBuddy || source == KindQoderCN || source == KindQoder { what = "MCP servers" }`。
4. `doc.go`：三处「three」改成四个产品（Claude Code、Codex、WorkBuddy、Qoder 的两个版本），文件清单加 `qoder.go`、`qoder_assets.go` 两行。
5. 架构快照：跑「架构门禁」；`TestSQLiteStatementsUnchanged` 会因新增字面量变红 → `go run ./scripts/sqlite-sql-snapshot -out pkg/architecture/testdata/sqlite_sql_snapshot.json` 后重跑必须 ok。**快照 diff 恰好多五条**：四条外来 SQLite 读（`chat_sessions`、附件 JOIN、绑定 JOIN、`long_term_memory`，可移植拼写）+ `migratedPlaceholderWithdrawSQL` 的 SQLite 臂；多出别的 = STOP。不许往 `dialect_coverage.go` 的 allowlist 加条目。
6. 端到端测试（`qoder_assets_test.go` 续）：
   - `TestRunSourceDispatchesQoder`（`RunSource/PlanSource` 对 `"qodercn"`、`"qoder"`、`" Qoder "` 不再返回 unknown source，`report.Source` 各等于对应 Kind；同一夹具根换品牌时用各自的 `buildFixtureQoderHome`）。
   - `TestRunQoderImportsEverythingAndIsIdempotent`（范本 `TestRunWorkBuddyImportsEverythingAndIsIdempotent`）：dry-run 零写；真跑：`fb_sessions` 里 `origin='migrated'` 行数 = units 数、子行 `parent_session_id` = 父 id、所有行 `project_id` 非空、`fb_messages` 行数 = `report.MessageRows`、`fb_migration_units` 有 `source='qodercn'` 的行；再跑全部 `StatusSkipped` 且 `Reason==reasonUnchangedSinceLastRun`、`MessageRows==0`、计划全部 `up-to-date`；给 `sid-0002.jsonl` 追加一行 user message 并 `os.Chtimes` 后再跑：该会话 `StatusUpdated`、`Messages==1`，其余仍 fast-path。`KindQoder` 品牌用其自己的夹具跑一遍（`fb_migration_units.source='qoder'`）。
   - `TestRunQoderReportMentionsOnlyImported`（`report.Text()` 与 `plan.Text()` 不含 `Input history`、`Language servers`、`plugin`、`s1`、`p1`、`docx`；`report.Notices` 只允许 `written MCP entries take effect for new sessions only`）。
   - `TestRunQoderProjectFilesNoteOmitsPermissionRules`（照范本 `workbuddy_assets_test.go:755-780` 分两句：`plan.Text()` 含 `Qoder CN's MCP servers would be copied into a .forebrain folder`、`report.Text()` 含 `Qoder CN's MCP servers are copied into a .forebrain folder`，两者都不含 `permission rules`；`plan_test.go` 既有黄金断言仍绿）。
   - `TestRunQoderConsolidatesOnlyWhenNotesWritten`（首跑 `Consolidate` 被调 1 次；清空夹具记忆后重跑 → `not run — no new notes`）。

**Verify**：包测试 + 架构门禁 → ok；`git diff -- pkg/architecture/testdata/sqlite_sql_snapshot.json | grep -c '^+  "'` = 5；`-run 'Qoder' -v` PASS = 18、SKIP 0；`git status --porcelain pkg/architecture/testdata/graph.json` 无输出；`gofmt -l pkg/migrate` 无输出。

### Step 6：暴露给 picker、TUI 文案、文档

1. `pkg/tui/commands.go:3294` → `migrate.DetectSources("", "", "", "", "")`；`:3297` 文案改为 `"No migratable agent found: none of Claude Code (~/.claude), Codex (~/.codex), WorkBuddy (~/.workbuddy), Qoder CN (~/.qoder-cn) or Qoder (~/.qoder) is installed on this machine."`。
2. `pkg/tui/commands_test.go:5809`：测试改名为 `TestMigrateNoSourcesMessageNamesEverySource`（注释里的 "All three" 同步），`want` 列表加 `Qoder CN (~/.qoder-cn)`、`Qoder (~/.qoder)`；`t.Setenv` 加 `QODERCN_CONFIG_DIR`、`QODER_CONFIG_DIR` 置空（HOME 为空已让默认根解析落空，置空是双保险）。
3. 文档：`README.md:57` → "imports your Claude Code, Codex, WorkBuddy, Qoder CN or Qoder history"；`:115` → "Coming from Claude Code, Codex, WorkBuddy or Qoder? Run `/migrate`."；`FOREBRAIN.md:158` 首句改为 "imports Claude Code's, Codex's, WorkBuddy's or Qoder's (the CN and the international edition) on-disk history"，段末加一句差异：Qoder 的转录是 Claude Code 行格式（`pkg/migrate/qoder.go` 文件头有格式说明），会话标题与聊天图片来自桌面应用的 `main.sqlite`（读不到就回落），用户级 MCP 读 `~/.qoder-cn/settings.json`、项目级读 `<cwd>/.qoder/settings*.json`，记忆来自 `memory.md`、镜像目录、`projects/<编码>/memory/` 与 `memories/db/memory.db`；不导插件、输入历史与语言服务器；报告只列已导入内容。

**Verify**：`… ./pkg/migrate -count=1 -run 'Detect|Source'` → ok；`… ./pkg/tui -count=1 -v -run 'Migrate' | grep -c '^--- PASS'` → ≥ 1；`grep -n "neither Claude Code" pkg/` 无输出；`grep -n "Qoder" README.md FOREBRAIN.md pkg/migrate/doc.go` 各 ≥ 1。

### Step 7：全量门禁

**Verify**：Commands 表全部行（gofmt、vet、包测试、Qoder 计数 ≥ 18、WorkBuddy 守卫 = 22、架构门禁、TUI 子集、构建、图谱）→ 全部期望结果；`git diff --stat a34af9d6 -- pkg cmd README.md FOREBRAIN.md` 的文件集 ⊆ Scope 的 In scope 列表。

### Step 8：真机验收（本机两个真实来源，只读；forebrain 侧用隔离 home）

**硬前置**：`pgrep -fl "Qoder CN"` 必须为空——Qoder 在运行时自己会写 `main.sqlite-wal`、`memory.db-shm`、日志与状态文件，零写入检查无法区分；**先请 owner 退出 Qoder CN，owner 不退就停下汇报**（不要自己 kill 它）。然后 `touch /tmp/fb-514-start`；记录 `ls ~/.qoder-cn | wc -l`、`ls ~/.qoder | wc -l`。验收后：

```bash
find ~/.qoder-cn ~/.qoder "$HOME/Library/Application Support/com.qodercn.app.stable" \
     "$HOME/Library/Application Support/com.qoder.app.stable" -newer /tmp/fb-514-start \
     -not -path '*/logs/*' -not -name '.qoder-app-status.json' -not -name 'state.json' \
     -not -name 'umid-cache.json' -not -name '.last-cleanup' -not -path '*/shell-snapshots/*' \
     -not -path '*/tmp/*' -not -name '*.sqlite*' -not -name 'memory.db*' | wc -l     # 期望 0
```

1. 读 `.forebrain/skills/run-forebrain/SKILL.md`，用 **worktree 里**的 `driver.sh`：`export FOREBRAIN_RUN_WORK="$TMPDIR/fb-514-run"; D=.forebrain/skills/run-forebrain/driver.sh; $D build && $D start reply`（隔离 home，provider 应答但不影响 `/migrate`）。
2. `/migrate`（`$D submit '/migrate'` 后 `$D screen`）→ picker 五行，其中：
   - `Qoder CN` 行描述 = `18 sessions 16 subagent transcripts`（独立核对：`ls ~/.qoder-cn/projects/*/*.jsonl | wc -l` = 18、`ls ~/.qoder-cn/projects/*/*/subagents/*.jsonl | wc -l` = 16；本机 0 记忆 0 MCP 所以没有那两段）；
   - `Qoder` 行描述 = `24 sessions`（`ls ~/.qoder/projects/*/*.jsonl | wc -l` = 24）。
3. 选 **Qoder CN** → 目录留空 → `All projects` → 预览帧：`From Qoder CN (/Users/doudou/.qoder-cn)`、`  Conversations: 18, plus 16 subagent transcripts <N> messages`、`  Memories: 0 Skills: 0 Plans: 0`、`  MCP servers: 0 global 0 in projects`、`  Database: grows by about …`、**没有** `Input history` 行、**没有** `Language servers` 行 → Enter。
4. 报告帧（`$D screen`）：`Migrated from Qoder CN (/Users/doudou/.qoder-cn)`、`  Conversations: 34 imported 0 already here 0 failed 0 belong to another agent`、`  Messages: <N>`（与预览同一个 N）、`  Memory consolidation: not run — no new notes`、没有 Memories/Skills/Plans/MCP 段；「Imported conversations — /resume lists them」里 18 个父会话的标题是索引 `title`（行形状 `<标题> <消息数> messages cli-<sid>`，如 `你好 3 messages cli-7165293e-86a8-498b-a706-9002697b23a4`、`修复主代理提前结束导致的子代理视图异常 <N> messages cli-071ca019-51e5-4848-9a71-b9b908e9946a`），子行形如 `    ↳ Audit diff security <N> messages cli-1614a4de-2557-4a50-aa0e-e748c37db01a-agent-ageneral-purpose-3f93bc8d2c72f4bd`。
5. 库核对（`$D db "…"`，库 = `<FOREBRAIN_RUN_WORK>/home/state/forebrain.state.sqlite`）：
   - `select count(*) from fb_sessions where origin='migrated'` = 34；`… and project_id is null` = 0；`select count(*) from fb_migration_units where source='qodercn'` = 34；
   - `select count(*) from fb_messages m join fb_sessions s on s.id=m.session_id where s.origin='migrated' and m.role='tool'` = **3,593**（= 真实转录的 `tool_result` 块总数，独立脚本计数）；`m.role='reasoning'` 的行数 = 独立脚本数的「非空 thinking 块」数；`m.role='system'`（边界行）= **23**；
   - §A1 的 7 个列表形结果的 `tool_use_id`（`cd ~/.qoder-cn/projects && grep -h '"toolUseResult":\[' ./*/*.jsonl | python3 -c '…打印 tool_result.tool_use_id'`）每个都有 `role='tool'` 行，且 `content` 不等于 `migratedCancelledNote`；
   - 溢出内联：会话 `14e591ef-b795-4dfb-b79a-07dc33c12a45` 里 `persistedOutput.path` 以 `bcs6sy5j8.output` 结尾的那次 Bash 调用：`select length(content) from fb_messages where tool_step_id='<该 callId>'` = **78024**（= `wc -c` 该文件）；CN 全部 20 个溢出文件各自对应一条 tool 行且长度相等；
   - 图片：用 python 读 `fb_messages`（存 parts 的列名是 `parts`；`message_id` = 转录 uuid）——含 image part 的行 = **7**，image part 总数 = **13**，每个 part 的 base64 解码后与 `~/Library/Application Support/com.qodercn.app.stable/chat-attachment-assets/v1/<asset_id>.bin` 逐字节相等（按 A3 的映射表）；
   - 抽查 `cli-7165293e-…`：有 `model='mmodel_latest'` 的 assistant 行；`cli-071ca019-…` 有 `role='system'` 且 `parts` 含 `"trigger":"auto"` 的边界行。
6. `/resume` 面板能看到导入会话并进入其一（标题是索引标题）；`/exit`。
7. 再跑一次 `/migrate` → Qoder CN：报告 `Conversations: 0 imported … 34 already here`，`Memory consolidation: not run — no new notes`。
8. `/migrate` → **Qoder** → 目录留空 → All projects → 预览 `Conversations: 24`（后面仍跟着 `plus 0 subagent transcripts` 这一段——`Plan.Text` 无条件打印它，执行时实测如此，不改）→ 报告 `Migrated from Qoder (/Users/doudou/.qoder)`、`Conversations: 24 imported`；库核对：`fb_migration_units where source='qoder'` = 24；国际版 136 条非对象 `toolUseResult` 的结果行（同上脚本，模式 `"toolUseResult":\[\|"toolUseResult":"`）全部有 `role='tool'` 行；图片 = **16 行 / 22 块**全嵌（用同一 python 脚本按 `com.qoder.app.stable` 的索引核对）。
9. **零真实数据的类别用夹具根验**（在 `$TMPDIR/fb-514-fixture/` 造一个只有资产、没有转录的 Qoder CN 数据根，不动任何真实目录）：
   - `settings.json`：`mcpServers` 两条，一条 stdio（`command: /bin/echo`），一条 `disabled:true`，名字不同。
   - `skills/qskill/SKILL.md`（frontmatter `name: qskill`）、`AGENTS.md`、`memory.md`、`memory/note.md`、`plans/draft-plan-Ab12Cd_E.md`（未被任何转录提到）。
   - `memories/db/memory.db`：**先把真实库复制到临时目录再取 DDL**（`sqlite3` 默认读写打开，直接对真实库跑 `.schema` 会在 `~/.qoder-cn/memories/db/` 留下 `memory.db-shm`/`-wal`——执行时就是这样留下了两个伴生文件，属本计划配方的缺陷）：`mkdir -p memories/db && cp ~/.qoder-cn/memories/db/memory.db /tmp/fb-514-memory-copy.db && { sqlite3 /tmp/fb-514-memory-copy.db ".schema long_term_memory" ".schema memory_scope_binding" ".schema memory_anchor"; rm -f /tmp/fb-514-memory-copy.db*; cat <<'SQL'
INSERT INTO memory_anchor(anchor_id,type,value,created_at,updated_at) VALUES('a1','AGENT','QODER',1796900000,1796900000);
INSERT INTO memory_scope_binding(agent_id,anchor_id,scope,mirror_path,read_enabled,write_enabled,created_at,updated_at) VALUES('QODER','a1','scope-agent','$PWD/memory',1,1,1796900000,1796900000);
INSERT INTO long_term_memory(id,created_at,updated_at,title,content,scope,status) VALUES('m1',1796900000,1796900001,'Agent memory','Remembered for the fixture.','scope-agent','active');
INSERT INTO long_term_memory(id,created_at,updated_at,title,content,scope,status) VALUES('m2',1796900000,1796900002,'User memory','Also remembered.','user','active');
SQL
} | sqlite3 memories/db/memory.db`——只建这三张表（真实 DDL），**不复制真实库文件**；绑定 AGENT 那行必须 `file_name=''`（默认），否则被镜像文件覆盖不列。（在执行器的 shell 里先把 `$PWD` 换成夹具根的绝对路径再执行。）
   - `/migrate` → Qoder CN → 目录提示里**输入这个夹具根** → picker 之后该行计数形如 `4 memories 2 MCP servers`（picker 只数记忆条目、不含 AGENTS.md 指令注，也不数技能——执行时实测是 4 不是 5）→ 预览 `Memories: 5 Skills: 1 Plans: 1`、`MCP servers: 2 global 0 in projects` → 报告：`Memories: 5 written`（memory.md、memory/note.md、AGENTS.md、绑定 AGENT 的库行、scope `user` 的库行）、`Skills: 1 installed`、`MCP servers: 2 written`（disabled 那条 Detail 带 `(disabled at the source)`）、`Plans: 1 installed`（Detail 带 `(no conversation mentioned this plan)`）、`Conversations: 0 imported`；`grep -rl 'origin: qoder-cn memory' "$FOREBRAIN_RUN_WORK" --include='*.md' | wc -l` = 4（memory.md、note.md 与两条库行注；AGENTS.md 注不带这个尾注）。索引缺失时的标题回落由 Step 4 的无索引单测证明；项目级 MCP 只由 Step 4 的单测证明（不在真实仓库里造 `.qoder/`）。
10. 记录：picker / 预览 / 报告三帧文本、第 5/8/9 步 SQL 与脚本输出、`find -newer` 的 0，写进执行报告。`$D stop`。

**Verify**：第 2–10 步逐条成立；两个来源目录与应用数据目录零写入（排除集合外）。

## Test plan

- 新测试文件：`pkg/migrate/qoder_test.go`（6 条）、`pkg/migrate/qoder_assets_test.go`（12 条）；扩展 `parse_test.go`（1 条回归）、`sessions_test.go`（1 条增量守卫）、`source_test.go`（6 处调用点 + 屏蔽 + 两个夹具根）、`pkg/tui/commands_test.go`（改名 + 两个名字）。Qoder 侧新测试名统一含 `Qoder`（`-run 'Qoder'` 全命中，= 18）。
- 结构范本：`codex_test.go`（夹具 + 幂等/增量/父子绑定）、`workbuddy_assets_test.go`（units/记忆/技能/计划/MCP）、`parse_test.go`（行类型映射/边界）、`source_test.go`（覆盖与环境变量屏蔽）。
- 覆盖：正常路径、子代理父子绑定与标题、增量（未变 → fast path；增长 → 追加；占位行让位）、dry-run 零写、索引删除态排除、索引缺失/损坏回落、压缩边界、列表/字符串形 `toolUseResult`（三来源共用解码器）、溢出输出内联与越界拒绝、图片映射（相等才嵌、缺文件不嵌、块多不嵌）、记忆四种来源与库行多种作用域、两版 `long_term_memory` 列差异、路径去重、技能只导用户级、计划归属与重跑幂等、用户级/项目级 MCP 与禁用态、报告只列已导入、项目文件导语不含权限规则、整合门槛、两个品牌。
- 验证命令：Commands 表「包测试」「Qoder 计数」「WorkBuddy 守卫」「TUI 子集」「架构门禁」。

## Done criteria

- [ ] `gofmt -l cmd pkg third_party plugins` 无输出
- [ ] `CGO_ENABLED=1 go vet -tags fts5 ./pkg/migrate ./pkg/tui`（带 PKG_CONFIG_PATH）exit 0
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/migrate -count=1` ok；`-run 'Qoder' -v | grep -E '^(--- PASS|--- SKIP|--- FAIL)'` PASS ≥ 18、SKIP 0、FAIL 0；`-run 'WorkBuddy' -v | grep -c '^--- PASS'` = 22
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` ok；`git status --porcelain pkg/architecture/testdata/graph.json` 无输出；`git diff -- pkg/architecture/testdata/sqlite_sql_snapshot.json | grep -c '^+  "'` = 5（四条外来 SQLite 读 + 一条占位行 UPDATE）
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -v -run 'Migrate' | grep -c '^--- PASS'` ≥ 1
- [ ] `grep -rn "neither Claude Code" pkg/` 无输出；`grep -n "Qoder" README.md FOREBRAIN.md pkg/migrate/doc.go` 各 ≥ 1
- [ ] `git diff --stat -- pkg/migrate/workbuddy_test.go pkg/migrate/workbuddy_assets_test.go pkg/migrate/workbuddy_parse_test.go` 无输出（WorkBuddy 测试一字未改）
- [ ] `git status --porcelain` 中改动文件集 ⊆ In scope 列表；零 commit（worktree 分支上 `git log a34af9d6..HEAD` 为空）
- [ ] Step 8 真机验收十条成立并附证据（三帧文本、SQL/脚本输出、`find -newer` = 0）；两个来源目录与应用数据目录零写入
- [ ] `plans/README.md` 状态行已更新（评审方未接管索引时）

## STOP conditions

- Drift check 发现 `pkg/migrate/*.go`、`pkg/tui/commands.go`、`README.md`、`FOREBRAIN.md` 与 §B 摘录内容不一致。
- Step 0 基线门禁本身是红的（先排除原生依赖缺失这一假红）。
- 真机转录的行格式与 §A 不符且承载对话内容——例如 `user`/`assistant`/`system` 行出现数字时间戳或 §A 之外的 `type`：停下并报告样本行（截断 400 字符）。`active-leaf`/`runtime-config` 走坏行路径不是 STOP，是已记录的事实。
- `openSQLiteSnapshot` 打不开 `main.sqlite` / `memory.db` 的副本：重试一次；仍失败则报告 `sqlite3` 的错误原文（本人 2026-12-14 在两个库上都打开成功过）。
- Step 3 的等价抽取让任何一条 WorkBuddy 或 Claude 测试变红且不是由改名笔误引起（那说明抽取改变了行为，不是测试要改）。
- `TestSQLiteStatementsUnchanged` 刷新快照后仍红，或刷新带出了 Step 5.5 所列五条以外的变化。
- Step 8 前置：owner 不退出 Qoder CN。
- 需要 `pkg/state` schema 变更、改 web/VS Code 面、导入插件/LSP/输入历史（owner 裁决不做），或改 Claude/Codex 行为（§C-5 的解码修复与占位行守卫除外）。
- 任一 Verify 两次合理修正后仍失败。
- **不是 STOP**：本机 Qoder 两版都是 0 记忆 / 0 用户 MCP / 0 用户技能 / 0 计划（这些类别以 Step 4 的夹具测试与 Step 8 第 9 条的夹具根为准，报告里写明「真机 0 候选」）。

## Maintenance notes

- **格式漂移**：Qoder 每次升级可能改行格式；`transcriptParser` 对未知 `type` 静默跳过，所以漂移的表现是「对话行数变少」而非报错。复核命令：`python3` 统计 `projects/*/*.jsonl` 的 `type` 分布，与 `qoder.go` 文件头的表比对；数字时间戳若蔓延到 `user`/`assistant` 行，那些行会被当坏行丢掉——那时把 `claudeRecord.Timestamp` 改成同时接受数字（毫秒）即可，本期按「不给不可能的情形写防御代码」不做。
- **解码修复的后果面**：修复只影响**今后**的解析；修复前已导入的 Claude 会话里，191 行对应的调用今天是占位行。它们不会被回填（本期不做一次性回填）；只有该会话再次增长触发增量追加时，Step 1.7 的守卫才让占位行让位。想立刻修正那些会话，另立一个回填计划（按会话重解析、比对 `tool_step_id`、把被真实结果取代的占位行标 `withdrawn`）。
- **图片顺序**：一条消息内第 i 个图片块 ↔ 第 i 个资源（按 `created_at, attachment_id` 排序）是按 A3 的逐条相等推断的映射，没有 id 级证据；所以定了「块数 ≠ 资源数整条不嵌」。若将来证明顺序不可靠，把 `qoderImageResolver` 改成只嵌单图消息。
- **体量**：本机最大的图片 904 KB 的 PNG 以 base64 内联进 `fb_messages.parts`（WorkBuddy 同款做法，424 记过同样的取舍）；最大的溢出输出国际版 1,064,887 字节、CN 367,213 字节，内联进 `content` + `parts`。plan 490 落地时内联图片会一并变成 `file_reference`。
- **索引位置**：`<appData>/<dataDirectoryName>/main.sqlite` 的目录名来自各版 `product.json` 的 `dataDirectoryName` + 渠道 `stable`；canary/dev 渠道是 `<appId>.canary` / `.dev…`，本计划不认。Windows 用户搬迁过数据目录（`location.v1.json`）后索引找不到 → 标题/图片回落，会话照常导入。国际版的 `QODER_CONFIG_DIR` 作为输入变量是对称推断（国际版 runtime 已不在盘上），验证过的是：该变量在 CN 构建里由 Electron 注入给 agent 子进程。
- **`memory.db` 时间戳**：按同库其余表与 DDL 注释按秒处理（`time.Unix`）；两版本机 `long_term_memory` 都是 0 行，拿到第一条真实记忆时复核一次 `updated_at` 的量级（10 位 = 秒）。
- **`session_kind`**：索引里 `sideChat`/`automationExecution` 的会话若在盘上有转录，今天照常导入（与无索引行时一致）；需要区别对待时在 `qoderUnits` 的 `Deleted` 判断旁加条件。
- **评审重点**：① `parse.go` 三处改动在零值 `sourceDialect` 下对 Claude 逐字节无影响，唯一的 Claude 行为变化是 §C-5（`parse_test.go` 新回归测试先红后绿）与增量守卫（`sessions_test.go`）；② Step 3 的八处抽取/改名没有改变 WorkBuddy 的 outcome（22 条测试 + 测试文件零改动是尺子）；③ `spilledUnder` 的目录约束与 `qoderImageResolver` 的「相等才嵌」；④ `writeImportNotes`、`Plan.Text`、`Report.Text`、`report.Notices` 没有从别处带入插件/LSP/输入历史/`~/.agents/skills` 的字样。
- **后续可立（本期刻意不做）**：修复前已导入会话的占位行一次性回填；`QODERCN_CONFIG_DIR_NAME`/`QODERCN_CLI_HOME` 两个根覆盖；canary 渠道目录；Windows 搬迁目录；`short_term_memory`（会话摘要）导入；Forge 角色文件；`location.v1.json`。

## Implementation Status

- **Verdict**：**APPROVE**（2026-12-15，评审方本人复跑全部 done 判据；一轮修订）。
- **Worktree**：曾在 `.worktrees/exec-514-qoder-migrate`，分支 `exec-514-qoder-migrate`，基线 dev `a34af9d6`；执行器 = `alibaba/deepseek-v4.1-flash-1017`（owner 指定），执行期间零 commit。**2026-12-15 owner 令「合并回主树dev分支，删除worktree和同名分支」→ 已落地 dev `933c3afa`，worktree 与分支已删除，未 push。**
- **执行器提交**：无（计划约定不提交）。评审方按 owner 指令在分支上提交 `933c3afa`（`feat(migrate): import Qoder CN and Qoder history`，35 文件，+3421/−143，DCO 签名），主检出 `git merge --ff-only` 进 dev。
- **合并后门禁（主检出 dev `933c3afa`，评审方实跑）**：`gofmt -l cmd pkg third_party plugins` 无输出；`go vet -tags fts5 ./pkg/migrate` exit 0；`./pkg/migrate` ok；`-run 'Qoder'` 18 PASS、`-run 'WorkBuddy'` 22 PASS；`./pkg/architecture` ok；`graph.json` 无变化。主检出里其他人的未提交改动（`frontend/**`、`editors/vscode/**`、`pkg/tui/setup*.go`）与本次合并无交集、原样保留，未提交。
- **任务完成度**：Step 0–8 全部完成（Step 8 十条真机验收全部成立，证据见下）。

### 评审方亲自复跑的 done 判据（2026-12-15，在 worktree 内）

- `gofmt -l cmd pkg third_party plugins` 无输出；`go vet -tags fts5 ./pkg/migrate ./pkg/tui` exit 0。
- `./pkg/migrate`：修订后连续 8 次全绿（修订前 6 次里红 4 次，见「修订」）；`-run 'Qoder' -v` **18 PASS / 0 SKIP / 0 FAIL**；`-run 'WorkBuddy' -v` **22 PASS / 0 SKIP / 0 FAIL**；两条回归测试（`TestParseSessionKeepsToolResultsWithNonObjectToolUseResult`、`TestAppendSessionDeltaWithdrawsThePlaceholderForARealResult`）PASS。
- `./pkg/architecture` ok；`graph.json` 无变化；`sqlite_sql_snapshot.json` 恰好 +5 条（四条外来 SQLite 读 + 占位行 UPDATE）；三个 WorkBuddy 测试文件零改动。
- `./pkg/tui -run Migrate`：`TestMigrateNoSourcesMessageNamesEverySource` PASS；`go build ./cmd/forebrain` exit 0。
- `grep -rn "neither Claude Code" pkg/` 无输出；`Qoder` 在 README.md（2）、FOREBRAIN.md（1）、doc.go（3）各有命中。
- 范围：16 个已跟踪文件修改 + 新建 `qoder.go`、`qoder_assets.go`、`qoder_test.go`、`qoder_assets_test.go`、`testdata/qoder/**`（15 个夹具文件），全部 ⊆ In scope；`16 files changed, 731 insertions(+), 143 deletions(-)`；`git log a34af9d6..HEAD` 为空。

### 真机验收（执行器实跑，评审方对遗留的隔离 home 状态库独立复核）

- picker 五行：`Qoder CN 18 sessions 16 subagent transcripts`、`Qoder 24 sessions`。
- Qoder CN：预览 `Conversations: 18, plus 16 subagent transcripts 9,837 messages`、无 `Input history`/`Language servers` 行；报告 `Conversations: 34 imported 0 already here 0 failed`、`Messages: 9,837`、`Memory consolidation: not run — no new notes`；重跑 `0 imported … 34 already here`。
- Qoder（国际版）：`Conversations: 24 imported`、`Messages: 13,981`。
- 评审方复核隔离 home 的状态库：`origin='migrated'` 58 行（34 + 24）、`project_id is null` 0 行、`fb_migration_units` `qodercn` 34 / `qoder` 24、tool 行 8,314、reasoning 5,097、system 边界 67、`migratedCancelledNote` 占位行 **0**、带 image part 的行 23（7 + 16）/ image part 35（13 + 22）、`cli-7165293e-…` 标题 `你好`、子会话标题 `Audit diff security`——与执行器报告逐项一致。溢出内联（含 `bcs6sy5j8.output` = 78,024 字节）与图片逐字节比对由执行器脚本完成，评审方未重跑。
- 夹具根（只有资产）：`Memories: 5 written`、`Skills: 1 installed`、`MCP servers: 2 written`（一条 `(disabled at the source)`）、`Plans: 1 installed`（`(no conversation mentioned this plan)`）、`origin: qoder-cn memory` 命中 4 个文件。
- `/resume`：需在项目 cwd 下才列导入会话（`/resume` 按项目过滤），执行器在 cwd = 仓库项目的 tmux 会话里验证通过（`resumed 644 messages above`），未向仓库写文件。
- 零写入：`find -newer`（排除集）= 1 个路径 `~/.qoder-cn/memories/db`——**本计划 Step 8.9 的配方直接对真实库跑 `sqlite3 .schema`，在用户目录留下了 `memory.db-shm`（32 KB）与 `memory.db-wal`（0 字节）两个 SQLite 伴生文件**（评审方复核时仍在；`memory.db` 本体的 mtime/大小未变）。执行器报告称它们「已创建/移除」不准确。计划配方已就地改为先复制再取 DDL；这两个文件无害（Qoder 下次打开库时会重建/复用），是否删除由 owner 决定。

### 修订（一轮，2026-12-15）

1. **不稳定测试（must-fix）**：`TestImportQoderSkillsCopiesOnlyUserSkills` 与 `TestRunQoderReportMentionsOnlyImported` 用裸两字符针 `"s1"`/`"p1"` 查 `report.Text()`/`plan.Text()`，而报告里带着测试自己的临时路径 `…/TestImportQoderSkillsCopiesOnlyUserSkills<随机数>/…`——「Skills」后跟以 1 开头的随机数就含 `s1`，本机 Go 版本约一半的运行会红（评审方复现 6 跑 4 红）。改为结构性断言（Skills outcome 的 `Name`/`Source`）+ 渲染形状的针（`"s1 —"`、`"ext-mk"`、插件技能目录路径），其余禁用词不变；修订后 8/8 全绿。
2. `importWorkBuddyUserMCP`：插件根展开恢复 `plugin.InstallPath != ""` 的守卫（原码与 Step 3.5 的要求）。
3. `importMemoryEntries` 的 `rootsErr != nil` 分支：有文件的条目恢复按源文件名报告 Skipped，只有无文件的库行回落到笔记名。
4. 注释：`qoderBrand.label` 不进账本 source 列（账本用 kind），注释改正。

### 偏差（已记录并裁定可接受）

- 新 worktree 里 `pkg/gateway/dist`（gitignored 构建产物）从主检出复制进来，否则 `./pkg/architecture` 基线必红。
- 夹具用 `__OUTSIDE__` 占位代替 `__ROOT__/outside.txt`：`spilledUnder` 是词法约束，根内路径证明不了越界拒绝。
- 图片夹具按 `qoderImageResolver` 的规则重新分配（img-2 = 2 块对 1 资源 → 不嵌；img-3 = 2 块对 2 资源、首文件缺失 → 只嵌有文件的那块）。
- 国际版夹具与 CN 共用同一棵树，放弃「国际版没有子代理转录」的夹具断言（真机已验证 0 子代理）。
- 国际版预览仍打印 `plus 0 subagent transcripts`（`Plan.Text` 无条件打印；计划原文写错，已就地更正）。
- 夹具根的 picker 计数是 `4 memories`（picker 不含 AGENTS.md 注；计划原文写 5，已就地更正）。
- 夹具根经 `QODERCN_CONFIG_DIR` 提供而不是在目录输入框里键入：driver 的输入框追加在预填值后面、退格无效；显式目录路径由单测与真机默认路径覆盖。

### 未做 / 留给 owner

- `~/.qoder-cn/memories/db/` 下残留的 `memory.db-shm`、`memory.db-wal`（见上）。
- 真机上的项目级 MCP 只有单测证明（不在真实仓库里造 `.qoder/`）。
- 修复前已导入 Claude 会话里的占位行不回填（Maintenance 已记为后续计划）。
