# Plan 424: `/migrate` 新增 WorkBuddy 来源——导入会话、子代理转录、记忆、技能、计划与 MCP

> **执行器说明**：逐步照做。每一步末尾的 **Verify** 命令必须实跑并得到期望结果，再进下一步；任一 **STOP 条件**出现就停下来汇报，不要即兴发挥。全部完成后把 `plans/README.md` 里本计划的状态行改成 DONE（评审方派发你时明确说自己维护索引的除外）。
>
> **Drift check（先跑）**：`git diff --stat 5aaf4a69 -- <下方 Scope 列出的每个路径>` 与 `git status --porcelain -- <同一路径集>`。任一 in-scope 文件自本计划写成后变了（已提交或未提交），就把「Current state」里的摘录与现码逐字比对；**内容不一致 = STOP**（只有行号漂移不算）。

## Status

- **Priority**：P1（owner 2026-12-01 点名功能）
- **Effort**：L
- **Risk**：MED（读用户本机 WorkBuddy 数据、写 fb_sessions/fb_messages 与 forebrain 配置；不碰 `~/.workbuddy`）
- **Depends on**：none
- **Category**：migration（新来源）
- **Planned at**：commit `5aaf4a69`（dev），2026-12-01

### Implementation（2026-12-01，`execute 424`）

- **Verdict**：APPROVE。改动全在 `git worktree` 分支 `exec-424-workbuddy-migrate`（路径 `.worktrees/exec-424-workbuddy-migrate`，基线 HEAD `5aaf4a69`，**零 commit**，owner 手动提交）。
- **评审方自跑的门禁**：`gofmt` 无输出；`go vet ./pkg/migrate ./pkg/tui` exit 0；`./pkg/migrate` ok 2.255s；`-run WorkBuddy -v` **22 PASS / 22 RUN（零跳过）**；`./pkg/tui -run Migrate` 1 PASS；`go build ./cmd/forebrain` ok；`graph.json` 无变化。
- **Step 0 基线红按裁决 B 处理**：`5aaf4a69` 上 `./pkg/architecture` 本就 5 条失败（`TestPackageShape` 36>35、`appserver` 无 doc.go、`pkg/gateway` 36 生产文件、`login_lock_test/serve_core_test/jsonrpc_limit_test/deliverables_outcome_test` 无配对、`pkg/gateway/dist` 未构建），改动后失败集逐行相同、无 `pkg/migrate` 新增行 —— 本计划 Done criteria 的「architecture ok」在这条基线上不可达，以「失败集不变」替代。
- **唯一越出 Scope 的改动（已接受）**：`pkg/architecture/testdata/sqlite_sql_snapshot.json` +1 行 —— 新增的 `sessions` 查询字面量必须进快照，`go run ./scripts/sqlite-sql-snapshot` 可逐字节复现；替代方案（往 `dialect_coverage.go` 加 workbuddy 豁免）会永久削弱门禁，故不采。
- **计划文本与现码的两处偏差**：报告帧是 `Conversations: 33 imported`（7 会话 + 26 子代理，Report 的 migrated 桶与 Claude/Codex 同一条代码路径），不是 Step 7 写的 `7 imported`；Step 3 的 Verify 需 `RunWorkBuddy`，实际先落 Step 4 编排再回跑。
- **真机验收的独立复核**（评审方，不采信执行器自述）：本机 `~/.workbuddy` 7 份主转录 + 26 份子代理、索引 9 行 1 删除、1 技能、0 计划、无 `mcp.json`/`.codebuddy.json`、4 份项目日志 —— 与 picker/预览帧一致；按解析规则独立重算 33 份真实转录得 **8,455** 行（报告 8,456，差 1 属重算近似）；`cli-7195f4b2…` 独立计数 tool 243 / reasoning 105 / model 行 365 与报告逐项吻合；三个新文件内零写调用（对源根只读）。
- **预存问题（不在本计划）**：`.forebrain/skills/run-forebrain/driver.sh` 仍指向 `$REPO/.claude/skills/run-forebrain/{model_seed.sh,fake_provider.py}`，技能实际在 `.forebrain/skills/` 下（Step 7 靠临时软链绕过，已清理）。

## Why this matters

owner 本机同时装着 WorkBuddy 5.11.3（腾讯，CodeBuddy 引擎）与 Claude Code/Codex，而 `/migrate` 只认后两者。本机 WorkBuddy 已有 7 个会话（9238 行转录、含 26 份子代理转录、43 MB）、4 份项目工作日志记忆、1 个用户技能、4 个插件 MCP 定义，今天一个都导不进 forebrain。目录布局与 Claude Code 同形（`projects/<编码cwd>/<sid>.jsonl`），但行格式完全是另一套（OpenAI Responses 风格的扁平记录：`message/reasoning/function_call/function_call_result`），Claude 解析器对它读出 0 行对话。本计划让 `/migrate` 的来源选择器多出 WorkBuddy 一项，走与 Claude/Codex 相同的 picker 流程、增量账本、续聊不变量与报告。

## Current state

### A. WorkBuddy 5.11.3 本机数据格式（2026-12-01 只读逆向实测，三份调查 + 本人抽验）

数据根 `~/.workbuddy`（环境变量 `WORKBUDDY_CONFIG_DIR` 可改；`~/.workbuddy-<n>` 多实例变体不在本期）。Electron 应用 `/Applications/WorkBuddy.app`，agent 引擎在 `app.asar.unpacked/cli/dist/codebuddy-lite-wb.mjs`。

**A1. 会话索引 `~/.workbuddy/workbuddy.db`**（SQLite，Drizzle 迁移表 `__workbuddy_drizzle_migrations` 24 条，journal_mode=wal）。`sessions` 表 42 列，导入要读的：

| 列 | 含义 | 实测 |
|---|---|---|
| `id` TEXT PK | 会话 uuid，= 转录文件名 stem | 9 行 |
| `cwd` | 工作目录 | 真实绝对路径 |
| `title`, `custom_title` | 标题（`title` 与转录 `ai-title` 7/7 一致；`custom_title` 本机全 NULL） | |
| `status` | completed / active / error | 6/2/1 |
| `created_at`, `updated_at`, `last_activity_at`, `deleted_at` | **整数毫秒**（`length(min(created_at))`=13） | `deleted_at` 非空 1 行 |
| `model`, `mode`, `permission_mode`, `transport`, `is_playground` | 元数据 | 全 `transport=local` |

本机 9 行里 7 行有转录；2 行是从未发过提示的空会话（无 jsonl）。

**A2. 转录 `~/.workbuddy/projects/<编码cwd>/<sid>.jsonl`**（编码规则同 Claude Code：`/`→`-`）。每行一个 JSON 对象，`type` 取值与键集（9238 行全量普查）：

| `type` | 行数 | 顶层键 | 导入处理 |
|---|---|---|---|
| `session-meta` | 60 | `id, sessionId, timestamp, type, meta{}` | 跳过（每约 200 行周期性重写，**不是**文件头专用行） |
| `message` | 809 | `id, parentId?, logicalParentId?, timestamp, type, role(user\|assistant), content[], cwd, sessionId, providerData{}, status?, message{usage}?, _meta?` | 见下 |
| `reasoning` | 1575 | `id, parentId, timestamp, type, content[](1568 行为空), rawContent[{type:"reasoning_text",text}], cwd, sessionId, providerData{}, status?` | 思考行 |
| `function_call` | 3036 | `id, parentId, timestamp, type, name, arguments(**JSON 字符串**), callId, cwd, sessionId, providerData{…,reasoning?(2634 行)}, message{usage}?, status?` | 工具调用行 |
| `function_call_result` | 3032 | `id, parentId, timestamp, type, name, callId, output{type:"text",text}\|[{…}], status(completed 3010/incomplete 22), cwd, sessionId, providerData{toolResult{content, title, renderer, rawResponse, subAgent?, error?}}` | 工具结果行 |
| `file-history-snapshot` | 136 | `timestamp, type, messageId, isSnapshotUpdate, snapshot{}, cwd` | 跳过 |
| `ai-title` | 7 | `id, sessionId, timestamp, type, aiTitle, cwd` | 标题（每主文件恰 1 行） |
| `credit-usage` | 583 | `id, parentId, timestamp, type, cwd, providerData{credit,…}` | 跳过 |

关键事实：
- **时间戳全是整数毫秒**（所有行 `timestamp` 都是 JSON number）；forebrain 的 `created_at` 是秒 → `/1000`。
- `id` 为 UUIDv7 字符串；`parentId` 指向上一行 `id`。根节点两类：用户回合锚点 `q-<n>`，压缩根 `cmp_<uuid>`（带 `logicalParentId`）。
- `message` 的 `content[]` 块类型只有三种：`input_text{text}`（user，104）、`output_text{text, providerData.annotations[]?}`（assistant，721）、`image_blob_ref{blob_id, blob_path, mime, original_filename, size}`（7）。**没有** `text/thinking/tool_use/tool_result/image`。同一用户消息里另有 `input_text` 块正文为 `<image_local_path>/abs/path.png</image_local_path>`。
- 图片：`blob_path` 是绝对路径 `~/.workbuddy/blobs/<2hex>/<sha256>.png`，转录里**没有 base64**。
- 首条用户消息 = 单个 `input_text`，正文 = `<system-reminder data-role="user-context">…</system-reminder>` + `<system-reminder data-role="additional-data">…</system-reminder>` + `<user_query>真实输入</user_query>`（约 2 KB 包装）。**owner 裁决：整段原样保留，不剥。**
- 模型：`providerData.model`（如 `step-5`、`hy4std`）；用量：`message.usage{input_tokens, output_tokens, cache_read_input_tokens, total_tokens}`（snake_case，与 `claudeUsage` 同名）。
- 压缩：`type:"message", role:"user"`，`id:"cmp_<uuid>"`，`providerData{isCompacted:true, compactionKind:"auto", compactionTrigger:"pre_message_threshold", compactionSeq:1, compactionId, compactType}`，正文以 `<cb_summary>` 开头（本机仅 1 条，`ab16acad….jsonl:1283`）。没有 preservedSegment。
- `providerData.isMeta:true`（9 条）= error-recovery 系统消息，role=user。
- **子代理**：`projects/<编码cwd>/<sid>/subagents/agent-<uuid>.jsonl`（本机 26 个），行格式同上。行内 `sessionId` 是**子代理自己的**会话 uuid（5256 行实测：0 行等于父 stem，5240 行是独立 uuid，16 行等于自身 stem）——解析器一律以 unit 的 TargetID 为会话身份、不读行内 `sessionId`。`providerData.agent` ∈ {`Explore`, `general-purpose`}，`providerData.isSubAgent:true`。**没有** `.meta.json`。父→子关联只由目录位置与父转录表达：父转录里 `Agent` 工具的 `function_call_result.providerData.toolResult.subAgent.sessionId == "agent-<uuid>"`（25/25 实测等于子文件 stem）；标题取该 `Agent` 调用 `arguments.description`（`arguments` 键集 `{description, prompt, subagent_type[, max_turns][, model][, run_in_background]}`）。26 次 `Agent` 调用里 1 次没有带 `subAgent` 的结果（`e2cfc53d…` 的子文件），其标题走转录兜底。
- **大输出旁路**：`projects/<编码cwd>/<sid>/tool-results/<callId>.txt`（+ `<callId>-render.txt`），比转录深一层；结果正文标记 `<persisted-output>\nOutput too large (61.0KB). Full output saved to: <绝对路径>\n\nPreview (first 2048 bytes):\n…\n</persisted-output>`（47 行）。
- 工具名（去重计数）：Read 1017 / Bash 646 / Grep 582 / Edit 381 / TaskUpdate 136 / TaskCreate 89 / Glob 79 / Agent 26 / Write 19 / present_files 13 / AskUserQuestion 7 / ViewImage 5 / Skill 4 / TaskOutput 3 / ToolSearch 2 / DeferExecuteTool 2 / TaskList 1 / TaskGet 24。参数键与 Claude Code 同名（`Read/Edit/Write`→`file_path`，`Bash`→`command`，`Grep`→`pattern/path`），只有 `ViewImage` 用 `image_path`。`callId` 形态 `chatcmpl-tool-<16hex>` 或 `call_<24hex>`。

**A3. 记忆（三层）**
- 用户级 `~/.workbuddy/memory/<uid>_memory.md`（+ `.bak`）：`# User Memory Profile` / `> Last updated:` / `> Version:` / `## Memory Block` 正文 / 尾部 HTML 注释 `<!-- RAW_JSON_START {uid, memoryBlock, updatedAt} RAW_JSON_END -->`（机读区为权威）。本机 `memoryBlock` 为空。
- 项目日志 `<cwd>/.workbuddy/memory/YYYY-MM-DD.md`：按日一文件的中文工作日志（本机 forebrain-harness 下 4 文件 38 KB，有真实内容）。
- auto-memory：`~/.workbuddy/projects/<编码cwd>/memory/MEMORY.md`（与 Claude 同布局）、`~/.workbuddy/memories/global/*.md`。本机都不存在，但代码里是这两条路径。
- 用户级指令文件：引擎热加载器读 `<configDir>/AGENTS.md` 系文件名（产品配置决定，本机无样本）。

**A4. 技能** `~/.workbuddy/skills/<name>/{SKILL.md, _user_meta.json, references/}`。`SKILL.md` frontmatter `name/description/license/metadata` 与 forebrain `skill.Parse` 兼容。本机仅 `improve`。`.skill-list-cache.json` 的 `source` 标签不可信（25 条 `userSettings` 里 24 条指向插件缓存）——**只按目录前缀 `~/.workbuddy/skills/` 判定用户技能**。

**A5. 插件系统**（与 Claude Code 同构）：`~/.workbuddy/plugins/{installed_plugins.json{version:2, plugins{"<name>@<marketplace>":[{scope,installPath,version,…}]}}, known_marketplaces.json{<mk>:{type, source, installLocation, isBuiltIn?…}}, marketplaces/<mk>/, cache/<mk>/<plugin>/<version>/}`。启用开关在 `~/.workbuddy/settings.json` → `enabledPlugins{"<name>@<marketplace>": bool}`（**与 Claude Code 同一键名**）。本机 43 个已装插件：39 个属 `workbuddy-builtin`，`known_marketplaces.json` 里标 `isBuiltIn:true` 的市场有 `workbuddy-builtin`、`workbuddy-wecom-unified`、`cb_teams_marketplace`、`codebuddy-plugins-official`（技能依赖 WorkBuddy 自带 node/python 与 `${CODEBUDDY_PLUGIN_ROOT}` 脚本）；**非内置的只有 `workbuddy-connector-plugins-official`（852 个连接器插件）与 `experts`**，本机已启用且非内置的插件为 0（`tencent-docs@…`、`ima-mcp@…` 均为 false）。已启用插件在 `cache/<mk>/<plugin>/<version>/` 下有副本，`<version>/skills/<name>/SKILL.md` 布局与 Claude 插件缓存相同。

**A6. MCP 定义（三层）**
- 用户级（桌面面板写）`~/.workbuddy/mcp.json`：`{"mcpServers":{"<name>":{"type"?: "stdio"|"sse", "command", "args", "env", "cwd", "url", "headers", "timeout"?, "disabled"?: true}}}`。本机**不存在**。
- 引擎 `~/.workbuddy/.codebuddy.json`（JSONC）：顶层 `mcpServers{}`、`disabledMcpServers[]`、`projects{"<cwd>":{mcpServers{}, disabledMcpServers[]}}`；项目级 `<cwd>/.mcp.json` → `<cwd>/mcp.json`（首个存在者）。本机都不存在。
- 插件级 `<plugin>/.mcp.json` 或 `<plugin>/mcp.json`：`mcpServers{}`，stdio 条目的 `command/args/env` 可含 `${CODEBUDDY_PLUGIN_ROOT}`；传输别名 `stdio | sse | http | streamable-http(→http)`。本机 4 个插件命中（miora、weixinpay、tencent-docs、ima-mcp），**全是内置市场或已禁用插件**。
- `~/.workbuddy/mcp-tool-list.json` 是 UI 工具清单缓存，不是配置，不读。

**A7. 计划** `~/.workbuddy/plans/*.md`，文件名随机 `<adj>-<gerund>-<scientist>-<8位base64url>.md`，与会话的唯一关联是转录里 ExitPlanMode 时的 `planFilePath`。本机目录为空、无样本。`~/.workbuddy/tasks/<sid>/N.json` 是 ACP todo 条目，**不是计划**。

**A8. 本期明确不碰**：`settings.json` 的 `sandbox.*`（108 条 file 规则全 `source:"preset"`，按路径的 read/write/delete 三态，与 forebrain 按工具模式的权限规则不同构）；`~/.workbuddy/user-<uid>-personal/{BOOTSTRAP,IDENTITY,SOUL,USER}.md`（OpenClaw 风格模板，本机无用户填写）；`workspace/sessions`（改文件备份）、`file-history`、`changes-*`、`artifact-index`、`traces`、`audit-log`、`storage`、`app`；`transport≠local` 的云端会话（本机无样本）。

### B. forebrain `pkg/migrate` 现状（Layer 2；摘录为现码）

**来源注册 `pkg/migrate/source.go`**
```go
// :16-21
const (
	KindClaude Kind = "claude"
	KindCodex  Kind = "codex"
)
// :42  DetectSources(claudeHome, codexHome string) []SourceInfo   // 调用点：pkg/tui/commands.go:3115、source_test.go 5 处（:96/:108/:118/:131/:150）
// :98   SourceRootPrompt(kind Kind) (label, def string)
// :109  DefaultSourceRoot(kind Kind) string      // $CODEX_HOME‖~/.codex / $CLAUDE_HOME‖~/.claude
// :153  sourceRootMarkers(kind Kind) []string    // codex: sessions, history.jsonl, config.toml / claude: projects, history.jsonl, settings.json
// :190  sourceDisplayName(kind Kind) string      // 二元 switch
// :198-201  var claudeRootOverride, codexRootOverride string   // 测试夹具根
```

**编排 `pkg/migrate/plan.go`**：`RunSource`（:160）与 `PlanSource`（:172）按 Kind 二分派；`RunClaude`（:361-450）是类别编排范本——`validate` → 根目录 → `withPercentProgress(progress, claudeStageOrder(opts))` → discovery → 按类别 `opts.wants(...)` → `newUnitLedger(ctx, opts, string(KindClaude))` → `importSessions` → memories → skills → plans → mcp → lsp → history → `importClaudeGlobalInstructions` + 整合门槛 `report.writtenMemoryCount() > 0` → `reportOrphanedMigratedSessions`。`RunCodex`（:455-560）用 `importUnitsCapture` 把解析结果留给计划抽取。`Plan.Text`（:255）**无条件**打印 `Input history: %s lines`（:280）；`Report.Text`（:602）各类别行都已按非零条件打印。`sourceCounts`（source.go:61-67）= Sessions/Subagents/Memories/HistoryLines/MCPServers。

**源无关的单元导入 `pkg/migrate/sessions.go`**：
```go
// :162  type sessionUnit struct{ Path, TargetID, ParentID string; IsChild bool; Bytes, MtimeMs int64; Title, Cwd, GitBranch string; FirstSeen, LastSeen int64 }
// :381  type sessionParser func(ctx, path, sessionID string, onBadLine func()) (*parsedSession, error)
// :212  importUnits(ctx, units, parse, opts, progress, ledger)
// :229  importUnitsCapture(...)  // 增量：fastPathOutcome 比指纹 → appendSessionDelta 只插新 message_id
// :463  claudeSessionTarget(sid) = "cli-" + sid ; :467 子代理 = 父 target + "-" + agentID
// :577  importProjectRoot(opts, cwd)   // OnlyProject → CurrentProjectRoot，否则 cwd
```
`importProjectRoot(opts, parsed.Cwd)==""` 的会话被拒（"no working directory"）。

**解析产物 `pkg/migrate/parse.go`**：
```go
// :23  type parsedSession struct{ SessionID string; Rows []parsedRow; Aggregates; toolCalls map[string]toolCallIdent; initialWindowID string; boundaries []int; byUUID map[string]int; stats codexSourceStats }
// :64  type parsedRow struct{ Role, Content, MessageID, PartsJSON, Model, UsageJSON, ToolStepID, ToolMetaJSON string; CreatedAt int64; SourceUUID string; IsBoundary bool; boundary state.CompactBoundaryPart; toolIdent toolCallIdent }
// :163 parseSessionFile  // 流式 ReadBytes('\n') + ctx 检查 + decodeRecord 失败计坏行 + lastTs 单调
// :206 applyWindows / :651 finalizeInvariants（续聊四不变量，源无关）/ :617 finish（标题兜底 fallbackTitle :865）
// :443 assistantRecord（thinking→Role "reasoning" 行；text→assistant；tool_use→toolUseRow :489）
// :396 toolResultRow（ToolStepID=tool_use_id，ToolDisplay{Body,Summary,ToolMetaJSON}）
// :545 flushBoundary（ReplacementHistory = [UserMessage(state.CompactSummaryPrefix+"\n\n"+summary)]，Strategy/SummarySource "migrated"）
// :987 blockText / :1026 sidecarPathIn（只认相对 "tool-results/<name>"）/ :1071 usageJSON(*claudeUsage)
```
`decodeRecord` 把行反序列化进 `claudeRecord`（`Timestamp string` :92）——WorkBuddy 整型 `timestamp` 会返回 `UnmarshalTypeError`，且 `record()` 只认 `user|assistant|system|ai-title|cost-state`，**Claude 解析器不可复用**，需独立解码器。

**工具名映射 `pkg/migrate/toolmap.go:15-30`**：`Bash→shell, Read→read_file, Write→write_file, Edit→edit_file, TaskCreate/TaskUpdate/TaskList→session_todo, AskUserQuestion→user_interaction, Task/Agent→subagent_run`；`invocationLine`（:77）按 `Bash/Read/Write/Edit/WebFetch` 取参数键；未知名原样保留。

**资产写入 `pkg/migrate/assets.go`**：`importSkillsFrom(candidates []claudePluginSkill, opts, progress, notes)`（:392，源无关；`claudePluginSkill{Name, Dir}`）；`importMemoryNote(backend, scope, file, now)`（:266，**单一调用点 :202**，尾注硬编码 `origin: claude-code memory`）；`globalInstructionsNote(kind, filename, root, body, now)`（:1107，已按 kind 参数化）；`importPlans`（:1014，Claude slug 归属）→ `writeExtractedPlan(workspace, projectRoot, projectKey, sessionID, name, body, dryRun)`（codex_assets.go:542，源无关）；`importProjectMCPJSONFile(projectPath, data *claudeData, opts)`（:732，Claude 专用）；`projectFileRel = ".forebrain/mcp_servers.yaml"`（:921）。`MemoryOutcome{ProjectDir, Scope, ResolvedPath, Written, Skipped, Reason}`、`SkillOutcome{Name, Source, Status, Detail}`、`MCPOutcome{Name, Scope, Status, Detail}`、`PlanOutcome{Name, ProjectKey, SessionID, Status, Detail}`。

**MCP 写入范本 `pkg/migrate/codex_assets.go`**：`importCodexUserMCP`（:271-330）经 `sectionDryRun/updateConfigSection(ctx, opts, "agents", fn)` 把条目追加到 `cur.Defaults.MCPServers`，同名（`mcp.SameServerName`，pkg/mcp/project_config.go:39）跳过；`codexMCPServerConfig`（:333）映射到 `appcfg.MCPServerConfig`（pkg/config/agents.go:648：`Transport stdio|streamable_http|sse`、`URL/Headers/Command/Args/Env`、`Enabled *bool`、`StartupTimeout/RequestTimeout float64` 秒）；项目级 `appendProjectMCPServer(projectPath, entry, opts)`（:679）、`projectUnloaded(home, projectPath)`。

**Codex 读 SQLite 快照 `pkg/migrate/codex.go`**：`openCodexSnapshot(path)`（:338-366）把 `path`、`-wal`、`-shm` 复制到 `os.MkdirTemp("", "forebrain-migrate-codex-")` 后经 `stateOpenReadOnly`（:603 = `state.OpenReadOnly`，pkg/state/db.go:450）打开；WorkBuddy 的 `workbuddy.db` 同样是 WAL 库，照此办理。

**增量账本 `pkg/migrate/ledger.go`**：`newUnitLedger(ctx, opts, source string)`（:169）；`fb_migration_units.source` 是自由文本列（无 CHECK），写 `"workbuddy"` 无需改 schema；`settledPlans()`（:259）对非 Codex 返回空切片 = 计划是文件复制、不依赖解析，WorkBuddy 正好适用。

**进度切片 `pkg/migrate/progress.go:130-142`**：`claudeStageOrder`/`codexStageOrder` 按执行顺序列出启用类别。

**TUI 接入 `pkg/tui`**：`commands.go:3104 handleMigrate` = 选来源 → `SourceRootPrompt` 输入目录（`ValidateSourceRoot`）→ 范围 → `session.BuildMigrateOptions` + `opts.Source = chosen.Kind` → `PreviewMigrationAsync`（`PlanSource`）→ `RunMigrationAsync`（`RunSource`）。`chat_slash.go:957 buildMigrateOptions` 已源无关。`commands.go:3117-3119` 无来源文案硬编码："No migratable agent found: neither Claude Code (~/.claude) nor Codex (~/.codex) is installed on this machine."（无测试钉住）。`pkg/turn/slash.go:110` 的描述 "migrate sessions, memories, skills, and MCP servers from another agent" 已通用，不改。

**文档**：`README.md:57`（"imports your Claude Code or Codex history"）、`:105`（"Coming from Claude Code or Codex?"）、`:127`（命令表）；`FOREBRAIN.md:152`（"imports Claude Code's or Codex's on-disk history…"）；`pkg/migrate/doc.go` 文件清单（:28-53）。`docs/plan/` 在本 checkout 不存在，不新建设计文档。

**测试范本**：`codex_test.go:26 buildFixtureCodexHome` + `:86 options(t, dryRun)`（forebrain 目标库用 `state.Open(ctx, <tmp>/state_5.sqlite, nil)` :205）；Claude 侧 `sessions_test.go:32 buildFixtureHome`。外来 SQLite 夹具用 `sql.Open("sqlite3", path)`（mattn 驱动，pkg/state 测试同款：session_store_test.go:1443）。解析器测试范本 `parse_test.go:29 TestParseSessionMapsRecordTypes`、`:160 TestParseSessionCompactBoundaries`。

### C. 必须遵守的约定与裁决

- **包形状**（`pkg/architecture` 强制）：每个测试文件与生产文件同名配对（`workbuddy_test.go ↔ workbuddy.go`），文件名最多两个下划线，生产文件 ≤34（`maxProductionFilesPerPackage`，pkg/architecture/cache_test.go:1536；现 15，本期 +3 = 18）；不加新包依赖（`pkg/architecture/testdata/graph.json` 不得变化；新代码只用标准库 `encoding/base64`、`strconv` 等）。
- **续聊不变量**（doc.go）：每个工具调用都有结果、无悬空结果、每段以用户消息开头、压缩边界自洽——由 `finalizeInvariants`/`applyWindows` 统一保证，WorkBuddy 解析器必须产出同样的 `parsedRow`。
- **增量**：重跑不得全量；账本指纹 (Bytes, MtimeMs) 由 `importUnitsCapture` 处理；增长的转录只追加新 `message_id`（WorkBuddy 每行 `id` 唯一，适用）。
- **记忆整合门槛**：只有本次写了笔记才跑整合（`writtenMemoryCount() > 0`），与 Claude/Codex 一致。
- **`Options.Only` 永不接入生产；`/migrate` 无 inline 参数**（picker 流程不变）。
- **owner 裁决（2026-12-01，本计划契约）**：
  1. 用户消息文本**整段原样保留**（含 `<system-reminder>`/`<user_query>` 包装）；图片从 blob 文件读出内嵌。
  2. 技能与插件 MCP 的候选 = `~/.workbuddy/skills/*/SKILL.md` + **已启用且市场非内置**（`known_marketplaces.json` 中 `isBuiltIn:true` 的市场整体排除）的插件。内置插件的技能/MCP 不是候选。
  3. 人设文件（A8）与 sandbox 权限规则不导入。
  4. MCP：`${CODEBUDDY_PLUGIN_ROOT}` 展开为该插件 `installPath`（绝对路径）；启用状态跟随源（`enabledPlugins` 为 true 的插件条目启用；`mcp.json`/`.codebuddy.json` 的 `disabled:true` / `disabledMcpServers[]` → `Enabled=false` 写入）；`timeout` 字段丢弃。
  - **总则：WorkBuddy 的 Plan/Report 只列已导入、已迁移的内容；对未导入的类别或条目（内置插件、人设、权限、timeout、输入历史、LSP）一个字都不提。** 作为候选但因已存在/同名而跳过的条目，沿用现有 skipped/up-to-date/diverged 语义照常列出。
- **不提交**：owner 手动提交（no-git-commits）；改动留在 worktree 工作区。
- **测试与验收绝不继承环境里的 `FOREBRAIN_HOME`**（House rules）：测试 `t.Setenv`/`mktemp -d`；真机验收用 run-forebrain 技能的隔离 home（`.forebrain/skills/run-forebrain/SKILL.md` §"The driver never touches ~/.forebrain"）。

## Commands you will need

| 目的 | 命令 | 成功期望 |
|---|---|---|
| 格式 | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/migrate ./pkg/tui` | exit 0 |
| 定点测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/migrate -count=1 -run '<正则>'` | ok |
| 包测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/migrate -count=1` | ok |
| 架构门禁 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | ok（graph.json 无 diff） |
| TUI 子集 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -v -run 'Migrate' \| grep -c '^--- PASS'` | 输出 ≥ 1（基线没有同名测试，`[no tests to run]` 不算通过；整包约 200 s，不必全跑） |
| 构建 | `CGO_ENABLED=1 go build -tags fts5 -o ./build/bin/forebrain ./cmd/forebrain` | exit 0 |
| 图谱 | `git status --porcelain pkg/architecture/testdata/graph.json` | 无变化（无新 import 时不必跑 `scripts/package-graph.sh`） |

## Suggested executor toolkit

- run-forebrain 技能（`.forebrain/skills/run-forebrain/`：`driver.sh build/screen/submit/key/reset/db`，隔离 `FOREBRAIN_HOME` 与 `FOREBRAIN_PEERS_DIR`）——仅 Step 7 真机验收用。
- 参考文件：`pkg/migrate/codex.go`、`codex_assets.go`、`codex_test.go`（第二来源的完整范本）；`docs`：无。

## Scope

**In scope（只改这些）**：
- `pkg/migrate/source.go`（Kind、根目录解析、DetectSources、显示名）
- `pkg/migrate/workbuddy.go`（新建：发现 + 计数 + 文件头格式说明）
- `pkg/migrate/workbuddy_parse.go`（新建：转录解析器）
- `pkg/migrate/workbuddy_assets.go`（新建：units、记忆、技能、计划、MCP）
- `pkg/migrate/plan.go`（`RunWorkBuddy`/`PlanWorkBuddy`、分派、`Plan.Text` 输入历史行条件）
- `pkg/migrate/progress.go`（`workbuddyStageOrder`）
- `pkg/migrate/toolmap.go`（两个映射）
- `pkg/migrate/ledger.go`（仅 `settledPlans` 注释如有必要）
- `pkg/migrate/codex.go`（`openCodexSnapshot` 泛化，行为不变）
- `pkg/migrate/assets.go`（`importMemoryNote` 加 `origin` 参数）
- `pkg/migrate/doc.go`
- `pkg/migrate/source_test.go`、`plan_test.go`、`toolmap_test.go`、`codex_test.go`（仅调用点）
- `pkg/migrate/workbuddy_test.go`、`workbuddy_parse_test.go`、`workbuddy_assets_test.go`（新建）
- `pkg/migrate/testdata/workbuddy/**`（新建夹具）
- `pkg/tui/commands.go`（`DetectSources` 第三参数 + 无来源文案）、`pkg/tui/commands_test.go`（新增无来源文案测试）
- `README.md`（:57、:105、:127）、`FOREBRAIN.md`（:152）
- `plans/README.md`（状态行）

**Out of scope（不要碰）**：
- `~/.workbuddy` 下任何文件（只读）；`~/.forebrain`（验收只用 scratch home）。
- `pkg/state` schema、`fb_migration_units`（`source` 已是自由文本）。
- 内置市场插件（`isBuiltIn:true`）的技能/MCP；人设文件；`settings.json` 权限规则；输入历史；LSP；云端会话；`workspace/sessions` 备份；`tasks/`。
- web / VS Code 面（`/migrate` 是 `SurfaceTUI` 专属，`pkg/turn/slash.go` 不改）。
- Claude/Codex 两条路径的行为：允许的例外只有三处——`openCodexSnapshot`/`importMemoryNote` 两个等价重构，以及 `Plan.Text` 的 `Input history` 行改为仅 `HistoryLines > 0` 时打印（Claude/Codex 夹具都带历史行，显示不变；已查 pkg/migrate、pkg/tui 测试无 "Input history" 断言）与 `writeImportNotes` 导语按来源取名词（Claude/Codex 文本字节不变）。
- `docs/plan/`（本 checkout 无此目录）。

## Git workflow

- 派发方在主 worktree 下建 `.worktrees/exec-424-workbuddy-migrate`（从 dev HEAD）；你在里面工作。
- **不要 commit、不要 push、不要合并**（owner 手动提交）；改动留在工作区，报告列出改动文件清单与 `git diff --stat`。
- 不动其他 agent 的改动（主树有并行 WIP）。

## Steps

### Step 0：基线门禁

1. drift check（见顶部）。若 `pkg/migrate` 任一文件与 §B 摘录不一致 → STOP。
2. 跑 Commands 表的「包测试」与「架构门禁」各一次，确认基线绿；记下输出。基线红 → STOP（预存问题不是本计划修的）。

**Verify**：两条命令 `ok`。

### Step 1：来源常量、根目录解析、发现与计数（`source.go` + 新建 `workbuddy.go`）

1. `source.go`：
   - `:16-21` 加 `KindWorkBuddy Kind = "workbuddy"`。
   - 加 `var workbuddyRootOverride string` 与 `workbuddyRootAt(explicit string) string`（优先级同 `claudeRootAt` :209：显式目录 → 测试覆盖 → `$WORKBUDDY_CONFIG_DIR` → `~/.workbuddy`）。
   - `SourceRootPrompt` 加分支：`"WorkBuddy home (WORKBUDDY_CONFIG_DIR) — leave empty for the default directory"`；`DefaultSourceRoot` 加 `$WORKBUDDY_CONFIG_DIR` → `~/.workbuddy`；`sourceRootMarkers(KindWorkBuddy)` = `{"projects", "workbuddy.db", "settings.json"}`；`sourceDisplayName` 加 `"WorkBuddy"`。
   - **本步不改 `DetectSources`**（Step 5 再暴露给 picker，避免中间态出现"可选但不可用"的来源）。
2. 新建 `workbuddy.go`，文件头注释写明 A1–A7 的格式要点（给后来者的唯一参考）：
   - `type workbuddyData struct{ Root string; Projects []workbuddyProject; Index map[string]workbuddySessionRow; UserSkills, PluginSkills []claudePluginSkill; PluginMCP []workbuddyPluginMCP; UserMCP map[string]rawMCPServer; UserMCPDisabled map[string]bool; ProjectMCP map[string]map[string]rawMCPServer; ProjectMCPDisabled map[string]map[string]bool; Memories []workbuddyMemory; Plans []claudePlan; GlobalInstructionsPath string }`
   - `type workbuddyProject struct{ Dir, Encoded, RealPath string; Sessions []claudeSession; Memories []string }`；`type workbuddySessionRow struct{ Cwd, Title, CustomTitle string; CreatedAt, UpdatedAt, DeletedAt int64(毫秒); Deleted bool }`；`type workbuddyMemory struct{ Path, ProjectRoot, Scope string }`（Scope ∈ `global`/`project`）；`type workbuddyPluginMCP struct{ Plugin, InstallPath string; Servers map[string]rawMCPServer }`。
   - `discoverWorkbuddy(root string) (*workbuddyData, error)`：
     a. 走 `root/projects/<encoded>/`：`<sid>.jsonl` → `claudeSession{Path, SessionID, Bytes, MtimeMs, Cwd, Slug}`，`Cwd/Slug` 用现成 `scanSessionHead`（claude.go:232，WorkBuddy 行有顶层 `cwd`）；子代理用现成 `discoverSubagents(dir, stem)`（claude.go:264，`.meta.json` 不存在时 MetaPath 为空）；`memory/*.md` 收进 `Memories`（scope=project，ProjectRoot=该 encoded 的真实路径）。按 SessionID/Encoded 排序（同 Claude）。
     b. 真实路径：encoded 目录下任一会话在索引里的 `cwd`；索引缺失时退化为 `"/" + strings.ReplaceAll(encoded, "-", "/")`，并先用 `existingDashCandidate(encoded)`（assets.go:102）校验目录真实存在（真实路径里的 `-` 会被编码弄混，本机 4 个目录恰好可逆，别把这个当保证）。
     c. 索引：`db, cleanup := openSQLiteSnapshot(filepath.Join(root, "workbuddy.db"), "workbuddy")`（见第 3 点）→ `SELECT id, cwd, COALESCE(custom_title,''), COALESCE(title,''), created_at, updated_at, deleted_at FROM sessions`；读完立刻 `db.Close()` + `cleanup()`（picker 的计数路径与 dry-run 同样要走这一步）。库不存在/打不开/无 `sessions` 表 → `Index` 为空，不报错（标题走转录 `ai-title`/首条用户消息兜底）。`deleted_at` 非空 → `Deleted=true`。
     d. 用户技能：`root/skills/*/SKILL.md`（跳过 `.` 开头条目）→ `UserSkills`。
     e. 插件：`enabled := enabledClaudePlugins(root)`（claude.go:373，同一 `enabledPlugins` 键）；`builtin := workbuddyBuiltinMarketplaces(root)`（读 `root/plugins/known_marketplaces.json`，取 `isBuiltIn:true` 的键）；对每个启用键 `name@mk` 且 `!builtin[mk]`：`PluginSkills += pluginSkillsFor(root/plugins/cache, mk, name)`（claude.go:436）；插件目录 = `highestPluginVersionDir(root/plugins/cache/mk/name)`（claude.go:419），依次读 `<dir>/.mcp.json`、无则 `<dir>/mcp.json` 的 `mcpServers` → `PluginMCP`（InstallPath=dir）。
     f. 用户 MCP：`root/mcp.json` 的 `mcpServers` → `UserMCP`。解码形状：`map[string]struct{ rawMCPServer; Disabled *bool `json:"disabled"` }`（嵌入结构的字段会被平铺解码；`rawMCPServer`（claude.go:97）没有 `disabled/timeout/cwd`，`timeout`/`cwd` 靠忽略未知键丢弃，`disabled` 必须显式解码），`Disabled!=nil && *Disabled` → `UserMCPDisabled[name]`。引擎：`root/.codebuddy.json` 用 `encoding/json` 解析（含注释解析失败 → 当作不存在，静默），顶层 `mcpServers` 并入 `UserMCP`、`disabledMcpServers` 并入 `UserMCPDisabled`，`projects[cwd].mcpServers/disabledMcpServers` 并入 `ProjectMCP/ProjectMCPDisabled`；对索引里每个不同 `cwd`：`<cwd>/.mcp.json` 不存在则 `<cwd>/mcp.json`，其 `mcpServers` 并入 `ProjectMCP[cwd]`。
     g. 记忆：`root/memory/*_memory.md`（跳过 `.bak`）→ `memoryBlock` 非空才算（解析：优先 `RAW_JSON_START … RAW_JSON_END` 之间 JSON 的 `memoryBlock`，退化取 `## Memory Block` 到 `---` 之间的正文）→ scope=global；`root/memories/global/*.md` → global；`<cwd>/.workbuddy/memory/*.md`（cwd 来自索引，目录须存在；空文件跳过）→ scope=project，ProjectRoot=cwd。
     h. 计划：`root/plans/*.md` → `Plans`（`claudePlan{Name: stem, Path}`）。
     i. 全局指令：`root/AGENTS.md` 存在且非空则记路径（不存在则空）。
   - `workbuddySourceCounts(root) (sourceCounts, error)`：Sessions = 非 Deleted 且有转录的会话数；Subagents；Memories = len(Memories)；HistoryLines = 0；MCPServers = len(UserMCP)+len(PluginMCP 的服务器)+Σ ProjectMCP。
3. `codex.go:338` 把 `openCodexSnapshot` 的主体抽成 `openSQLiteSnapshot(path, prefix string) (*sql.DB, func(), error)`（`os.MkdirTemp("", "forebrain-migrate-"+prefix+"-")`），`openCodexSnapshot` 变为一行转调；`copyFile`（:562）复用。
4. 测试 `source_test.go`：`TestDetectSourcesWithOverrides`（:81）暂不动（Step 5 改）；新增 `TestValidateSourceRootWorkBuddy`（临时目录含 `projects/` 与 `workbuddy.db` 通过；空目录报 `holds none of the markers of a WorkBuddy install`）与 `TestSourceRootPromptWorkBuddy`（label/def）。新建 `workbuddy_test.go`：`TestWorkBuddyRootAtPrefersOverrideAndEnv`（`t.Setenv("WORKBUDDY_CONFIG_DIR", …)` + `workbuddyRootOverride`，模式同 claude 测试）。所有新测试名统一用 `WorkBuddy`（大小写一致），Done criteria 的 `-run 'WorkBuddy'` 才能全部命中。

**Verify**：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/migrate -count=1 -run 'Source|WorkbuddyRoot|Codex'` → ok（`openCodexSnapshot` 等价重构由 Codex 既有测试护住）；`gofmt -l pkg/migrate` 无输出。

### Step 2：转录解析器（新建 `workbuddy_parse.go` + `workbuddy_parse_test.go` + 夹具）

1. 记录类型（联合结构，未知字段忽略）：
   ```go
   type workbuddyRecord struct {
       Type, ID, ParentID, LogicalParentID string  // json: type, id, parentId, logicalParentId
       Timestamp int64                         // json: timestamp（毫秒）
       Cwd, SessionID, Role, Name, CallID string  // json: cwd, sessionId, role, name, callId
       Arguments string                         // json: arguments（JSON 字符串）
       Status   string
       Content  []workbuddyBlock                // json: content
       RawContent []struct{ Type, Text string } `json:"rawContent"`
       AITitle  string                          `json:"aiTitle"`
       Message  *struct {
           Model string
           Usage *claudeUsage `json:"usage"`
       } `json:"message"`
       ProviderData *workbuddyProviderData `json:"providerData"`
   }
   type workbuddyBlock struct{ Type, Text, BlobPath, MIME string } // json: type, text, blob_path, mime
   type workbuddyProviderData struct {
       MessageID string `json:"messageId"`   // 同一轮的 reasoning/function_call 共享，思考去重键
       Model, Reasoning string
       IsMeta, IsCompacted bool
       CompactionTrigger string `json:"compactionTrigger"`
       ToolResult *struct {
           Content  json.RawMessage
           Title    string
           SubAgent *struct{ SessionID string `json:"sessionId"` } `json:"subAgent"`
       } `json:"toolResult"`
   }
   ```
2. `parseWorkBuddyTranscript(ctx, path, sessionID string, onBadLine func()) (*parsedSession, error)`：循环体照抄 `parseSessionFile`（parse.go:163-204：`bufio.NewReaderSize(file, 1<<20)`、`ctx.Err()`、`json.Unmarshal` 失败计坏行、`lastTs` 单调），`ts := rec.Timestamp/1000`，为 0 时 `lastTs+1`。按 `type`：
   - `ai-title`：`Title = strings.TrimSpace(rec.AITitle)`。
   - `message`：
     - `providerData.isCompacted` → **立即**产出边界行（不等待下一行）：`parsedRow{Role: llm.RoleSystem, Content: "compact boundary (migrated) trigger " + compactionTrigger, MessageID/SourceUUID: rec.ID, IsBoundary: true, boundary: state.CompactBoundaryPart{Trigger, Strategy: "migrated", SummarySource: "migrated", ReplacementHistory: []llm.Message{llm.UserMessage(llm.Text(state.CompactSummaryPrefix + "\n\n" + strings.TrimSpace(text)))}}}`，`PartsJSON = state.PartsJSONWithCompactPart(...)`（照 `flushBoundary` parse.go:545-566）；`text` = 该行 `content[]` 全部 `input_text` 拼接，**原样**。同一行不再产出用户行。
     - 否则 `role=="user"`：`msg := llm.UserMessage()`，`msg.IsMeta = providerData.isMeta`；对每个块：`input_text` → `llm.Text(block.Text)`（原样，不剥任何包装）；`image_blob_ref` → `os.ReadFile(block.BlobPath)` 成功则 `llm.ImageBase64(block.MIME, base64.StdEncoding.EncodeToString(body))`，失败则跳过该块。`firstUserText` 取 `msg.TextContent()` 首条（只用于标题兜底）。行：`parsedRow{Role: llm.RoleUser, Content, MessageID: rec.ID, SourceUUID: rec.ID, PartsJSON: state.MessagePartsJSON(msg, content), CreatedAt: ts}`。
     - `role=="assistant"`：每个 `output_text`（TrimSpace 非空）→ assistant 行（范本 `assistantRecord` parse.go:472-482），`Model = firstNonEmpty(providerData.Model, Message.Model)`，`UsageJSON = usageJSON(Message.Usage)`。`MessageID`：首块 `rec.ID`，第 i≥1 块 `rec.ID + "-" + strconv.Itoa(i)`——每行唯一，因为 `appendSessionDelta` 按 `message_id` 去重（sessions.go:27 `migratedMessageIDsSelectSQL` 取 DISTINCT、:660 只插 `!existing[MessageID]` 的行）；这与 Claude 侧同 UUID 多行（parse.go:459-482）的既有差异是有意的（本机多 `output_text` 行为 0，只有夹具会触发）。
   - `reasoning`：`text = strings.Join(rawContent[].text, "\n")`，非空 → `Role: "reasoning"` 行（范本 parse.go:459-471），`MessageID = rec.ID`；把 `providerData.MessageID` 记入 `reasoningSeen`。
   - `function_call`：若 `providerData.Reasoning` 非空且 `providerData.MessageID` 不在 `reasoningSeen` → 先追加一条 reasoning 行（`MessageID = rec.ID + "-reasoning"`），并把该 MessageID 加入 `reasoningSeen`（去重键是 `messageId`：同一轮多次调用共享同一 `messageId`，避免重复思考）。然后照 `toolUseRow`（parse.go:489-514）产出工具调用行：`stepID = rec.CallID`，`toolCalls[stepID] = toolCallIdent{Name, Arguments: json.RawMessage(rec.Arguments)}`，`buildToolMeta(name, args, "")`，`llm.AssistantMessage(nil, llm.ToolCall{ID: stepID, Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: mapToolName(name), Arguments: canonicalArgs}})`，`Model/UsageJSON` 同上。
   - `function_call_result`：`body = output.text`（`output` 为数组时拼各 `text`）；若正文匹配 `Full output saved to: <绝对路径>`（新助手 `workbuddyPersistedPath(text) string`，取该行到行尾的路径，仅接受以 `/` 开头者）且文件可读 → `body = 文件内容`（与 Claude 侧 `blockText` 内联 sidecar 同义）。`display = body`；`providerData.ToolResult.Content` 是字符串时 `display` 用它（与 Claude 侧 `toolUseResultBody` 的优先级一致），`Summary = firstLine(display)`；行照 `toolResultRow`（parse.go:396-427）：`Role: llm.RoleTool, ToolStepID: stepID, ToolMetaJSON: marshalToolMeta(buildToolMeta(ident…))`。`status:"incomplete"` 不特殊处理（结果存在即可；缺失结果由不变量补取消行）。
   - `session-meta`、`file-history-snapshot`、`credit-usage` 与任何未知 `type`：跳过，不计数不报告。
   - 聚合：`observeAggregate`（parse.go:324）的逻辑复用（FirstSeen/LastSeen/Cwd/PromptTok/CompletionTok 按 `Message.Usage` 累加）；`GitBranch` 空。
   - 收尾与 `parseSessionFile` **同序**（parse.go:199-203）：标题兜底 → `finalizeInvariants()` → `rebuildIndexes()` → `applyWindows()`。标题兜底：`Title` 为空时取 `firstUserText` 里 `<user_query>…</user_query>` 的内文（本机首条用户消息 56/56 带包装，直接取全文会让标题以 `<system-reminder` 开头）；无该标签再用全文；`fallbackTitle(text, sessionID)` 截 40 字。存储正文仍逐字原样（不违裁决 1）。
3. `toolmap.go`：加 `"TaskGet": "session_todo"`、`"ViewImage": "read_file"`；`toolmap_test.go` 加两条断言。
4. 夹具 `pkg/migrate/testdata/workbuddy/`（**手工按 A2 写，不复制用户真实数据**）：
   ```
   projects/Users-tmp-proj/sid-0001.jsonl          # 含：session-meta ×2、user message(含 <system-reminder>+<user_query> 原样)、file-history-snapshot、ai-title、reasoning(rawContent)、function_call(Read, providerData.reasoning, messageId 同上一条 reasoning)、function_call_result(Read)、function_call(Bash)、function_call_result(Bash, <persisted-output> 指向 <sid>/tool-results/call_b.txt)、assistant output_text、cmp 压缩行(<cb_summary>)、其后 user+assistant+function_call(无结果→应补取消行)、image_blob_ref 用户消息(指向 testdata/blobs/aa/pixel.png)、isMeta user 行、credit-usage、坏 JSON 一行
   projects/Users-tmp-proj/sid-0001/subagents/agent-aaaa.jsonl   # 首行 user 任务说明 + assistant + Agent 类型标记(providerData.agent="Explore", isSubAgent)
   projects/Users-tmp-proj/sid-0001/tool-results/call_b.txt
   blobs/aa/pixel.png                               # 1×1 PNG，测试里用字节常量写
   ```
   路径里的 blob 绝对路径由测试在 `t.TempDir()` 复制夹具后按 A2 用 `blob_path` 重写（夹具文件里放占位 `__ROOT__`，测试替换）。
5. 测试 `workbuddy_parse_test.go`：
   - `TestParseWorkBuddyMapsRecordTypes`：角色计数（user/assistant/reasoning/tool 各若干）、工具调用与结果按 `callId` 配对、`Model=="step-5"`、`UsageJSON` 含 `input_tokens`、用户行 `Content` **逐字等于**夹具 `<system-reminder>…<user_query>你好</user_query>` 全文（钉住 owner 裁决 1）、**`Title=="你好"`**（兜底取 `<user_query>` 内文；夹具的 `ai-title` 行另用 `TestParseWorkBuddyTitleFromAiTitle` 钉住 `aiTitle` 优先）、persisted 输出已内联为 `call_b.txt` 内容、`onBadLine` 被调 1 次、`session-meta/file-history-snapshot/credit-usage` 零行、`providerData.reasoning` 与前一 `reasoning` 行同 `messageId` 时**不**重复、多 `output_text` 行的 `MessageID` 互不相同。
   - `TestParseWorkBuddyImagePartEmbeddedFromBlob`：PartsJSON 含 `image` 部分且 base64 解码等于 PNG 字节。
   - `TestParseWorkBuddyCompactBoundarySelfContained`：恰 1 条 `IsBoundary` 行，`boundary.ReplacementHistory[0]` 为 user 且含 `state.CompactSummaryPrefix` 与摘要正文，`Trigger=="pre_message_threshold"`，`applyWindows` 后 `WindowNumber==1`、`WindowID` 非空、`initialWindowID` 非空。
   - `TestParseWorkBuddyOrphanCallAnsweredWithCancelledResult`：无结果的调用后紧跟 `Role: tool, ToolStepID==该 callId` 的行，`Content == migratedCancelledNote`。
   - `TestParseWorkBuddyTimestampsMillisecondsMonotonic`：`CreatedAt` 等于毫秒/1000；缺时间戳的行取上一行 +1。
   - `TestParseWorkBuddySubagentRowsCarryNoParentSidechain`：子代理文件解析后首行为 user、`providerData.isSubAgent` 不影响行、行内 `sessionId` 被忽略（`parsedSession.SessionID` 等于传入的参数）。

**Verify**：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/migrate -count=1 -run 'WorkBuddy|ToolName|ToolMap'` → ok；`gofmt -l pkg/migrate` 无输出。

### Step 3：单元展开与资产写入（新建 `workbuddy_assets.go` + `workbuddy_assets_test.go`）

1. `workbuddyUnits(data *workbuddyData, opts *Options) []sessionUnit`（范本 `codexUnits` codex_assets.go:30-103 与 `claudeUnits` sessions.go:391-440）：
   - 父：`TargetID: claudeSessionTarget(sid)`，`Title: firstNonEmptyStr(CustomTitle, Title)`（索引有则覆盖），`Cwd: firstNonEmptyStr(index.Cwd, session.Cwd, project.RealPath)`，`FirstSeen/LastSeen: CreatedAt/1000, UpdatedAt/1000`。**`Deleted` 的会话不是候选**（不进 units、不进报告）。
   - 子：`AgentID = stem`（`agent-<uuid>`），`TargetID: claudeSubagentTarget(sid, agentID)`，`ParentID: 父 TargetID`，`IsChild: true`，`Cwd: 父.Cwd`，`Title: agentDescriptions(父 Path)[agentID]`——`agentDescriptions(path) map[string]string` 流式扫父转录，把 `function_call{name:"Agent"}` 的 `arguments.description` 与其后同 `callId` 的 `function_call_result.providerData.toolResult.subAgent.sessionId` 配对（范本 `subagentMeta` 的替换）。父转录没有对应 `Agent` 结果的子文件（本机 1 个）Title 为空，走转录兜底。
   - `OnlyProject` 过滤（`memory.ProjectRoot` 比较）+ Codex 同款"父被过滤掉则清空 ParentID/IsChild"修正；最后 `orderUnitsParentsFirst`。
2. `assets.go`：`importMemoryNote(backend, scope, file, origin string, now)`，尾注改为 `"---\norigin: " + origin + " memory " + filepath.Base(file) + suffix`；唯一调用点 :202 传 `"claude-code"`。
3. `importWorkBuddyMemories(ctx, data, opts, progress) ([]MemoryOutcome, error)`：结构照 `importMemories`（assets.go:143-220）：`memory.ResolveRootsForAgent(opts.AgentWorkspace)`；global 条目 → `memory.AdHocNoteScopeGlobal`（范本 `importCodexGlobalInstructions` codex_assets.go:252-263）；project 条目 → `memory.ProjectScope(memory.ProjectKey(ProjectRoot))`（OnlyProject 时只保留匹配 `opts.CurrentProjectRoot` 的）。dry-run 用 `planMemoryNote` 的存在性检查算 `Written/Skipped`（命名 `<mtime>-<slug>.md`，与 Claude 一致）。用户 profile 记忆的笔记正文 = `# WorkBuddy user memory\n\n<memoryBlock>\n\n---\norigin: workbuddy memory <uid>_memory.md\n`（走 `backend.AddAdHocNote(scope, filename, body)`）。最后追加全局指令：`globalInstructionsNote("workbuddy", "AGENTS.md", data.Root, body, opts.now())`（路径为空 → 不追加任何 outcome）。
4. `importWorkBuddySkills(data, opts, progress)`：`importWorkBuddySkills = importSkillsFrom(append(append([]claudePluginSkill{}, data.UserSkills...), data.PluginSkills...), opts, progress, nil)`（notes=nil：没有要说明的）。
5. `importWorkBuddyPlans(data *workbuddyData, opts *Options, progress func(Progress)) []PlanOutcome`——**只读 `data`，不接解析结果**（fast-path 命中的会话不会被重新解析，若依赖 `parsed` 会在重跑时把同一计划再写一份到未作用域根，范本 Claude 的 `planSlugSessions(data)` assets.go:1061 同样只读 `data`）。对每个 `data.Plans`：按 Encoded/SessionID 顺序流式扫 `data.Projects[].Sessions[].Path`（读法同 `agentDescriptions`），首个任一 `function_call.arguments` 或 `message.content[].text` 含 `filepath.Base(plan.Path)` 的会话给出 `projectRoot = memory.ProjectRoot(firstNonEmptyStr(index.Cwd, session.Cwd, project.RealPath))`、`projectKey = memory.ProjectKey(同)`、`sessionID = claudeSessionTarget(sid)` → `writeExtractedPlan(workspace, projectRoot, projectKey, sessionID, plan.Name, normalized, opts.DryRun)`；无命中 → `writeExtractedPlan(workspace, "", "", "", …)`（未作用域根，范本 assets.go:1039）。正文规范化同 :1036。同一会话被多个计划命中各自独立；同一计划只归属首个命中会话。
6. `importWorkBuddyUserMCP(data, opts) ([]MCPOutcome, []string, error)`：结构照 `importCodexUserMCP`（codex_assets.go:271-330），候选 = `UserMCP ∪ 各 PluginMCP.Servers`，去重按名字（先 UserMCP）。映射不另起炉灶：先 `cfg := convertMCPServer(name, server)`（assets.go:555，已做 `sse→sse`、`http/streamable-http→streamable_http`、有 command→`stdio` 的归一），再对 `cfg.Command`、`cfg.Args` 各项、`cfg.Env` 各值把 `${CODEBUDDY_PLUGIN_ROOT}` 替换为 `installPath`（插件条目；用户条目 installPath 为空、不替换）；`disabled` 时 `enabled := false; cfg.Enabled = &enabled`（包里没有 `ptr` helper，codex.go:492 就是这个写法）；`cwd`、`timeout` 不在 `rawMCPServer` 里，天然丢弃。Status 一律 `"written"`，Detail 用 `describeMCPServer(展开后的 rawMCPServer)`（assets.go:580，产出 "runs …"/"connects to …"），禁用加 `" (disabled at the source)"`。同名已存在 → `"skipped", "an entry with this name is already configured; not overwritten"`。`notices` 与 Codex 同款：真有条目写入时追加一条 `"written MCP entries take effect for new sessions only"`（说的是已导入内容的生效时机，不违反总则）。
7. `importWorkBuddyProjectMCP(data, opts, progress) ([]MCPOutcome, []ProjectWrite)`：对每个 cwd：`ProjectMCP[cwd]` 各条 → `appendProjectMCPServer(cwd, entry, opts)`（codex_assets.go:679），`ProjectWrite{Path: cwd, Unloaded: projectUnloaded(opts.Home, cwd)}`；仅当有 written/up-to-date 条目才产出 ProjectWrite。
8. 夹具与测试（`workbuddy_assets_test.go`，`buildFixtureWorkBuddyHome(t)` 范本 `codex_test.go:26-120`：目标库 `state.Open(ctx, <tmp>/state_5.sqlite, nil)`，`Options{Home, AgentWorkspace, ConfigPath, DB, InputHistoryPath, Now}` 固定时钟）：
   - 夹具根（`t.TempDir()/.workbuddy`）：Step 2 的 `projects/` 树（两个 encoded 目录：`Users-tmp-proj`、`Users-tmp-other`）+ 子代理 1 份；`workbuddy.db` 用 `sql.Open("sqlite3", path)` 建 `sessions(id TEXT PRIMARY KEY, cwd TEXT, title TEXT, custom_title TEXT, created_at INTEGER, updated_at INTEGER, deleted_at INTEGER)` 并插 4 行（sid-0001 有标题、sid-0002 custom_title、sid-0003 `deleted_at` 非空且有转录、sid-0004 无转录）；`skills/improve/SKILL.md`；`memory/uid_memory.md`（RAW_JSON 里 memoryBlock 非空）与 `.bak`；`memories/global/g.md`；`Users-tmp-proj/memory/MEMORY.md`；`plans/toasty-forging-babbage-Ab12Cd_E.md`（正文含在 sid-0001 某条 assistant 文本里）；`mcp.json`（stdio 条目 + sse 条目 + `disabled:true` 条目）；`plugins/known_marketplaces.json`（`wb-builtin` isBuiltIn true、`ext-mk` 无）；`settings.json`（`enabledPlugins`：`p1@ext-mk:true`、`docx@wb-builtin:true`）；`plugins/cache/ext-mk/p1/1.0.0/{.mcp.json(command 含 ${CODEBUDDY_PLUGIN_ROOT}), skills/s1/SKILL.md}`；`plugins/cache/wb-builtin/docx/9.0.0/skills/s9/SKILL.md`；`<proj>/.workbuddy/memory/2026-12-01.md`（proj 为临时项目目录，db cwd 指向它）。
   - `TestWorkBuddyUnitsParentsFirstAndDeletedExcluded`：units 顺序父先子后、`TargetID` 形状 `cli-<sid>`/`cli-<sid>-agent-<uuid>`、子 `Title=="描述"`、`Cwd` 继承父、sid-0003 不在、sid-0004 不在；`OnlyProject` 只剩 `Users-tmp-proj` 的。
   - `TestWorkBuddySourceCountsMatchesFixture`。
   - `TestImportWorkBuddyUserMCPExpandsPluginRootAndKeepsDisabled`：dry-run 零写；真跑后 `agents` 段 3 条：stdio 条目 command 已展开为 installPath、sse 条目 `Transport=="sse"`、disabled 条目 `Enabled!=nil && !*Enabled`；`timeout` 不在任何字段；`cwd` 未写。
   - `TestImportWorkBuddyMemoriesWritesGlobalAndProjectNotes`：dry-run 报 Written 但目录无文件；真跑后 global 根 `extensions/ad_hoc/notes/` 多出 2 个（profile + g.md）、项目根多出 2 个（MEMORY.md + 日志）、尾注含 `origin: workbuddy memory`；空 `memoryBlock` 的 profile 不产出 outcome。
   - `TestImportWorkBuddySkillsCopiesUserAndExternalPluginOnly`：`<Home>/skills/` 出现 `improve`、`s1`，**没有** `s9`；outcome 里没有名字含 `docx`/`s9` 的行。
   - `TestImportWorkBuddyPlansAttributeByTranscriptMention`：计划落在 `state.PlanDir(<proj>, workspace)` 下，`SessionID=="cli-sid-0001"`；无归属的计划落未作用域根；**再调一次**：全部 `up-to-date`、`SessionID` 不变、未作用域根下没有该计划、计划目录文件总数不变。
   - `TestImportWorkBuddyProjectMCPWritesProjectFile`：夹具 `<proj>/.mcp.json` 一条 stdio → `report.Projects` 恰 1 项（Path==<proj>，`Unloaded` 来自 `projectUnloaded`），`<proj>/.forebrain/mcp_servers.yaml` 含该条目；dry-run 不写文件。

**Verify**：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/migrate -count=1` → ok（含 Claude/Codex 全部既有测试，证明两处等价重构无回归）；`gofmt -l pkg/migrate` 无输出。

### Step 4：编排、分派、进度、端到端（`plan.go`、`progress.go`、`ledger.go`）

1. `progress.go`：`workbuddyStageOrder(opts)` = `enabledStages(opts, []string{"sessions", "memories", "consolidating", "skills", "plans", "mcp"})`。
2. `plan.go`：
   - `RunSource`/`PlanSource` 加 `case KindWorkBuddy`。
   - `PlanWorkBuddy`（同 `PlanCodex` :186 的 DryRun 包装）。
   - `RunWorkBuddy(ctx, opts, progress)`：`validate` → `root := workbuddyRootAt(opts.SourceRoot)`，空则 `fmt.Errorf("WorkBuddy's data directory (~/.workbuddy or $WORKBUDDY_CONFIG_DIR) was not found")` → `withPercentProgress(progress, workbuddyStageOrder(opts))` → `discoverWorkbuddy` → `report := &Report{Source: KindWorkBuddy, SourceRoot: root, DryRun: opts.DryRun}` → `SkippedCategories` 只按 `Only` 收集（类别表同 stage order）→ sessions：`units := workbuddyUnits(data, opts)`；`ledger = newUnitLedger(ctx, opts, string(KindWorkBuddy))`；`importUnits(ctx, units, parseWorkBuddyTranscript, opts, progress, ledger)`（同 `RunClaude` :385；**不用** `importUnitsCapture`——计划归属不依赖解析结果，fast-path 命中的会话不该被重新解析）→ memories（含整合门槛，照 :435-447）→ skills → plans：`importWorkBuddyPlans(data, opts, progress)` → mcp：`importWorkBuddyUserMCP` + `importWorkBuddyProjectMCP` → `reportOrphanedMigratedSessions`。**不**追加任何关于未导入类别的 notice。
   - `Plan.Text`（:280）：`Input history` 行改为仅当 `p.HistoryLines > 0` 打印。
   - `writeImportNotes`（:294-312）导语按来源取名词，否则 WorkBuddy 的项目文件段会打出 "permission rules"（违反裁决 3）：`what := "MCP servers and permission rules"; if source == KindWorkBuddy { what = "MCP servers" }`，`fmt.Fprintf(b, "  %s's %s %s into a .forebrain folder in each project below. The copies load in new sessions only, …", name, what, copied)`；Claude/Codex 文本字节不变。
   - `ledger.go:259 settledPlans`：WorkBuddy 走默认空切片，无需改；在其注释加一句 "Claude and WorkBuddy plans are file copies"。
3. `doc.go`：包注释 "Both sources" 改 "All three sources"，文件清单加三行（`workbuddy.go` 发现、`workbuddy_parse.go` 转录、`workbuddy_assets.go` 资产）。
4. 测试 `plan_test.go` / `workbuddy_assets_test.go`：
   - `TestRunSourceDispatchesWorkBuddy`：`RunSource(ctx, "workbuddy", …)`/`PlanSource` 不再返回 `unknown migration source`；`"workbuddy "` 带空格也命中（`strings.TrimSpace` 已有）。
   - `TestRunWorkBuddyImportsEverythingAndIsIdempotent`（范本 `TestRunCodexImportsEverythingAndIsIdempotent` codex_test.go:124）：dry-run 零写（状态库无 migrated 行、skills 目录不存在、配置段为空、计划目录不存在）；真跑：`fb_sessions` 里 `origin='migrated'` 行数 = units 数、子行 `parent_session_id` = 父 id、所有行 `project_id` 非空、`fb_messages` 行数 = `report.MessageRows`、`fb_migration_units` 有 `source='workbuddy'` 的行；再跑：全部 `StatusSkipped` 且 `Reason==reasonUnchangedSinceLastRun`，`MessageRows==0`，`report.Plans` 全部 `up-to-date` 且 `SessionID` 与首跑相同，`state.PlanDir("", workspace)` 下没有该计划，计划目录文件总数不变；给 sid-0001.jsonl 追加一行 user message 并 `os.Chtimes` 改 mtime 后再跑：该会话 `StatusUpdated`、`Messages==1`，其余仍 fast-path。
   - `TestRunWorkBuddyReportMentionsOnlyImported`：`report.Text()` 与 `plan.Text()` 不含 `docx`、`s9`、`SOUL`、`sandbox`、`timeout`、`permission rules`、`Input history`、`Language servers` 任一子串；`report.Notices` 不含上述任一子串（允许且仅允许 "written MCP entries take effect for new sessions only"）。
   - `TestRunWorkBuddyProjectFilesNoteOmitsPermissionRules`：夹具 `<proj>/.mcp.json` 一条 stdio；真跑后 `len(report.Projects)==1`，`plan.Text()` 含 `WorkBuddy's MCP servers are copied`、不含 `permission rules`；同一夹具跑 `PlanClaude` 的既有测试文本不变（`plan_test.go` 的黄金断言仍绿）。
   - `TestRunWorkBuddyConsolidatesOnlyWhenNotesWritten`：首跑 `Consolidation` 记录回调被调 1 次；把 fixture 的记忆文件清空后重跑 → `"not run — no new notes"`。
   - 不写"无 cwd 会话被拒"的 WorkBuddy 用例：`workbuddyUnits` 的 `Cwd` 三级兜底（索引 → 转录 `cwd` → 真实路径退化）永不为空，该路径经正常发现不可达；它测的是既有 `importProjectRoot`，已由 Claude/Codex 测试覆盖。

**Verify**：包测试 + 架构门禁（Commands 表）→ ok；`git status --porcelain pkg/architecture/testdata/graph.json` 无输出；`gofmt -l pkg/migrate` 无输出。

### Step 5：暴露给 picker、TUI 文案、文档

1. `source.go`：`DetectSources(claudeHome, codexHome, workbuddyHome string)`，在 Codex 行之后追加 `SourceInfo{Kind: KindWorkBuddy, Title: "WorkBuddy", Detected: true, Available: true, Description: sourceSummary(root, workbuddySourceCounts)}`（顺序 Claude → Codex → WorkBuddy）。注释补一句根目录覆盖。
2. 调用点：`pkg/tui/commands.go:3115` → `migrate.DetectSources("", "", "")`；`:3117-3119` 文案改为 `"No migratable agent found: none of Claude Code (~/.claude), Codex (~/.codex) or WorkBuddy (~/.workbuddy) is installed on this machine."`。`source_test.go` 的 5 处调用（:96/:108/:118/:131/:150）补第三参数；`TestDetectSourcesWithOverrides` 加 WorkBuddy 分支（临时目录含 `projects/`）。**注意**：该测试把三个 override 置空后会落到 `$WORKBUDDY_CONFIG_DIR`/`~/.workbuddy`，而本机真实存在 `~/.workbuddy`——凡是断言来源个数或顺序的调用，都用 `t.Setenv("WORKBUDDY_CONFIG_DIR", filepath.Join(dir, "missing"))` 把真实安装屏蔽掉（`workbuddyRootAt` 镜像 `claudeRootAt` :218-223，env 指向不存在的目录返回 ""），否则 `len(sources) != 2` 之类的断言会因第三行而红；Codex 那一行靠显式传参覆盖，不要指望 env（`DefaultSourceRoot(KindCodex)` 对 `$CODEX_HOME` 不 Stat）。`TestDetectSourcesCountsEveryHomeAlike`（:127-157）扩到三源同形：给它传第三个夹具根而不是屏蔽；其现有断言 `strings.Contains(row.Description, "input-history line")`（:138）对 WorkBuddy 必红（HistoryLines=0），改为只对 Claude/Codex 行断 `input-history line`，WorkBuddy 行断 `session`、`subagent transcript`、`memor`；memories 计数含非空 profile。
3. 文档：`README.md:57-59` 改为 "imports your Claude Code, Codex or WorkBuddy history"；`:105` "Coming from Claude Code, Codex or WorkBuddy? Run `/migrate`."；`:127` 命令表行不变（已通用）。`FOREBRAIN.md:152`：首句改为 "imports Claude Code's, Codex's or WorkBuddy's on-disk history"，并在该段末尾加一句：WorkBuddy 的差异——行格式独立（`pkg/migrate/workbuddy.go` 文件头有格式说明）、用户级 MCP 读 `~/.workbuddy/mcp.json` 与 `.codebuddy.json`、项目级读 `<cwd>/.mcp.json`、已启用的非内置插件贡献技能与 MCP、记忆来自 `memory/*_memory.md`、`memories/global/`、`projects/<encoded>/memory/` 与 `<cwd>/.workbuddy/memory/`；没有输入历史与语言服务器类别；报告只列已导入内容。
4. `pkg/tui/commands_test.go`：`grep -n 'neither Claude Code' pkg/tui/*_test.go` 目前无命中，没有旧文案要同步；新增 `TestMigrateNoSourcesMessageNamesAllThree`。夹具要点：`pkg/migrate` 的三个 `*RootOverride` 是未导出变量，`pkg/tui` 测试改不到；`DefaultSourceRoot(KindCodex)` 对 `$CODEX_HOME` 不 Stat 直接返回，`DetectSources` 的 Codex 分支也不查存在——所以清环境变量屏蔽不掉 Codex，唯一可行的是让 `os.UserHomeDir()` 报错（三家 `*RootAt` 与 `DefaultSourceRoot` 都在它出错时返回 ""）：`t.Setenv("HOME", "")` 并清空 `CLAUDE_HOME`/`CODEX_HOME`/`WORKBUDDY_CONFIG_DIR`（Windows 读 `USERPROFILE`，`runtime.GOOS=="windows"` 时 `t.Skip`）。`handleMigrate` 先做 `c.session.(migrateSession)` 断言（commands.go:3107），`fakeSession`（run_test.go:635）没有那三个方法，需包一层：
   ```go
   type migrateFakeSession struct{ *fakeSession }
   func (s *migrateFakeSession) BuildMigrateOptions(bool, string, string) *migrate.Options { return nil }
   func (s *migrateFakeSession) PreviewMigrationAsync(context.Context, *migrate.Options, func()) {}
   func (s *migrateFakeSession) RunMigrationAsync(context.Context, *migrate.Options) {}
   ```
   控制器与渲染缓冲的构造范本 `newMemoryImportController`（chat_session_test.go:22693）；断言渲染帧 Content 含 `WorkBuddy (~/.workbuddy)`。

**Verify**：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/migrate -count=1 -run 'Detect|Source'` → ok；`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -v -run 'Migrate' | grep -c '^--- PASS'` → ≥ 1；`grep -n "neither Claude Code" pkg/tui/commands.go` 无输出；`grep -n "WorkBuddy" README.md FOREBRAIN.md` 各 ≥1。

### Step 6：全量门禁

**Verify**：Commands 表全部行（gofmt、vet、`./pkg/migrate` 包测试、`./pkg/architecture`、`./pkg/tui -run Migrate`、构建）→ 全部期望结果；`git diff --stat 5aaf4a69 -- pkg cmd` 的文件集 ⊆ Scope 的 In scope 列表。

### Step 7：真机验收（本机 WorkBuddy 数据，只读；forebrain 侧用隔离 home）

1. 读 `.forebrain/skills/run-forebrain/SKILL.md`，用 `driver.sh` 起 TUI（隔离 `FOREBRAIN_HOME`、`FOREBRAIN_PEERS_DIR`；**绝不**用 `~/.forebrain`）。
2. `/migrate` → 选 **WorkBuddy**（第三行，描述形如 `/Users/doudou/.workbuddy 7 sessions 26 subagent transcripts N memories 1 skill`）→ 目录留空 → `All projects` → 预览（`From WorkBuddy (/Users/doudou/.workbuddy)`，`Conversations: 7, plus 26 subagent transcripts … messages`，`Skills: 1`，无 `Input history` 行）→ Enter。
3. 报告核对（`capture-pane`）：`Migrated from WorkBuddy`、`Conversations: 7 imported`（含 status=error 的 `7195f4b2…`，不含 deleted/空会话）、`Memories: ≥4 written`（4 份项目日志；profile 为空不计）、`Skills: 1 installed`、`MCP servers` 行不出现（本机 0 候选）、`Notes` 段不出现（本机 0 MCP 时没有任何 notice）。
4. 库核对（driver `db` 子命令，或 `sqlite3 <scratch home>/state/forebrain.state.sqlite`）：`select count(*) from fb_sessions where origin='migrated'` = 33（7+26）；`select count(*) from fb_sessions where origin='migrated' and project_id is null` = 0；`select count(*) from fb_migration_units where source='workbuddy'` = 33；抽查 `cli-7195f4b2-b312-4704-a569-f958d9311a78`：有 `tool_step_id` 以 `call_`/`chatcmpl-tool-` 开头的 tool 行、`role='reasoning'` 行、`model='step-5'` 行。
5. `/resume` 面板能看到导入会话并进入其一（标题为 WorkBuddy 的 `title`）；`/exit`。
6. 再跑一次 `/migrate` → WorkBuddy：报告 `Conversations: 0 imported … 33 already here`，`Memory consolidation: not run — no new notes`。
7. 记录：预览/报告两帧文本、第 4 步 SQL 输出，写进执行报告。

**Verify**：第 3–6 步逐条成立；验收前 `touch /tmp/fb-424-start && ls ~/.workbuddy | wc -l` 记下数字（起草时实测 61），验收后 `ls ~/.workbuddy | wc -l` 相同且 `find ~/.workbuddy -newer /tmp/fb-424-start | wc -l` = 0（`~/.workbuddy` 零写入；WorkBuddy 本身在运行时先退出它再测，否则它的日志会让 `-newer` 非零）。

## Test plan

- 新测试文件：`pkg/migrate/workbuddy_test.go`、`workbuddy_parse_test.go`、`workbuddy_assets_test.go`（用例见 Step 1/2/3/4）；扩展 `source_test.go`、`plan_test.go`、`toolmap_test.go`、`pkg/tui/commands_test.go`。
- 结构范本：`codex_test.go`（夹具 + 幂等/增量/父子绑定）、`parse_test.go`（行类型映射/边界）、`source_test.go`（覆盖与环境变量）。
- 覆盖：正常路径、子代理父子绑定、增量（未变 → fast path；增长 → 追加）、dry-run 零写、删除会话排除、压缩边界、孤儿调用补取消行、图片内嵌、persisted 内联、插件根展开、禁用 MCP、内置插件排除、计划归属与重跑幂等、项目文件导语不含权限、报告只列已导入、整合门槛。
- 验证命令：Commands 表「包测试」「TUI 子集」「架构门禁」。

## Done criteria

- [ ] `gofmt -l cmd pkg third_party plugins` 无输出
- [ ] `CGO_ENABLED=1 go vet -tags fts5 ./pkg/migrate ./pkg/tui`（带 PKG_CONFIG_PATH）exit 0
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/migrate -count=1` ok，且 `go test -tags fts5 ./pkg/migrate -count=1 -run 'WorkBuddy' -v | grep -c '^--- PASS'` ≥ 22（Step 1 ×3、Step 2 ×7、Step 3 ×7、Step 4 ×5）
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` ok；`git status --porcelain pkg/architecture/testdata/graph.json` 无输出
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -v -run 'Migrate' | grep -c '^--- PASS'` ≥ 1
- [ ] `grep -rn "neither Claude Code" pkg/` 无输出；`grep -n "WorkBuddy" README.md FOREBRAIN.md pkg/migrate/doc.go` 各 ≥1 命中
- [ ] `git status --porcelain` 中改动文件集 ⊆ In scope 列表；零 commit（`git log 5aaf4a69..HEAD` 在 worktree 分支上为空）
- [ ] Step 7 真机验收七条成立并附证据（预览帧、报告帧、SQL 输出）；`~/.workbuddy` 零写入
- [ ] `plans/README.md` 状态行已更新（评审方未接管索引时）

## STOP conditions

- Drift check 发现 `pkg/migrate/*.go`、`pkg/tui/commands.go`、`README.md`、`FOREBRAIN.md` 与 §B 摘录内容不一致。
- Step 0 基线门禁本身是红的。
- 真机 `~/.workbuddy/projects/*/*.jsonl` 的行格式与 A2 不符（例如 `timestamp` 不是整数、`type` 出现表外取值且承载对话内容）——停下并报告样本行（截断 400 字符）。
- `state.OpenReadOnly` 打不开 `workbuddy.db` 副本（例如 WorkBuddy 运行中 WAL 锁导致复制失败）：先重试一次；仍失败则报告 `sqlite3 -readonly` 的错误原文。
- 任一 Verify 两次合理修正后仍失败。
- 需要 `pkg/state` schema 变更、改 web/VS Code 面、或改 Claude/Codex 行为（两处等价重构除外）。
- 发现 "已启用的非内置插件" 在本机为 0 导致 Step 7 MCP 行为无法真机观察——不是 STOP：MCP 路径以 Step 3 的夹具测试为准，报告里写明"真机 0 候选"。

## Maintenance notes

- **格式漂移**：WorkBuddy 每次升级可能改行格式；`workbuddy_parse.go` 的未知 `type` 静默跳过，所以漂移的表现是"对话行数变少"而非报错。复核命令：`python3 -c` 统计 `projects/*/*.jsonl` 的 `type` 分布，与 `workbuddy.go` 文件头的表比对。
- **思考去重**依赖 `providerData.messageId`；若未来 WorkBuddy 不再在 `function_call` 上带 `reasoning`，去重集合为空、不重复。
- **增量盲点**：同一 `id` 的行被 WorkBuddy 改写（内容变、id 不变）时 `appendSessionDelta` 不会更新旧行；`session-meta` 周期重写会触发重解析但产出零行，属正常。
- **评审重点**：用户消息原样保留（owner 裁决）与 `<system-reminder>` 进入 forebrain 上下文是已知取舍；内置插件零提及（owner 裁决）——检查 `report.Notices`、`writeImportNotes` 导语与 `Plan.Text` 没有从别处带入未导入项；`importMemoryNote` 的 `origin` 参数化没有改变 Claude 笔记字节（`assets_test.go` 既有黄金断言）。
- **体量观察**：本机 10 个图片 blob 共 686 KB（最大 163 KB）、persisted 输出最大 217 KB，内联进 `fb_messages` 可接受；若将来 blob 变大，考虑 `image_blob_ref` 不内联而存路径（会破坏续聊可见性，需 owner 裁决）。
- **子代理 `sessionId`**：行内是子代理自己的 uuid，不是父的；会话身份一律来自 unit 的 TargetID，别改成读行内值。
- **后续可立**（本期刻意不做）：sandbox 规则/人设导入（owner 裁决不做）；`transport≠local` 云端会话；`~/.workbuddy-<n>` 多实例；`.codebuddy.json` 的 JSONC 容错解析；`workspace/sessions` 文件回滚备份。
