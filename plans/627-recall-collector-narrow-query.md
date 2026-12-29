# Plan 627: Recall 采集器窄查询、单次解析与 cwd 缓存共享（F10 采集器侧）

- **Generated and delivered by**: qkey/deepseek-flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (第 1 轮冷读 APPROVE；CR627-01 已修；CR627-02 记为可选后续)

> **Executor instructions**: 逐步执行本计划，每条 **Verify** 都跑并确认预期结果后再进入下一步。
> 遇到 `STOP conditions` 里的任何一条立即停止并原样上报，不得自行发挥或绕过。
> 不要修改 `plans/README.md` 与本计划文件（由 reviewer 维护状态）；不要动 Scope 之外的文件。
> 本计划是**保持行为完全等价的性能改造**：唯一允许的外部结果是 `MemoryRecall` 逐字段不变，任何可见行为变化都是 STOP。
>
> **Drift check (run first)**:
> `git status --porcelain -- pkg/memory/recall.go pkg/memory/recall_test.go pkg/state/session_store.go pkg/state/session_store_test.go pkg/architecture/testdata/sqlite_sql_snapshot.json`
> 以及逐段对照本文 `## Current state` 的摘录（锚点是 `func 精确签名` + 短逐字摘录，`file:line` 只作参考，允许行号移动）。
> 本计划 **`Depends on` `plans/611-memory-reset-extraction-watermark.md` 与 `plans/618-recall-shell-grep-envelope-snapshot.md`**（618 又依 `plans/605-recall-path-manifest-readfile.md`）：三份均已 APPROVE；你的 worktree 必须从**已含 611、605、618 的 HEAD** 切出，`## Current state` 的摘录即按「已含 605 + 611 + 618」的树写就。
> 从 `7d193fea` 切出的干净 worktree **不含**主树那份未提交的「Recall 未引用 Excerpt 单行改多行」修复属**预期**；本计划**不碰 `excerptOf`**，也不碰 `citation_backfill.go`，两种树都能精确回放。
> 前置计划合入后的改动属**预期**；`pkg/architecture/testdata/sqlite_sql_snapshot.json` 的既有差异见 Step 3 的说明，**不算漂移**。
> `## Current state` 里本计划**直接要改**的代码块摘录（`Collect` 的 cwd/tree/`collectSession` 循环、`collectSession` 整段、`toolResultsOf` 整段、`sessionDir` 注释、`lastToolResultContentSQL` 常量尾与 `)` 收尾、`ListAllMessages` 整段）：任一与你的树对不上（**内容漂移**，不是行号移动）→ 触发 STOP 1。

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: LOW（纯读路径改造：不加列、不加表、不加索引、不迁移、不写库；`MemoryRecall` 的类型与字段一个不动，`collectSession` 之外签名不变；唯一新增的对外符号是 `state.RecallMessage` 与 `(*SessionStore).ListRecallMessages`，不改任何既有方法的语义。回滚 = `git revert` 本提交）
- **Depends on**: `plans/611-memory-reset-extraction-watermark.md`、`plans/618-recall-shell-grep-envelope-snapshot.md`（618 依 `plans/605-recall-path-manifest-readfile.md`）
- **Category**: bug（性能兼正确性契约：每条会话的整份 transcript 被读两遍、解两遍，是 O(全部行) 的读放大；采集结果必须逐字段等价是硬契约）
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树含 605 + 611 + 618 已回放补丁与主树未提交的 Excerpt 修复）

## Owner decisions（F10 采集器侧的定死契约，不给执行器留二选一）

1. **窄查询（唯一读入口）**。`pkg/state/session_store.go` 新增一个 `dbx.SQL` 语句常量 `recallMessagesSelectSQL`（三方言齐备）与一个方法：

   ```go
   func (s *SessionStore) ListRecallMessages(ctx context.Context, sessionID string) ([]RecallMessage, error)
   ```

   返回类型 `state.RecallMessage{Role, Content, PartsJSON string; CreatedAt int64}`。SQL 逐字定死为（SQLite / MySQL 同一文本，Postgres 只换占位符）：

   ```sql
   SELECT role, content, parts, created_at FROM fb_messages
   WHERE session_id=? AND visibility='visible' AND role IN ('assistant','tool')
   ORDER BY id
   ```

   - **只取这 4 列**：不 `LEFT JOIN fb_runs`，不读 `usage_json` / `model` / `tool_step_id` / `tool_meta_json` / `exec_*` / `message_id` / `run_id`。
   - **只取这两类行**：`assistant`（tool calls + 记忆引用）与 `tool`（工具结果）。`user` / `system` / `reasoning` 行在采集器里**什么都不贡献**（现状也是对它们 `ParseMessage` 之后直接 `continue`），所以由 SQL 挡掉。过滤安全的前提是该列由 schema 约束为小写词表：`pkg/state/schema.sql` 的 `fb_messages` 定义带 `role TEXT NOT NULL CHECK (role IN ('user','assistant','tool','reasoning','system'))`；`visibility` 同为枚举列。**不得**用 `LIKE`/`instr` 去筛 `parts` 内容（那是保守预筛，会漏合法行）；**不得**加索引（现有 `idx_fb_messages_session_visibility ON fb_messages(session_id, visibility)` 已足够覆盖 `session_id + visibility` 的选择性，见 Maintenance notes）。
   - **顺序不变**：`ORDER BY id`（= 现 `listStoredMessagesSince` 的 `ORDER BY m.id DESC` 再反转后的顺序）。顺序是语义的一部分：同一个 `tool_call_id` 的多条 result 行，**后到的非空文本覆盖先到的**（现 `toolResultsOf` 的 map 赋值语义），`citations`/`records` 的追加顺序也按行序。
   - **可见性不变**：仍只读 `visibility='visible'`（与 `listStoredMessagesSince` 的 `m.visibility = 'visible'` 同款；`withdrawn` / `repaired` / `rewound` 行照旧不进采集）。
   - **所有权不变**：方法先调 `s.requireOwned(ctx, s.db, sessionID)`，非本 agent 的会话照旧返回 `state.ErrSessionNotOwned`（与 `ListAllMessages` 的错误路径一致）。
   - **`ListAllMessages` 不动**：`pkg/memory/citation_backfill.go`、`pkg/tui/chat_surface.go`、`pkg/gateway/api_extra_sessions.go` 等仍在用，本计划一字不改它的实现。
2. **单次解析**。`pkg/memory/recall.go` 里每个会话原来对每一行 `state.ParseMessage` **两次**（`toolResultsOf` 一次 tool 行 + `collectSession` 主循环一次全部行）。定死改成：`collectSession` 对 `ListRecallMessages` 返回的每一行**只调一次** `state.ParseMessage`，并在同一次遍历里分流：
   - 解析出的角色（`strings.TrimSpace(parsed.Role)`）是 `tool` 且 `parsed.ToolCallID` 非空且 `parsed.TextContent()` 非空 → 写进 `results[parsed.ToolCallID]`（后到覆盖先到）；
   - 是 `assistant` → 存进一个 `[]recalledAssistant{message llm.Message; at int64}` 切片，等 `results` 收齐后再走原来的引用/工具调用分支；
   - 其它（含 `state.ParseMessage` 返回 `ok=false` 的行、compaction 行）→ 丢弃。

   `toolResultsOf(messages []state.Message)` **整体删除**（`grep` 实跑：全仓只有 `recall.go` 三处引用：`:675` 调用、`:773-774` 注释与定义，无测试调用它）。新类型 `recalledAssistant` 放 `collectSession` 紧下方。**不得**改变结果语义：`results` 仍是「全部行先收齐、再消费 assistant 行」，所以 assistant 行永远拿到**整份 transcript 里**该 `call.ID` 的最后一条非空结果（不是"之前最近一条"）。
3. **cwd 缓存共享**。现状 `collectSession` 每个会话建一份 `cwds := map[string]*sessionDir{}`，而 `Collect` 自己已经为 root 读过一次 `SessionWorkingDir` → root 的目录一次 `Collect` 被查**两遍**。定死：把 `cwds` 提升到 `Collect` 级（整棵树一份 map），并用 `Collect` 已读到的那个 `cwd` 预种子化 root：

   ```go
   cwds := map[string]*sessionDir{sessionID: {loaded: true, dir: strings.TrimSpace(cwd)}}
   ```

   并把 `collectSession` 签名改成带 `cwds map[string]*sessionDir`（`sessionWorkingDir` / `resolveFileToolPath` / `recordOfToolCall` / `recordFileRead` / `recordShellGrep` 的签名**全部不动**，只是 map 的生命周期变了）。缓存语义：**同一次 `Collect` 内 cwd 不可变、按 `node.id` 分键**（每个会话仍解析自己的目录，绝不把 root 的目录给子会话），跨 `Collect` 重新取（map 是 `Collect` 的局部变量，不挂在 `RecallCollector` 上）。
4. **不改的契约**：`MemoryRecall` / `RecalledEntry` / `CitationRecord` / `RecallCounts` / `SessionRef` 的字段与 JSON 形状不动；`Collect` 的返回值与错误语义不动；`collectManifests` / `recordMemoryRead` / `recordMemorySearch` / `recordFileRead` / `recordShellGrep` / `recordOfToolCall` / `resolveFileToolPath` / `sessionWorkingDir` 的函数体与签名不动；`pkg/memory/citation_backfill.go` 不动（它那一次性的 `ListAllMessages` 仍在，见 Maintenance notes）；**不加 schema 迁移、不加索引、不加列、不写库**。

## Why this matters

Recall 视图（TUI 面板、Web/VS Code 记忆设置页、gateway 的记忆接口）每次打开都跑一遍 `Collect`，而它今天对**会话树里每个会话**都把整份 transcript 读出来并逐行解析两遍：一张 1440 行的会话（600 条 2.2KB 的用户消息 + 600 条 2.2KB 的助手正文 + 120 组 read_file 调用与结果）一次 `Collect` 要读 1440 行 / 5.30MB（其中 3.9MB 是采集器根本不会用的 `user`/`system` 文本与 `LEFT JOIN fb_runs` 带出的列）、调 1560 次 `ParseMessage`，稳定态耗时 34.5ms、分配 26MB；修后读 840 行 / 2.69MB、调 840 次 `ParseMessage`，耗时 21.5ms、分配 14.3MB（同一台机器同一次运行实测，见 `## 评审记录`）。会话越长、子会话越多，浪费按行数线性放大（有 200 个节点的会话树就是 200 倍）；在 MySQL/PostgreSQL 上这还意味着每个节点一次更宽的网络读取。修后 `MemoryRecall` 逐字段不变。

## Root cause and evidence

审计发现编号：**F10（采集器侧）**。三处根因都在采集器的读路径上，彼此独立、修法独立：

1. **整份 transcript 读取（`pkg/memory/recall.go:670`）**：`collectSession` 调 `c.store.ListAllMessages(ctx, node.id, 0)`，被调方的 SQL 是 `listStoredMessagesSince`（`pkg/state/session_store.go:2546-2559`）的 `SELECT ` + `messageColumnsJoined`（同文件 `:2331`，18 列，含 `m.usage_json`/`m.model`/`m.tool_step_id`/`m.tool_meta_json`/`m.exec_*` 与 `LEFT JOIN fb_runs r` 的 4 个 run 计时列）`FROM fb_messages m LEFT JOIN fb_runs r ON r.id = m.run_id WHERE m.session_id=? AND m.visibility='visible' ORDER BY m.id DESC`，然后在 Go 里整片反转。采集器随后只用 `msg.Role` / `msg.Content` / `msg.PartsJSON` / `msg.CreatedAt`，而且只对 `role='tool'` 与 `role='assistant'` 的行做事。
2. **每行解析两遍**：`toolResultsOf(messages)`（`:774-790`）对 `role='tool'` 的行调一次 `state.ParseMessage`；`collectSession` 的主循环（`:682`）对**全部行**再调一次。即 1440 行的会话 = 1440 + 120 = **1560** 次 `ParseMessage`，而且每次 `ParseMessage` 都会 `json.Unmarshal` 整段 `parts`。
3. **cwd 每 `Collect` 多查一次**：`Collect` 在 `:478` 为 `projectKey` 读一次 `c.store.SessionWorkingDir(ctx, sessionID)`；随后 root 节点进 `collectSession`，那里新建一份空的 `cwds := map[string]*sessionDir{}`（`:676`），于是 `sessionWorkingDir`（`:1017-1030`）对同一个 `node.id` **再查一次** `SessionWorkingDir`（`pkg/state/session_store.go:1566-1583`，`sessionWorkingDirSelectSQL`）。

**实测复现（作者在 `/tmp` 隔离树上跑的探针，不在计划块内，探针文件跑完已删）**：

- 探针口径：`newRecallFixture` + 600 条 `user` 文本（2.2KB）+ 600 条 `assistant` 文本（2.2KB）+ 120 组 `read_file` assistant/tool 对 = **1440 行**；`Collect` 连跑三次，第 2/3 次为稳定态（`backfillMissingCitationParts` 的 `store` 级 gate 已置位）；`runtime.ReadMemStats` 取 `TotalAlloc` 增量；`ParseMessage` 用临时计数器统计（`pkg/state/message_parts.go` 里加临时包级 int，测完还原）。
- 修前 / 修后（同一台机器同一次会话内连续实跑）：
  - 读出的行数：**1440 → 840**（`SELECT COUNT(*)` 对照：`role IN ('assistant','tool')` 恰 840 行）；
  - 读出的 `content+parts` 字节：**5,303,940 → 2,685,160**；
  - 每次 `Collect` 的 `state.ParseMessage` 调用次数：**1560 → 840**；
  - 稳定态 `Collect` 耗时：**34.5–34.7 ms → 21.5–21.7 ms**；`TotalAlloc`：**26,006–26,011 KB → 14,273–14,279 KB**（更早一轮同型运行的数字为 42.6–43.6 ms / 26,004 KB → 25.1–31.0 ms / 14,273 KB，机器抖动可见，量级与方向一致）；
  - 首次 `Collect`（含一次性 citation backfill 扫描，本计划不动它）：**38.2 ms / 34,148 KB → 26.0 ms / 22,421 KB**。
- cwd 查询探针（3 节点会话树：main + 2 个子会话，每节点 5 组相对路径 `read_file`）：一次 `Collect` 的 `SessionWorkingDir` 调用次数 **4 → 3**（修前 root 被查 2 次）。
- 采集结果等价：红态/绿态对新测试 `TestMemoryRecallNarrowRowsKeepEveryRecallSignal` 与整包 `./pkg/memory` 均绿，`MemoryRecall` 字段逐字不变（见 `## 评审记录` 的 green 与 mutation 记录）。

**已排除的竞争解释**：(a) 慢在 `backfillMissingCitationParts`？它只在每个 `store` 第一次 `Collect` 时跑（`citationBackfillGates` 的 `done` gate），稳定态 `Collect#2/#3` 仍在 34ms/26MB，故不是它；(b) 慢在 `ListSessionPromptStateByPrefix`/`sessionTree`？两者一次 `Collect` 各 1 次 + 每个节点 1 次，行数极小，修后这两条路径一字未改而耗时仍减半；(c) 慢在解析大 `parts`？`ParseMessage` 次数减 46% 而耗时减约 38%、分配减 45%，方向吻合，且行数与字节数都已被 SQL 层量化确认；(d) 内存放大来自 `results` map 里的工具结果大文本？修前修后该 map 大小不变（同一批 tool 行），分配的差来自被丢掉的 `user`/`system` 行与其 18 列扫描值。

## Current state

目标文件角色：`pkg/memory/recall.go` 是召回视图的唯一收集器（`MemoryRecall` 类型 + 路径别名映射 + `RecallCollector` 与各 `record*` 采集函数）；`pkg/state/session_store.go` 是会话/消息持久化层（`fb_messages` 的全部读写与其 `dbx.SQL` 常量）；`pkg/memory/recall_test.go` 与 `pkg/state/session_store_test.go` 是两个包各自的测试集；`pkg/architecture/testdata/sqlite_sql_snapshot.json` 是 SQLite 字面量语句快照（由 `scripts/sqlite-sql-snapshot` 再生）。

以下摘录均实读自**已含 605 + 611 + 618 的基线树**（行号只作参考）：

- **`pkg/memory/recall.go`**
  - import 块（`:14-27`）：`context`, `encoding/json`, `fmt`, `path`, `path/filepath`, `sort`, `strconv`, `strings`, `time`，空行后 `pkg/llm`、`pkg/state`。**本计划不需要新增 import**（新代码只用 `strings` / `llm` / `state`）。
  - `Collect` 的 cwd → tree → 循环段（`:478-503`，本计划改动点）：
    ```go
    	cwd, _, _, err := c.store.SessionWorkingDir(ctx, sessionID)
    	if err != nil {
    		return nil, err
    	}
    	projectKey := ProjectKey(cwd)

    	tree, err := c.sessionTree(ctx, sessionID)
    	if err != nil {
    		return nil, err
    	}
    	if err := backfillMissingCitationParts(ctx, c.store, tree); err != nil {
    		return nil, err
    	}

    	merged := make(map[string]*recalledSeed)
    	var citations []citationSeed
    	for _, node := range tree {
    		records, sessionCitations, err := c.collectSession(ctx, node, projectKey)
    		if err != nil {
    			return nil, err
    		}
    		for _, record := range records {
    			mergeRecalled(merged, record)
    		}
    		citations = append(citations, sessionCitations...)
    	}
    ```
  - `collectSession`（`:663-694`，本计划改动点）：
    ```go
    // collectSession gathers one session's contributions: its manifest rows and
    // its persisted messages.
    func (c *RecallCollector) collectSession(ctx context.Context, node sessionNode, projectKey string) ([]recalledSeed, []citationSeed, error) {
    	records, err := c.collectManifests(ctx, node, projectKey)
    	if err != nil {
    		return nil, nil, err
    	}
    	messages, err := c.store.ListAllMessages(ctx, node.id, 0)
    	if err != nil {
    		return nil, nil, err
    	}
    	var citations []citationSeed
    	results := toolResultsOf(messages)
    	cwds := map[string]*sessionDir{}
    	for _, msg := range messages {
    		agent := RecallAgentSubagent
    		if node.role == RecallRoleMain {
    			agent = RecallAgentMain
    		}
    		parsed, ok := state.ParseMessage(msg.Role, msg.Content, msg.PartsJSON)
    		if !ok {
    			continue
    		}
    		if strings.TrimSpace(parsed.Role) == llm.RoleAssistant {
    			citations = append(citations, citationsOfMessage(parsed, msg.CreatedAt, node, agent)...)
    			for _, call := range parsed.ToolCalls {
    				records = append(records, c.recordOfToolCall(ctx, node, projectKey, agent, call, results[call.ID], msg.CreatedAt, cwds)...)
    			}
    		}
    	}
    	return records, citations, nil
    }
    ```
  - `toolResultsOf`（`:773-790`，本计划删除）：
    ```go
    // toolResultsOf maps tool_call_id → result text for one session's transcript.
    func toolResultsOf(messages []state.Message) map[string]string {
    	results := make(map[string]string)
    	for _, msg := range messages {
    		if strings.TrimSpace(msg.Role) != llm.RoleTool {
    			continue
    		}
    		parsed, ok := state.ParseMessage(msg.Role, msg.Content, msg.PartsJSON)
    		if !ok || strings.TrimSpace(parsed.ToolCallID) == "" {
    			continue
    		}
    		text := parsed.TextContent()
    		if text != "" {
    			results[parsed.ToolCallID] = text
    		}
    	}
    	return results
    }
    ```
  - `recordOfToolCall` 分派（`:795-809`，**不改**，仅说明分派）：
    ```go
    func (c *RecallCollector) recordOfToolCall(ctx context.Context, node sessionNode, projectKey string, agent string, call llm.ToolCall, result string, at int64, cwds map[string]*sessionDir) []recalledSeed {
    	name := strings.TrimSpace(call.Function.Name)
    	switch name {
    	case "memories_read":
    		return c.recordMemoryRead(node, projectKey, agent, call.Function.Arguments, result, at)
    	case "memories_search":
    		return c.recordMemorySearch(node, projectKey, agent, result, at)
    	case "read_file":
    		return c.recordFileRead(ctx, node, projectKey, agent, call.Function.Arguments, result, at, cwds)
    	case "shell":
    		return c.recordShellGrep(ctx, node, projectKey, agent, call.Function.Arguments, result, at, cwds)
    	default:
    		return nil
    	}
    }
    ```
  - `sessionDir` 注释（`:1007-1012`，本计划只改注释）：
    ```go
    // sessionDir memoizes one session's persisted working directory for one
    // collection pass, so a transcript with many file reads asks the store once.
    type sessionDir struct {
    	loaded bool
    	dir    string
    }
    ```
  - `sessionWorkingDir`（`:1017-1030`，**不改**）与 `resolveFileToolPath`（`:1040-1055`，**不改**）：后者先判 `absoluteMemoryPath(slashed)`，否则 `cwd := c.sessionWorkingDir(ctx, node, cwds)` 拼 `cwd + "/" + slashed` 再 `NormalizeMemoryPath(c.roots, projectKey, joined)`。cwd 为空时返回 `false`（相对路径绝不凭空解析）。
  - `agentOfRole(role string) string`（`:750-755`）已存在，可替换 `collectSession` 里那段 `RecallAgentSubagent` / `RecallAgentMain` 的重复判定（等价：`node.role == RecallRoleMain` → main，否则 subagent）。
  - 相关但不改：`sessionTree`（`:535-552`，BFS，`RecallMaxSessions=200` 封顶，`visited` 去重 —— 每个 `node.id` 只出现一次，这是「整棵树一份 cwds map 按 `node.id` 分键」不串会话的前提）；`collectManifests`（`:703-747`）。
- **`pkg/state/session_store.go`**
  - `messageColumnsJoined`（`:2331`）与 `messageColumns`（`:2326`）：18 列 + `LEFT JOIN fb_runs` 的 4 个 run 计时列。
  - `listStoredMessagesSince`（`:2532-2580`，**不改**）：`SELECT ` + `messageColumnsJoined` + `FROM fb_messages m LEFT JOIN fb_runs r ON r.id = m.run_id WHERE m.session_id = ` + 占位 + ` AND m.visibility = 'visible'` + 可选 `AND m.id > ?` + `ORDER BY m.id DESC` + 可选 `LIMIT`，随后 Go 内反转成时间序。
  - `ListAllMessages`（`:2583-2597`，**不改**）：
    ```go
    func (s *SessionStore) ListAllMessages(ctx context.Context, sessionID string, limit int) ([]Message, error) {
    	rows, err := s.listAllStoredMessages(ctx, sessionID, limit)
    	if err != nil {
    		return nil, err
    	}
    	out := make([]Message, 0, len(rows))
    	for _, row := range rows {
    		out = append(out, messageFromStored(row))
    	}
    	return out, nil
    }
    ```
  - `SessionWorkingDir`（`:1566-1583`）：`QueryRowContext(sessionWorkingDirSelectSQL.For(...), sessionID, s.AgentID()).Scan(&cwd, &title)`，`sql.ErrNoRows` → `("", "", false, nil)`。
  - `dbx.SQL` 常量块收尾（`:496-506`，本计划在该 `)` 之前插入新常量）：
    ```go
    	lastToolResultContentSQL = dbx.SQL{
    		SQLite: `SELECT content FROM fb_messages
    		WHERE session_id=? AND role='tool'
    		ORDER BY id DESC LIMIT 1`,
    		MySQL: `SELECT content FROM fb_messages
    		WHERE session_id=? AND role='tool'
    		ORDER BY id DESC LIMIT 1`,
    		Postgres: `SELECT content FROM fb_messages
    		WHERE session_id=$1 AND role='tool'
    		ORDER BY id DESC LIMIT 1`,
    	}
    )
    ```
  - `requireOwned`（`:1125-1145`）：`sessionOwnerSelectSQL` 查 `fb_sessions` 的 `agent_id`，`sql.ErrNoRows` → `nil`（ghost 会话不报错），不同 agent → `fmt.Errorf("%w: %s", ErrSessionNotOwned, sessionID)`。
  - `dbx.SQL` 结构（`pkg/state/dbx/dbx.go:40-62`）：`{SQLite, MySQL, Postgres string}`，`For(d)` 命中空臂会 panic（由 `TestEveryDBXSQLArmIsFilled` 兜住）。
  - schema 事实（`pkg/state/schema.sql:107-131`，**不改**）：`fb_messages.role` 带 `CHECK (role IN ('user','assistant','tool','reasoning','system'))`、`visibility` 带 `CHECK (visibility IN ('visible','repaired','withdrawn','rewound'))`，两列都 `NOT NULL`；现有索引 `idx_fb_messages_session_visibility ON fb_messages(session_id, visibility)` 与 `idx_fb_messages_run`。
- **`pkg/state/message_parts.go`（只读参照，不改）**：`func ParseMessage(role string, content string, partsJSON string) (llm.Message, bool)`（`:382`）先把 role 小写，`assistant` 行会解 `MemoryCitation`，`tool` 行要求 `tool_call_id` 非空否则 `ok=false`；compaction 行在 role 判定**之前**就返回 `llm.Message{Compaction: ...}`（`Role` 为空串）且 `ok=true` —— 这正是「按解析后角色分流、compaction 行自然被丢弃」等价于现状的原因。`func MessagePartsJSON(msg llm.Message, fallbackText string) string`（`:286`）在 `llm.RoleTool` 分支写出 `{"type":"tool_result_meta","tool_call_id":...}`（`:356-361`）。`llm.ToolResultMessage(toolCallID string, parts ...ContentPart) Message`（`pkg/llm/llm.go:494-496`）把 `Role` 置为 `tool`。`llm.TextContent()`（同文件 `:443-445`）拼接 `ContentTypeText` 分片。
- **`pkg/memory/recall_test.go`（只读参照 + 追加）**：既有 helper 签名逐字（`:20/51/60/70/82/89/95/799`）：
  ```go
  func newRecallFixture(t *testing.T) (context.Context, *state.SessionStore, *RecallCollector, string)
  func appendStoredMessage(t *testing.T, store *state.SessionStore, session string, msg llm.Message)
  func assistantWithCall(t *testing.T, name, arguments, callID string) llm.Message
  func toolResult(t *testing.T, callID, text string) llm.Message
  func recallScopeRoot(t *testing.T, roots Roots, projectKey string, global bool) string
  func citationMessage(t *testing.T, path string, start, end int, note string) llm.Message
  ```
  该文件 import 已含 `context`, `encoding/json`, `fmt`, `os`, `path/filepath`, `strconv`, `strings`, `testing`, `pkg/llm`, `pkg/state` —— 新测试**不需要新增 import**。文件末尾是 `TestMemoryRecallLooksLikeGrepCommand`（618 追加的最后一个测试函数），本计划在它之后追加。参照的既有测试模式：`TestMemoryRecallSubagentTree`（子会话树与归因）、`TestMemoryRecallCollectReadFile`（`read_file` 记忆读取）、`TestMemoryRecallCitationMatchedAndClamped`（引用窗口）、`TestMemoryRecallFileToolsNeverReadWorkspacePathsAsMemory`（相对路径不解析成记忆文件）。
- **`pkg/state/session_store_test.go`（只读参照 + 追加）**：helper `openStateDB(t *testing.T) *sql.DB`（定义在 `pkg/state/action_service_test.go:1344-1352`，`OpenStateForTest` + `t.TempDir()`），`NewSessionStore(db, "main")`，`store.Ensure(ctx, id, title)` / `store.EnsureAt(ctx, id, title, SessionBirth{...})`；既有同型测试：`TestSessionPromptStateManifestPrefixListing`、`TestMemoryRecallSessionTreeQueries`。文件 import 已含 `context`, `errors`, `testing`（新测试不需要新增 import）。文件末尾是 `TestSessionResumePageSearch` 的收尾三行：
  ```go
  	if err != nil || len(byTitleOnly) != 0 {
  		t.Fatalf("status search without ExecutionStatus = %+v (err=%v), want none", byTitleOnly, err)
  	}
  }
  ```
- **`pkg/architecture`（只读门禁）**：`TestSQLiteStatementsUnchanged`（`pkg/architecture/sqlite_sql_test.go:22`）比对全仓 SQLite 字面量集合与 `pkg/architecture/testdata/sqlite_sql_snapshot.json`；`TestStatementsHaveDialectArms` / `TestEveryDBXSQLArmIsFilled`（`dialect_coverage_test.go:19/35`）要求每条语句三方言齐备；`TestStateTablesExistInEveryDialectSchema`；`TestFanOutOnlyShrinks` / `TestImportsAreGroupedStdlibFirst` / `TestFileNamesHaveAtMostTwoUnderscores` / `TestTestFilesCorrespondToProductionFiles`。本计划不新增 import、不新建文件。
- **项目约定**：Go 侧 `gofmt` 干净是硬要求；Conventional Commits + `git commit -s`（DCO）+ footer `Executed-by: <UI footer 模型显示名>@<effort>`（须过 `scripts/check-commit-message.sh`）；注释用英文（沿用文件风格）；用户可见文案不暴露内部字段/表名、不用中点分隔（本计划不改任何用户可见文案与 locale 文案）；SQL 一律走 `dbx.SQL` 三方言；路径比较一律 slash 形式（`filepath.ToSlash`），保证 Windows/macOS/Linux 语义一致。

## Commands you will need

设 `WT` 为派发方给你的 worktree 根（如 `.worktrees/plan-627`），`MAIN_CHECKOUT` 为主检出路径（派发方告知；命令里不要写死 `/Users/...`）。

```bash
# worktree 准备（只在缺件时做一次）：Go 侧 go:embed 要 pkg/gateway/dist，third_party 是软链
cd "$WT"
cp -R "$MAIN_CHECKOUT/pkg/gateway/dist/." pkg/gateway/dist/    # 覆盖 .gitkeep，补齐真实构建产物（缺它 ./pkg/architecture 的 TestWebBuildLoadsNoExternalAsset 会红）
for n in libtokenizers pdfium; do [ -e "third_party/$n" ] || ln -sfn "$MAIN_CHECKOUT/third_party/$n" "third_party/$n"; done
```

```bash
# Go 测试的公共环境前缀。TREE / PKG_CONFIG_PATH / go_env 是 shell 状态：
# 每开一个新 shell 都要先跑一遍这三行，下面表格与各 Step 的命令都依赖它们。
export TREE="$WT"
export PKG_CONFIG_PATH="$TREE/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
go_env() { FOREBRAIN_HOME="$(mktemp -d)" GOTMPDIR="${TMPDIR:-/tmp}" CGO_ENABLED=1 "$@"; }
```

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `cd "$TREE" && gofmt -l pkg/memory/recall.go pkg/memory/recall_test.go pkg/state/session_store.go pkg/state/session_store_test.go` | 无输出（exit 0） |
| vet | `cd "$TREE" && go_env go vet -tags fts5 ./pkg/memory ./pkg/state` | exit 0，无输出 |
| 新增 memory 测试（4 条） | 见下方 fenced 块 `RECALL4` | 见 Step 1 / Step 6 的 Verify |
| 新增 state 测试（1 条） | 见下方 fenced 块 `STORE1` | `exit=0`、`^--- PASS: TestListRecallMessagesNarrowsToAssistantAndToolRows` 计数 = 1、`no tests to run` 计数 = 0 |
| `pkg/memory` 全包 | `cd "$TREE" && go_env go test -tags fts5 ./pkg/memory -count=1` | `ok  github.com/forebrain-harness/forebrain-harness/pkg/memory`（约 11-30s） |
| `pkg/state` 全包 | `cd "$TREE" && go_env go test -tags fts5 ./pkg/state -count=1` | `ok  github.com/forebrain-harness/forebrain-harness/pkg/state`（约 7-30s） |
| `pkg/architecture` 全包 | `cd "$TREE" && go_env go test -tags fts5 ./pkg/architecture -count=1` | `ok  github.com/forebrain-harness/forebrain-harness/pkg/architecture`（约 3-11s；`pkg/gateway/dist` 需有真实产物，见上） |
| SQLite 快照再生 | `cd "$TREE" && CGO_ENABLED=1 go run ./scripts/sqlite-sql-snapshot -out pkg/architecture/testdata/sqlite_sql_snapshot.json` | `wrote 299 statements to pkg/architecture/testdata/sqlite_sql_snapshot.json` |
| SQL 快照守卫 | `cd "$TREE" && go_env go test -tags fts5 ./pkg/architecture -run '^TestSQLiteStatementsUnchanged$' -count=1 -v` | `exit=0`、`--- PASS: TestSQLiteStatementsUnchanged` 计数 = 1、`no tests to run` 计数 = 0 |

精确 `-run` 正则统一放这里（GFM 表格会吞裸 `|`，所以不进表格）：

```bash
RECALL4='^TestMemoryRecallCollectorReadsNarrowRows$|^TestMemoryRecallCollectorSharesOneWorkingDirCache$|^TestMemoryRecallTreeResolvesEachSessionsOwnWorkingDir$|^TestMemoryRecallNarrowRowsKeepEveryRecallSignal$'
STORE1='^TestListRecallMessagesNarrowsToAssistantAndToolRows$'

# 用法：把 $RECALL4 / $STORE1 原样代入 -run（Go 的 -run 是 RE2，'|' 是交替，不要转义成 \|）
cd "$TREE" && go_env go test -tags fts5 ./pkg/memory -run "$RECALL4" -count=1 -v > /tmp/p627-recall.log 2>&1; echo "exit=$?"
grep -c '^--- PASS: TestMemoryRecall' /tmp/p627-recall.log
grep -c '^--- FAIL: TestMemoryRecall' /tmp/p627-recall.log
grep -c 'no tests to run' /tmp/p627-recall.log

cd "$TREE" && go_env go test -tags fts5 ./pkg/state -run "$STORE1" -count=1 -v > /tmp/p627-store.log 2>&1; echo "exit=$?"
grep -c '^--- PASS: TestListRecallMessagesNarrowsToAssistantAndToolRows' /tmp/p627-store.log
grep -c 'no tests to run' /tmp/p627-store.log
```

## Scope

**In scope**（只许修改这 5 个文件）：

- `pkg/memory/recall.go`
- `pkg/memory/recall_test.go`
- `pkg/state/session_store.go`
- `pkg/state/session_store_test.go`
- `pkg/architecture/testdata/sqlite_sql_snapshot.json`（**脚本再生，无回放块**：只在 Step 3 用官方脚本 `go run ./scripts/sqlite-sql-snapshot -out ...` 再生，绝不手改）

**Out of scope**（不要碰）：

- `plans/README.md` 与本计划文件 `plans/627-recall-collector-narrow-query.md`（由 reviewer 维护状态）。
- `pkg/tui/recall_panel.go` 及 TUI 侧召回面板改动：归 **plan 629**（渲染侧），本计划只改收集器。
- `pkg/memory/instruction.go`（冻结清单/`renderRecallSection`）、`pkg/memory/turn_reads.go`、`pkg/memory/files.go`、`pkg/memory/backend.go`：只读参照，不改。
- `pkg/memory/citation_backfill.go`：它自己那一次 `ListAllMessages`（每个 `store` 只在首次 `Collect` 跑一次）**不在本计划范围**（见 Maintenance notes）；不改它的签名、不改它的 gate。
- `pkg/state/schema.sql` / `schema_mysql.sql` / `schema_postgres.sql` / `schema_migrations.go` / 任何迁移：**零 schema 变更**（不加列、不加表、不加索引）。
- `pkg/state/dbx/*`、`pkg/llm/*`、`pkg/gateway/*`、`pkg/tool/*`、`pkg/run/*`、前端与 VS Code webview：只读参照，不改。
- `pkg/memory/recall.go` 里 605/618 已改好的 `pathClean` / `collectManifests` / `parseNumberedLines` / `recordFileRead` / `recordShellGrep` / `recordShellGrep` 的 grep helper / `mergeRecalled` / `unionSnapshots`：不动。
- 任何用户可见文案、locale 文案、工具描述、`plans/` 下其它计划文件。

## Git workflow

在派发方提供的 worktree（形如 `.worktrees/<name>`，已含 605 + 611 + 618 的提交或由其 HEAD 切出）内工作，**不要自己创建 worktree**。按逻辑单元提交（Conventional Commits，建议 `perf(memory): read only the recall rows once and share the working-dir cache`，若分两次提交可用 `feat(state): narrow transcript reader for the recall collector` + `perf(memory): collect recall from the narrow rows in one parse`），提交用 `git commit -s`（DCO）并带 footer `Executed-by: <你的 UI footer 模型显示名>@<effort>`（必须能过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。本计划改了 SQLite 字面量，**必须**在同一提交里带上 Step 3 再生的 `pkg/architecture/testdata/sqlite_sql_snapshot.json`。**永不 push、永不 merge 到用户分支**。若派发简报要求留工作区不提交则按简报执行。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

在 worktree 根目录执行，逐条确认输出与期望一致（计数在「已含 605 + 611 + 618 的基线树」上实跑核对过；行号仅供参考）：

```bash
git status --porcelain -- pkg/memory/recall.go pkg/memory/recall_test.go pkg/state/session_store.go pkg/state/session_store_test.go pkg/architecture/testdata/sqlite_sql_snapshot.json
grep -c 'func (c \*RecallCollector) collectSession(' pkg/memory/recall.go
grep -c 'c.store.ListAllMessages(ctx, node.id, 0)' pkg/memory/recall.go
grep -c 'func toolResultsOf(' pkg/memory/recall.go
grep -c 'state.ParseMessage(' pkg/memory/recall.go
grep -c 'cwds := map\[string\]\*sessionDir{}' pkg/memory/recall.go
grep -c 'func (c \*RecallCollector) sessionWorkingDir(' pkg/memory/recall.go
grep -c 'func (s \*SessionStore) ListRecallMessages(' pkg/state/session_store.go || true
grep -c 'recallMessagesSelectSQL' pkg/state/session_store.go || true
grep -c 'func (s \*SessionStore) ListAllMessages(' pkg/state/session_store.go
grep -c 'store.ListAllMessages(ctx, node.id, 0)' pkg/memory/citation_backfill.go
grep -c 'func TestMemoryRecallCollectorReadsNarrowRows\|func TestMemoryRecallCollectorSharesOneWorkingDirCache\|func TestMemoryRecallTreeResolvesEachSessionsOwnWorkingDir\|func TestMemoryRecallNarrowRowsKeepEveryRecallSignal' pkg/memory/recall_test.go || true
grep -c 'func TestListRecallMessagesNarrowsToAssistantAndToolRows' pkg/state/session_store_test.go || true
grep -c '^  "' pkg/architecture/testdata/sqlite_sql_snapshot.json
tail -8 pkg/memory/recall_test.go
tail -4 pkg/state/session_store_test.go
```

期望（在基线上实跑得到的数字）：

- 第一条：干净 worktree 为空（若带着 611 尚未提交的快照再生改动，只落在 `pkg/architecture/testdata/sqlite_sql_snapshot.json`，属**预期**）。
- `collectSession(` → **1**；`c.store.ListAllMessages(ctx, node.id, 0)` → **1**；`func toolResultsOf(` → **1**；`state.ParseMessage(` → **2**（`toolResultsOf` 1 + `collectSession` 1，这是「解析两遍」的直接计数证据）；`cwds := map[string]*sessionDir{}` → **1**；`func (c *RecallCollector) sessionWorkingDir(` → **1**。
- `ListRecallMessages(）` → **0**、`recallMessagesSelectSQL` → **0**（新符号尚不存在）。
- `func (s *SessionStore) ListAllMessages(` → **1**（原读取入口仍在，本计划不改它）；`pkg/memory/citation_backfill.go` 里的同一调用 → **1**（本计划不动它）。
- 四个新 memory 测试名与那一个 state 测试名 → **各 0**（都尚未存在）。
- 快照语句数 `grep -c '^  "'` → **298**（已含 611 的快照再生）；若你的树显示 **295**，说明快照还没带上 611 的再生（累积基线树就是这样），**不算 STOP**，按 Step 3 的对照表处理。
- `tail` 两段输出逐字等于本文 `## Current state` 里给出的末尾摘录。

再核对 `## Current state` 里本计划要改的逐段摘录逐字出现（`Collect` 的 cwd/tree/循环段、`collectSession` 整段、`toolResultsOf` 整段、`sessionDir` 注释、`lastToolResultContentSQL` 常量 + 收尾 `)`、`ListAllMessages` 整段、两个测试文件末尾摘录）。任一不一致 → STOP 1。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

本步只有 **1 个 EDIT 块**，在 `pkg/memory/recall_test.go`：在文件最后一个测试函数 `TestMemoryRecallLooksLikeGrepCommand` 的 `for _, tc := range cases { … }` 收尾之后追加 4 个测试。**这些测试只用既有 API（`Collect` / `newRecallFixture` / `os.ReadFile("recall.go")`），不引用尚不存在的 `ListRecallMessages`**，所以在红态（只回放到本块）能编译并断言红，不会 build failed。

**本步结束后累计补丁块数 = K_red = 1**（红态机械验证用：`python3 /tmp/memory-plans-gen/replay.py --plan <计划绝对路径> --tree <副本树> --upto-block 1`）。

<!-- EDIT pkg/memory/recall_test.go -->
Find:
```go
	for _, tc := range cases {
		if got := LooksLikeGrepCommand(tc.command); got != tc.want {
			t.Fatalf("LooksLikeGrepCommand(%q) = %v, want %v", tc.command, got, tc.want)
		}
	}
}
```
Replace:
```go
	for _, tc := range cases {
		if got := LooksLikeGrepCommand(tc.command); got != tc.want {
			t.Fatalf("LooksLikeGrepCommand(%q) = %v, want %v", tc.command, got, tc.want)
		}
	}
}

// TestMemoryRecallCollectorReadsNarrowRows pins the collector's transcript
// read: it asks the store for the assistant and tool rows it uses, never the
// whole transcript, and parses each row once instead of decoding every row of
// every session on every Collect.
func TestMemoryRecallCollectorReadsNarrowRows(t *testing.T) {
	src, err := os.ReadFile("recall.go") // go test runs in pkg/memory
	if err != nil {
		t.Fatal(err)
	}
	body := string(src)
	if n := strings.Count(body, "c.store.ListAllMessages("); n != 0 {
		t.Fatalf("collector still reads the whole transcript: %d ListAllMessages call sites, want the narrow ListRecallMessages read", n)
	}
	if n := strings.Count(body, "c.store.ListRecallMessages("); n != 1 {
		t.Fatalf("ListRecallMessages call sites = %d, want the one narrow transcript read", n)
	}
	if n := strings.Count(body, "state.ParseMessage("); n != 1 {
		t.Fatalf("state.ParseMessage call sites = %d, want 1: a transcript row is parsed once, not once per pass", n)
	}
}

// TestMemoryRecallCollectorSharesOneWorkingDirCache pins the working-directory
// cache's lifetime: one cache per Collect, seeded with the walking session's
// own directory, so the root's directory is not read from the store twice.
func TestMemoryRecallCollectorSharesOneWorkingDirCache(t *testing.T) {
	src, err := os.ReadFile("recall.go")
	if err != nil {
		t.Fatal(err)
	}
	body := string(src)
	if strings.Contains(body, "cwds := map[string]*sessionDir{}") {
		t.Fatal("the collector still builds a per-session working-directory cache; one Collect keeps one cache for the whole walk")
	}
	if n := strings.Count(body, "cwds := map[string]*sessionDir{sessionID: {loaded: true"); n != 1 {
		t.Fatalf("Collect-level working-directory cache = %d, want one cache seeded with the root session's directory", n)
	}
	if n := strings.Count(body, "collectSession(ctx context.Context, node sessionNode, projectKey string, cwds map[string]*sessionDir)"); n != 1 {
		t.Fatalf("collectSession taking the shared cache = %d, want 1", n)
	}
}

// TestMemoryRecallTreeResolvesEachSessionsOwnWorkingDir is the behavioural
// half of the shared working-directory cache: every session in the walk
// resolves a relative file tool path against its own persisted directory. The
// subagent works inside the project's memory root, so its relative read names
// a memory file; the walking session works in the project directory, so its
// own relative read names nothing recalled.
func TestMemoryRecallTreeResolvesEachSessionsOwnWorkingDir(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	memoryRoot := recallScopeRoot(t, collector.roots, projectKey, false)
	if err := os.MkdirAll(filepath.Join(memoryRoot, "extensions/ad_hoc/notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(memoryRoot, "extensions/ad_hoc/notes/scout.md"), []byte("note one\nnote two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := store.EnsureAt(ctx, "s-sub", "memory scout", state.SessionBirth{Cwd: memoryRoot}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetParentSessionID(ctx, "s-sub", "s-main"); err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-sub", assistantWithCall(t, "read_file", `{"file_path":"extensions/ad_hoc/notes/scout.md"}`, "sub-1"))
	appendStoredMessage(t, store, "s-sub", toolResult(t, "sub-1", "1| note one\n2| note two"))
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "read_file", `{"file_path":"MEMORY.md"}`, "main-1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "main-1", "1| workspace line"))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %d, want the subagent's own directory to be the only one that resolves: %+v", len(recall.Recalled), recall.Recalled)
	}
	entry := recall.Recalled[0]
	if entry.Path != "extensions/ad_hoc/notes/scout.md" || entry.Kind != RecallKindNote || entry.Source != RecallSourceRead {
		t.Fatalf("recalled entry wrong: %+v", entry)
	}
	if entry.FirstSeen.SessionID != "s-sub" || entry.FirstSeen.Agent != RecallAgentSubagent {
		t.Fatalf("the subagent's own working directory must resolve its read: %+v", entry.FirstSeen)
	}
	if len(recall.Sessions) != 2 || recall.Sessions[0].ID != "s-main" || recall.Sessions[1].ID != "s-sub" {
		t.Fatalf("sessions = %+v, want main then the subagent", recall.Sessions)
	}
}

// TestMemoryRecallNarrowRowsKeepEveryRecallSignal is the equivalence guard
// for the narrowed transcript read: the collector skips the rows it does not
// need — the user's words, the system prompt, a reasoning block, a compaction
// marker, a withdrawn result — without losing one signal it does need: a
// memory read, a file read, a citation, and the last non-empty result a call
// id ever returned.
func TestMemoryRecallNarrowRowsKeepEveryRecallSignal(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	memoryRoot := recallScopeRoot(t, collector.roots, projectKey, false)
	insertRaw := func(role, visibility, content, parts string, at int64) {
		t.Helper()
		if _, err := store.DB().Exec(`INSERT INTO fb_messages(session_id, role, visibility, content, parts, created_at) VALUES('s-main',?,?,?,?,?)`, role, visibility, content, parts, at); err != nil {
			t.Fatal(err)
		}
	}

	// Rows no recall evidence lives in.
	appendStoredMessage(t, store, "s-main", llm.UserMessage(llm.Text("remember MEMORY.md rule one")))
	insertRaw("system", "visible", "system prompt about MEMORY.md", "[]", 10)
	insertRaw("reasoning", "visible", "thinking about MEMORY.md", "[]", 11)
	insertRaw("user", "visible", "", `[{"type":"compaction","id":"c1","encrypted_content":"sealed"}]`, 12)

	// A memories_read pair: the result's own path and start line anchor it.
	readResult, err := json.Marshal(map[string]any{"path": "MEMORY.md", "start_line_number": 1, "content": "rule one\nrule two"})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "memories_read", `{"path":"MEMORY.md"}`, "read-1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "read-1", string(readResult)))

	// One call id answered twice: the later non-empty result is the one the
	// model saw, and an empty result written after it never blanks it.
	noteArgs := `{"file_path":` + strconv.Quote(filepath.ToSlash(memoryRoot+"/extensions/ad_hoc/notes/kept.md")) + `}`
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "read_file", noteArgs, "file-1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "file-1", "1| first note"))
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "read_file", noteArgs, "file-1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "file-1", "1| later note"))
	insertRaw("tool", "visible", "", state.MessagePartsJSON(llm.ToolResultMessage("file-1"), ""), 900)

	// A withdrawn tool result never reached the model.
	ghostArgs := `{"file_path":` + strconv.Quote(filepath.ToSlash(memoryRoot+"/extensions/ad_hoc/notes/ghost.md")) + `}`
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "read_file", ghostArgs, "ghost-1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "ghost-1", "1| ghost note"))
	if _, err := store.DB().Exec(`UPDATE fb_messages SET visibility='withdrawn' WHERE role='tool' AND parts LIKE '%ghost-1%'`); err != nil {
		t.Fatal(err)
	}

	// The model's citation of the memory it read.
	appendStoredMessage(t, store, "s-main", citationMessage(t, "MEMORY.md", 1, 1, "used the rule"))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 2 {
		t.Fatalf("recalled = %d, want the memory read and the note read: %+v", len(recall.Recalled), recall.Recalled)
	}
	byPath := map[string]RecalledEntry{}
	for _, entry := range recall.Recalled {
		byPath[entry.Path] = entry
	}
	summary, ok := byPath["MEMORY.md"]
	if !ok || summary.Source != RecallSourceRead || summary.Snapshot == nil || len(summary.Snapshot.Lines) != 2 {
		t.Fatalf("the memories_read entry is wrong: %+v", summary)
	}
	if summary.Snapshot.Lines[0].Number != 1 || summary.Snapshot.Lines[0].Text != "rule one" || summary.Snapshot.Lines[1].Text != "rule two" {
		t.Fatalf("the memories_read snapshot is wrong: %+v", summary.Snapshot)
	}
	note, ok := byPath["extensions/ad_hoc/notes/kept.md"]
	if !ok || note.Source != RecallSourceRead || note.Kind != RecallKindNote {
		t.Fatalf("the read_file entry is wrong: %+v", note)
	}
	if note.Snapshot == nil || len(note.Snapshot.Lines) != 1 || note.Snapshot.Lines[0].Text != " later note" {
		t.Fatalf("the last non-empty tool result must be the one recalled: %+v", note.Snapshot)
	}
	if _, leaked := byPath["extensions/ad_hoc/notes/ghost.md"]; leaked {
		t.Fatalf("a withdrawn tool result was recalled: %+v", recall.Recalled)
	}
	if len(recall.Cited) != 1 || !recall.Cited[0].Available || recall.Cited[0].Path != "MEMORY.md" || recall.Cited[0].LineStart != 1 {
		t.Fatalf("cited = %+v, want the one available citation of MEMORY.md line 1", recall.Cited)
	}
	want := RecallCounts{Recalled: 2, Cited: 1, CitedPercent: 50}
	if recall.Counts != want {
		t.Fatalf("counts = %+v, want %+v", recall.Counts, want)
	}
}
```

**Verify**（红态，必须先看到失败再往下走）：

```bash
cd "$TREE" && go_env go test -tags fts5 ./pkg/memory -run "$RECALL4" -count=1 -v > /tmp/p627-red.log 2>&1; echo "exit=$?"
grep -c '^--- FAIL: TestMemoryRecall' /tmp/p627-red.log     # 期望 2
grep -c '^--- PASS: TestMemoryRecall' /tmp/p627-red.log     # 期望 2
grep -c 'no tests to run' /tmp/p627-red.log                 # 期望 0
grep -n 'collector still reads the whole transcript' /tmp/p627-red.log
grep -n 'still builds a per-session working-directory cache' /tmp/p627-red.log
```

预期：`exit=1`；**2 FAIL / 2 PASS**；失败原文两条（不是编译失败、不是 `no tests to run`）：
`collector still reads the whole transcript: 1 ListAllMessages call sites, want the narrow ListRecallMessages read`
（`TestMemoryRecallCollectorReadsNarrowRows`）与
`the collector still builds a per-session working-directory cache; one Collect keeps one cache for the whole walk`
（`TestMemoryRecallCollectorSharesOneWorkingDirCache`）。两条守卫 `TestMemoryRecallTreeResolvesEachSessionsOwnWorkingDir` 与 `TestMemoryRecallNarrowRowsKeepEveryRecallSignal` 红绿两态都 PASS（它们钉住的是"行为不许变"）。

### Step 2: 窄查询常量 `recallMessagesSelectSQL`（生产代码）

本步只有 **1 个 EDIT 块**，在 `pkg/state/session_store.go`：在 `dbx.SQL` 常量块收尾的 `lastToolResultContentSQL` 之后、`const (...)` 的 `)` 之前插入新常量。本步之后**编译通过**，但 `TestSQLiteStatementsUnchanged` 会**预期变红**（快照尚未再生）——Step 3 处理。

<!-- EDIT pkg/state/session_store.go -->
Find:
```go
	lastToolResultContentSQL = dbx.SQL{
		SQLite: `SELECT content FROM fb_messages
		WHERE session_id=? AND role='tool'
		ORDER BY id DESC LIMIT 1`,
		MySQL: `SELECT content FROM fb_messages
		WHERE session_id=? AND role='tool'
		ORDER BY id DESC LIMIT 1`,
		Postgres: `SELECT content FROM fb_messages
		WHERE session_id=$1 AND role='tool'
		ORDER BY id DESC LIMIT 1`,
	}
)
```
Replace:
```go
	lastToolResultContentSQL = dbx.SQL{
		SQLite: `SELECT content FROM fb_messages
		WHERE session_id=? AND role='tool'
		ORDER BY id DESC LIMIT 1`,
		MySQL: `SELECT content FROM fb_messages
		WHERE session_id=? AND role='tool'
		ORDER BY id DESC LIMIT 1`,
		Postgres: `SELECT content FROM fb_messages
		WHERE session_id=$1 AND role='tool'
		ORDER BY id DESC LIMIT 1`,
	}
	// recallMessagesSelectSQL is the narrowed transcript read the memory-recall
	// collector makes: only the rows that can carry recall evidence (an
	// assistant row's tool calls and memory citation, a tool row's result) and
	// only the four columns it reads. Every other role — the user's words, the
	// system prompt, a reasoning row — and every other column, including the
	// run join, is left in the database. The role filter is safe because
	// fb_messages.role is a CHECK-constrained vocabulary of lower-case words,
	// and it matches what the collector does with a row: the other roles
	// contribute nothing to it.
	recallMessagesSelectSQL = dbx.SQL{
		SQLite: `SELECT role, content, parts, created_at FROM fb_messages
		WHERE session_id=? AND visibility='visible' AND role IN ('assistant','tool')
		ORDER BY id`,
		MySQL: `SELECT role, content, parts, created_at FROM fb_messages
		WHERE session_id=? AND visibility='visible' AND role IN ('assistant','tool')
		ORDER BY id`,
		Postgres: `SELECT role, content, parts, created_at FROM fb_messages
		WHERE session_id=$1 AND visibility='visible' AND role IN ('assistant','tool')
		ORDER BY id`,
	}
)
```

**Verify**：

```bash
cd "$TREE" && gofmt -l pkg/state/session_store.go          # 期望：无输出
cd "$TREE" && go_env go build -tags fts5 ./pkg/state ./pkg/memory   # 期望：exit 0
cd "$TREE" && grep -c 'recallMessagesSelectSQL' pkg/state/session_store.go   # 期望 3（注释 1 + 常量定义 1 + Step 4 之后的 .For 调用 1；本步刚插入时是 2）
cd "$TREE" && grep -c "role IN ('assistant','tool')" pkg/state/session_store.go   # 期望 3（三方言各一行）
```

### Step 3: 再生 SQLite 快照并跑架构门禁（命令步，无代码块）

在 worktree 根目录执行。先用**未改动的快照**做一次「再生结果对账」，确认前置计划有没有给本树留下快照缺口：

```bash
cd "$TREE"
CGO_ENABLED=1 go run ./scripts/sqlite-sql-snapshot -out /tmp/p627-regen-check.json
diff /tmp/p627-regen-check.json pkg/architecture/testdata/sqlite_sql_snapshot.json > /tmp/p627-snap-before.diff; echo "diff-exit=$?"
grep -c '^[<>]' /tmp/p627-snap-before.diff
```

对账期望（**只有这两种情形是允许的**）：

- **1 行差异（0 删 + 1 加）**：你的树已含前置计划的快照再生（611 已落地），差异唯一一行就是**本计划自己**新增的 `SELECT role, content, parts, created_at FROM fb_messages …`。直接进入下面的正式再生。
- **14 行差异（5 删 + 9 加）**：这棵树的快照还停留在 611 之前（只出现在手工回放补丁、未跑 611 快照再生的口径树；正式 worktree 若已含 611 源码，基线快照应为 298 而只会看到上面的 1 行差异）。此形态下差异 = 611 的 5 删 + 8 加（13 行）+ 本计划自己那 1 行；若你的树快照是 295 但源码里**没有** 611 的语句（`grep -c 'COALESCE(MAX(id),0) FROM fb_messages' pkg/memory/*.go` = 0），说明基线根本没进 611，按 STOP 3/4 上报而不是走此分支。**判定只用下面这条关键字筛**，差异行里出现任何别的东西 → STOP 4：

```bash
grep '^[<>]' /tmp/p627-snap-before.diff | grep -v -E 'fb_memory_|SELECT COALESCE\(MAX\(id\),0\) FROM fb_messages|SELECT role, content, parts, created_at FROM fb_messages'
# 期望：空输出（13 条 611 语句中 12 条含 fb_memory_，余下 1 条是 SELECT COALESCE(MAX(id),0) FROM fb_messages；本计划 1 条）
grep -c '^[<>]' /tmp/p627-snap-before.diff    # 期望 1（已含 611）或 14（累积树）
```

611 那 13 条（仅供人工核对，脚本不解析）为：`DELETE FROM fb_memory_jobs WHERE agent_id=? AND kind IN (?,?)` 消失、`DELETE FROM fb_memory_stage1_outputs WHERE agent_id=?` 消失、`DELETE FROM fb_memory_stage1_outputs WHERE agent_id=? AND project_key=?` 消失、`SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE agent_id=?` 消失、`SELECT thread_id FROM fb_memory_stage1_outputs WHERE agent_id=? AND project_key=?` 消失；新增 `DELETE FROM fb_memory_jobs WHERE agent_id=? AND kind=?`、`INSERT INTO fb_memory_stage1_outputs(thread_id,agent_id,project_key,source_updated_at,raw_memory,rollout_summary,rollout_slug,generated_at,last_message_row_id) …`、`SELECT COALESCE(MAX(id),0) FROM fb_messages WHERE session_id=? AND visibility='visible'`、`SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE agent_id=? AND (TRIM(raw_memory)<>'' OR TRIM(rollout_summary)<>'')`、`SELECT j.job_key, COALESCE(s.cwd,''), COALESCE(s.updated_at,0) FROM fb_memory_jobs AS j …`、`SELECT o.thread_id, o.project_key, o.source_updated_at, o.last_message_row_id, COALESCE(s.updated_at, o.source_updated_at) …`、`UPDATE fb_memory_jobs SET status=?,finished_at=?,lease_until=NULL,ownership_token=NULL,retry_at=NULL,last_error=NULL, …`、`UPDATE fb_memory_stage1_outputs SET source_updated_at=?, raw_memory='', rollout_summary='', rollout_slug=NULL, …`。注意本步的 `/tmp/p627-regen-check.json` 是 Step 2 之后生成的，所以它**已经含**本计划新增的那一条（299 条）。

然后正式再生并跑门禁：

```bash
cd "$TREE"
CGO_ENABLED=1 go run ./scripts/sqlite-sql-snapshot -out pkg/architecture/testdata/sqlite_sql_snapshot.json
grep -c '^  "' pkg/architecture/testdata/sqlite_sql_snapshot.json          # 期望 299
grep -c "role IN ('assistant','tool')" pkg/architecture/testdata/sqlite_sql_snapshot.json   # 期望 1
go_env go test -tags fts5 ./pkg/architecture -run '^TestSQLiteStatementsUnchanged$' -count=1 -v > /tmp/p627-sql.log 2>&1; echo "exit=$?"
grep -c '^--- PASS: TestSQLiteStatementsUnchanged' /tmp/p627-sql.log       # 期望 1
grep -c 'no tests to run' /tmp/p627-sql.log                               # 期望 0
go_env go test -tags fts5 ./pkg/architecture -count=1                     # 期望 ok
```

预期：脚本打印 `wrote 299 statements to pkg/architecture/testdata/sqlite_sql_snapshot.json`（累积基线树是 295 → 299；已含 611 的树是 298 → 299，两者终点同为 299）；`TestSQLiteStatementsUnchanged` 恰 1 条 PASS；`./pkg/architecture` 整包 `ok`（含 `TestStatementsHaveDialectArms` 与 `TestEveryDBXSQLArmIsFilled`，证明新语句三方言齐备）。若脚本报错、或 `grep -c '^  "'` 不是 299、或某条门禁红 → STOP 4。

### Step 4: `state.RecallMessage` 与 `(*SessionStore).ListRecallMessages`（生产代码）

本步只有 **1 个 EDIT 块**，在 `pkg/state/session_store.go`：在 `ListAllMessages` 之后插入新类型与新方法。方法体只读 4 列、先 `requireOwned` 再查询、`rows.Err()` 收尾，与 `ListAllMessages` 的错误路径一致。

<!-- EDIT pkg/state/session_store.go -->
Find:
```go
// ListAllMessages returns the full stored transcript as Turns in chronological
// order, ignoring any compaction boundary. Resume replay uses this so the user
// sees their entire conversation history to scroll through — not the compacted
// model-context window that ListRecentMessages returns for the next prompt.
func (s *SessionStore) ListAllMessages(ctx context.Context, sessionID string, limit int) ([]Message, error) {
	rows, err := s.listAllStoredMessages(ctx, sessionID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]Message, 0, len(rows))
	for _, row := range rows {
		out = append(out, messageFromStored(row))
	}
	return out, nil
}
```
Replace:
```go
// ListAllMessages returns the full stored transcript as Turns in chronological
// order, ignoring any compaction boundary. Resume replay uses this so the user
// sees their entire conversation history to scroll through — not the compacted
// model-context window that ListRecentMessages returns for the next prompt.
func (s *SessionStore) ListAllMessages(ctx context.Context, sessionID string, limit int) ([]Message, error) {
	rows, err := s.listAllStoredMessages(ctx, sessionID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]Message, 0, len(rows))
	for _, row := range rows {
		out = append(out, messageFromStored(row))
	}
	return out, nil
}

// RecallMessage is one transcript row the memory-recall collector reads: an
// assistant row (its tool calls and memory citation) or a tool result row (the
// text a call returned). The collector reads no other role and no other
// column, so neither is fetched.
type RecallMessage struct {
	Role      string
	Content   string
	PartsJSON string
	CreatedAt int64
}

// ListRecallMessages returns one session's visible assistant and tool rows in
// chronological order, narrowed to the columns the memory-recall collector
// reads. It replaces a whole-transcript read for that caller: the user's and
// the system's rows carry no recall evidence, and a row's run timing, usage,
// display metadata and model are never consulted, so the collector no longer
// pays for reading, scanning and holding them.
func (s *SessionStore) ListRecallMessages(ctx context.Context, sessionID string) ([]RecallMessage, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if err := s.requireOwned(ctx, s.db, sessionID); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, recallMessagesSelectSQL.For(dbx.DialectOf(s.db)), sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]RecallMessage, 0, 32)
	for rows.Next() {
		var row RecallMessage
		if err := rows.Scan(&row.Role, &row.Content, &row.PartsJSON, &row.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}
```

**Verify**：

```bash
cd "$TREE" && gofmt -l pkg/state/session_store.go                          # 期望：无输出
cd "$TREE" && go_env go vet -tags fts5 ./pkg/state                         # 期望：exit 0
cd "$TREE" && grep -c 'func (s \*SessionStore) ListRecallMessages(ctx context.Context, sessionID string) (\[\]RecallMessage, error)' pkg/state/session_store.go   # 期望 1
cd "$TREE" && grep -c 'func (s \*SessionStore) ListAllMessages(ctx context.Context, sessionID string, limit int) (\[\]Message, error)' pkg/state/session_store.go   # 期望 1（原方法仍在）
cd "$TREE" && go_env go test -tags fts5 ./pkg/architecture -count=1        # 期望 ok（Step 3 的快照已含这条语句，本步不新增 SQL）
```

### Step 5: 新增 `ListRecallMessages` 的行为测试（不改生产代码）

本步只有 **1 个 EDIT 块**，在 `pkg/state/session_store_test.go` 的文件末尾追加 1 个测试。它覆盖的是**上一步已存在的新 API**，所以本步不存在「先红」：它是对新查询的独立行为覆盖（红态在 Step 1 已经给过）。**本步结束后累计补丁块数 = 4**。

<!-- EDIT pkg/state/session_store_test.go -->
Find:
```go
	if err != nil || len(byTitleOnly) != 0 {
		t.Fatalf("status search without ExecutionStatus = %+v (err=%v), want none", byTitleOnly, err)
	}
}
```
Replace:
```go
	if err != nil || len(byTitleOnly) != 0 {
		t.Fatalf("status search without ExecutionStatus = %+v (err=%v), want none", byTitleOnly, err)
	}
}

// TestListRecallMessagesNarrowsToAssistantAndToolRows pins the narrowed
// transcript read the memory-recall collector makes: the visible assistant and
// tool rows only, in transcript order, carrying the four columns the collector
// reads — and the same ownership refusal the full transcript read gives.
func TestListRecallMessagesNarrowsToAssistantAndToolRows(t *testing.T) {
	ctx := context.Background()
	db := openStateDB(t)
	store := NewSessionStore(db, "main")
	if err := store.Ensure(ctx, "s-recall", "recall rows"); err != nil {
		t.Fatal(err)
	}
	exec := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO fb_messages(session_id, role, visibility, content, parts, created_at) VALUES('s-recall','user','visible','ask about the rule','[]',10)`)
	exec(`INSERT INTO fb_messages(session_id, role, visibility, content, parts, created_at) VALUES('s-recall','system','visible','system prompt','[]',11)`)
	exec(`INSERT INTO fb_messages(session_id, role, visibility, content, parts, created_at) VALUES('s-recall','reasoning','visible','thinking','[]',12)`)
	exec(`INSERT INTO fb_messages(session_id, role, visibility, content, parts, created_at) VALUES('s-recall','assistant','visible','calling','[{"type":"text","text":"calling"}]',20)`)
	exec(`INSERT INTO fb_messages(session_id, role, visibility, content, parts, created_at) VALUES('s-recall','tool','visible','1| rule one','[]',21)`)
	exec(`INSERT INTO fb_messages(session_id, role, visibility, content, parts, created_at) VALUES('s-recall','assistant','withdrawn','taken back','[]',22)`)
	exec(`INSERT INTO fb_messages(session_id, role, visibility, content, parts, created_at) VALUES('s-recall','tool','repaired','repaired text','[]',23)`)

	rows, err := store.ListRecallMessages(ctx, "s-recall")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want the visible assistant and tool rows only: %+v", len(rows), rows)
	}
	if rows[0].Role != "assistant" || rows[0].Content != "calling" || rows[0].PartsJSON != `[{"type":"text","text":"calling"}]` || rows[0].CreatedAt != 20 {
		t.Fatalf("row 0 = %+v, want the assistant row in transcript order", rows[0])
	}
	if rows[1].Role != "tool" || rows[1].Content != "1| rule one" || rows[1].PartsJSON != "[]" || rows[1].CreatedAt != 21 {
		t.Fatalf("row 1 = %+v, want the tool row in transcript order", rows[1])
	}

	if rows, err := store.ListRecallMessages(ctx, "ghost"); err != nil || len(rows) != 0 {
		t.Fatalf("ghost rows = %+v err=%v, want none", rows, err)
	}
	if _, err := NewSessionStore(db, "stranger").ListRecallMessages(ctx, "s-recall"); !errors.Is(err, ErrSessionNotOwned) {
		t.Fatalf("another agent's read err = %v, want ErrSessionNotOwned", err)
	}
}
```

**Verify**：

```bash
cd "$TREE" && gofmt -l pkg/state/session_store_test.go                     # 期望：无输出
cd "$TREE" && go_env go test -tags fts5 ./pkg/state -run "$STORE1" -count=1 -v > /tmp/p627-store.log 2>&1; echo "exit=$?"   # 期望 exit=0
grep -c '^--- PASS: TestListRecallMessagesNarrowsToAssistantAndToolRows' /tmp/p627-store.log   # 期望 1
grep -c '^--- FAIL' /tmp/p627-store.log                                    # 期望 0
grep -c 'no tests to run' /tmp/p627-store.log                              # 期望 0
```

### Step 6: 采集器改窄读 + 单次解析 + 共享 cwd 缓存（生产代码，4 个 EDIT 块）

本步 4 块都在 `pkg/memory/recall.go`。块 5 改 `Collect`（建 `cwds` 并传参），块 6 改 `collectSession` 并新增 `recalledAssistant`，块 7 删除 `toolResultsOf`，块 8 只改 `sessionDir` 注释。块 5 与块 6 必须同一步落地（单独应用任一块都会编译不过）。**本步结束后累计补丁块数 = K_total = 8**。

<!-- EDIT pkg/memory/recall.go -->
Find:
```go
	cwd, _, _, err := c.store.SessionWorkingDir(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	projectKey := ProjectKey(cwd)

	tree, err := c.sessionTree(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if err := backfillMissingCitationParts(ctx, c.store, tree); err != nil {
		return nil, err
	}

	merged := make(map[string]*recalledSeed)
	var citations []citationSeed
	for _, node := range tree {
		records, sessionCitations, err := c.collectSession(ctx, node, projectKey)
		if err != nil {
			return nil, err
		}
		for _, record := range records {
			mergeRecalled(merged, record)
		}
		citations = append(citations, sessionCitations...)
	}
```
Replace:
```go
	cwd, _, _, err := c.store.SessionWorkingDir(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	projectKey := ProjectKey(cwd)

	tree, err := c.sessionTree(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if err := backfillMissingCitationParts(ctx, c.store, tree); err != nil {
		return nil, err
	}

	// One working-directory cache for the whole walk: every session resolves
	// its relative file paths against its own persisted directory, and the
	// root's is already in hand from the project key read above.
	cwds := map[string]*sessionDir{sessionID: {loaded: true, dir: strings.TrimSpace(cwd)}}

	merged := make(map[string]*recalledSeed)
	var citations []citationSeed
	for _, node := range tree {
		records, sessionCitations, err := c.collectSession(ctx, node, projectKey, cwds)
		if err != nil {
			return nil, err
		}
		for _, record := range records {
			mergeRecalled(merged, record)
		}
		citations = append(citations, sessionCitations...)
	}
```

<!-- EDIT pkg/memory/recall.go -->
Find:
```go
// collectSession gathers one session's contributions: its manifest rows and
// its persisted messages.
func (c *RecallCollector) collectSession(ctx context.Context, node sessionNode, projectKey string) ([]recalledSeed, []citationSeed, error) {
	records, err := c.collectManifests(ctx, node, projectKey)
	if err != nil {
		return nil, nil, err
	}
	messages, err := c.store.ListAllMessages(ctx, node.id, 0)
	if err != nil {
		return nil, nil, err
	}
	var citations []citationSeed
	results := toolResultsOf(messages)
	cwds := map[string]*sessionDir{}
	for _, msg := range messages {
		agent := RecallAgentSubagent
		if node.role == RecallRoleMain {
			agent = RecallAgentMain
		}
		parsed, ok := state.ParseMessage(msg.Role, msg.Content, msg.PartsJSON)
		if !ok {
			continue
		}
		if strings.TrimSpace(parsed.Role) == llm.RoleAssistant {
			citations = append(citations, citationsOfMessage(parsed, msg.CreatedAt, node, agent)...)
			for _, call := range parsed.ToolCalls {
				records = append(records, c.recordOfToolCall(ctx, node, projectKey, agent, call, results[call.ID], msg.CreatedAt, cwds)...)
			}
		}
	}
	return records, citations, nil
}
```
Replace:
```go
// collectSession gathers one session's contributions: its manifest rows and
// its persisted messages. cwds is the whole walk's working-directory cache, so
// a session's own directory is read from the store once per Collect.
func (c *RecallCollector) collectSession(ctx context.Context, node sessionNode, projectKey string, cwds map[string]*sessionDir) ([]recalledSeed, []citationSeed, error) {
	records, err := c.collectManifests(ctx, node, projectKey)
	if err != nil {
		return nil, nil, err
	}
	rows, err := c.store.ListRecallMessages(ctx, node.id)
	if err != nil {
		return nil, nil, err
	}
	agent := agentOfRole(node.role)
	// One parse per row: a tool result is normally a later row than the call
	// that asked for it, so the results are gathered first and the assistant
	// rows wait in their parsed form for them.
	results := make(map[string]string, len(rows)/2)
	assistants := make([]recalledAssistant, 0, len(rows)/2)
	for _, row := range rows {
		parsed, ok := state.ParseMessage(row.Role, row.Content, row.PartsJSON)
		if !ok {
			continue
		}
		switch strings.TrimSpace(parsed.Role) {
		case llm.RoleTool:
			if strings.TrimSpace(parsed.ToolCallID) == "" {
				continue
			}
			if text := parsed.TextContent(); text != "" {
				results[parsed.ToolCallID] = text
			}
		case llm.RoleAssistant:
			assistants = append(assistants, recalledAssistant{message: parsed, at: row.CreatedAt})
		}
	}
	var citations []citationSeed
	for _, assistant := range assistants {
		citations = append(citations, citationsOfMessage(assistant.message, assistant.at, node, agent)...)
		for _, call := range assistant.message.ToolCalls {
			records = append(records, c.recordOfToolCall(ctx, node, projectKey, agent, call, results[call.ID], assistant.at, cwds)...)
		}
	}
	return records, citations, nil
}

// recalledAssistant is one assistant row kept between the collector's two
// passes: the parsed message (its tool calls and memory citation) and the
// instant the row was written.
type recalledAssistant struct {
	message llm.Message
	at      int64
}
```

<!-- EDIT pkg/memory/recall.go -->
Find:
```go
// toolResultsOf maps tool_call_id → result text for one session's transcript.
func toolResultsOf(messages []state.Message) map[string]string {
	results := make(map[string]string)
	for _, msg := range messages {
		if strings.TrimSpace(msg.Role) != llm.RoleTool {
			continue
		}
		parsed, ok := state.ParseMessage(msg.Role, msg.Content, msg.PartsJSON)
		if !ok || strings.TrimSpace(parsed.ToolCallID) == "" {
			continue
		}
		text := parsed.TextContent()
		if text != "" {
			results[parsed.ToolCallID] = text
		}
	}
	return results
}

// recordOfToolCall turns one persisted tool call into recall records. Only
```
Replace:
```go
// recordOfToolCall turns one persisted tool call into recall records. Only
```

<!-- EDIT pkg/memory/recall.go -->
Find:
```go
// sessionDir memoizes one session's persisted working directory for one
// collection pass, so a transcript with many file reads asks the store once.
type sessionDir struct {
	loaded bool
	dir    string
}
```
Replace:
```go
// sessionDir memoizes one session's persisted working directory for one
// Collect pass — the whole session tree shares the map — so a transcript with
// many file reads, and a tree with many sessions, asks the store once.
type sessionDir struct {
	loaded bool
	dir    string
}
```

**Verify**（先跑新测试确认 4+1 全绿，再跑三个整包）：

```bash
cd "$TREE" && gofmt -l pkg/memory/recall.go pkg/memory/recall_test.go pkg/state/session_store.go pkg/state/session_store_test.go   # 期望：无输出
cd "$TREE" && go_env go vet -tags fts5 ./pkg/memory ./pkg/state        # 期望：exit 0
cd "$TREE" && go_env go test -tags fts5 ./pkg/memory -run "$RECALL4" -count=1 -v > /tmp/p627-recall.log 2>&1; echo "exit=$?"
grep -c '^--- PASS: TestMemoryRecall' /tmp/p627-recall.log             # 期望 4
grep -c '^--- FAIL' /tmp/p627-recall.log                               # 期望 0
grep -c 'no tests to run' /tmp/p627-recall.log                         # 期望 0
cd "$TREE" && go_env go test -tags fts5 ./pkg/state -run "$STORE1" -count=1 -v > /tmp/p627-store.log 2>&1; echo "exit=$?"
grep -c '^--- PASS: TestListRecallMessagesNarrowsToAssistantAndToolRows' /tmp/p627-store.log   # 期望 1
cd "$TREE" && go_env go test -tags fts5 ./pkg/memory -count=1          # 期望 ok（约 11-30s）
cd "$TREE" && go_env go test -tags fts5 ./pkg/state -count=1           # 期望 ok（约 7-30s）
cd "$TREE" && go_env go test -tags fts5 ./pkg/architecture -count=1    # 期望 ok（约 3-11s）
cd "$TREE" && grep -c 'c.store.ListAllMessages(' pkg/memory/recall.go || true     # 期望 0
cd "$TREE" && grep -c 'c.store.ListRecallMessages(' pkg/memory/recall.go          # 期望 1
cd "$TREE" && grep -c 'state.ParseMessage(' pkg/memory/recall.go                  # 期望 1
cd "$TREE" && grep -c 'func toolResultsOf(' pkg/memory/recall.go || true          # 期望 0
cd "$TREE" && grep -c 'cwds := map\[string\]\*sessionDir{}' pkg/memory/recall.go || true   # 期望 0
cd "$TREE" && grep -c 'cwds := map\[string\]\*sessionDir{sessionID: {loaded: true' pkg/memory/recall.go   # 期望 1
```

## Test plan

新增测试 5 条（4 条在 `pkg/memory/recall_test.go`，1 条在 `pkg/state/session_store_test.go`；测试名与既有测试不重复，Step 0 已 grep 计数 0；全部复用两个文件既有 import，不新建文件、不新建 helper）：

- `TestMemoryRecallCollectorReadsNarrowRows`（Step 1，**红态 FAIL**，结构钉）：读 `pkg/memory/recall.go` 源码，断言 `c.store.ListAllMessages(` 出现 0 次、`c.store.ListRecallMessages(` 恰 1 次、`state.ParseMessage(` 恰 1 次。覆盖「窄查询」与「单次解析」两条契约（修前红：`collector still reads the whole transcript: 1 ListAllMessages call sites…`；即使只把读取换窄而不去重解析，第三条也会红）。
- `TestMemoryRecallCollectorSharesOneWorkingDirCache`（Step 1，**红态 FAIL**，结构钉）：断言 `recall.go` 里不再有空的 `cwds := map[string]*sessionDir{}`、有且仅有 1 处 `cwds := map[string]*sessionDir{sessionID: {loaded: true`、`collectSession` 的签名带 `cwds map[string]*sessionDir`。覆盖 cwd 缓存提升到 `Collect` 级（修前红：`the collector still builds a per-session working-directory cache…`）。
- `TestMemoryRecallTreeResolvesEachSessionsOwnWorkingDir`（Step 1，红绿两态都绿，行为守卫）：main 会话在项目目录、子会话生在项目记忆根内、各自发一次相对路径 `read_file`（子会话 `extensions/ad_hoc/notes/scout.md` 落盘且是真记忆文件，main 的 `MEMORY.md` 不在记忆根内）→ `Recalled` 恰 1 条且归因给子会话（`FirstSeen.SessionID=s-sub`、`Agent=subagent`）、`Sessions` 为 `[s-main, s-sub]`。它钉住「缓存按 `node.id` 分键、不把 root 的目录给子会话」（若有人把 map 换成单个 cwd 字符串，main 的相对读会被解析出来 → 红）。
- `TestMemoryRecallNarrowRowsKeepEveryRecallSignal`（Step 1，红绿两态都绿，等价守卫）：一锅端放进 `user` / `system` / `reasoning` / compaction（`role='user'` + compaction part）四条**采集器不需要**的行、一组 `memories_read`、同一个 `tool_call_id` 的两条非空结果（后者胜）外加一条**空结果**（不得抹掉非空）、一条 `visibility='withdrawn'` 的 tool 结果（不得进召回）、一条 assistant 引用 → 断言 `Recalled` 恰 2 条（`MEMORY.md` 1..2 行、`kept.md` 单行 `" later note"`）、`ghost.md` 不在其中、`Cited` 恰 1 条可用、`Counts{2,1,50}`。它钉住窄查询与单次解析**没有丢任何信号**、且覆盖顺序/覆盖语义与旧实现逐字等价（见 mutation 3）。
- `TestListRecallMessagesNarrowsToAssistantAndToolRows`（Step 5，新 API 行为覆盖）：`user` / `system` / `reasoning` / `withdrawn` / `repaired` 行不进结果，`assistant` 与 `tool` 两条按 `id` 顺序返回且 4 个字段（`Role` / `Content` / `PartsJSON` / `CreatedAt`）都对；`ghost` 会话 → 空且无错；另一个 agent 的 store 读同一会话 → `errors.Is(err, ErrSessionNotOwned)`。覆盖窄查询的角色/可见性过滤、列选择、顺序与所有权错误路径。

回归范围与预期：`./pkg/memory` 整包（`ok`，含 605/618 的既有 `TestMemoryRecall*` 与 `turn_reads_test.go`、`instruction_test.go`）；`./pkg/state` 整包（`ok`）；`./pkg/architecture` 整包（`ok`，含 `TestSQLiteStatementsUnchanged`、`TestStatementsHaveDialectArms`、`TestEveryDBXSQLArmIsFilled`）。

## Done criteria

- [ ] `gofmt -l pkg/memory/recall.go pkg/memory/recall_test.go pkg/state/session_store.go pkg/state/session_store_test.go` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory ./pkg/state` exit 0。
- [ ] 4 条新 memory 测试：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run '^TestMemoryRecallCollectorReadsNarrowRows$|^TestMemoryRecallCollectorSharesOneWorkingDirCache$|^TestMemoryRecallTreeResolvesEachSessionsOwnWorkingDir$|^TestMemoryRecallNarrowRowsKeepEveryRecallSignal$' -count=1 -v > /tmp/p627-recall.log 2>&1; echo "exit=$?"` → `exit=0`、`grep -c '^--- PASS: TestMemoryRecall' /tmp/p627-recall.log` = **4**、`grep -c '^--- FAIL' /tmp/p627-recall.log` = 0、`grep -c 'no tests to run' /tmp/p627-recall.log` = 0。
- [ ] 新 state 测试：`-run '^TestListRecallMessagesNarrowsToAssistantAndToolRows$' -count=1 -v > /tmp/p627-store.log 2>&1` → `exit=0`、`grep -c '^--- PASS: TestListRecallMessagesNarrowsToAssistantAndToolRows' /tmp/p627-store.log` = **1**、`no tests to run` = 0。
- [ ] 整包：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -count=1` → `ok`；`./pkg/state` → `ok`；`./pkg/architecture` → `ok`（三条都要真跑，不能只看 exit 0 的 grep）。
- [ ] SQL 快照：`grep -c '^  "' pkg/architecture/testdata/sqlite_sql_snapshot.json` = **299**；`grep -c "role IN ('assistant','tool')" pkg/architecture/testdata/sqlite_sql_snapshot.json` = **1**；`go run ./scripts/sqlite-sql-snapshot -out pkg/architecture/testdata/sqlite_sql_snapshot.json` 打印 `wrote 299 statements`；`TestSQLiteStatementsUnchanged` 恰 1 条 `--- PASS`。快照是脚本再生的产物，**手改任何一行都是失败**。
- [ ] 代码形状（grep 计数必须实跑等于给定期望）：`grep -c 'c.store.ListAllMessages(' pkg/memory/recall.go || true` = **0**；`grep -c 'c.store.ListRecallMessages(' pkg/memory/recall.go` = **1**；`grep -c 'state.ParseMessage(' pkg/memory/recall.go` = **1**；`grep -c 'func toolResultsOf(' pkg/memory/recall.go || true` = **0**；`grep -c 'cwds := map\[string\]\*sessionDir{}' pkg/memory/recall.go || true` = **0**；`grep -c 'cwds := map\[string\]\*sessionDir{sessionID: {loaded: true' pkg/memory/recall.go` = **1**；`grep -c 'func (c \*RecallCollector) collectSession(ctx context.Context, node sessionNode, projectKey string, cwds map[string]*sessionDir)' pkg/memory/recall.go` = **1**；`grep -c 'func (c \*RecallCollector) recordOfToolCall(' pkg/memory/recall.go` = **1**（签名未改）；`grep -c 'func (c \*RecallCollector) recordShellGrep(' pkg/memory/recall.go` = **1**；`grep -c 'func (c \*RecallCollector) sessionWorkingDir(' pkg/memory/recall.go` = **1**（签名未改）；`grep -c 'func (s \*SessionStore) ListAllMessages(ctx context.Context, sessionID string, limit int) (\[\]Message, error)' pkg/state/session_store.go` = **1**（原方法未改）；`grep -c 'func (s \*SessionStore) ListRecallMessages(' pkg/state/session_store.go` = **1**；`grep -c 'store.ListAllMessages(ctx, node.id, 0)' pkg/memory/citation_backfill.go` = **1**（本计划没碰它）。
- [ ] `git status --porcelain -- pkg/memory/recall.go pkg/memory/recall_test.go pkg/state/session_store.go pkg/state/session_store_test.go pkg/architecture/testdata/sqlite_sql_snapshot.json` 只列出这 5 个文件（提交后为空）；`git diff --name-only` 里**没有** Scope 外的文件。
- [ ] 未碰兄弟边界（判据是命令**打印出的数字**，不是退出码：`grep -c` 计数 0 时退出码为 1，所以每条接 `|| true`）：`git diff -U0 -- pkg/memory/recall.go | grep -c -E '^[+-].*(collectManifests|recordFileRead|recordShellGrep|mergeRecalled|unionSnapshots|parseNumberedLines|pathClean|recordMemoryRead|recordMemorySearch)' || true` 输出 **0**（这些行是 hunk 头里的函数名，`-U0` + `^[+-]` 才能不误命中）；`git diff --name-only -- pkg/memory/citation_backfill.go pkg/memory/instruction.go pkg/memory/turn_reads.go pkg/tui pkg/state/schema.sql pkg/state/schema_mysql.sql pkg/state/schema_postgres.sql` 为空；`git diff -U0 -- pkg/state/session_store.go | grep -c -E '^[+-].*(CREATE|ALTER|DROP|CREATE INDEX)' || true` 输出 **0**（零 schema/索引变更）。
- [ ] 本计划未新增 import、未新建文件：`git diff -U0 -- pkg/memory/recall.go pkg/memory/recall_test.go pkg/state/session_store.go pkg/state/session_store_test.go | grep -c -E '^\+.*"github.com/' || true` 输出 **0**。
- [ ] 提交（如派发方要求提交）：Conventional Commit + `git commit -s` + `Executed-by:` footer，`scripts/check-commit-message.sh` 通过；快照与代码在同一提交里；未 push、未 merge。

## STOP conditions

1. Step 0 的锚点/摘录与 `## Current state` 不符（**内容漂移**，不是行号移动）：`Collect` 的 cwd/tree/循环段、`collectSession` 整段、`toolResultsOf` 整段、`sessionDir` 注释、`lastToolResultContentSQL` + 收尾 `)`、`ListAllMessages` 整段、两个测试文件末尾摘录有任一不是逐字摘录的样子，或 Step 0 的计数与给定期望不符 —— 停止并报告。
2. Step 1 红态不是「2 FAIL + 2 PASS」：出现编译失败、出现 `no tests to run`、或某条预期失败的测试转 PASS、或失败关键字与期望不符 —— 说明基线与审计复现不符，停止并附完整输出，不要改测试去迁就代码。
3. 前置计划的契约符号缺失：`state.SessionBirth` / `store.EnsureAt` / `store.SetParentSessionID` / `memory.agentOfRole` / `memory.LooksLikeGrepCommand` 任一不存在（说明 605/611/618 没落地）—— 停止并报告，先合前置计划再执行本计划。
4. Step 3 的 SQL 快照对账出现**不在 13 条已知 611 差异清单里**的语句差异，或再生后语句数不是 **299**，或 `TestSQLiteStatementsUnchanged` / `./pkg/architecture` 变红（如 `TestStatementsHaveDialectArms`、`TestEveryDBXSQLArmIsFilled` 报新语句缺臂）—— 停止并报告，不要手改快照、不要加方言例外、不要改别的语句。
5. 需要修改 Out of scope 文件才能实现（例如要动 `pkg/memory/citation_backfill.go` 去省它那次 `ListAllMessages`、要动 `pkg/state/schema*.sql` 加索引、要动 `pkg/state/dbx/*`、要动 `pkg/tui/recall_panel.go`、要改 `sessionWorkingDir`/`resolveFileToolPath`/`recordOfToolCall` 的签名）—— 停止并报告，不要擅自扩 Scope。
6. 需要 schema 迁移、加索引、加列或加表才能达标（本计划契约是**零 schema 变更**）—— 停止并报告，不自行写迁移。
7. 行为不等价：任一既有 `pkg/memory` 测试（尤其 `TestMemoryRecallSubagentTree`、`TestMemoryRecallDedupe`、`TestMemoryRecallCitation*`、`TestMemoryRecallShellGrep*`、`TestTurnMemoryReads*`、`TestMemoryRecallCollectInstruction`）变红，或 `MemoryRecall` 的任一字段与修前不同 —— 停止并附输出，不放宽断言、不回退既有契约。
8. 全量 `./pkg/memory` / `./pkg/state` 的失败点落在本计划改动的文件之外（例如 peer 计划的文件）—— 原样上报，不修、不回退、不绕过。
9. 同一 Verify 修正一次后第二次仍失败 —— 停止并附两次完整输出。
10. 发现树里 `pkg/state/session_store.go` 已有别人（如 plan 604）留下的同型窄查询方法 `ListRecallMessages` 或同名 `RecallMessage` 类型 —— 停止并报告，不要覆盖、不要改名硬上。

## Maintenance notes

- **性能与复杂度**：采集器每个会话的读放大从 O(全部 transcript 行 × 18 列) 降到 O(assistant+tool 行 × 4 列)，解析次数从「全部行 + tool 行」降到「assistant+tool 行」。实测（1440 行会话）：行数 1440 → 840、`content+parts` 字节 5.30MB → 2.69MB、`ParseMessage` 1560 → 840、稳定态 `Collect` 34.5ms → 21.5ms、分配 26.0MB → 14.3MB。SQL 侧仍是单条 `WHERE session_id=? AND visibility='visible'` 查询，命中现有 `idx_fb_messages_session_visibility(session_id, visibility)`，`role IN (...)` 是索引上的残余过滤（无 `file:` 排序临时表：`ORDER BY id` 是主键顺序，索引扫描天然有序）。**刻意不加索引**：零 schema 变更是本计划契约；若将来实测该残余过滤成为瓶颈，另立带迁移方案的计划。
- **内存**：解析后的 assistant 行（`recalledAssistant`）会在一份会话的采集期间驻留（旧实现是逐行解析、逐行释放，但旧实现同时还持有 1440 行的 18 列 `state.Message`，净占仍是下降的）。工具结果文本仍按旧规模进 `results` map（同一 `tool_call_id` 后到覆盖先到，只保留最后一条非空文本）。`RecallMaxSessions=200` 的树宽封顶与 `RecallMaxSnapshotLines=500` / `RecallMaxLineRunes=2000` 的快照上限不变，无新增无界结构。
- **并发与取消**：`ListRecallMessages` 只读、单条查询、`rows.Err()` 收尾、`defer rows.Close()`；`Collect` 的 `cwds` map 是 `Collect` 的局部变量（不挂到 `RecallCollector` 上），所以并发的两次 `Collect` 各持一份，无共享可变状态、无锁、无 goroutine、无新增等待/超时/取消路径。cwd 查询沿用 `sessionWorkingDir` 的既有失败语义（查不到 → `dir=""` → 相对路径跳过，不报错），本计划不变。
- **SQL 次数**：每个节点仍是 1 次 `requireOwned`（`sessionOwnerSelectSQL`）+ 1 次 `ListRecallMessages` + 1 次 `ListSessionPromptStateByPrefix`（manifest），与修前同量级但更窄；root 的 `SessionWorkingDir` 从一次 `Collect` 2 次降到 1 次（3 节点树实测 4 → 3）。`backfillMissingCitationParts` 的 `ListAllMessages` 仍在（每个 `store` 只在首次 `Collect` 跑一次），**刻意延后**：它在 `pkg/memory/citation_backfill.go`（Out of scope），且它的 gate 让成本只付一次。
- **跨平台**：新 SQL 三方言齐备且只有占位符差异（`?` vs `$1`），`role IN ('assistant','tool')` 与 `visibility='visible'` 在三引擎都是字面量比较；`strings.TrimSpace(cwd)` 与 `map[string]*sessionDir` 的 key 是 `node.id`（无路径分隔符），无平台分支。内存根与 cwd 的 slash 归一化仍走 `resolveFileToolPath` / `NormalizeMemoryPath`，未新增平台逻辑。
- **reviewer 必查点**：① `recallMessagesSelectSQL` 三方言逐字只有占位符差别，且 SQLite 臂的**唯一**新增语句出现在快照里；② 角色过滤只挡住「采集器确实什么都不做」的角色（`user`/`system`/`reasoning`），没有用 `LIKE`/`instr` 预筛 `parts`；③ `ORDER BY id`（升序）与旧 `listStoredMessagesSince`（`DESC` 后反转）等价，`results` 的「后到非空覆盖」语义与 `citations`/`records` 追加顺序未变；④ `ListRecallMessages` 先 `requireOwned`，错误路径与 `ListAllMessages` 一致；⑤ `state.ParseMessage` 在 `recall.go` 里恰 1 个调用点，`toolResultsOf` 已删且全仓无残留引用；⑥ `cwds` 只在 `Collect` 里建一次、按 `node.id` 分键、root 用 `Collect` 已读的 cwd 预种子化（不额外查一次库）；⑦ 未新增 import、未新增文件、未动 `excerptOf` / `citation_backfill.go` / schema / 索引 / 迁移。
- **与其它计划的文件交集**：`pkg/state/session_store.go` 也是 **plan 604** 的改动文件；本计划（Wave 3）在 604 之后**串行执行**，漂移只锚本计划 `## Current state` 的摘录（604 若改了同文件其它函数，行号会移动但不影响块匹配；若 604 也新增了同型窄查询方法 `ListRecallMessages` 或 `RecallMessage` 类型，触发 STOP 10）。TUI 渲染侧（`pkg/tui/recall_panel.go`）归 **plan 629**，与本计划零文件交集。
- **回滚**：`git revert` 本提交即可（含快照的 `+1` 语句行）；无数据迁移、无 schema 变化、无持久化格式变化 —— `RecallMessage` 只是一次读取的中间结构，`MemoryRecall` 的响应形状一字未改。
- **刻意延后**：`citation_backfill.go` 的整份 `ListAllMessages`（Out of scope，且每个 store 只跑一次）；`pkg/tui` 与 web/VS Code 面板对 `recall` 的渲染（plan 629）；`fb_messages` 上按 `(session_id, visibility, role)` 的复合索引（要迁移，零 schema 契约下不做）。

## 评审记录

### 起草 dry-run 自验（作者实跑）

全部在 `/tmp` 隔离树完成（主检出零写入，只新建了本计划文件）：

- **基线树**：`/private/tmp/memory-plans-gen/base/for-627`（= 已回放 605 全 11 块 + 611 最终 9 块 + 618 最终 9 块）。自建验证树配方：`python3 /tmp/memory-plans-gen/mktree.py /tmp/p627tree --from-tree /private/tmp/memory-plans-gen/base/for-627 --go`（stdout 打印 `/private/tmp/p627tree`）。红态/绿态/分步/变异全部在这一棵树上换文件复现（用完已删）。
- **量化探针（写作证据，非计划块）**：在树内临时加 `pkg/memory/zz_probe_test.go`（1440 行会话：600×2.2KB user + 600×2.2KB assistant + 120×(`read_file` assistant/tool 对)）与 `pkg/state/message_parts.go` 里的临时 `ParseMessage` 计数器，测 `Collect` 三次。修前：`collect#1 38.2ms alloc=34,148KB parse=1560`、`collect#2 34.7ms alloc=26,011KB parse=1560`、`collect#3 34.5ms alloc=26,006KB parse=1560`；修后：`collect#1 26.0ms alloc=22,421KB parse=840`、`collect#2 21.7ms alloc=14,273KB parse=840`、`collect#3 21.5ms alloc=14,279KB parse=840`；行数 `rows total=1440 needed(assistant+tool)=840`，字节 `total=5,303,940 needed=2,685,160`（另有更早一轮同型运行：修前 43.6ms/26,004KB → 修后 31.0ms/14,273KB）。cwd 探针（3 节点树，每节点 5 组相对 `read_file`）：修前 `SessionWorkingDir queries in one Collect = 4`、修后 `= 3`（第二次 `Collect` 同值）。三个探针文件与两处临时计数器跑完即还原/删除。
- **完整回放（绿态）**：`python3 /tmp/memory-plans-gen/replay.py --plan <本计划绝对路径> --tree <副本>` → `edits=8 new_files=0`，目标文件 = `pkg/memory/recall.go`、`pkg/memory/recall_test.go`、`pkg/state/session_store.go`、`pkg/state/session_store_test.go`；`--list-blocks` 列出 8 块（1 memory 测试、2 SQL 常量、3 `ListRecallMessages`、4 state 测试、5 `Collect`、6 `collectSession`+`recalledAssistant`、7 删 `toolResultsOf`、8 `sessionDir` 注释）。K_red = 1，K_total = 8。`gofmt -l` 对四个 Go 文件无输出。
- **红态验证**（`--upto-block 1`，本步累计块数 K_red = 1）：`go test -tags fts5 ./pkg/memory -run "$RECALL4" -count=1 -v` → `exit=1`、`^--- FAIL: TestMemoryRecall` 计数 **2**、`^--- PASS: TestMemoryRecall` 计数 **2**、`no tests to run` 计数 **0**（非编译失败）。失败断言原文：
  - `recall_test.go:1842: collector still reads the whole transcript: 1 ListAllMessages call sites, want the narrow ListRecallMessages read`（`TestMemoryRecallCollectorReadsNarrowRows`）
  - `recall_test.go:1862: the collector still builds a per-session working-directory cache; one Collect keeps one cache for the whole walk`（`TestMemoryRecallCollectorSharesOneWorkingDirCache`）
  红态 PASS 的两条守卫：`TestMemoryRecallTreeResolvesEachSessionsOwnWorkingDir`、`TestMemoryRecallNarrowRowsKeepEveryRecallSignal`（与 Step 1 预期一致）。
- **绿态验证**（全量回放 8 块 + Step 3 快照再生之后）：
  - `gofmt -l pkg/memory pkg/state` → 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory ./pkg/state` → `exit 0`。
  - 4 条新 memory 测试 → `exit=0`、`^--- PASS: TestMemoryRecall` 计数 **4**（`TestMemoryRecallCollectorReadsNarrowRows`、`TestMemoryRecallCollectorSharesOneWorkingDirCache`、`TestMemoryRecallTreeResolvesEachSessionsOwnWorkingDir`、`TestMemoryRecallNarrowRowsKeepEveryRecallSignal`）、`^--- FAIL` 0、`no tests to run` 0。
  - 1 条新 state 测试 → `exit=0`、`^--- PASS: TestListRecallMessagesNarrowsToAssistantAndToolRows` 计数 **1**。
  - `./pkg/memory` 整包 → `ok  github.com/forebrain-harness/forebrain-harness/pkg/memory 10.862s`。
  - `./pkg/state` 整包 → `ok  github.com/forebrain-harness/forebrain-harness/pkg/state 6.592s`。
  - 快照再生 → `wrote 299 statements to pkg/architecture/testdata/sqlite_sql_snapshot.json`；`grep -c '^  "'` = **299**；`grep -c "role IN ('assistant','tool')"` = **1**；`./pkg/architecture` 整包 → `ok  github.com/forebrain-harness/forebrain-harness/pkg/architecture 2.606s`（含 `TestSQLiteStatementsUnchanged`、`TestStatementsHaveDialectArms`、`TestEveryDBXSQLArmIsFilled`）。
  - 另在一棵**只靠本计划 8 块回放 + 官方脚本再生快照**的干净树（`/tmp/p627replay`，从 `for-627` 新建）上复跑同一批门禁：4 条新 memory 测试 `exit=0` / PASS **4** / FAIL 0 / `no tests to run` 0；state 新测试 PASS **1**；`./pkg/memory ./pkg/state ./pkg/architecture` 三包 `ok 12.288s / 8.773s / 4.130s`；该树的快照与主验证树的快照**逐字节相同**（`cmp` 无差异）。
  - **红态同块复跑**（在 `/tmp/p627replay` 上把 5 个文件还原为基线后 `--upto-block 1`）：`exit=1`、FAIL **2** / PASS **2** / `no tests to run` **0**，失败原文与行号与上文完全一致（`recall_test.go:1842`、`recall_test.go:1862`），证明计划文本本身（不是手改的树）就能走到红态。
  - **Done 判据机械实跑**（在 `/tmp/p627replay` 里 `git init` 并把 5 个目标文件 + `citation_backfill.go`/`instruction.go`/`turn_reads.go`/`schema*.sql`/`recall_panel.go` 提交为基线 HEAD，再全量回放 8 块 + 再生快照）：`git status --porcelain -- <5 文件>` 只列这 5 个；`git diff --name-only` 也只有这 5 个；§Done 的四条 `git diff` 判据实跑输出 **0 / 0 / 0 / 空**（`-U0` + `^[+-]` 不会命中 hunk 头里的未改动函数名）；§Done 的 13 条 `grep -c` 形状判据实跑全部等于给定期望（`collectSession` 带 `cwds` 的签名 = 1、`ListAllMessages` 在 `recall.go` = 0、`state.ParseMessage` = 1、`toolResultsOf` = 0、空 `cwds` = 0、种子化 `cwds` = 1、`ListRecallMessages` = 1、`ListAllMessages`（state）= 1、`citation_backfill.go` 的 `ListAllMessages` = 1、`role IN ('assistant','tool')`（`session_store.go`）= 3、`recallMessagesSelectSQL` = 3、快照语句数 = 299、快照里的新语句 = 1）。
  - **快照对账（累积基线树特有）**：基线树的快照是 **295** 条（611 的 SQL 已进源码、快照再生没被回放进累积树），故未改快照时的再生结果是 `wrote 298 statements`，与树的快照差 13 条 —— 恰好是 611 那 5 删 + 8 加（清单见 Step 3）。在已含 611 快照再生的 worktree 里该对账为 0 差异，两边终点都是 299。此事实已写进 Step 3，**不是**本计划的漂移。
- **反证（mutation，在 `/tmp/p627tree` 绿态树上改、跑完 `cp` 恢复并用 `cmp` 确认逐字节还原）**：
  1. **角色过滤收窄成只留 `assistant`**（SQLite 臂 `role IN ('assistant','tool')` → `role IN ('assistant')`）→ `go test ./pkg/memory ./pkg/state -run '^TestMemoryRecallNarrowRowsKeepEveryRecallSignal$|^TestListRecallMessagesNarrowsToAssistantAndToolRows$'` 两条都红：`recall_test.go:1972: recalled = 0, want the memory read and the note read: []`、`session_store_test.go:3875: rows = 1, want the visible assistant and tool rows only: [{Role:assistant Content:calling …}]`。
  2. **去掉可见性过滤**（SQLite 臂删掉 `AND visibility='visible'`）→ 两条都红：`recall_test.go:1972: recalled = 3, want the memory read and the note read: [ … ]`（`ghost.md` 泄漏）、`session_store_test.go:3875: rows = 4, want the visible assistant and tool rows only: [ … {Role:assistant Content:taken back …} {Role:tool Content:repaired text …}]`。
  3. **改坏单次解析的覆盖语义**（`results[id] = text` 改成「首个非空胜」：`if _, seen := results[parsed.ToolCallID]; !seen { results[...] = text }`）→ `recall_test.go:1990: the last non-empty tool result must be the one recalled: &{StartLine:1 Lines:[{Number:1 Text: first note}]}`（`TestMemoryRecallNarrowRowsKeepEveryRecallSignal` 红；其余 4 条仍绿）。
- **测试片段三问自检**：① helper 签名逐字实读自重放基线（`newRecallFixture`/`appendStoredMessage`/`freezeManifest`/`assistantWithCall`/`toolResult`/`recallScopeRoot`/`citationMessage`，`openStateDB` 在 `pkg/state/action_service_test.go:1344`），5 条新测试**零新增 import**（`os`/`filepath`/`strconv`/`strings`/`json`/`llm`/`state` 两个测试文件本就都 import 了）；② 触发前置是真的：`newRecallFixture` 建真状态库 + 真 `ResolveRootsForAgent(t.TempDir())` + 真 `EnsureAt(SessionBirth{Cwd: ...})`，子会话生在记忆根内才有相对路径可解析（`isMemoryFile` 只认 `MEMORY.md`/`memory_summary.md`/`extensions/**`/`rollout_summaries/**`，所以守卫测试用 `extensions/ad_hoc/notes/scout.md`，不用任意 `.md`）；`insertRaw` 直写的 `system`/`reasoning`/compaction/空 tool 结果行都满足 schema 的 `role`/`visibility` CHECK 与列 NOT NULL 约束；③ 没有 stub/默认值顶掉被测对象：全是真 SQLite 状态库 + 真 `Collect`，无 fake、无并发、无网络、无真实模型。
- **哪些检查未跑及原因**：`./...` 全仓其余包未跑（改动只在这 4 个 Go 文件 + 快照，`pkg/memory`/`pkg/state`/`pkg/architecture` 已整包实跑）；MySQL / PostgreSQL 真机未跑（新语句只有占位符方言差异，由 `TestStatementsHaveDialectArms` 与 `TestEveryDBXSQLArmIsFilled` 与既有的三方言兄弟语句形态兜底；真实服务端行为未在本机验证）；Windows / Linux 真机未跑（无平台分支）；真实模型会话与 TUI/Web 渲染未跑（本计划不改模型可见文案与渲染）。

（后续冷读评审记录由 reviewer/advisor 追加）

### 第 1 轮独立冷读评审（VERDICT: APPROVE）

- **独立评审员（未参与起草）**：`VERDICT: APPROVE`，无 BLOCKER/MAJOR。实跑：8 块目标 ⊆ 5 In scope（1 `recall_test.go`、2–3 `session_store.go`、4 `session_store_test.go`、5–8 `recall.go`）；红 `--upto-block 1` rc=1 2 FAIL / 2 PASS（`recall_test.go:1842 collector still reads the whole transcript…`、`:1862 the collector still builds a per-session working-directory cache…`，no tests 0、无 build failed）；全量 8 块绿 `RECALL4` 4 PASS、`STORE1` 1 PASS、`./pkg/memory` ok(7.7s)、`./pkg/state` ok(3.5s)、`./pkg/architecture` ok(5.1s，含 `TestSQLiteStatementsUnchanged` PASS×1)、`gofmt` 空、`go vet` exit 0。
- **快照对账**：基线 `for-627` 快照已为 298（主控已再生）；绿树脚本再生后与基线 diff **恰 1 行**（本计划新增的 `SELECT role, content, parts, created_at FROM fb_messages …`），正式再生 `wrote 299 statements`、`grep -c '^  "'`=299、`grep -c "role IN ('assistant','tool')"`=1。Step 0 全计数实跑相符（`state.ParseMessage(`=2 等）。
- **等价性**：`listStoredMessagesSince` 本就带 `AND m.visibility='visible'`（新查询的可见性过滤非语义变更）；`messageFromStored` 把 `parts` 原样映射 `PartsJSON`；`ParseMessage` 对 `assistant`/`tool` 的分流与旧「全行 ParseMessage 后只消费 assistant + toolResultsOf role 门」等价；`ORDER BY id` = 旧 DESC 反转；绿态 `state.ParseMessage(`=1、`toolResultsOf(`=0、`c.store.ListAllMessages(`=0、`c.store.ListRecallMessages(`=1；`Collect` 顶部 `TrimSpace(sessionID)` 使预种子键与 root node.id 必等。
- **mutation 4 组**：只留 assistant → 两测试红；去 `visibility='visible'` → 两测试红（ghost 泄漏）；「后到非空覆盖」改「首个非空胜」→ `recall_test.go:1990` 红；reviewer 自加「root cwd 灌给所有节点」→ `recall_test.go:1903 recalled = 0, want the subagent's own directory…` 红（cwd 缓存共享守卫有牙）。
- **Done/静态**：临时 git 仓库实跑 5 文件 `git status`/`git diff --name-only` 恰 5 个；`git diff -U0` 四条 0/0/0/空；13 条 grep 形状判据全中；`citation_backfill.go` 仍 1 处 `ListAllMessages`（未越界）；无第二份计划撞名 `ListRecallMessages`；STOP 1..10 闭合；`line 301 -run in table` 警告核实为误报（正则无裸 `|`）。
- **评审新增 MINOR**：① **CR627-01（已修）**：Step 3「14 行差异」分支改写——此形态只出现在手工回放补丁、未跑 611 快照再生的口径树；正式 worktree 只会看到 1 行差异；295 快照但源码无 611 语句 → 按 STOP 3/4 上报；② **CR627-02（可选、未改）**：两条源码计数断言（`state.ParseMessage(` 等）若以后有人在 `recall.go` 注释里写到同名字符串会假红——可收窄为代码形态锚点（如 `state.ParseMessage(row.Role,`）或计数前剥 `//`；当前实跑成立、不影响本次验收，记为后续措辞优化。
- **评审轮次**：full round = 1（首次冷读直接 APPROVE），无需闭环轮。未跑项：MySQL/PostgreSQL 真库（仅由 `TestStatementsHaveDialectArms`/`TestEveryDBXSQLArmIsFilled` 兜底）、Windows/Linux 真机、全仓 `./...`。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。4 条新 memory 测试 4 PASS、新 state 测试 1 PASS、`pkg/memory` `ok 12.050s`、`pkg/state` `ok 7.317s`、`pkg/architecture` `ok 3.725s`；13 条形状 grep 全中（`c.store.ListAllMessages(` 0、`c.store.ListRecallMessages(` 1、`state.ParseMessage(` 1、`func toolResultsOf(` 0、旧 cwds 写法 0 / 新 seed 形式 1、`collectSession` 新签名 1、`ListAllMessages` 原方法 1 且新 `ListRecallMessages` 1、`citation_backfill.go` 旧调用点未动）；兄弟边界 0 行、零 schema/DDL、无新增 import。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-627-recall-narrow-query`，提交 `e48a976c`（`perf(memory): read only the recall rows once and share the working-dir cache`），快照同提交。
- **收口**：ff-only 落 dev `e48a976c`（未 push）；worktree/分支已删。
- **快照**：reviewer 独立再生一次（`wrote 304 statements`）与提交逐字节一致；基线 303 → 304（+1，本计划唯一新 SQL）。
