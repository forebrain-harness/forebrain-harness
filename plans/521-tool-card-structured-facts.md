# 521 — 工具卡结构化 facts 迁移程序（A–E 五阶段，禁止一次性执行）

> **Executor instructions**：这是五个独立执行阶段的程序，不是一个可一次性派发的 XL diff。operator 必须点名 521A/521B/521C/521D/521E 中的一阶段；每阶段使用独立 worktree、独立提交和独立 review，通过并合入 dev 后才能进入下一阶段。不得把后续阶段的删除/迁移顺手提前。遇到本阶段 STOP 条件立即报告。

## Status

- **Priority**: P1 · **Risk**: HIGH
- **Planned at**: dev `669681ee`，2026-12-16
- **Category**: tech-debt / migration
- **Depends on**: 518 先落；执行前当前工具卡 WIP 必须已经提交或由 owner 明确裁决。与 522 串行，522 等待 521E。
- **Worktrees**: `.worktrees/exec-521a-card-facts`、`exec-521b-web-facts`、`exec-521c-tui-notify`、`exec-521d-card-backfill`、`exec-521e-remove-body`，均位于主 worktree 下。

## Owner ruling 2026-12-16（终态零 legacy，按新库落地；覆盖下文 R3 / Legacy / 521D / 521E 的兼容表述）

- **终态零 legacy**：不保留任何 display body/summary 的 legacy 写入、解码字段、fallback 渲染或旧 formatter（`FormatToolStepResult`/`format*Step`/英文哨兵生产、`legacy_card_facts.go`、521D backfill 机制与 `fb_state_backfills` 表一并删除）。保留的只有：模型面（provider payload、`state.ParseMessage` 的 content/tool calls、`subagent_list/status/wait` progress JSON 逐字不变，`subagent_progress` 只做读取适配）、外部 wire 字段（keyed notification JSON、hook/channel 通知字段形状）。
- **按新库落地 + 清历史**：历史会话与会话相关数据全部清空，只保留配置性数据；不迁移、不保留旧行、读不懂的行直接丢弃（画不出卡就不画）。升级迁移 v39→v40：清空会话相关表、DROP `fb_state_backfills`；fresh schema 移除 `fb_state_backfills`。保留配置性表：`fb_projects`、`fb_project_channels`、`fb_config`、`fb_llm_models`、`fb_env_vars`、`fb_mcp_oauth`、`fb_cron_jobs`；其余会话/运行/历史/派生表全部清空（`fb_sessions`、`fb_messages`、`fb_file_changes`、`fb_rewinds`、`fb_session_ui_state`、`fb_session_model_state`、`fb_session_permission_state`、`fb_session_image_refusals`、`fb_session_prompt_state`、`fb_actions`、`fb_runs`、`fb_run_owners`、`fb_leases`、`fb_session_events`、`fb_run_waits`、`fb_llm_attempts`、`fb_files`、`fb_memory_stage1_outputs`、`fb_memory_jobs`、`fb_cron_runs`、`fb_heartbeats`、`fb_memory_index_files`、`fb_migration_units`、`fb_artifacts`、`fb_tasks`、`fb_task_executions`、`fb_file_read_states`、`output_records`）。
- **新写入 facts-only**：`llm.ToolDisplayState`、`state.toolDisplayPart`、`event` 三类 tool payload、gateway 历史 DTO 与前端消息类型中的 legacy display 字段（Body/Summary/DisplayBody/display_body/summary/header/header_parts 等仅由旧 body 派生的字段）删除；新事件/parts 只带 facts（`facts_json` / `display_facts` / `card_facts`）+ tool meta。旧 payload 无需 decode。
- **521D backfill 撤销**：已合入的 521D backfill worker/state 访问/`legacy_card_facts.go`/`fb_state_backfills` 与对应测试在 521E 中删除；`pkg/run/capture_test.go` 文件数 cap 随删除同步下调。
- **验证**：本期只要求 SQLite 验证（`scripts/test-db.sh` 的 PG/MySQL 不跑；三方言 schema/migration SQL 仍按仓库规则写齐并通过 DBX arm 架构测试，待有 Docker 环境再补跑）。`make build`/`make test`、Go focused/surfaces、frontend、VS Code、`go vet`、`gofmt` 必须全跑。
- **521E 修订后的范围**：A–D 已触达的全部文件族 + `pkg/state` schema/migration（**基线重置 v0 + 删历史迁移代码与测试 + 清死代码**，见「迁移基线重置 v0」裁决；不再写 v40 清库 migration）+ `pkg/gateway`（DTO/历史回放/事件页只读 facts）+ `pkg/tui`（replay/live/notify 只读 facts，删 legacy replay/派生 helper）+ `pkg/cardview`（按族 facts 正文渲染全部工具族，删对 `FormatToolStepResult` 的依赖）+ `pkg/run/subagent_progress.go`（仅 facts-only 读取适配，输出逐字不变）+ frontend/VS Code（ToolCallCard/useChatStream/api 等只读 facts，删 legacy fallback 与旧字段）+ `pkg/migrate`（导入写入 facts-only）+ 删除 `format*Step`/英文哨兵/`legacy_card_facts.go`/521D backfill 代码 + 一次性清库**临时脚本**（`scripts/`，非生产）。开工先列精确文件清单并做 drift，超出该族 STOP。
- **521E 验收**：新写入的任何 event/parts/DTO/前端消息不带 legacy display 字段（grep 验证，排除 external wire 与模型面文件）；`FormatToolStepResult`/`format*Step`/`legacy_card_facts.go`/backfill 代码与 `fb_state_backfills` 消失；cardview/TUI/gateway/frontend/VS Code 全部工具族正文与卡头只从 facts 渲染（旧 body 字段不再存在）；**schema 基线为 v0、历史迁移代码与测试已删、死代码清理、临时清库脚本在 scratch DB 证明（版本归 0 + 会话表空 + 配置保留）**；模型 payload、`state.ParseMessage` 模型输入/tool calls、`subagent_list/status/wait` progress JSON 与 `subagent_progress` 文案逐字不变（旧双写 fixture 不再使用：新增 facts-only 行驱动 progress 基线）；全部门禁 + SQLite 测试 + 三端真机 smoke。
- **Note**：521A–521D 的既有 Implementation Status 仅作历史记录；终态以本裁决 + 修订后的 521E 为准。

## Owner ruling 2026-12-16（迁移基线重置 v0；一次性清库走临时脚本；覆盖上文 v39→v40 迁移表述）

- **背景**：本项目仅开发者一人使用，无真实用户、尚未正式上线，必须按新库（当前 facts-only schema）设计与开发；历史升级路径无需保留。
- **一次性清库不进生产代码**：清空 state DB 会话/运行/历史/派生表的一次性操作写成**临时脚本**执行，不得作为生产 migration。上文「升级迁移 v39→v40 清空会话表」作废——v40 清库 migration（`migrateStateV39ToV40`/`migrateStateV39ToV40MySQL`/`migrateStateV39ToV40Postgres`/`execStateCleanupV40`/`stateTablesEmptiedV40`，commit `4da9a9cd`）从生产代码删除。
- **schema 基线重置 v0**：`stateSchemaVersion` 由 40 重置为 **0**；当前 `schema.sql`/`schema_mysql.sql`/`schema_postgres.sql`（facts-only 形状、无 `fb_state_backfills`）即 v0 初始化版本。fresh DB 执行 schema 后 stamp 0；`requireCurrentSchemaVersion`/read-only gate 以 0 为准。
- **删历史迁移代码与测试、清死代码**：`stateSchemaMigrations` 置空 `[]schemaMigration{}`；删除全部 `migrateStateV0ToV1`…`migrateStateV39ToV40` 实现及其**仅被迁移使用**的私有 helper/常量/类型（已核实的候选：`partsHaveToolDisplayV7`/`deniedToolDisplayPartV7`/`deniedRowUserFeedbackV7`/`sendCallOfSubagentEventV8`/`fbMessagesDDLV10`/`rebuildMessagesForRewoundV10`/`streamDeltaTypesV11`/`streamDeltaTextTypesV11`/`streamDeltaAnswerTypesV11`/`streamDeltaToolOutputV11`/`backupBeforeStreamDeltaMigrationV11`（含 `migrateStateSchema` 内 line ~3307 的无条件调用）/`fbCronJobsDDLV14`/`memoryRetractionScopeV27`/`batchMemoryRetractionScopesV27`/`rewriteStoredConfigV28`/state 侧 `formatBytes` 等）。删除 `schema_migrations_test.go`（3691 行）/`schema_dialect_test.go`/`rewind_test.go` 中全部历史升级测试（`TestStateV*UpgradesToV*`、`TestStateV0AndPrematureV1UpgradeThroughV3`、`TestFinishedV1File*`、`TestIntermediateV1File*`、`TestMigrateAwayStoredStreamDeltas`、`TestStateMigration*`、`TestStateV39UpgradesToV40*`、`Test*MigrationReachesAnOlderDatabase`、`TestStateMigrationMatchesFreshSchema` 等），保留并调整通用状态行为测试（fresh schema、`TestStateOpenIsIdempotentAtCurrentVersion`、`TestOpenRejectsStateDatabaseFromANewerBinary`、`TestReadOnlyOpenRejectsOutdatedSchema`、并发追加/首消息等）。**保留通用迁移框架**（version 读写/迁移锁/`stateSchemaMigrations` 空切片/dispatch loop/`requireDialectMigrations`/`requireNoForeignKeyViolations`/迁移后 VACUUM）作为未来 v0→v1 扩展点。**删除每个 helper 前必须 grep 确认无迁移外调用方**（注意 `formatBytes` 在 pkg/tool、pkg/cardview 各有同名本地函数，state 侧那个才是候选），有迁移外调用方则保留并在 NOTES 报告。
- **临时清库脚本契约**：一次性 ops 脚本（如 `scripts/reset-state-baseline.go`，`go run` 执行；非运行时迁移路径，不进 `pkg/state` 生产代码）打开 state DB，DELETE 会话/运行/历史/派生表（原 `stateTablesEmptiedV40` 清单，含 `fb_memory_fts`）、`DROP TABLE IF EXISTS fb_state_backfills`、把版本 stamp 重置为 0（SQLite `PRAGMA user_version=0`；MySQL/PG 写 `fb_schema_version`），保留配置表（`fb_projects`/`fb_project_channels`/`fb_config`/`fb_llm_models`/`fb_env_vars`/`fb_mcp_oauth`/`fb_cron_jobs`）。executor 在 **scratch DB** 上证明脚本正确（建当前形状库并 stamp 旧版本→跑脚本→版本 0 + 会话表空 + 配置表保留），**不得对 owner 真实 home 库执行**；脚本与运行说明交付 owner，由 owner 自行对真实库执行。
- **生产 open 旧库行为**：基线 0 后，旧版本（>0）库触发 `ErrStateSchemaNewer`；开发者跑临时脚本重置为 v0 后即可打开。无真实用户，无需旧库兼容路径。
- **架构测试同步**：`pkg/architecture/dialect_coverage.go` 的 `dialectAllowlist` 中 `pkg/state/schema_migrations.go` 条目理由更新为 dispatcher（仍用 PRAGMA/sqlite_master，allowance 保留）；`pkg/architecture/testdata/sqlite_sql_snapshot.json` 用 `go run ./scripts/sqlite-sql-snapshot` 重生成（删迁移语句改变快照）；`TestDialectMigrationsMustImplementEveryDialect` 随空迁移调整或保留（空切片平凡通过）；`TestStateTablesExistInEveryDialectSchema` 保持绿（fresh schema 已无 `fb_state_backfills`）。
- **验证**：本期只 SQLite（PG/MySQL 不跑，三方言 schema/arm 仍写齐过架构测试）。521E 验收的「v40 迁移清库」判据替换为「v0 基线 + 临时脚本 scratch 证明」。

## Why / owner rulings

当前引擎用 `FormatToolStepResult` 生成 Markdown/英文 display body，state/event 再持久化它；gateway/TUI 各自解析，live/history 易漂移。目标是：

- **R1**：新 display 数据使用版本化结构化 facts；新渲染文案/布局归 surface。
- **R2**：卡头动作/状态也从 facts 渲染。
- **R3**：新写入最终只含 facts；旧 state/event 必须可读；state DB 一次性 backfill，append-only event log 不重写。
- **R4**：通知/channel 保持可用，但只能在本阶段消费者已切 facts 后删除旧来源。
- **R5**：保留 TUI 可见效果；web/VS Code 的 write/edit 仍是带行号和增删背景的 diff。
- **R6（不可突破）**：模型面 provider payload 与工具结果逐字不变，尤其 `subagent_list/status/wait` 的 progress JSON。
- **R7**：TUI/gateway 可共享 Go UI renderer；web/VS Code 共享 TS 组件/方法。不得让 run import 同级 UI 包。

## Current state / 必须知道的事实

- `pkg/tool/format.go`：`FormatToolStepResult`、`SummarizeToolStep`、英文哨兵与各 format*Step。
- `pkg/tool/notification.go` `RunEventFromStep`：started、output-delta、completed 三类事件都写 Summary；completed 还写 DisplayBody。
- `pkg/llm/llm.go` `ToolDisplayState{Body,Summary,ToolMetaJSON}`；`pkg/state/message_parts.go` 有对应 `toolDisplayPart`。
- `pkg/event/tool_events.go`：started/delta/completed 三种 payload；旧 event 由这些 typed 字段解码。**删除字段会让 JSON 在 legacy reader 之前静默丢失旧 body。**
- `pkg/run/subagent_progress.go` 的 Header/Current/Recent 会进入模型工具结果，不是纯 UI；本程序不得改变它的文字。
- `pkg/state/schema_migrations.go` 当前版本 38；fresh SQLite/MySQL/PostgreSQL 直接执行 schema SQL 并 stamp 当前版本，不跑历史 migration。
- 架构：state(L1) 不得 import tool(L2)；session/turn/run 同为 L3 且互不 import；新增 depth-2 包默认被 `TestPackageShape` 拒绝；TUI/gateway fan-out 已到 ratchet 上限。
- 跨语言先例：`pkg/tool/testdata/cards.json` 与 Go/TS 测试共读。**第一版不新增 JSON Schema、代码生成器或根目录 shared 树。**

## 全局固定契约

### CardFacts

`pkg/tool/card_facts.go` 定义 `V=1`、Tool、Status、Reason、Action、Target、Suffix、Duration/StartedAt、ErrorReason、DenyFeedback、Result。Result 用 optional-pointer struct，每工具族一个分支，不用接口 union，不含引擎拼接的 Markdown display body、颜色或 UI 句子；`ReadableAnswer.Text` 等工具原始答案可原样携带，是否按 Markdown 渲染由 surface 决定。

覆盖 read/write/edit、shell/apply_patch、process、web、lsp、retrieve、memory、todo、plan mode、user_interaction、permissions、notes、skill/capture、context_budget、peers/models、subagent、present_files、MCP/migrated/unknown。复用现有 `ToolMeta`、`ShellCard`、`FileDiff`、`ReadableAnswer`、`SubagentCall`、`Deliverable`，不造平行概念。

- started/delta/completed 三类事件都必须能构造 facts；delta 的正文 chunk 仍走原字段。
- 每份 facts 与每分支有明确截断/omitted/retrieve_id；不得携带无界原始输出。具名总上限 `MaxCardFactsJSONBytes = 1 << 20`；实现前为每分支的字符串、slice/map（含 `ToolMeta.Input`）列出具体字段上限并做成 corpus 测试。超限必须重建为合法、更小的 facts，不得直接截断 JSON 字节。
- `facts_json` 只作为 provider-invisible display part，不进入模型 content/tool calls。

### Legacy 与模型面

- `Body/Summary/DisplayBody` 等 Go 字段可标记 deprecated、decode-only、`omitempty`；**永不因为“旧兼容”而删除解码字段**。
- 新写入是否停止由 521E 决定，A–D 一律保留旧写入/旧 fallback。
- legacy body→facts 只放 `pkg/tool/legacy_card_facts.go` 同包文件，不创建被架构禁止的 `pkg/tool/legacydisplay`。
- `pkg/run/subagent_progress.go` 与 subagent 工具结果不在任何阶段的 UI 文案迁移 scope；用逐字 golden 保护。

### Go UI 公共层（仅 521C）

- 新 `pkg/cardview`（layer3，至少 `labels.go`、`render.go` 两个生产文件），只 import 低层 tool/event 等。
- TUI/gateway **不直接新增 cardview import**。在已共享的 `pkg/process.Environment` 上定义/注入所需 interface，由 process(L4) 实例化 cardview；surface 经已有 process 依赖调用，避免 fan-out 增长。
- 不创建 `pkg/tui/cardview`；薄适配留在现有 pkg/tui 文件。
- web/VS Code 共享 `ai-elements-vue/packages/elements/src/tool/` 与 frontend 组件。
- Go/TS 文案用 `pkg/tool/testdata/card_labels.json` + 两侧 golden/corpus 对齐，不生成代码。

## 通用命令

每阶段都从自己的 worktree 运行相应 focused 命令；Go 前置：

```bash
export PATH=/usr/local/go/bin:$PATH
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
```

| 范围 | 命令 | 成功结果 |
|---|---|---|
| Go focused | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool ./pkg/event ./pkg/llm ./pkg/state -count=1` | exit 0 |
| Go surfaces | 同环境 `go test -tags fts5 ./pkg/run ./pkg/turn ./pkg/migrate ./pkg/process ./pkg/gateway ./pkg/tui ./pkg/architecture -count=1` | exit 0 |
| Frontend | `cd frontend && corepack pnpm install --frozen-lockfile && pnpm typecheck && pnpm test` | exit 0 |
| VS Code | `cd frontend && corepack pnpm --filter @forebrain/vscode-webview typecheck && corepack pnpm --filter @forebrain/vscode-webview test` | exit 0 |
| 方言 | `scripts/test-db.sh up && scripts/test-db.sh all`；结束 `scripts/test-db.sh down` | exit 0 |
| 最终 | `make build`；`make test`；`CGO_ENABLED=1 go vet -tags fts5 ./...`；`gofmt -l cmd pkg third_party plugins` | exit 0 / gofmt 空 |

---

# 521A — 附加 CardFacts 与双写（不迁移、不切 surface、不删旧实现）

**Effort L · Risk MED · Depends: 518 + WIP 裁决。**

### Scope

- `pkg/tool/card_facts.go`、`card_actions.go`、对应测试、`testdata/card_facts_corpus.json`、`testdata/card_labels.json`。
- `pkg/tool/notification.go` 及测试。
- `pkg/event/tool_events.go` 及测试。
- `pkg/llm/llm.go`、`pkg/state/message_parts.go` 及测试。
- 新 facts 写入点：`pkg/run/orchestration_llm.go`、`pkg/turn/session.go`、`pkg/migrate/parse.go`、`workbuddy_parse.go`、`zcode_parse.go`、`codex_parse.go` 及对应测试。
- `pkg/run/subagent.go`：仅限 `EventStreamSink.OnWebSearch` 及对应测试；provider web-search 绕过 `RunEventFromStep` 的 started/completed direct constructors 也写 DisplayFacts。不得改变模型流、工具结果或 subagent progress。
- 模型面 parity 测试所需的现有测试文件；不改 provider 产品代码。

明确不改 gateway/frontend/TUI/cardview/schema SQL/legacy backfill。

### Steps

1. **冻结与基线**：跑 Go focused/surfaces；冻结当前 display corpus、subagent 工具结果、`state.ParseMessage` 的 model-facing parts/tool calls/call id。
2. **BuildCardFacts**：实现全局契约和所有工具族；先写每族 completed/failed/denied/canceled/running/not_run、哨兵、context_budget、截断红测。
3. **三事件双写**：三类 payload 都增加 `DisplayFacts json.RawMessage`，JSON key 为 `display_facts` 且带 `omitempty`；`pkg/event` 不 import `pkg/tool`。`RunEventFromStep` 与 provider web-search direct constructors 将 BuildCardFacts 的结果 marshal 一次后写入。`ToolDisplayState` 增 `FactsJSON`，state part 增 `facts_json`，保存同一 JSON 文本；gateway 后续输出的 `card_facts` 必须是 JSON 对象而非二次字符串化。缺失、畸形或未知版本均视为无 facts并走 legacy fallback。旧 Body/Summary 和现有消费方不动。
4. **parity/不变性**：对 corpus 比较旧 display 与 facts 可推导事实；断言旧 surface 测试不变通过；OpenAI-compatible 与 Anthropic 投影不含 facts；subagent 工具结果逐字相同。
5. **资源预算**：按 `DefaultMaxFormattedBody=120_000` bytes 的既有正文预算及全局 MaxCardFactsJSONBytes，覆盖大输出、大 notes/diff/search、image/PDF 和 ToolMeta.Input；逐分支字段上限与总上限均有测试。记录 event/parts 双写大小；超限必须设置 omitted/retrieve_id 并重建成合法 facts，不得截断 JSON 或静默无限增长。

### Done / STOP

- [ ] 所有内置工具族与三类事件都有 facts，包括 provider web-search 等 direct payload constructors；旧 surface 完全未切、旧字段仍写。
- [ ] 模型 payload、state.ParseMessage 模型输入、subagent progress 逐字不变。
- [ ] Go focused/surfaces、architecture、gofmt/vet 全绿；facts 大小有界。
- 需要任何 surface 改动才能证明 facts 完整 → 补 facts/测试，不进入 B；需要改变模型结果 → STOP 报 owner。

---

# 521B — Gateway + Web/VS Code 优先读 facts（旧路径原样 fallback）

**Effort L · Risk MED · Depends: 521A 已合并。**

### Scope

- `pkg/gateway/server.go`、`wsevents.go`、`api_extra.go` 及测试。
- `frontend/src/lib/api.ts`、`composables/useChatStream.ts` 及测试、`lib/cardCorpus.test.ts`。
- `frontend/src/components/chat/ToolCallCard.vue`、`DiffBlock.vue`（仅必要）、`ToolCallCard.test.ts`、共享 tool UI 文件与 locales。
- `editors/vscode/webview/src/components/ThreadView.test.ts` 及确有必要的共享组件接入文件。

不改 TUI、通知、state migration、模型面、旧 display_body fallback。

### Steps

1. Gateway live/stored/history 增加 `card_facts`；新数据优先 facts，旧数据继续原 `display_body/shell_card/file_diff/readable_answer`。
2. 前端 `cardFacts` 类型与 history/live/subagent 投影闭合；ToolCallCard 各分支优先 facts，缺 facts 原样走旧路径。
3. 红测覆盖新 facts 与旧 body 两种 payload、running/delta/completed、write/edit 行号及 `.dr.add/.dr.del`、失败/拒绝/哨兵；旧事件测试不得重写。
4. 跑 Gateway、Frontend、VS Code 全门禁；真机截图证明新/旧会话都可读。

### Done / STOP

- [ ] 新旧数据 live/history 都能渲染；无 `output:` JSON 替代 diff 的回归。
- [ ] TUI/通知完全未变；旧字段 fallback 未删；模型面不变。
- 为兼容旧事件而删除旧字段或引入全局 backfill → STOP，归 D/E。

---

# 521C — TUI 与通知优先读 facts（单 Go UI 层，模型 progress 冻结）

**Effort L · Risk HIGH · Depends: 521B 已合并。**

### Scope

- 新增 `pkg/cardview/labels.go`、`render.go` 与测试；`pkg/architecture/cache_test.go` 注册 layer/fan-out。
- `pkg/process` 仅 composition/injection 与生命周期测试。
- `pkg/tui/reducer.go`、`render.go`、`notify.go`、`commands.go`、`chat_turn.go`、`tool_header.go` 及测试；不新建子包。
- `pkg/tool/notification.go` 及通知测试；`pkg/gateway` 通知调用点与测试。
- `ai-elements-vue` 仅在需要共享 frozen labels 时改测试，不重做 B。

明确排除 `pkg/run/subagent_progress.go` 产品逻辑和模型工具结果。

### Steps

1. **先证明 architecture 设计**：注册 cardview L3；process 注入 interface；TUI/gateway fan-out 不增长。若必须 run→cardview、gateway→tui 或提高 ratchet，STOP。
2. **通知契约**：`NotificationHookInput` 增加 `Facts json.RawMessage`，JSON tag 为 `facts,omitempty`；keyed notification JSON 逐字不变。tool-step Message 在 gateway 调 `Notify` 之前由注入 cardview 渲染，内容 parity 与旧 Message 一致；不修改 `pkg/hook.NotificationInput`。
3. **TUI**：Frame/reducer 携带 facts；live/replay/notify 优先 facts，旧 body 继续旧 renderer；无 part 的模型面结果用 BuildCardFacts 重建，不把 raw JSON 误当 display body。
4. **全生命周期红测**：started/running、output-delta、completed、awaiting、denied/canceled、subagent replay、通知和 keyed hook；TUI snapshot 逐字保持。
5. **门禁 + 真机**：Go surfaces/architecture/race；三端 smoke，重点 shell、write/edit、process、peer、subagent、skill、context_budget。

### Done / STOP

- [ ] 新数据 TUI/通知从 facts 渲染；旧数据仍走旧路径；外部 notification Message 与 keyed JSON 兼容。
- [ ] subagent 模型结果逐字不变；architecture 与 fan-out 全绿；无新 depth-2 包。
- 需要删除 legacy 字段或修改模型 progress 才能过 → STOP，不得扩大本阶段。

---

# 521D — 一次性 state backfill（独立迁移，旧 event log 不重写）

**Effort L · Risk HIGH · Depends: 521C 已合并。若当前 schema 已不是 38，重钉版本并调整所有引用，禁止硬写 v39 冲突。**

### Scope

- `pkg/state/schema.sql`、`schema_mysql.sql`、`schema_postgres.sql`、`schema_migrations.go`、对应 dialect/schema 测试。
- `pkg/state/tool_display_backfill.go`（原始 rows/keyset/CAS/marker 数据访问）及测试；state 不 import tool。
- `pkg/process/tool_display_backfill.go`（调用 `tool.LegacyCardFactsFromBody`/重建 facts、批次调度、Close 生命周期）及测试。
- `pkg/process/open.go`：Environment 持有专属 cancel/done；仅在 Open 的最后一条失败路径之后、`return env` 前启动 backfill，Open 失败不得留下后台工作。
- `pkg/tool/legacy_card_facts.go` 与测试。
- `pkg/event`/surface 仅限旧事件 decode-only fixture 测试，不重写 event log。

### 设计硬性条款

- 三份 fresh schema 都含 marker 表；migration 有 SQLite/MySQL/Postgres 三 arm。
- process 在 state open 后**异步** backfill，不阻塞 Open；固定 keyset 批次（100 行），每批 DB 调用有 timeout。Close 先 cancel，再有界等待 done；超时记录错误且不写完成 marker。不得无限等待，也不得提前释放仍在使用的事务资源或留下 goroutine。
- state 层读取并返回 `fb_messages.parts` 原文（Go 字段 `PartsJSON`）；只改其中的 `tool_display` raw part，不 map-reencode 整份消息。CAS 用 `dbx.SQL` 分方言：SQLite/MySQL 为 `UPDATE fb_messages SET parts=? WHERE id=? AND parts=?`，PostgreSQL 使用 `$1/$2/$3`。`RowsAffected==1` 才是更新成功；0 表示并发冲突，必须重读并重新分类，不得记作已更新。
- marker 只在完整扫描且没有 transient/store error 后写完成；崩溃/错误不写 done，重启幂等重试。未知/畸形/截断 body 保留原文、不伪造 facts，记录 unsupported 计数并继续由 legacy fallback 读取。
- **不得在整轮扫描期间持有 schema migration lock**（MySQL/PostgreSQL 会阻塞其它 Open）。每批短事务+CAS；每个 Environment 至多一个 worker，每批前重查版本化 marker key `tool_display_facts_v1`，发现其它进程已完成即退出。双进程测试证明第二个 Open 不等待在飞 backfill、不会提前写 marker、CAS 不覆盖并发写入。
- 无 display part 的重建必须按 assistant tool_call_id 关联 args/status；关联不确定就保留原文并计 unsupported，不猜。

### Steps / 验收

1. 先写 fresh/upgrade 三方言红测、旧 body→facts、无 part 关联、哨兵、未知/截断保留、CAS 并发、崩溃在 marker 前、幂等测试。
2. 实现 schema/store/process/tool 边界；`scripts/test-db.sh up && scripts/test-db.sh all` 全绿。
3. 用阻塞 fake backfill 证明 Open 可先返回；Close 能取消并等待；批次运行中内存不随总行数增长。
4. 用至少 10k synthetic rows 的 SQLite fixture 记录耗时/峰值内存；断言批次数为 `ceil(eligible/100)`、任意时刻仅当前批 rows 驻留、Close 后 worker 退出。出现全表常驻、worker 不退出或启动被 backfill 阻塞即 STOP。
5. 旧 event log fixture 不重写且仍由 decode-only 字段/fallback 播放；模型面 ParseMessage/provider golden 不变。

### Done / STOP

- [ ] fresh+upgrade 三方言、崩溃恢复、并发 CAS、幂等、unsupported 保留、marker 最后写全部通过。
- [ ] Open 不被 backfill 阻塞；Close 无泄漏；100 行 keyset 批次与 10k fixture 有实测。
- [ ] 任何无法确认的行都没有丢原 body；append-only event log 字节未改。
- 需要 state→tool、重写 event log、删除原 body 或接受静默转换失败 → STOP。

---

# 521E — 停止新 body 写入并删除新路径 formatter（保留 legacy 解码）

> **2026-12-16 修订（owner 裁决，覆盖本节旧文字）**：按顶部「Owner ruling 2026-12-16（终态零 legacy，按新库落地）」与「Owner ruling 2026-12-16（迁移基线重置 v0；一次性清库走临时脚本）」执行。旧文字中的「保留 legacy 解码 / decode-only 字段永久保留 / 旧数据 fallback / legacy_card_facts.go 永久保留 / 521D backfill 保留」全部作废：历史会话数据由**临时脚本**清空（只留配置表）、schema 基线重置 **v0**、历史迁移代码与测试删除、新写入 facts-only、旧 decode 字段/fallback/formatter/backfill/legacy_card_facts.go 全部删除，外部 wire 字段（keyed notification JSON、hook/channel 通知字段）保留。
>
> **当前进度（2026-12-16）**：上一会话已把 521E 主体合入 dev（`4da9a9cd` v40 清库、`68101760` facts-only display data、`52aa23a7`/`0dfe78c0`/`9b3bac8d` 测试迁移、`23870532` 删 legacy markdown 解析器、`a766b885` frontend facts-only、`c06982c2` web search/fetch facts、`8a9154d5` e2e seed facts、`c6a688e4` vscode harness v40、`398bb952` 删最后 Summary 字段+哨兵）。dev HEAD `398bb952`。**剩余工作**：①按「迁移基线重置 v0」裁决把 v40 清库 migration 改临时脚本、`stateSchemaVersion` 重置 0、删历史迁移代码与测试、清死代码、重生成 sqlite 快照、修架构测试；②复核 521E 验收 grep（facts-only、formatter 消失、模型面逐字不变）；③跑全门禁（make build/make test、vet/gofmt、frontend、VS Code、SQLite）+ 三端真机 smoke。`SummarizeToolStep` 作为 facts 卡头共享派生保留（不在删除清单），TUI 对其的 fallback 调用属 live-event 派生、非 stored legacy body，保留。

**Effort L · Risk HIGH · Depends: 521D 已合并并验收。**

### Scope

- A–C 已触达的 tool/llm/state/event/run/turn/migrate/process/gateway/tui/frontend/shared UI 文件及测试；executor 开工时必须把实际要写文件列成精确清单并做 drift，超出该族即 STOP。
- `pkg/tool/legacy_card_facts.go` 永久保留；deprecated decode-only DTO 字段永久保留。
- `pkg/run/subagent_progress.go` 及测试仅在“无 body/summary 的新 facts-only 行”读取适配确有需要时加入；其对外 JSON 与 Header/Current/Recent 文案逐字不变。
- 不重写 event log，不改 provider/model/subagent progress 合同。

### Steps

1. **迁移基线重置（剩余核心工作）**：按「迁移基线重置 v0」裁决——`stateSchemaVersion=0`、`stateSchemaMigrations` 置空、删全部 `migrateStateV*` 实现与仅迁移使用的 helper（含 `backupBeforeStreamDeltaMigrationV11` 及其无条件调用）、删历史升级测试、保留通用框架与通用状态测试、写一次性清库临时脚本并在 scratch DB 证明、重生成 `sqlite_sql_snapshot.json`、修 `dialect_coverage.go` allowance 理由与相关架构测试。每个 helper 删除前 grep 确认无迁移外调用方。
2. **复核 facts-only 终态**（主体已合入）：新写入 event/parts/DTO/前端消息只带 facts + tool meta；`FormatToolStepResult`/`format*Step`/`legacy_card_facts.go`/backfill/`fb_state_backfills`(fresh) 已消失；cardview/TUI/gateway/frontend/VS Code 全族正文与卡头只从 facts 渲染。`SummarizeToolStep` 作为 facts 卡头共享派生保留。**不得误删 subagent progress 需要的模型面 helper。**
3. **模型面逐字不变**：provider payload、`state.ParseMessage` 模型输入/tool calls、`subagent_list/status/wait` progress JSON 与 `subagent_progress` 文案逐字不变；用 facts-only 新行（`facts_json + tool_meta_json`、无 body/summary）驱动 progress 基线，不得只用旧双写 fixture。
4. **验收 grep** 排除明确列出的 external wire（keyed notification JSON、hook/channel 通知字段）与模型 progress 文件；不能用全库「字段名零命中」作为目标。
5. **全门禁 + 三端真机 smoke**：`make build`、`make test`（SQLite 全量）、`go vet`/`gofmt`、frontend typecheck+test、VS Code webview typecheck+test、architecture；TUI/web/VS Code 真机 smoke（fake provider + 隔离 HOME）；保存 fixture 和截图。本期 PG/MySQL 方言矩阵不跑（三方言 schema/arm 写齐过架构测试）。

### Done criteria / STOP

- [ ] 新 event/parts/DTO/前端消息不产生非空 display body/summary UI 文本；facts-only 行完整渲染。
- [ ] 新生产路径不再生成 Markdown/英文卡头；UI 文案只存在 cardview/surface/shared TS。
- [ ] `stateSchemaVersion=0`、历史迁移代码与测试已删、死代码清理、通用框架保留；临时清库脚本在 scratch DB 证明（版本归 0 + 会话表空 + 配置保留）；sqlite 快照重生成、架构测试绿。
- [ ] provider payload、state.ParseMessage 模型输入、subagent 工具结果与 progress 文案逐字不变。
- [ ] 全部门禁（make build/make test、vet/gofmt、frontend、VS Code、architecture）+ SQLite 测试 + 三端 smoke 通过；diff 仅本阶段登记文件。本期 PG/MySQL 不跑。
- 需要保留旧 decode 字段/重写 event log/改变模型面/旧库兼容路径才能结束，或 helper 有迁移外调用方却被删 → STOP。

## Reviewer checklist（每一阶段都要）

- 实际 diff 是否符合该阶段 scope，没有提前做后续阶段。
- 红/绿测试是否承重，旧 fixture 是否真经过生产 decode 路径。
- facts 是否有界，双写/backfill 是否有启动、内存、并发和关闭证据。
- 模型面与 subagent progress 是否逐字不变。
- 是否偷偷增加 state→tool、run→cardview、gateway→tui、新 depth-2 包或 fan-out 上限。
- 完成后只更新 521 对应阶段状态和审核日志，不把整个 521 提前标 DONE；521E 验收后整项才 DONE。

---

## Implementation Status — 521A（2026-12-16）

- **Verdict**：**APPROVE**（零修订轮；评审方在 worktree 复跑 focused+surfaces+vet+gofmt 全绿并读 production diff 与核心测试）。
- **Worktree**：`.worktrees/exec-521a-card-facts`，分支 `exec-521a-card-facts`，基线 dev `e741068c`，提交 `c478ce80` → `e8e55b16`（5 笔：event / tool / state / run / turn+migrate）、27 文件 +4319/−35，**未 push**。
- **评审方复跑门禁（HEAD `e8e55b16`）**：focused `./pkg/tool ./pkg/event ./pkg/llm ./pkg/state` 全 ok（tool 23.8s、llm 162.8s、event 1.8s、state 4.2s）；surfaces `./pkg/run ./pkg/turn ./pkg/migrate ./pkg/process ./pkg/gateway ./pkg/tui ./pkg/architecture` 全 ok（run 53.4s、process 240.5s、tui 233.1s）；`go vet -tags fts5 ./...` exit 0；`gofmt -l cmd pkg third_party plugins` 空。frontend/VS Code/dialect/make 未跑（本阶段零 frontend/DB 改动，不在本阶段门禁）。
- **实现要点**：`pkg/tool/card_facts.go`（`CardFacts` V=1、`CardFactsResult` optional-pointer 17 族分支复用 `ShellCard`/`FileDiff`/`ReadableAnswer`/`ToolMeta`；`BuildCardFacts`/`CardFactsFromMeta`/`NotRunCardFacts`/`ParseCardFacts`；预算 `MaxCardFactsJSONBytes=1MiB`、`MaxCardFactsContentBytes=DefaultMaxFormattedBody`、`MaxCardFactsFieldBytes=4KiB`、`MaxCardFactsInputBytes=8KiB`、`MaxCardFactsItems=100`，超限按 rune 安全截断/重建（halve→drop payload→drop meta→drop result）并记 `Truncated`/`OmittedBytes`/`retrieve_id`，不切 JSON 字节）；`card_actions.go`（头部三段复用 `DisplayHeaderParts`，`CardReason*` 四键 + `CardFactsLabels` 闭集）；`pkg/event` 三类 payload 增 `DisplayFacts json.RawMessage`（`display_facts,omitempty`，不 import tool）；`llm.ToolDisplayState.FactsJSON` + state `facts_json` 存同一文本（`ParseToolDisplayPart` legacy 兼容）；`RunEventFromStep` 与 `pkg/run/subagent.go` `OnWebSearch` direct constructors 写 facts；`orchestration_llm.go`/`turn/session.go`/migrate 四解析器写 facts；`notification.go` 三类事件双写 facts 且旧 Summary/DisplayBody 原样保留。
- **测试审计**：corpus 48 条 golden（`testdata/card_facts_corpus.json`，覆盖 finished/failed/denied/canceled/running/not_run/started/delta、哨兵、context_budget、PDF/image、subagent/present_files、MCP/unknown）；`TestCardFactsLabelsGolden`（`card_labels.json` 174 labels）；parity 测试对照 legacy body 回读（shell/file/header/ask/web_search/process/rosters/memory）；`TestCardFactsLifecycleEventsCarryFacts` 断言三类事件同时带旧字段与 `display_facts`；`TestToolDisplayStateNeverReachesTheProvider` + `TestToolDisplayPartCarriesFactsJSON` 断言模型面不含 facts；`TestCardFactsBudgets` 大输出/大 Input/12MB apply_patch shed/CJK rune 安全；`TestParseCardFactsRejectsUnusableDocuments` 缺失/畸形/未知版本 fallback；migrate/turn/subagent 新测试。
- **已接受偏差**：`pkg/run/capture_test.go` 的 `TestCaptureToolAddsNoToolPackageFile` 文件数 34→37——基线 dev `e741068c` 上该测试已红（520 的 `process_access.go` 使 pkg/tool 变 35，未提 cap；520 Commands 不含 pkg/run 故当时未检出），521A 新增 `card_facts.go`/`card_actions.go` 后为 37，随本阶段一并修正并注明。
- **合并**：`git merge --ff-only exec-521a-card-facts` 落 dev `e8e55b16`（27 文件 +4319/−35）；worktree 与同名分支删除，未 push。

---

## Implementation Status — 521B（2026-12-16）

- **Verdict**：**APPROVE**（零修订轮；评审方在 worktree 复跑 gateway/frontend/vscode 门禁并读 diff 与真机截图）。
- **Worktree**：`.worktrees/exec-521b-web-facts`，分支 `exec-521b-web-facts`，基线 dev `5481791d`，提交 `6a221ed3`（gateway）+ `d32419b3`（web/VS Code），12 文件 +1638/−106，**未 push**。
- **评审方复跑门禁（HEAD `d32419b3`）**：`go test -tags fts5 ./pkg/gateway ./pkg/architecture -count=1` ok（gateway 12.0s、architecture 2.9s）；`go vet -tags fts5 ./pkg/gateway` exit 0；`gofmt -l cmd pkg third_party plugins` 空；frontend `pnpm typecheck` 0 错、`pnpm test` 213 files / 1915 passed；`corepack pnpm --filter @forebrain/vscode-webview` typecheck 0 错、test 13 files / 191 passed。
- **实现要点**：gateway `wsevents.go` `cardFactsField/cardFactsRaw/cardFactsFromStepPayload/withCardFacts`（`tool.ParseCardFacts` 校验；缺失/畸形/未知版本/字符串化一律无 facts；以 JSON 对象输出 `card_facts` 而非二次字符串化）；live step 帧（started/completed/approval-gate/lint-feedback）、canonical run event（`display_facts`）、session event page（`display_facts`→`card_facts`，补 delta 边界）、stored tool row（`storedToolCardFacts` 读 facts_json）；legacy `display_body/shell_card/file_diff/readable_answer/header_parts` 原样保留。前端 `CardFacts` 类型与校验 `cardFactsFrom`、`toolStepFromPayload`/`toolStepFromRow` 携带 facts、sentinel（hidden/plan-review-delivered/cardless-exit）优先读 facts reason/status 再 legacy；`ToolCallCard.vue` 各分支优先 facts（head action/target/suffix/duration、shell、file diff `.dr.add/.dr.del`、readable answer、peer、ask entries、skill、preview、input），缺 facts 走旧路径；`AskDoneCard.vue` 可选 `entries`。旧事件测试未改写。
- **测试审计**：gateway 6 条新测试（facts 对象出现在 event/live step/canonical event/stored row/session event page；旧 payload 不变；不可用 facts 被忽略）；frontend 新增 63 条（corpus 48 文档 live/row 闭合、ToolCallCard 各分支与 legacy fallback、useChatStream live running→delta→completed、stored row、worker transcript、sentinel reasons、Ask entries、validator；`.dr.add/.dr.del` 与 no-`output:` 断言）；ThreadView.test +3。
- **真机**：`FOREBRAIN_E2E_SPEC=… scripts/acceptance/web_e2e.sh`（真实 gateway + 构建 UI + Chrome + fake provider）2/2 通过；截图 `$TMPDIR/forebrain-521b-evidence/shots/521b-old-session-legacy-rows.png` 与 `521b-new-session-facts-rows.png`（新会话 shell/diff/新建文件均为 facts 渲染、带行号与增删背景；旧会话 legacy 行不变），评审方已查看新会话截图。
- **已接受的偏差 / 留给 521C 的注意点**：facts 的 `target` 由 521A 在引擎侧用 `DisplayHeaderParts(f, "")`（进程 cwd）导出，而 gateway legacy `header_parts` 用 `sessionDisplayRoot`；当 gateway 进程 cwd 与会话项目根不同，facts-first 卡头会显示按 gateway cwd 拼写的路径。此为本计划 R2「卡头从 facts 渲染」与 CardFacts 固定契约的直接结果，521B 未改 521A 契约，记为 521C/legacy-facts 的后续考量（例如 facts 存原始路径或 surface 按会话根再拼）。
- **合并**：`git merge --ff-only exec-521b-web-facts` 落 dev `d32419b3`（12 文件 +1638/−106）；worktree 与同名分支删除，未 push。

---

## Implementation Status — 521C（2026-12-16）

- **Verdict**：**APPROVE**（零修订轮；评审方在 worktree 复跑 focused/surfaces/race/vet/gofmt 全绿并读 production diff 与新增测试）。
- **Worktree**：`.worktrees/exec-521c-tui-notify`，分支 `exec-521c-tui-notify`，基线 dev `d439c898`，提交 `a007d36f`（cardview/tool/process/architecture）+ `798f463b`（gateway/tui/appserver/cmd 接线与测试），28 文件 +1205/−13，**未 push**。
- **评审方复跑门禁（HEAD `798f463b`）**：focused `./pkg/tool ./pkg/event ./pkg/llm ./pkg/state ./pkg/cardview` 全 ok（tool 23s、llm 170s、cardview 1.4s）；surfaces `./pkg/run ./pkg/turn ./pkg/migrate ./pkg/process ./pkg/gateway ./pkg/tui ./pkg/architecture ./pkg/appserver ./cmd/...` 全 ok（run 51s、process 240s、tui 235s、gateway 20s、architecture 5.9s、cmd/forebrain 27s；run/turn 以真实退出码复核 exit 0）；`-race ./pkg/cardview ./pkg/tool ./pkg/gateway` 全 ok（exit 0）；`go vet -tags fts5 ./...` exit 0；`gofmt -l cmd pkg third_party plugins` 空。
- **实现要点**：新增 `pkg/cardview`（layer3，`labels.go` 对齐 `card_labels.json` golden；`render.go` `StepCards` 实现 `tool.StepCardViews`，`StepBody` 对 facts 完整承载的 denied/canceled 从 facts 渲染，其余族经 step event 的既有 formatter 保持逐字 parity；`ToolStepNotification` 复用 `BuildRenderedToolStepNotification` 可见性/标题/角色策略并把 facts 带在 input/result）；`pkg/tool/notification.go` 增 `NotificationHookInput.Facts json.RawMessage`（`facts,omitempty`，keyed notification 不设保持字节原样）与 `RenderedNotification.Facts` + `StepCardViews` 接口（pkg/gateway 不 import cardview）；`pkg/process` 增 `OpenOptions.StepCards`/`Environment.StepCards()`（不新增 process fan-out）；`pkg/tool.StepCardViews` 由 composition edge 注入（`cmd/forebrain/{interactive,serve,app_server}.go`、`pkg/appserver.Options`、`pkg/gateway.ServeOptions`）；TUI `Message.Facts`/`Frame.Facts`（buildFrame 解析一次）+ `tool_header.go` facts-first 卡头（duration 按 `DisplayParts` 规则回拼）+ `notify.go`/`chat_turn.go`/`commands.go` 在 live/replay/subagent/audit-hook 携带 facts，notify 走注入渲染器；无 display part 但有 facts 的行用模型面输出重建 step event 格式化（`rebuiltRowDisplayBody`），不显示 raw JSON；旧行保持原路径。
- **测试审计**：`cardview` 4 条（Labels golden、denied/canceled facts-only 剥空 event 仍渲染同字节、48 corpus 文档 denied/canceled parity、通知契约 started 不通知/非覆盖族 legacy body 逐字一致且 facts 同时携带）；`tool/notification` 2 条（facts 携带、无注入 legacy producer）；`process` 2 条（Open 注入/无注入 nil）；`gateway` 2 条（注入路径与 legacy 一致、keyed JSON 逐字不变）；`tui` 4 组（notify hooks facts、subagent 事件漏斗 facts、reducer Frame.Facts、facts 卡头对 legacy 推导逐字一致；replay facts-无-body 行成卡不露 raw JSON、legacy 无 part 行保旧路径）。旧 TUI snapshot 未改且通过。
- **已接受偏差（已在 NOTES 记录并评审）**：
  - 注入路径：计划写「由 process(L4) 实例化 cardview」，但 process fan-out 已在 ratchet 上限 21/21，实例化会触发计划自身的「提高 ratchet → STOP」。改为 composition edge 注入（`OpenOptions.StepCards` + `Env.StepCards()`；接口 `tool.StepCardViews`）；新增 `pkg/architecture` 注册 `cardview` L3 与 `{current:1,target:1}`，未提高任何 ratchet、未新增 depth-2 包、无 run→cardview/gateway→tui；必要接线文件 `cmd/forebrain`×3、`pkg/appserver`、`pkg/gateway/serve_run.go`、`pkg/tui/chat_session.go` 超出显式清单但属最小注入接线。
  - 卡体渲染：521C 的 facts-first 体现在卡头（全部状态）与 facts 完整承载的 denied/canceled 正文；其余族正文仍经 `FormatToolStepResult`（对 step event 渲染）以保持通知 Message 与 TUI snapshot 逐字 parity（facts 契约刻意不带的部分字节如原始错误文本/色度表/MCP 原样 JSON 转储，辅助函数未导出）。完整的按族 facts 正文组装留给 521E 的「清理旧 formatter」阶段，届时 `StepBody` 调用点不用改。
- **真机 smoke（fake provider）**：TUI 从本 worktree 构建——shell 卡 `● Ran echo hello-from-521c` / `└ hello-from-521c`；subagent fanout 卡任务行 + 429 拒绝原因且无 raw JSON；`fb_messages` 工具行带 `facts_json`；真实 gateway + Chrome web e2e：message-cards + subagent-cards 11/11、peer-cards + skills-lifecycle 9/9 通过。write/edit、process、context_budget 的 TUI 可见渲染由单元/corpus 测试覆盖（fake provider 无对应模式）。
- **合并**：`git merge --ff-only exec-521c-tui-notify` 落 dev `798f463b`（28 文件 +1205/−13）；worktree 与同名分支删除，未 push。

---

## Implementation Status — 521D（2026-12-16）

- **Verdict**：**APPROVE（带验证缺口：MySQL/PostgreSQL 方言矩阵未跑）**（零修订轮；评审方在 worktree 复跑 focused/surfaces/vet/gofmt 与 10k fixture）。
- **Worktree**：`.worktrees/exec-521d-card-backfill`，分支 `exec-521d-card-backfill`，基线 dev `b4b44070`，提交 `34615b6e`，15 文件 +2396/−3，**未 push**。
- **评审方复跑门禁（HEAD `34615b6e`）**：focused `./pkg/tool ./pkg/event ./pkg/llm ./pkg/state` exit 0（tool 22.4s、llm 152s、state 3.8s）；surfaces `./pkg/run ./pkg/turn ./pkg/migrate ./pkg/process ./pkg/tui ./pkg/architecture` 全 ok，`./pkg/gateway` 首跑撞上**既有 flaky** `TestCurrentBoundSessionFollowsTheLatestBind`（单测 `-count=5` 全过、整包重跑 exit 0，测试不调用 Open，与 521D 改动无关）；`go vet -tags fts5 ./...` exit 0；`gofmt -l` 空；`TestBackfillTenThousandRows` PASS（`batches=100 updated=10000 elapsed 882ms close 240µs sampled heap growth 2.1MB of 15.68MB total body bytes`）。
- **⚠ 方言矩阵未跑**：本机 Docker daemon 不可用（`docker info` 挂起/失败，`~/.docker/run/docker.sock` 不存在，`scripts/test-db.sh up` 无法执行），MySQL 8 与 PostgreSQL 14 的实际执行未做；三份 schema + v38→v39 三 arm + 全部 `dbx.SQL` 三臂已写，架构测试（`TestStatementsHaveDialectArms`/`TestEveryDBXSQLArmIsFilled`/`TestStateTablesExistInEveryDialectSchema`）与 SQLite 套件通过。必须在有 Docker 的机器或 CI 上补跑 `scripts/test-db.sh up && scripts/test-db.sh all && scripts/test-db.sh down` 后才能算满足三方言 done 判据。
- **实现要点**：`stateSchemaVersion` 38→39；三份 fresh schema 加 `fb_state_backfills(key PK, completed_at_ms)`；v38→v39 migration 三 arm 仅 `CREATE TABLE IF NOT EXISTS`（不进 migration lock）；`pkg/state/tool_display_backfill.go`（keyset 100 行、返回 `PartsJSON` 原文、`ReadToolDisplayBackfillPart`/`WriteToolDisplayFacts` 只重写 `tool_display` raw part 其余字节原样、CAS `WHERE id=? AND parts=?` / PG `$1/$2/$3`、`RowsAffected==1`、冲突重读重分类最多 3 次计 conflicts、marker `tool_display_facts_v1` 读/写、assistant tool_call 关联 `AssistantToolCallFor` 歧义不猜）；`pkg/tool/legacy_card_facts.go`（`LegacyCardFactsFromBody`/`LegacyCardFactsFromCall`，保守：meta 缺失/畸形、未知 status、截断 body 哨兵、completed shell 非 shell card、write/edit 非 diff、关联不确定 → unsupported 且行字节不动）；`pkg/process/tool_display_backfill.go` + `open.go`（Open 最后一条失败路径之后启动、Close 首步 cancel + 5s 有界等待、每批前重查 marker、每批 DB 调用 10s timeout、崩溃/取消不写 marker 重启幂等重试）；`pkg/architecture/testdata/sqlite_sql_snapshot.json` 重新生成。
- **测试审计**：`TestDisplayBackfillWritesFactsToLegacyRows`、`TestOpenDoesNotWaitForTheBackfillAndCloseCancelsIt`（阻塞 hook 证明 Open 先返回、Close 取消且不写 marker）、`TestTwoProcessesShareOneBackfill`（第二 Open 不等在飞 backfill、不提前写 marker、完成后第一进程 by marker 退出）、`TestBackfillRereadsARowAContentWriterChanged`（CAS 冲突不覆盖并发写）、`TestBackfillCrashBeforeTheMarkerIsRetried`、`TestBackfillLeavesTheEventLogAndModelFaceUntouched`（`payload_json` 字节不变、旧 payload decode-only 仍解读、`state.ParseMessage` 模型面不变）、`TestBackfillTenThousandRows`（100 批、堆有界、Close 后 worker 退出）、`TestReadToolDisplayBackfillPart`/`TestWriteToolDisplayFactsKeepsEveryOtherPartAndTheModelFace`/`TestToolCallIDOf`、`TestStateSchemaV38UpgradesToV39AddsTheBackfillMarker`；`pkg/tool` 侧 legacy 转换红/绿测试（哨兵、截断、未知 status、无 part 关联、unsupported 保留）。
- **已接受偏差**：①`tool_display_backfill.go`/`legacy_card_facts.go` 文件名含 2 个下划线，按 `TestFileNamesHaveAtMostTwoUnderscores` 不能再配同名 `_test.go`，测试放入对应既有测试文件（`card_facts_test.go`、`message_parts_test.go`+`session_store_test.go`、`open_test.go`）；②`pkg/run/capture_test.go` pkg/tool 生产文件数上限 37→38（`legacy_card_facts.go`）；③`sqlite_sql_snapshot.json` +9 语句随新表重生成；④`make build` 的 `install-dictionary.sh` 步在本 worktree 因 `libpdfium.dylib` rpath（软链 pdfium）失败，`go build ./cmd/forebrain` 成功，属 worktree 构建布线环境问题；⑤CAS 冲突重试 3 次后计 conflicts 继续并最终写 marker（不记 updated、不覆盖、原 body 保留由 legacy fallback 渲染）。
- **合并**：`git merge --ff-only exec-521d-card-backfill` 落 dev `34615b6e`（15 文件 +2396/−3）；worktree 与同名分支删除，未 push。

---

## Implementation Status — 521E（2026-12-16，终态零 legacy + 迁移基线重置 v0）

- **Verdict**：**APPROVE**（零修订轮；评审方在 worktree 复跑全量 `go test -tags fts5 ./...` 45 包 ok / 0 FAIL、vet exit 0、gofmt 空、验收 grep 全符合，读核心 diff 与新测试，脚本 scratch 证明复核）。
- **Worktree**：`.worktrees/exec-521e-remove-body`，分支 `exec-521e-remove-body`，基线 dev `398bb952`，提交 `d15bafbd`（1 commit / 13 文件 +674/−9340），executor 模型 qoqo/DeepSeek-Flash。
- **背景**：521E 主体（facts-only 写入、删 formatter/legacy 解析器、三端切 facts、v40 清库）已由上一会话分 8 笔合入 dev（`4da9a9cd`…`398bb952`）。本轮按 owner 新裁决完成**迁移基线重置 v0**：一次性清库改临时脚本、删历史迁移代码与测试、清死代码。
- **实现要点**：
  - `pkg/state/schema_migrations.go` 4977→237 行：`stateSchemaVersion=0`、`stateSchemaMigrations=[]schemaMigration{}`；删全部 `migrateStateV0ToV1`…`migrateStateV39ToV40` 实现及仅迁移使用的 helper/常量/类型（`partsHaveToolDisplayV7`/`deniedToolDisplayPartV7`/`deniedRowUserFeedbackV7`/`sendCallOfSubagentEventV8`/`fbMessagesDDLV10`/`rebuildMessagesForRewoundV10`/`streamDelta*V11`/`backupBeforeStreamDeltaMigrationV11`+其无条件调用/`fbCronJobsDDLV14`/`memoryRetractionScopeV27`/`batchMemoryRetractionScopesV27`/`rewriteStoredConfigV28`/`stateTablesEmptiedV40`/`formatBytesV11`/`sqlInListV11` 等）；**保留通用框架**（`schemaMigration` 类型、version 读写、迁移锁、dispatch loop、`requireDialectMigrations`、`requireNoForeignKeyViolations`、迁移后 VACUUM、`requireCurrentSchemaVersion`、`ErrStateSchemaNewer/Outdated`）作未来 v0→v1 扩展点。`migrateStateSchema` 删死 `dbPath` 参数；**fresh-init 建表移到 `version==baseline` 早返回之前**（否则 v0 基线下空库 user_version=0 会跳过 schema.sql），`version>baseline` 仍先返 `ErrStateSchemaNewer`。删每个 helper 前 grep 确认无迁移外调用方。
  - `scripts/reset-state-baseline.go`（新 347 行，一次性 ops 脚本，非生产迁移）：事务性 DELETE 29 张会话/运行/历史/派生表（子表先于父表，含 `fb_memory_fts`，fts5 缺失时引导 `-tags fts5`）、`DROP TABLE IF EXISTS fb_state_backfills`、版本 stamp 归 0（SQLite `PRAGMA user_version`/MySQL·PG `fb_schema_version`）、保留 7 张配置表；后置校验每张被清表 0 行否则非零退出。**scratch DB 证明**（未碰 owner 真实 home）：seed v40 + 配置/会话行→reset 前 `state.Open` 拒 `ErrStateSchemaNewer`→脚本清行/.drop marker/stamp 40→0/留配置→reset 后 `state.Open` 接受 v0、`fb_projects=1`。
  - 测试：`schema_migrations_test.go` 3691→390 行（删历史升级测试），`rewind_test.go` 删 V9→V10，`testdata/legacy_v0_*.sql` 删；`db_test.go` 旧迁移测试改写为通用 `TestAppendMessageSequencePersistsExactRunAssociation`；`config_db_test.go` outdated-schema 改 stamp 40。保留/调整：`TestFreshStateSchemaIsAtV0`（断言 fb_sessions 建表，钉住 fresh-init 重排）、`TestStateOpenIsIdempotentAtCurrentVersion`、`TestOpenRejectsStateDatabaseFromANewerBinary`、**新增 `TestOpenRejectsStateDatabaseFromAnOlderBaseline`**（v0 库 stamp 40→拒）、`TestReadOnlyOpenRejectsOutdatedSchema`、`TestOpenLeavesThePoolAtTheOrdinaryBusyTimeout`、并发追加/首消息、project sandbox copy、`TestDialectMigrationsMustImplementEveryDialect`（空切片平凡通过）。
  - 架构：`sqlite_sql_snapshot.json` 重生成 465→279 语句；`dialect_coverage.go` 的 `schema_migrations.go` allowance 理由改述 dispatcher；`editors/vscode/src/integration/runTests.ts` `STATE_SCHEMA_VERSION` 40→0。
- **评审方复跑门禁（HEAD `d15bafbd`）**：`FOREBRAIN_HOME=$(mktemp -d) CGO_ENABLED=1 go test -tags fts5 ./... -count=1`（仅 `PKG_CONFIG_PATH`，避开 Makefile `CGO_LDFLAGS` 的 worktree rpath 问题）→ **45 包 ok / 0 FAIL**（state 4.3s、architecture 3.7s、process 244s、tui 228.9s、llm 178.5s、run 49.7s、gateway 24s、cmd/forebrain 33s）；`go vet -tags fts5 ./...` exit 0；`gofmt -l cmd pkg third_party plugins scripts` 空；验收 grep：`migrateStateV`/`FormatToolStepResult`/`legacy_card_facts`/`stateTablesEmptiedV40`/`backupBeforeStreamDeltaMigrationV11` 生产零命中，`fb_state_backfills` 三份 fresh schema 零命中，`stateSchemaVersion=0`。
- **三端真机 smoke（executor，fake provider + 隔离 HOME）**：TUI shell 卡 `● Ran echo hello-from-shell / └ hello-from-shell`，工具行 parts 带 `facts_json`+`tool_meta_json` 无 body/summary，`user_version=0`；web e2e 222 passed / 1 skipped / 3 failed（均既有无关：`exit-plan-approval` effort 4vs3、`tenant-shell` /processes 菜单为 520 所加 spec 未更新、`artifacts` 文案 `本轮交付物`→`交付物` 陈旧），521E 卡 spec 全绿（message-cards 8/8、approval-families 2/2、web-fetch-approval 2/2、subagent-cards 3/3、subagent-conversation 5/5）；VS Code `npm run test:integration` exit 0（v0 seeding + post-run schema 检查）。证据 `$TMPDIR/forebrain-521e-evidence/`。
- **已接受偏差**：①fresh-init 重排（v0 基线必需）+ 删 `dbPath` 死参数；②`db_test.go` 旧迁移测试改写为通用 run-association 测试（保留覆盖）；③测试改名 `TestFreshStateSchemaIsAtV3`→`…V0`、`TestMigrationLeavesThePool…`→`TestOpenLeavesThePool…`；④`make build`/`make test` 在本 worktree 因 Makefile 导出 `CGO_LDFLAGS` 致 22 个测试二进制 dyld `no LC_RPATH` abort（既有 fresh-worktree 布线问题，非代码缺陷），仅设 `PKG_CONFIG_PATH` 时全 22 包通过；`make build` 的 Go 构建成功、仅 `install-dictionary.sh` 撞 rpath。⑤脚本 MySQL/PG arm 编译/vet 通过但本期未执行（SQLite-only）。
- **owner 待办**：真实 home 库需手动重置——停 forebrain、备份后 `CGO_ENABLED=1 go run -tags fts5 ./scripts/reset-state-baseline.go ~/.forebrain/state/forebrain.state.sqlite`（脚本头含 MySQL/PG URL 形式）。本期未对真实库执行。
- **合并**：`git merge --ff-only exec-521e-remove-body` 落 dev `d15bafbd`（13 文件 +674/−9340）；worktree 与同名分支删除，未 push。**521A–E 全部 DONE，整项 521 DONE。**
