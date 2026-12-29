# Plan 640: pkg/state 条件写 UpdateMessagePartsIfUnchanged 关闭引用回填残余 CAS 窗口（F06 既有缺陷收口）

- **Generated and delivered by**: qkey/deepseek-flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (第 1 轮冷读直接 APPROVE；CR640-01..03 文档级 MINOR 已修)

> **Executor instructions**: 逐步执行本计划，每个 Step 末尾的 **Verify** 必须实跑并逐条确认输出与「Expected on success」一致（含 `--- PASS:` 计数与 `no tests to run` 为 0）；任何 STOP 条件（见 `## STOP conditions`）一出现立即停止并在报告里附上原始输出，不得自行发挥或扩大范围。只许修改 `## Scope` 里列出的 5 个文件。不要修改 `plans/README.md`，不要修改本计划文件（状态由 reviewer 维护）。每个补丁块都是机器可回放的：`Find` 段必须原文命中且唯一，逐字照抄，不要手改空白、缩进（块内是 tab）与对齐（gofmt 结果已写入块内）。SQL 快照 `pkg/architecture/testdata/sqlite_sql_snapshot.json` **只能**用 Step 5 的脚本命令再生，不要手改。

> **Drift check (run first)**:
> 1. 在 worktree 根执行 `git status --porcelain -- pkg/state/session_store.go pkg/state/session_store_test.go pkg/architecture/testdata/sqlite_sql_snapshot.json pkg/memory/citation_backfill.go pkg/memory/citation_backfill_test.go`，预期无输出（干净）或只有本计划自己的未提交改动。
> 2. 逐段对照 `## Current state` 的摘录（都在基线树 `/private/tmp/memory-plans-gen/base/post-633` 上实读）。允许行号移动；**内容**不符（函数签名、语句文本、注释段落变了）→ 触发 `STOP 1`。
> 3. 本计划 `Depends on` 的 611、627、632 与基线树已含的 605–633 都在基线树 `/private/tmp/memory-plans-gen/base/post-633` 里（属**预期**改动：`pkg/memory/citation_backfill.go` 与 `pkg/memory/citation_backfill_test.go` 已被 632 改造过，快照已是 299 条；`Current state` 的摘录就是改造后的文本，请照它核对）；worktree 必须由派发方从该基线树建 —— **从 dev/`7d193fea` 切出的干净 worktree 没有 632 的 `currentMessageRow`、`needsCitationPart`、`repairCitationRow` 与 3 条测试，必然触发 `STOP 2`**。
> 4. 若 `pkg/state/session_store.go` 的 `updateMessagePartsSQL`/`UpdateMessageParts` 摘录、`pkg/memory/citation_backfill.go` 的 `repairCitationRow` 摘录、`pkg/memory/citation_backfill_test.go` 的 `TestCitationBackfillKeepsAConcurrentPartsUpdate` 摘录、或 `pkg/architecture/testdata/sqlite_sql_snapshot.json` 的条数（299）与 `Current state` 不同 → `STOP 1`。

## Status

- **Priority**: P2
- **Effort**: M
- **Risk**: MED（改的是 recall 读路径上历史行修补的写语句：新增一条条件 UPDATE（三方言）并让 `repairCitationRow` 走它，会动 SQL 快照；不改 schema/迁移、不改 `UpdateMessageParts` 的签名与语义、不改 recall 返回结构）
- **Depends on**: `plans/611-memory-reset-extraction-watermark.md`、`plans/627-recall-collector-narrow-query.md`、`plans/632-citation-backfill-gate-and-cas.md`（已 APPROVE；这三份与 605–633 的最终块都已在基线树 `/private/tmp/memory-plans-gen/base/post-633` 里）
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树 post-633 已含 632 最终块与 299 条 SQL 快照）

## Owner decisions

632 在 `Maintenance notes` 把「残余 CAS 窗口」挂起为后续计划（原文：「真正关闭它需要在 `pkg/state` 里加一条 `dbx.SQL` 级语句（`UPDATE fb_messages SET parts=? WHERE id=? AND parts=?` + 三方言 + 再生 SQL 快照 + `TestSQLiteStatementsUnchanged`），**超出本计划 In scope**」）。本计划就是那份收口，逐条定死契约，执行器不留二选一：

1. **CAS API 签名（定死）**：在 `pkg/state/session_store.go` 新增导出方法

   ```go
   func (s *SessionStore) UpdateMessagePartsIfUnchanged(ctx context.Context, q dbtx, rowID int64, partsJSON, previousPartsJSON string) (bool, error)
   ```

   - 形状对齐同文件既有的 `UpdateMessageParts(ctx context.Context, q dbtx, rowID int64, partsJSON string) error`：`q` 仍是包内的 `dbtx`（`*sql.DB`、`*sql.Tx`、`*dbx.Tx` 都满足，生产调用照旧传 `store.DB()`），校验顺序与文案也照抄它：
     - `s == nil || s.db == nil` → 返回 `false, nil`（与 `UpdateMessageParts` 的 `return nil` 同义：无 store 不写）；
     - `rowID <= 0` → `false, fmt.Errorf("invalid message row id")`；
     - `partsJSON = strings.TrimSpace(partsJSON)`，空串改成 `"[]"`，然后 `json.Valid` 不通过 → `false, fmt.Errorf("invalid parts json")`（这三条与 `UpdateMessageParts` 完全一致，不新增错误文案）；
     - **`previousPartsJSON` 不做任何归一化、不做 TrimSpace、不做 `""→"[]"`、不校验 JSON**：它就是要与库里那一列逐字比较的「调用方读到的那份字节」。归一化会让条件匹配到一份调用方根本没读过的状态（例如把空串当成 `[]`），那是伪装成 CAS 的盲写。
   - 返回值语义（定死）：`affected > 0` → `true, nil`；`affected == 0` → `false, s.messageRowOwnershipError(ctx, q, rowID)`，于是三种原因的区分固定为：
     - 行已删除 → `false, nil`（沿用 `UpdateMessageParts` 对「行没了」的一贯容忍）；
     - 行属于另一个 primary agent → `false, ErrSessionNotOwned`（越界写不得被伪装成「没写进去」）；
     - 行存在、归属正确，但 `parts` 已不是 `previousPartsJSON` → `false, nil`。
     - **MySQL 的 `RowsAffected` 只数变更行**：驱动未开 `clientFoundRows`（全仓无 `ClientFoundRows`），所以把与原值逐字节相同的 bytes 再写一遍在 MySQL 上得 `affected==0` → `false, nil`，而 SQLite/Postgres 得 `true, nil`。本计划唯一调用方每次都追加一个 part、字节必变，三方言行为一致；将来复用该方法做「可能不改字节」的幂等改写时须记得这一点。
   - `UpdateMessageParts` **原样不动**：签名、函数体、`updateMessagePartsSQL`、以及它的两处生产调用点语义都不变；新的条件写是**新增**的导出面，本计划不改任何既有导出方法签名。
2. **条件写 SQL（三方言，定死文本）**：新增包内常量 `updateMessagePartsIfUnchangedSQL = dbx.SQL{...}`，随 `updateMessagePartsSQL` 放同一个 `var (...)` 语句块（紧跟 `updateMessagePartsSQL` 之后，即 `updateMessageContentAndPartsSQL` 之前）：
   - 参数顺序**定死**：新 `parts`、`rowID`、旧 `parts`、`agentID`（与 `updateMessagePartsSQL` 的前三个位置的相对顺序一致，只把 agentID 从第 3 位挪到第 4 位）；SQLite/MySQL 共 4 个 `?`，Postgres 用 `$1..$4`。
   - 旧值比较用裸 `parts=?`（Postgres `parts=$3`），**不加 `COALESCE`、不加 `BINARY`/`COLLATE`**：三方言 schema 里 `fb_messages.parts` 都是 `NOT NULL DEFAULT '[]'`（`pkg/state/schema.sql:114`、`pkg/state/schema_mysql.sql:163`、`pkg/state/schema_postgres.sql:169`），不存在 NULL 需要折算；MySQL 的库与表用 `utf8mb4_bin`（`pkg/state/schema_migrations.go:147` 的 `COLLATE=utf8mb4_bin`、`db.go:351` 的 `CREATE DATABASE ... COLLATE utf8mb4_bin`），字符串比较是区分大小写的字节比较；SQLite 默认 `BINARY`、Postgres `TEXT` 都是逐字节。**结论：不需要 `COALESCE`，不需要 `BINARY`，不需要任何 schema/迁移改动。**
3. **`repairCitationRow` 走条件写 + `false` 的处理（定死：不重试、不报错）**：`pkg/memory/citation_backfill.go` 的 `repairCitationRow` 尾部由
   `return store.UpdateMessageParts(ctx, store.DB(), current.RowID, partsJSON)`
   改成以**重读得到的 `current.PartsJSON`** 作为旧值的条件写：

   ```go
   if _, err := store.UpdateMessagePartsIfUnchanged(ctx, store.DB(), current.RowID, partsJSON, current.PartsJSON); err != nil {
       return err
   }
   return nil
   ```

   - **条件不成立（`updated == false`）时定死：直接 `return nil`，不覆盖、不重试、不降级成无条件写、不改 `repairSessionCitationParts` 的循环**（那一行 `if err := repairCitationRow(...); err != nil { return err }` 不变，所以 false 之后扫描继续下一行）。
   - 不重试的理由（写进 `## Maintenance notes`）：false 的三种成因（被删/被隐藏、归属不符、字节已被别人改）里，重放本进程手上的字节正是本计划要消灭的行为；重读重试在同一微秒级窗口里还得再赌一次，收益不确定；而修复是幂等的、下一次进程启动会从它当时读到的字节重算。**因此定死不做有界重试**。
   - `repairCitationRow` 的文档注释同步改写成条件写语义（块内文本已定稿，见 Step 4），不得留下「`UpdateMessageParts` is unconditional」的旧注释（那条注释在修后是错的）。
4. **SQL 快照（脚本再生，不手改）**：只允许 `go run -tags fts5 ./scripts/sqlite-sql-snapshot -out pkg/architecture/testdata/sqlite_sql_snapshot.json`。作者在基线树上实跑确认：脚本输出 `wrote 300 statements to pkg/architecture/testdata/sqlite_sql_snapshot.json`（基线 299 条 + 新语句 1 条），与基线快照 `diff -u` 恰为 **+1 行 / −0 行**（新增的就是 `updateMessagePartsIfUnchangedSQL` 的 SQLite 臂文本）。实际输出与这两个数字不符 → `STOP 4`。
5. **回归测试为什么这样摆（残余窗口不可用 sleep 注入，定死）**：`currentMessageRow`（一次 `ListMessagesBefore` 读）与写出之间**只有纯 Go 计算、没有第二条 SQL、也没有可挂的钩子**，SQLite 的触发器只能挂在写语句上，所以「重读后、UPDATE 前」这个窗口**无法**在单进程测试里被确定性插入（靠 goroutine + sleep 的写法在本仓库被禁：不确定、会偶红）。因此本计划的证据链固定为三层，全部确定性、无 sleep：
   - **接线层（红态）**：`pkg/memory/citation_backfill_test.go` 的源码守卫 `TestCitationBackfillWritesThroughTheConditionalStatement`（照 `pkg/memory/recall_test.go:1835` 的 `TestMemoryRecallCollectorReadsNarrowRows` 同型），钉住 `citation_backfill.go` 里 `store.UpdateMessagePartsIfUnchanged(` = 1、`store.UpdateMessageParts(` = 0。基线树上它**编译得过、断言失败**（红），接线改完后转绿；退回无条件写 → 它立刻变红。
   - **原语层**：`pkg/state/session_store_test.go` 的 `TestUpdateMessagePartsIfUnchangedRefusesAStaleRow` 钉住条件写本身：旧值相符→`true` 且写入；旧值不符→`false` 且保留并发写者的字节；行不存在→`false, nil`；另一个 agent 的行→`false, ErrSessionNotOwned`；校验与 `[]` 归一化沿用 `UpdateMessageParts`；事务传参（`*dbx.Tx`）同样成立。去掉 SQL 里的 `AND parts=?` 条件 → 它立刻变红。
   - **窗口核层**：`pkg/memory/citation_backfill_test.go` 的 `TestCitationBackfillRefusesAStaleRowWrite` 按真实顺序复现窗口：读字节 → 用 `store.UpdateMessageParts`（转录修复剥掉未应答 tool call 的那次并发提交）改行 → 用「读到的那份字节」当旧值做条件写 → `false`、行保持并发写者的字节、没有 `memory_citation` part；随后真实 `Collect` 走过该会话：已修好的行不再动、被并发改过的行不再是候选、`Counts.Cited` = 1 如实。
6. **不动的东西（定死）**：不改 `UpdateMessageParts`；不改 `updateMessagePartsSQL`；不改 schema 与迁移；不改 `pkg/architecture` 的任何 allowlist/门禁/测试文件；不改 `pkg/memory/recall.go`、`pkg/memory/citations.go`、`pkg/memory/recall_test.go`（含 `TestMemoryRecallCollectorReadsNarrowRows` 的 0/1/1 计数）；不新增依赖、不新增文件（5 个 In scope 文件全是既有文件，快照由脚本再生）；不新增任何模型可见文本/错误文案（新错误文案全部沿用 `UpdateMessageParts` 的两条既有字符串）。

## Why this matters

`memory_citation` part 是 recall 面板与 TUI footer「memories M/N」里 cited 计数的唯一来源；632 把回填从「读整段会话再盲写」收窄到「写前重读一行再写」，但 `pkg/state` 的那次写仍是**无条件** `UPDATE parts`，所以只要别的写者（转录修复剥掉悬空 tool call、live citation merge、另一个进程的回填）在「重读之后、UPDATE 之前」提交，它刚落库的字节就被整段盖回去 —— 悬空 tool call 会复活，provider 侧报 `Invalid assistant message`，而一次 live citation merge 的更新会无声丢失、cited 计数随之失真。修后：那一行只有在它的 `parts` 仍等于回填读到的那份字节时才被写，任何并发提交都不会被覆盖；条件不成立就放手（该行归它的写者，下一个进程的扫描从最新字节重算），cited 如实偏低而不伪造。用户看到的行为不变，丢更新的窗口被真正关闭。

## Root cause and evidence

因果链（行号均为基线树 `/private/tmp/memory-plans-gen/base/post-633` 实读，`pkg/state/session_store.go` 与 `pkg/memory/citation_backfill.go`）：

1. **写入口是盲写**：`pkg/memory/citation_backfill.go:148` `return store.UpdateMessageParts(ctx, store.DB(), current.RowID, partsJSON)`。`pkg/state/session_store.go:3487` `func (s *SessionStore) UpdateMessageParts` 执行 `pkg/state/session_store.go:293-300` 的 `updateMessagePartsSQL`：`UPDATE fb_messages SET parts=? WHERE id=? AND EXISTS (SELECT 1 FROM fb_sessions s WHERE s.id=fb_messages.session_id AND s.agent_id=?)` —— WHERE 里**没有**任何针对旧 `parts` 的条件，`RowsAffected()>0` 只表示「行在且归属正确」，不表示「行还是我读到的那份」。
2. **窗口落在「重读之后、UPDATE 之前」**：`pkg/memory/citation_backfill.go:128-149` 的 `repairCitationRow` 先 `currentMessageRow`（`:155-166`，走 `store.ListMessagesBefore(ctx, sessionID, rowID+1, 1)`）重读一行，然后在纯 Go 里 `state.ParseMessage` → `CitationFromToolCalls` → `appendMemoryCitationPart`，最后 `:148` 写。这两次数据库访问之间**没有事务、没有锁、没有第二条 SQL**，所以在这段时间里提交的第三方写必然发生在同一条 `WHERE id=?` 的命中范围内，被 `:148` 覆盖。
3. **并发写者真实存在且写同一列**：`pkg/state/session_store.go:3794` 的转录修复在事务里 `s.UpdateMessageParts(ctx, tx, batch.row.ID, stripped)`，`stripped` 来自 `StripUnansweredToolCalls`（`pkg/state/message_parts.go`，把悬空 tool call 从 `parts` 剥掉）；`pkg/memory` 的 live citation merge 与另一个进程的回填写同一列。
4. **632 的护栏只钉住了更早的那一层**：`pkg/memory/citation_backfill_test.go:86` 的 `TestCitationBackfillKeepsAConcurrentPartsUpdate` 用 `AFTER UPDATE ON fb_messages WHEN NEW.id = <row1>` 的触发器在回填**写第 1 行时**改第 2 行，也就是在「第 2 行的重读之前」注入并发提交 —— 它钉住的是「写前重读」这一层（扫描时的旧字节不复用），**钉不住**「重读之后、UPDATE 之前」这一层：那一层没有任何条件写兜底。
5. **复现（在未打补丁的基线树上实跑探针）**：把一份探针测试放进基线树的副本（`/private/tmp/memory-plans-gen/base/post-633` 的副本，`newRecallFixture` + `partialCitationMessage` + `freezeManifest`，不 sleep、不并发）：读行字节 → 计算「回填会写的字节」（`appendMemoryCitationPart`）→ 用 `store.UpdateMessageParts` 提交并发写者会写的 `stripped` 字节 → 用**基线唯一的写入口** `store.UpdateMessageParts` 写回回填算好的字节 → 读回。实跑命令与结果：

   ```
   go test -tags fts5 ./pkg/memory -run 'TestProbeBaselineBlindWrite' -count=1 -v
   exit=1
       zzprobe_test.go:48: the repair's write overwrote the concurrent writer's commit to row 1:
            got [{"text":"calling","type":"text"},{"tool_calls":[{"id":"call-cite-first","type":"function","function":{"name":"report_memory_citations","arguments":"{\"entries\":[{\"path\":\"memory_summary.md\",\"line_start\":1,\"line_end\":2,\"note\":\"first\"}]}"}}],"type":"tool_calls"},{"entries":[{"path":"memory_summary.md","line_start":1,"line_end":2,"note":"first"}],"rollout_ids":[],"type":"memory_citation"}]
           want [{"text":"calling","type":"text"}]
   --- FAIL: TestProbeBaselineBlindWriteOverwrites (0.01s)
   ```

   `want` 是并发写者（转录修复）刚落库的字节：只有 text part；`got` 是回填的盲写把整份旧字节 + 新 `memory_citation` part 写回去 —— 悬空 tool call 复活、并发提交丢失。（该探针是**起草期的历史探针**，文件在作者自己的 `/tmp` 副本里跑完即删，不属于本计划的测试、也不要当现存测试去找；落地的是 Step 6/7 的两个测试。）

   **被排除的竞争解释**：
   - 「632 的写前重读已经把窗口关完」——不成立：`citation_backfill.go:148` 之前那次重读与 UPDATE 之间无条件，探针在重读之后提交的字节照样被覆盖。
   - 「并发写者不存在/不会写同一列」——不成立：`session_store.go:3794` 是同一列 `parts` 的真实写者，且它的输出与回填的重拼装字节必然不同（`StripUnansweredToolCalls` 删掉 tool call）。
   - 「靠 sleep 或重试就能避开」——不成立：没有原子条件时任意两次读之间都能插进第三方提交，且 sleep 让测试不确定（本仓库禁止）。
   - 「修它要改 schema 或迁移」——不成立：`fb_messages.parts` 三方言都是 `NOT NULL DEFAULT '[]'`，条件写只用既有列（`schema.sql:114`、`schema_mysql.sql:163`、`schema_postgres.sql:169`）。
   - 「`UpdateMessageParts` 才该改成本身带条件」——不成立：它的另外两个调用方（`session_store.go:3794` 转录修复、`pkg/state/action_service_test.go:1513/1530/1533` 的越界与不存在的行断言）依赖它现在的无条件语义与 `ErrSessionNotOwned` 行为；本计划只新增条件写，既有 API 原样保留。

## Current state

`pkg/state/session_store.go`：会话/消息行的唯一 store 层（`dbtx` 查询面、`dbx.SQL` 三方言语句常量的 `var (...)` 块在文件顶部，store 方法在文件下半部）。基线实读摘录：

```go
	updateMessagePartsSQL = dbx.SQL{
		SQLite: `UPDATE fb_messages SET parts=?
		WHERE id=? AND EXISTS (SELECT 1 FROM fb_sessions s WHERE s.id=fb_messages.session_id AND s.agent_id=?)`,
		MySQL: `UPDATE fb_messages SET parts=?
		WHERE id=? AND EXISTS (SELECT 1 FROM fb_sessions s WHERE s.id=fb_messages.session_id AND s.agent_id=?)`,
		Postgres: `UPDATE fb_messages SET parts=$1
		WHERE id=$2 AND EXISTS (SELECT 1 FROM fb_sessions s WHERE s.id=fb_messages.session_id AND s.agent_id=$3)`,
	}
	updateMessageContentAndPartsSQL = dbx.SQL{
```

```go
func (s *SessionStore) UpdateMessageParts(ctx context.Context, q dbtx, rowID int64, partsJSON string) error {
	if s == nil || s.db == nil {
		return nil
	}
	if rowID <= 0 {
		return fmt.Errorf("invalid message row id")
	}
	partsJSON = strings.TrimSpace(partsJSON)
	if partsJSON == "" {
		partsJSON = "[]"
	}
	if !json.Valid([]byte(partsJSON)) {
		return fmt.Errorf("invalid parts json")
	}
	// Row ids reach this from elsewhere in the process (compaction hands back a
	// boundary row it read), so ownership is re-derived from the row's own
	// session rather than trusted: this is the one write in the package that is
	// not keyed by a session id, and it must still stay inside the boundary.
	res, err := q.ExecContext(ctx, updateMessagePartsSQL.For(dbx.DialectOf(q)),
		partsJSON, rowID, s.AgentID())
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil || affected > 0 {
		return err
	}
	// Nothing changed: either the row is gone, which callers have always
	// tolerated, or it belongs to another primary agent, which they must not.
	return s.messageRowOwnershipError(ctx, q, rowID)
}
```

同文件的相关契约（实读，不改）：`type dbtx interface`（`pkg/state/db.go:388`，`*sql.DB`/`*sql.Tx`/`*dbx.Tx` 都满足）、`dbx.SQL{SQLLite,MySQL,Postgres}` + `For(d)`（`pkg/state/dbx/dbx.go:40-60`，缺臂 panic）、`dbx.DialectOf(q any)`（`dbx.go:158`，`*dbx.Tx`/`*sql.DB` 之外回落 SQLite）、`func (s *SessionStore) messageRowOwnershipError(ctx context.Context, q dbtx, rowID int64) error`（`session_store.go:3554`：行不存在→`nil`，`agent_id` 不符→`ErrSessionNotOwned`）、`func (s *SessionStore) DB() *sql.DB`（`:847`）、`Append`（`:3102`，写入的 `parts` 恒为 `"[]"`）、`ListAllMessages`（`:2607`）、`ListMessagesBefore`（`:2665`）、`messageColumnsJoined`（`:2351`，`m.parts` 原样读出，无 `COALESCE`）。

`pkg/memory/citation_backfill.go`：引用 part 的历史行回填（632 产物，读路径上每会话每进程一次，失败只记 `slog.Warn`）。基线实读摘录：

```go
// repairCitationRow appends the memory_citation part to one row. It re-reads
// the row immediately before writing and derives the part from the bytes the
// database holds at that moment, never from the earlier scan: a writer that
// updated the row in between — the transcript repair stripping unanswered tool
// calls, the live citation merge, another process's backfill — keeps its
// update, and a row that is gone, hidden, already repaired or no longer citing
// is left alone. The store's UpdateMessageParts is unconditional, so this one
// fresh read to one UPDATE is the narrowest window the store exposes; see the
// plan's maintenance notes for the conditional statement that would close it.
func repairCitationRow(ctx context.Context, store *state.SessionStore, sessionID string, rowID int64) error {
	current, found, err := currentMessageRow(ctx, store, sessionID, rowID)
	if err != nil {
		return err
	}
	if !found || !needsCitationPart(current.Role, current.PartsJSON) {
		return nil
	}
	parsed, ok := state.ParseMessage(current.Role, current.Content, current.PartsJSON)
	if !ok {
		return nil
	}
	citation := CitationFromToolCalls(parsed.ToolCalls)
	if citation == nil {
		return nil
	}
	partsJSON, err := appendMemoryCitationPart(current.PartsJSON, citation)
	if err != nil {
		return err
	}
	return store.UpdateMessageParts(ctx, store.DB(), current.RowID, partsJSON)
}
```

`repairSessionCitationParts`（`:80-108`）逐行 `if err := repairCitationRow(ctx, store, sessionID, row.RowID); err != nil { return err }`；`backfillMissingCitationParts`（`:41-51`）对错误只 `slog.Warn("memory citation backfill skipped", "session", node.id, "error", err)`。

`pkg/memory/citation_backfill_test.go`：632 新建的回填测试（基线 3 个测试函数）。实读摘录（并发注入用的 SQLite 触发器写法，本计划的测试照它同型）：

```go
	// A concurrent writer rewrites the second row between the repair pass's
	// scan and its write to that row, exactly as the transcript repair does
	// when it strips unanswered tool calls. The trigger fires on the repair's
	// own write to the first row, so the interleaving needs no sleep.
	trigger := fmt.Sprintf(`CREATE TRIGGER citation_backfill_concurrent_writer AFTER UPDATE ON fb_messages
WHEN NEW.id = %d
BEGIN
  UPDATE fb_messages SET parts = '%s' WHERE id = %d;
END`, first.RowID, strings.ReplaceAll(stripped, "'", "''"), second.RowID)
	if _, err := store.DB().ExecContext(ctx, trigger); err != nil {
		t.Fatal(err)
	}
```

该文件当前的 import 块（本计划要加 `os`）与三个测试的桩件签名：`partialCitationMessage(t *testing.T, note string) llm.Message`（`:16`）、`citationPartCount(t *testing.T, ctx context.Context, store *state.SessionStore, sessionID string) int`（`:30`），以及 `TestCitationBackfillRepairsSessionsOutsideTheFirstTree`（`:43`）、`TestCitationBackfillKeepsAConcurrentPartsUpdate`（`:86`）、`TestCitationBackfillFailureLeavesRecallStanding`（`:136`，尾行是 `t.Fatalf("counts must stay honest without the repair: %+v cited=%+v", recall.Counts, recall.Cited)` 与收尾的 `}`）。

`pkg/state/session_store_test.go`：store 层测试（`package state`，基线 67 个 `func Test`）。文件末尾是 `TestListRecallMessagesNarrowsToAssistantAndToolRows`（`:3849-3890`）。可复用的真实 helper（实读）：`openStateDB(t *testing.T) *sql.DB`（`pkg/state/action_service_test.go:1344`，`OpenStateForTest` 开真 schema）、`twoTenantStores(t)`（`:1356`）、`dbx.BeginTx(ctx, db, nil)`（用法见 `pkg/state/session_store_test.go:3413`）、`store.Append(ctx, sessionID, role, content) (int64, error)`（`:3102` 返回 rowID，`parts` 为 `"[]"`）、`store.Ensure(ctx, id, title) error`。

`pkg/memory/recall_test.go` 的真实 helper（本计划测试沿用，实读）：`newRecallFixture(t) (context.Context, *state.SessionStore, *RecallCollector, string)`（`:20`）、`appendStoredMessage(t, store, session, msg)`（`:60`，走 `state.MessagePartsJSON` + `AppendStructuredMessageForRun`，因此残缺行**真的**没有 `memory_citation` part）、`freezeManifest(t, store, session, variant, instruction, manifest)`（`:70`）、`manifestWithLines(start, end int) *InstructionManifest`（`:806`）；源码守卫先例 `TestMemoryRecallCollectorReadsNarrowRows`（`:1835`，`os.ReadFile("recall.go")` + `strings.Count`）。

`pkg/architecture` 的 SQL 门禁（实读，不改）：`TestSQLiteStatementsUnchanged`（`pkg/architecture/sqlite_sql_test.go:22`，逐字比较快照集合，集合比对不看位置）、`TestStatementsHaveDialectArms`（`dialect_coverage_test.go:19`，不允许只有 SQLite 拼法的语句）、`TestEveryDBXSQLArmIsFilled`（`:35`，不允许空的方言臂）、`TestNoBareHandleWrites`（`:160`，写语句不能落在裸 `*sql.DB` 句柄上）；快照生成器 `scripts/sqlite-sql-snapshot/main.go` 结尾 `fmt.Printf("wrote %d statements to %s\n", len(stmts), *out)`。基线快照 `pkg/architecture/testdata/sqlite_sql_snapshot.json` 实读 **299** 条。

schema 事实（三方言一致的 `NOT NULL`，实读）：`pkg/state/schema.sql:114` `parts TEXT NOT NULL DEFAULT '[]',`；`pkg/state/schema_mysql.sql:163` `parts LONGTEXT NOT NULL DEFAULT ('[]'),`；`pkg/state/schema_postgres.sql:169` `parts TEXT NOT NULL DEFAULT '[]',`。

项目约定：gofmt 干净（`gofmt -l` 无输出）；Go 测试带 `-tags fts5`、`CGO_ENABLED=1`、`PKG_CONFIG_PATH` 指 `third_party/pdfium/<os>_<arch>`、`FOREBRAIN_HOME`/`GOTMPDIR` 指树内；Conventional Commits + `git commit -s` + footer `Executed-by: qkey/deepseek-flash@max`；界面/文案禁中点分隔符（本计划不新增任何用户可见文案）；注释用英文、解释「为什么」；测试禁 sleep（确定性靠真实触发器或直接调用）。

## Commands you will need

设 `WT` 为派发方给你的 worktree 根（如 `.worktrees/640-message-parts-cas-update`），`MAIN_CHECKOUT` 为主检出路径（派发方告知；命令里**不要**写死 `/Users/...`）。

```bash
# worktree 准备（只在缺件时做一次）：Go 侧 go:embed 要 pkg/gateway/dist，third_party 是软链
cd "$WT"
cp -R "$MAIN_CHECKOUT/pkg/gateway/dist/." pkg/gateway/dist/    # 覆盖 .gitkeep，补齐真实构建产物（缺它 ./pkg/architecture 的 TestWebBuildLoadsNoExternalAsset 会红）
for n in libtokenizers pdfium; do [ -e "third_party/$n" ] || ln -sfn "$MAIN_CHECKOUT/third_party/$n" "third_party/$n"; done
```

```bash
# Go 测试的公共环境前缀。TREE / PKG_CONFIG_PATH 是 shell 状态：
# 每开一个新 shell 都要先跑一遍这两行，下面的命令与表格里的命令都依赖它们。
export TREE="$WT"
export PKG_CONFIG_PATH="$TREE/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
mkdir -p "$TREE/.home" "$TREE/.gotmp"
go_env() { FOREBRAIN_HOME="$TREE/.home" GOTMPDIR="$TREE/.gotmp" CGO_ENABLED=1 "$@"; }
```

| Purpose | Command | Expected on success |
|---|---|---|
| 基线漂移检查 | `git status --porcelain -- pkg/state/session_store.go pkg/state/session_store_test.go pkg/architecture/testdata/sqlite_sql_snapshot.json pkg/memory/citation_backfill.go pkg/memory/citation_backfill_test.go` | 只列出本计划自己改的文件（或空） |
| 锚点存在性（Step 0） | 见下方锚点 grep 代码块 | 每项计数与 Step 0 给的期望值一致 |
| 红态（Step 1 之后） | 用下方『焦点正则（memory 回填，红/绿态用）』那一行的正则（包 `./pkg/memory`） | `exit=1`、`--- PASS:` = `3`、`--- FAIL:` = `1`、`no tests to run` = `0`，失败断言是 Step 1 列出的那句原文 |
| 绿态（Step 7 之后，Done criteria 用） | 同一条焦点正则 | `exit=0`、`--- PASS:` = `5`、`--- FAIL:` = `0`、`no tests to run` = `0` |
| pkg/state 焦点（Step 6 之后） | 用下方『pkg/state 焦点正则』那一行的正则 | `exit=0`、`--- PASS:` = `2`、`--- FAIL:` = `0`、`no tests to run` = `0` |
| SQL 快照再生（Step 5） | `go_env go run -tags fts5 ./scripts/sqlite-sql-snapshot -out pkg/architecture/testdata/sqlite_sql_snapshot.json` | 输出 `wrote 300 statements to pkg/architecture/testdata/sqlite_sql_snapshot.json` |
| 架构门禁焦点（Step 5 与 Done） | 用下方『架构门禁正则』那一行的正则（包 `./pkg/architecture`） | `exit=0`、`--- PASS:` = `3`、`--- FAIL:` = `0`、`no tests to run` = `0` |
| 整包 `./pkg/state` | `go_env go test -tags fts5 ./pkg/state -count=1` | `ok  github.com/forebrain-harness/forebrain-harness/pkg/state` |
| 整包 `./pkg/memory` | `go_env go test -tags fts5 ./pkg/memory -count=1` | `ok  github.com/forebrain-harness/forebrain-harness/pkg/memory` |
| 整包 `./pkg/architecture` | `go_env go test -tags fts5 ./pkg/architecture -count=1` | `ok  github.com/forebrain-harness/forebrain-harness/pkg/architecture` |
| 引用提醒路径回归 | 用下方『citation reminder 正则（./pkg/run，回归用）』那一行的正则（包 `./pkg/run`） | `exit=0`、`--- PASS:` = `8`、`--- FAIL:` = `0`、`no tests to run` = `0` |
| 格式化 | `gofmt -l pkg/state/session_store.go pkg/state/session_store_test.go pkg/memory/citation_backfill.go pkg/memory/citation_backfill_test.go` | 无输出 |
| 静态检查 | `go_env go vet -tags fts5 ./pkg/state ./pkg/memory ./pkg/architecture` | 无输出，exit 0 |
| 快照条数（Done） | `python3 -c "import json;print(len(json.load(open('pkg/architecture/testdata/sqlite_sql_snapshot.json'))))"` | `300` |

`-run` 正则统一放这里（**不要**在表格里写带竖线的正则，GFM 表格会吞掉它）：

```
# 焦点正则（memory 回填，红/绿态用）
'^TestCitationBackfill'
# pkg/state 焦点正则
'^TestUpdateMessagePartsIfUnchangedRefusesAStaleRow$|^TestMessageRowWritesStayInsideTheBoundary$'
# 架构门禁正则
'^TestSQLiteStatementsUnchanged$|^TestStatementsHaveDialectArms$|^TestEveryDBXSQLArmIsFilled$'
# citation reminder 正则（./pkg/run，回归用）
'^TestMemoryCitationReminderAppendedAtTheAnswerRequest$|^TestMemoryCitationReminderStaysSilentWhenTheTurnAlreadyCited$|^TestMemoryCitationReminderStaysSilentOnANonMemoryTurn$|^TestMemoryCitationReminderFiresOncePerTurn$|^TestMemoryCitationReminderSkipsWhenTheToolIsNotOffered$|^TestMemoryCitationReminderIgnoresPreviousTurns$|^TestMemoryCitationReminderIdentityWhenMemoryIsOff$|^TestMemoryCitationReminderNoSessionNoReminder$'
```

在隔离树/worktree 里跑测试的模板（`cd "$TREE"` 并已设上面环境前缀）：

```bash
go_env go test -tags fts5 ./pkg/memory -run '<上面的正则>' -count=1 -v > /tmp/f640.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/f640.log; grep -c '^--- FAIL:' /tmp/f640.log; grep -c 'no tests to run' /tmp/f640.log
```

锚点 grep 代码块（Step 0 用；每个数字都是作者在基线树 post-633 实跑确认过的）：

```bash
cd "$TREE"
grep -c 'updateMessagePartsSQL = dbx.SQL{' pkg/state/session_store.go                 # 1
grep -c 'func (s \*SessionStore) UpdateMessageParts(ctx context.Context, q dbtx, rowID int64, partsJSON string) error {' pkg/state/session_store.go   # 1
grep -c 'updateMessagePartsIfUnchangedSQL' pkg/state/session_store.go              # 0
grep -c 'UpdateMessagePartsIfUnchanged' pkg/state/session_store.go                 # 0
grep -c 'store.UpdateMessageParts(' pkg/memory/citation_backfill.go                # 1
grep -c 'UpdateMessagePartsIfUnchanged' pkg/memory/citation_backfill.go           # 0
grep -c 'func TestCitationBackfill' pkg/memory/citation_backfill_test.go           # 3
grep -c '^func Test' pkg/state/session_store_test.go                               # 67
grep -c 'func TestMemoryRecallCollectorReadsNarrowRows' pkg/memory/recall_test.go  # 1
grep -c 'func (s \*SessionStore) messageRowOwnershipError(' pkg/state/session_store.go   # 1
grep -c 'func (s \*SessionStore) DB() \*sql.DB' pkg/state/session_store.go         # 1
grep -c 'func DialectOf(' pkg/state/dbx/dbx.go                                     # 1
grep -c 'type dbtx interface' pkg/state/db.go                                      # 1
grep -c 'func TestSQLiteStatementsUnchanged' pkg/architecture/sqlite_sql_test.go  # 1
grep -c 'func TestStatementsHaveDialectArms' pkg/architecture/dialect_coverage_test.go  # 1
grep -c 'func TestEveryDBXSQLArmIsFilled' pkg/architecture/dialect_coverage_test.go     # 1
python3 -c "import json;print(len(json.load(open('pkg/architecture/testdata/sqlite_sql_snapshot.json'))))"   # 299
```

（本计划不改 `pkg/gateway`，`pkg/gateway/dist` 只是 `./pkg/architecture` 的 `TestWebBuildLoadsNoExternalAsset` 需要，缺件时按上面准备段补；命令里禁止写死 `/Users/...`；禁止 `git stash` / `git checkout --` / `git worktree`。）

## Scope

**In scope**（只许修改这些文件，5 个，不得增删）：

- `pkg/state/session_store.go`（新增 `updateMessagePartsIfUnchangedSQL` + 新增 `UpdateMessagePartsIfUnchanged`；`UpdateMessageParts` 与 `updateMessagePartsSQL` 原样不动）
- `pkg/state/session_store_test.go`（文件末尾追加 1 个测试函数）
- `pkg/architecture/testdata/sqlite_sql_snapshot.json`（**脚本再生**，无回放块；只允许 Step 5 的官方命令写它）
- `pkg/memory/citation_backfill.go`（只改 `repairCitationRow` 的注释与尾部写入口）
- `pkg/memory/citation_backfill_test.go`（加 `os` import + 文件末尾追加 2 个测试函数）

**Out of scope**（不要碰）：

- `plans/README.md` 与本计划文件 `plans/640-message-parts-cas-update.md`（由 reviewer 维护）。
- `pkg/state` 的任何其它文件：`message_parts.go`、`dbx/`、`db.go`、`schema*.sql`、`schema_migrations.go`、`action_service_test.go`（`twoTenantStores`/`openStateDB` 只被复用，不改）、以及 `UpdateMessageParts` 的既有调用点（`session_store.go:3794` 的转录修复保持无条件写）。
- `pkg/memory/recall.go`、`pkg/memory/citations.go`、`pkg/memory/recall_test.go`（含源码护栏 `TestMemoryRecallCollectorReadsNarrowRows` 的 0/1/1 计数，必须原样变绿）、`pkg/memory/pipeline.go`、`pkg/memory/ftsindex.go`、`pkg/memory/backend.go`。
- `pkg/architecture` 的任何 `.go` 文件（含 `dialect_coverage.go` 的 allowlist、`sqlite_sql_test.go`、`dialect_coverage_test.go`）与 `scripts/sqlite-sql-snapshot/main.go`。
- `pkg/run`、`pkg/tool`、`pkg/gateway`、`pkg/tui`、`pkg/cardview`、`frontend`、`editors/vscode`（只跑回归，不改代码；本计划不碰前端）。
- 兄弟计划的文件：`pkg/memory/ftsindex.go` 与 `pkg/memory/backend.go`（计划 633）、`pkg/memory/recall.go` 的窄读/收集器逻辑（计划 627、631）、`pkg/memory/store.go`/`storage.go`/`jobs.go`（计划 611）；本计划不碰它们。
- 不动 `plans/README.md` 里的状态表（reviewer 维护）。

## Git workflow

- 在派发方提供的 worktree（形如 `.worktrees/640-message-parts-cas-update`）内工作，**不要自己创建 worktree**。
- 按逻辑单元提交，Conventional Commits：先 `test(memory): pin the conditional write the citation backfill must go through`（Step 1 的红态测试可单独提交，也可与修复合并提交，由你按 worktree 状态决定），再 `fix(state): add UpdateMessagePartsIfUnchanged and write citation repairs through it`（含 `pkg/memory/citation_backfill.go`、`pkg/state/session_store.go`、`pkg/state/session_store_test.go`、`pkg/memory/citation_backfill_test.go` 与再生的 SQL 快照）。SQL 快照的改动**必须和 `pkg/state/session_store.go` 的 SQL 改动在同一个提交里**（否则该提交上 `TestSQLiteStatementsUnchanged` 会红）。
- 提交一律 `git commit -s`（DCO），并带 footer `Executed-by: qkey/deepseek-flash@max`（必须能过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。
- **永不 push、永不 merge 到用户分支**；不要 `git stash`、不要 `git checkout --` 别人的改动。若派发简报要求留工作区不提交，按简报执行。

## Steps

块序总览（共 **7** 个补丁块，`K_red = 2`、`K_total = 7`）：

| 块 | Step | 类型 | 目标文件 |
|---|---|---|---|
| 1 | Step 1 | edit | `pkg/memory/citation_backfill_test.go`（import 加 `os`） |
| 2 | Step 1 | edit | `pkg/memory/citation_backfill_test.go`（追加源码守卫测试） |
| 3 | Step 2 | edit | `pkg/state/session_store.go`（新增 `updateMessagePartsIfUnchangedSQL`） |
| 4 | Step 3 | edit | `pkg/state/session_store.go`（新增 `UpdateMessagePartsIfUnchanged`） |
| 5 | Step 4 | edit | `pkg/memory/citation_backfill.go`（`repairCitationRow` 注释 + 尾部改条件写） |
| 6 | Step 6 | edit | `pkg/state/session_store_test.go`（追加 `TestUpdateMessagePartsIfUnchangedRefusesAStaleRow`） |
| 7 | Step 7 | edit | `pkg/memory/citation_backfill_test.go`（追加 `TestCitationBackfillRefusesAStaleRowWrite`） |

### Step 0: 核实基线与漂移检查（不改代码）

在 worktree 根（已设 `## Commands you will need` 的环境前缀）逐条实跑 `## Commands you will need` 末尾的锚点 grep 代码块，逐项核对行尾注明的期望值（这些数字都在基线树 `/private/tmp/memory-plans-gen/base/post-633` 上实跑确认过）：`updateMessagePartsSQL = dbx.SQL{` = 1、`func (s \*SessionStore) UpdateMessageParts(...)` = 1、`updateMessagePartsIfUnchangedSQL` = **0**、`UpdateMessagePartsIfUnchanged` = **0**（`pkg/state` 与 `pkg/memory` 两处都为 0，说明本计划还没被应用）、`store.UpdateMessageParts(`（`citation_backfill.go`）= 1、`func TestCitationBackfill` = 3、`^func Test`（`session_store_test.go`）= 67、`func TestMemoryRecallCollectorReadsNarrowRows` = 1、`messageRowOwnershipError(` = 1、`DB() *sql.DB` = 1、`func DialectOf(` = 1、`type dbtx interface` = 1、三个架构门禁测试各 1、快照条数 = **299**。

再逐段对照 `## Current state` 的摘录：`updateMessagePartsSQL` 与 `updateMessageContentAndPartsSQL` 相邻（前者后面紧跟后者）、`UpdateMessageParts` 的收尾两行注释 + `return s.messageRowOwnershipError(ctx, q, rowID)`、`repairCitationRow` 的整段（含 `// ... The store's UpdateMessageParts is unconditional ...` 那三行旧注释）、`citation_backfill_test.go` 的触发器片段、`session_store_test.go` 末尾是 `TestListRecallMessagesNarrowsToAssistantAndToolRows`。任一内容不符 → `STOP 1`；`currentMessageRow`/`needsCitationPart`/`repairCitationRow` 等 632 契约符号缺失 → `STOP 2`。

**Verify**: 上面的锚点计数逐项等于期望值；`git status --porcelain -- pkg/state/session_store.go pkg/state/session_store_test.go pkg/architecture/testdata/sqlite_sql_snapshot.json pkg/memory/citation_backfill.go pkg/memory/citation_backfill_test.go` 只列出本计划自己的改动或为空。

### Step 1: 新增回归测试（此步不改生产代码，必须先红；本步结束后累计补丁块数 = K_red = 2）

只有 2 个测试侧 EDIT 块（都在 `pkg/memory/citation_backfill_test.go`）：块 1 给 import 块加 `os`（源码守卫要读 `citation_backfill.go`），块 2 在文件末尾（`TestCitationBackfillFailureLeavesRecallStanding` 之后）追加 `TestCitationBackfillWritesThroughTheConditionalStatement`。

这个守卫测的是**接线**：回填的行修复必须走条件写、不能走无条件的 `UpdateMessageParts`。它在**未打补丁的基线树**上编译得过（不引用新 API）、并且断言失败 —— 这正是本步的红。之所以红态只能钉在接线上：`currentMessageRow` 与写之间没有第二条 SQL、没有可挂的钩子，窗口无法在单进程测试里被确定性插入（详见 `## Owner decisions` 第 5 条），窗口的语义由 Step 6 的 `pkg/state` 原语测试与 Step 7 的窗口核测试钉住。

<!-- EDIT pkg/memory/citation_backfill_test.go -->
Find:
```go
import (
	"context"
	"fmt"
	"strings"
	"testing"
```
Replace:
```go
import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
```

<!-- EDIT pkg/memory/citation_backfill_test.go -->
Find:
```go
	if recall.Counts.Recalled != 1 || recall.Counts.Cited != 0 || len(recall.Cited) != 0 {
		t.Fatalf("counts must stay honest without the repair: %+v cited=%+v", recall.Counts, recall.Cited)
	}
}
```
Replace:
```go
	if recall.Counts.Recalled != 1 || recall.Counts.Cited != 0 || len(recall.Cited) != 0 {
		t.Fatalf("counts must stay honest without the repair: %+v cited=%+v", recall.Counts, recall.Cited)
	}
}

// TestCitationBackfillWritesThroughTheConditionalStatement pins the write the
// row repair goes through. The store's UpdateMessageParts carries no condition
// on the old bytes, so the row a concurrent writer commits between the
// repair's fresh read and its UPDATE would be overwritten; the repair must
// hand its write the bytes that read saw and take the store's conditional
// statement instead.
func TestCitationBackfillWritesThroughTheConditionalStatement(t *testing.T) {
	src, err := os.ReadFile("citation_backfill.go") // go test runs in pkg/memory
	if err != nil {
		t.Fatal(err)
	}
	body := string(src)
	if n := strings.Count(body, "store.UpdateMessagePartsIfUnchanged("); n != 1 {
		t.Fatalf("conditional writes = %d, want 1: an unconditional write overwrites a concurrent writer's commit", n)
	}
	if n := strings.Count(body, "store.UpdateMessageParts("); n != 0 {
		t.Fatalf("unconditional writes = %d, want 0: the repair must not overwrite a row another writer changed", n)
	}
}
```

**Verify**（红态，预期**测试失败**、不是编译失败、不是 `no tests to run`）：

```bash
go_env go test -tags fts5 ./pkg/memory -run '^TestCitationBackfill' -count=1 -v > /tmp/red640.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/red640.log; grep -c '^--- FAIL:' /tmp/red640.log; grep -c 'no tests to run' /tmp/red640.log; grep -A1 '^--- FAIL:' /tmp/red640.log
```

判据：`exit=1`、`--- PASS:` = **3**（632 的三条）、`--- FAIL:` = **1**（`TestCitationBackfillWritesThroughTheConditionalStatement`）、`no tests to run` = 0，且失败原文恰为：

```
    citation_backfill_test.go:171: conditional writes = 0, want 1: an unconditional write overwrites a concurrent writer's commit
--- FAIL: TestCitationBackfillWritesThroughTheConditionalStatement (0.00s)
```

（回放树里实测到的就是这两个行；若失败原因是 `build failed` 或 `no tests to run` → `STOP 5`。）

红态机械验证命令（把本计划回放到第 2 块后跑上面那条测试）：`python3 /tmp/memory-plans-gen/replay.py --plan <本计划绝对路径> --tree <副本树> --upto-block 2`。

### Step 2: 新增三方言条件写语句 `updateMessagePartsIfUnchangedSQL`（生产代码，块 3；只回放到本块时仍是红态，属预期）

1 个 EDIT 块，在 `pkg/state/session_store.go` 的 `var (...)` 语句块里，把新常量插在 `updateMessagePartsSQL` 与 `updateMessageContentAndPartsSQL` 之间（`Find` 是 `updateMessageContentAndPartsSQL = dbx.SQL{` 那一行，它在文件里只出现 1 次）。

<!-- EDIT pkg/state/session_store.go -->
Find:
```go
	updateMessageContentAndPartsSQL = dbx.SQL{
```
Replace:
```go
	// updateMessagePartsIfUnchangedSQL is the conditional form of
	// updateMessagePartsSQL: the row is written only while its parts still hold
	// the bytes the caller read, so a writer that committed in between keeps
	// its update. parts is NOT NULL DEFAULT '[]' in all three schemas, so the
	// old-value test needs no COALESCE.
	updateMessagePartsIfUnchangedSQL = dbx.SQL{
		SQLite: `UPDATE fb_messages SET parts=?
		WHERE id=? AND parts=? AND EXISTS (SELECT 1 FROM fb_sessions s WHERE s.id=fb_messages.session_id AND s.agent_id=?)`,
		MySQL: `UPDATE fb_messages SET parts=?
		WHERE id=? AND parts=? AND EXISTS (SELECT 1 FROM fb_sessions s WHERE s.id=fb_messages.session_id AND s.agent_id=?)`,
		Postgres: `UPDATE fb_messages SET parts=$1
		WHERE id=$2 AND parts=$3 AND EXISTS (SELECT 1 FROM fb_sessions s WHERE s.id=fb_messages.session_id AND s.agent_id=$4)`,
	}
	updateMessageContentAndPartsSQL = dbx.SQL{
```

**Verify**（本步目标：`pkg/state` 仍可编译、三方言臂齐全、旧语句没被碰；`pkg/memory` 的 Step 1 守卫仍是红的，属预期 —— 接线在 Step 4 才改）：

```bash
cd "$TREE"
go_env go vet -tags fts5 ./pkg/state ./pkg/memory > /tmp/v640-step2.log 2>&1; echo "vet exit=$?"; cat /tmp/v640-step2.log
gofmt -l pkg/state/session_store.go
grep -c 'updateMessagePartsIfUnchangedSQL' pkg/state/session_store.go          # 2（注释一行 + 声明一行）
grep -c 'AND parts=?' pkg/state/session_store.go                               # 2（SQLite/MySQL 臂；Postgres 是 parts=$3）
grep -c 'parts=\$3 AND EXISTS' pkg/state/session_store.go                      # 1
grep -c 'updateMessagePartsSQL = dbx.SQL{' pkg/state/session_store.go          # 1（旧常量原样还在）
go_env go test -tags fts5 ./pkg/state -run '^TestMessageRowWritesStayInsideTheBoundary$' -count=1 -v > /tmp/s640-step2.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/s640-step2.log
```

判据：`vet exit=0` 且无输出；`gofmt -l` 无输出；四个 `grep -c` 依次为 `2`/`2`/`1`/`1`；`TestMessageRowWritesStayInsideTheBoundary` `exit=0`、`--- PASS:` = 1。

### Step 3: 新增条件写方法 `UpdateMessagePartsIfUnchanged`（生产代码，块 4）

1 个 EDIT 块，紧跟在 `UpdateMessageParts` 结尾之后插入新方法（`Find` 是 `UpdateMessageParts` 结尾那两行注释 + `return s.messageRowOwnershipError(ctx, q, rowID)` + `}`，在文件里只出现 1 次）。方法体走 `updateMessagePartsIfUnchangedSQL`，参数顺序与 Step 2 的语句一致（新 parts、rowID、旧 parts、agentID）；`affected == 0` 时用既有 `s.messageRowOwnershipError` 区分「行没了」与「越界」。

<!-- EDIT pkg/state/session_store.go -->
Find:
```go
	// Nothing changed: either the row is gone, which callers have always
	// tolerated, or it belongs to another primary agent, which they must not.
	return s.messageRowOwnershipError(ctx, q, rowID)
}
```
Replace:
```go
	// Nothing changed: either the row is gone, which callers have always
	// tolerated, or it belongs to another primary agent, which they must not.
	return s.messageRowOwnershipError(ctx, q, rowID)
}

// UpdateMessagePartsIfUnchanged rewrites a message row's parts only while the
// row still holds previousPartsJSON. It is the write a caller that read the row
// first uses: a writer that committed between its read and this write keeps
// its update instead of losing it to a blind overwrite. The report is whether
// this call wrote: true when it did, false when the row changed, is gone or
// belongs to another primary agent — the last of which is still an
// ErrSessionNotOwned error, so a row outside the boundary is not silently
// reported as "changed". On MySQL the driver counts changed rows only (no
// clientFoundRows), so writing bytes identical to the stored ones reports
// false there while SQLite and PostgreSQL report true; every caller here
// changes the bytes, so the three dialects agree for them.
//
// previousPartsJSON is compared byte for byte with the stored column and is
// taken as is: it is the bytes the caller read, never normalized, because the
// comparison is against what the database holds now.
func (s *SessionStore) UpdateMessagePartsIfUnchanged(ctx context.Context, q dbtx, rowID int64, partsJSON, previousPartsJSON string) (bool, error) {
	if s == nil || s.db == nil {
		return false, nil
	}
	if rowID <= 0 {
		return false, fmt.Errorf("invalid message row id")
	}
	partsJSON = strings.TrimSpace(partsJSON)
	if partsJSON == "" {
		partsJSON = "[]"
	}
	if !json.Valid([]byte(partsJSON)) {
		return false, fmt.Errorf("invalid parts json")
	}
	res, err := q.ExecContext(ctx, updateMessagePartsIfUnchangedSQL.For(dbx.DialectOf(q)),
		partsJSON, rowID, previousPartsJSON, s.AgentID())
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if affected > 0 {
		return true, nil
	}
	return false, s.messageRowOwnershipError(ctx, q, rowID)
}
```

**Verify**（本步目标：新方法可编译且形状正确；`UpdateMessageParts` 仍在、签名未变；`pkg/memory` 的 Step 1 守卫仍红，属预期）：

```bash
cd "$TREE"
go_env go vet -tags fts5 ./pkg/state > /tmp/v640-step3.log 2>&1; echo "vet exit=$?"; cat /tmp/v640-step3.log
gofmt -l pkg/state/session_store.go
grep -c 'func (s \*SessionStore) UpdateMessagePartsIfUnchanged(ctx context.Context, q dbtx, rowID int64, partsJSON, previousPartsJSON string) (bool, error) {' pkg/state/session_store.go   # 1
grep -c 'func (s \*SessionStore) UpdateMessageParts(ctx context.Context, q dbtx, rowID int64, partsJSON string) error {' pkg/state/session_store.go                            # 1
grep -c 'UpdateMessagePartsIfUnchanged' pkg/state/session_store.go             # 2（注释 1 + 签名 1）
go_env go test -tags fts5 ./pkg/state -run '^TestMessageRowWritesStayInsideTheBoundary$' -count=1 -v > /tmp/s640-step3.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/s640-step3.log
```

判据：`vet exit=0` 且无输出；`gofmt -l` 无输出；三个 `grep -c` 依次为 `1`/`1`/`2`；`TestMessageRowWritesStayInsideTheBoundary` `exit=0`、`--- PASS:` = 1。（此时 `TestSQLiteStatementsUnchanged` 是**红**的：新语句还没进快照，Step 5 再生。）

### Step 4: `repairCitationRow` 改走条件写（生产代码，块 5；本步让 Step 1 的红转绿）

1 个 EDIT 块，整段替换 `pkg/memory/citation_backfill.go` 的 `repairCitationRow`（文档注释 + 函数体）。旧值传**重读得到的** `current.PartsJSON`；条件不成立（`updated == false`）按 `## Owner decisions` 第 3 条定死：不覆盖、不报错、直接 `return nil`（该行留给它的写者，扫描继续下一行）。

<!-- EDIT pkg/memory/citation_backfill.go -->
Find:
```go
// repairCitationRow appends the memory_citation part to one row. It re-reads
// the row immediately before writing and derives the part from the bytes the
// database holds at that moment, never from the earlier scan: a writer that
// updated the row in between — the transcript repair stripping unanswered tool
// calls, the live citation merge, another process's backfill — keeps its
// update, and a row that is gone, hidden, already repaired or no longer citing
// is left alone. The store's UpdateMessageParts is unconditional, so this one
// fresh read to one UPDATE is the narrowest window the store exposes; see the
// plan's maintenance notes for the conditional statement that would close it.
func repairCitationRow(ctx context.Context, store *state.SessionStore, sessionID string, rowID int64) error {
	current, found, err := currentMessageRow(ctx, store, sessionID, rowID)
	if err != nil {
		return err
	}
	if !found || !needsCitationPart(current.Role, current.PartsJSON) {
		return nil
	}
	parsed, ok := state.ParseMessage(current.Role, current.Content, current.PartsJSON)
	if !ok {
		return nil
	}
	citation := CitationFromToolCalls(parsed.ToolCalls)
	if citation == nil {
		return nil
	}
	partsJSON, err := appendMemoryCitationPart(current.PartsJSON, citation)
	if err != nil {
		return err
	}
	return store.UpdateMessageParts(ctx, store.DB(), current.RowID, partsJSON)
}
```
Replace:
```go
// repairCitationRow appends the memory_citation part to one row. It re-reads
// the row immediately before writing and derives the part from the bytes the
// database holds at that moment, never from the earlier scan: a writer that
// updated the row in between — the transcript repair stripping unanswered tool
// calls, the live citation merge, another process's backfill — keeps its
// update, and a row that is gone, hidden, already repaired or no longer citing
// is left alone. The write is conditional on those same bytes: the row is
// written only while it still holds what the fresh read saw, so a writer that
// commits in the gap the read cannot cover — between the read and the UPDATE —
// is not overwritten either. That row is left for its own writer, and the next
// process's scan repairs it from the bytes it then holds.
func repairCitationRow(ctx context.Context, store *state.SessionStore, sessionID string, rowID int64) error {
	current, found, err := currentMessageRow(ctx, store, sessionID, rowID)
	if err != nil {
		return err
	}
	if !found || !needsCitationPart(current.Role, current.PartsJSON) {
		return nil
	}
	parsed, ok := state.ParseMessage(current.Role, current.Content, current.PartsJSON)
	if !ok {
		return nil
	}
	citation := CitationFromToolCalls(parsed.ToolCalls)
	if citation == nil {
		return nil
	}
	partsJSON, err := appendMemoryCitationPart(current.PartsJSON, citation)
	if err != nil {
		return err
	}
	// The bytes the fresh read saw are the write's condition, so a concurrent
	// writer's commit in the window the read cannot close keeps its update.
	// Nothing to do when the condition fails: the row is not ours to force.
	if _, err := store.UpdateMessagePartsIfUnchanged(ctx, store.DB(), current.RowID, partsJSON, current.PartsJSON); err != nil {
		return err
	}
	return nil
}
```

**Verify**（Step 1 的红转绿 + 632 的三条回填测试仍绿）：

```bash
cd "$TREE"
go_env go test -tags fts5 ./pkg/memory -run '^TestCitationBackfill' -count=1 -v > /tmp/g640-step4.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/g640-step4.log; grep -c '^--- FAIL:' /tmp/g640-step4.log; grep -c 'no tests to run' /tmp/g640-step4.log; grep '^--- PASS:' /tmp/g640-step4.log
gofmt -l pkg/memory/citation_backfill.go
go_env go vet -tags fts5 ./pkg/memory > /tmp/v640-step4.log 2>&1; echo "vet exit=$?"
```

判据：`exit=0`、`--- PASS:` = **4**（`TestCitationBackfillRepairsSessionsOutsideTheFirstTree`、`TestCitationBackfillKeepsAConcurrentPartsUpdate`、`TestCitationBackfillFailureLeavesRecallStanding`、`TestCitationBackfillWritesThroughTheConditionalStatement`）、`--- FAIL:` = 0、`no tests to run` = 0；`gofmt -l` 无输出；`vet exit=0`。（第 5 条测试在 Step 7 才加入，所以这里期望 4 而不是 5。）

### Step 5: 再生 SQLite SQL 快照并跑架构门禁（命令步，无补丁块）

在 worktree 根用官方脚本再生快照，然后跑 SQL/方言门禁。**不要手改 JSON。**

```bash
cd "$TREE"
go_env go run -tags fts5 ./scripts/sqlite-sql-snapshot -out pkg/architecture/testdata/sqlite_sql_snapshot.json | tee /tmp/snap640.log
python3 -c "import json;print(len(json.load(open('pkg/architecture/testdata/sqlite_sql_snapshot.json'))))"
git diff --stat -- pkg/architecture/testdata/sqlite_sql_snapshot.json
git diff -- pkg/architecture/testdata/sqlite_sql_snapshot.json | grep -c '^+  "UPDATE fb_messages SET parts=?'
go_env go test -tags fts5 ./pkg/architecture -run '^TestSQLiteStatementsUnchanged$|^TestStatementsHaveDialectArms$|^TestEveryDBXSQLArmIsFilled$' -count=1 -v > /tmp/arch640.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/arch640.log; grep -c '^--- FAIL:' /tmp/arch640.log; grep -c 'no tests to run' /tmp/arch640.log
```

判据：脚本输出恰为 `wrote 300 statements to pkg/architecture/testdata/sqlite_sql_snapshot.json`（基线 299 + 1）；`python3` 打印 `300`；`git diff --stat` 是 **1 insertion(+)**、`0 deletions(-)`；新增行计数 = **1**；架构门禁 `exit=0`、`--- PASS:` = **3**、`--- FAIL:` = 0、`no tests to run` = 0。任一数字不符 → `STOP 4`。

### Step 6: `pkg/state` 的条件写原语测试（此步不改生产代码，块 6；本步不存在「先红」）

1 个 EDIT 块，在 `pkg/state/session_store_test.go` 文件末尾（`TestListRecallMessagesNarrowsToAssistantAndToolRows` 之后）追加 `TestUpdateMessagePartsIfUnchangedRefusesAStaleRow`。它覆盖的是 Step 3 已新增的导出方法，所以在应用本步之前不存在「先红」（红态已在 Step 1 给出，同 627 的 Step 5 形态）。测试只用同包已 import 的包与真实 helper：`openStateDB`（`action_service_test.go:1344`）、`NewSessionStore`、`dbx.BeginTx`、`store.Ensure`/`store.Append`/`store.ListAllMessages`，不写 fake、不 sleep。

<!-- EDIT pkg/state/session_store_test.go -->
Find:
```go
	if _, err := NewSessionStore(db, "stranger").ListRecallMessages(ctx, "s-recall"); !errors.Is(err, ErrSessionNotOwned) {
		t.Fatalf("another agent's read err = %v, want ErrSessionNotOwned", err)
	}
}
```
Replace:
```go
	if _, err := NewSessionStore(db, "stranger").ListRecallMessages(ctx, "s-recall"); !errors.Is(err, ErrSessionNotOwned) {
		t.Fatalf("another agent's read err = %v, want ErrSessionNotOwned", err)
	}
}

// TestUpdateMessagePartsIfUnchangedRefusesAStaleRow pins the conditional write
// the memory citation backfill needs: parts move only while the row still
// holds the bytes the caller read, so a writer that committed in between keeps
// its update. Everything else follows UpdateMessageParts — the same
// validation, the same empty parts stored as [], the same ownership refusal —
// and a row that is gone stays the no-op callers already tolerate.
func TestUpdateMessagePartsIfUnchangedRefusesAStaleRow(t *testing.T) {
	ctx := context.Background()
	db := openStateDB(t)
	store := NewSessionStore(db, "main")
	if err := store.Ensure(ctx, "s-parts", "parts cas"); err != nil {
		t.Fatal(err)
	}
	rowID, err := store.Append(ctx, "s-parts", "assistant", "answer")
	if err != nil {
		t.Fatal(err)
	}
	partsOf := func() string {
		t.Helper()
		rows, err := store.ListAllMessages(ctx, "s-parts", 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 {
			t.Fatalf("rows = %d, want the one assistant row: %+v", len(rows), rows)
		}
		return rows[0].PartsJSON
	}
	read := partsOf()

	// The row still holds the bytes the caller read, so the write lands.
	updated, err := store.UpdateMessagePartsIfUnchanged(ctx, store.DB(), rowID, `[{"type":"text","text":"first"}]`, read)
	if err != nil || !updated {
		t.Fatalf("conditional write on the bytes the row holds: updated=%v err=%v, want true", updated, err)
	}
	current := partsOf()
	if current != `[{"type":"text","text":"first"}]` {
		t.Fatalf("parts = %s after the write, want the first body", current)
	}

	// A baseline the row no longer holds is refused: the concurrent writer's
	// bytes stay, and the caller is told nothing was written.
	updated, err = store.UpdateMessagePartsIfUnchanged(ctx, store.DB(), rowID, `[{"type":"text","text":"stale"}]`, read)
	if err != nil || updated {
		t.Fatalf("stale baseline: updated=%v err=%v, want false with no error", updated, err)
	}
	if got := partsOf(); got != current {
		t.Fatalf("a stale write changed the row: %s, want %s", got, current)
	}

	// A row that is gone is the no-op callers already tolerate.
	updated, err = store.UpdateMessagePartsIfUnchanged(ctx, store.DB(), rowID+9999, `[]`, `[]`)
	if err != nil || updated {
		t.Fatalf("missing row: updated=%v err=%v, want false with no error", updated, err)
	}

	// Another agent's row is an ownership refusal, not a "nothing written".
	stranger := NewSessionStore(db, "stranger")
	updated, err = stranger.UpdateMessagePartsIfUnchanged(ctx, stranger.DB(), rowID, `[{"type":"text","text":"taken"}]`, current)
	if updated || !errors.Is(err, ErrSessionNotOwned) {
		t.Fatalf("another agent's row: updated=%v err=%v, want false and ErrSessionNotOwned", updated, err)
	}
	if got := partsOf(); got != current {
		t.Fatalf("another agent's write changed the row: %s, want %s", got, current)
	}

	// Validation is UpdateMessageParts's: a row id, a parseable document.
	if updated, err := store.UpdateMessagePartsIfUnchanged(ctx, store.DB(), 0, `[]`, current); err == nil || updated {
		t.Fatalf("row id 0: updated=%v err=%v, want an error", updated, err)
	}
	if updated, err := store.UpdateMessagePartsIfUnchanged(ctx, store.DB(), rowID, `[{`, current); err == nil || updated {
		t.Fatalf("unparseable parts: updated=%v err=%v, want an error", updated, err)
	}

	// Empty parts land as [] exactly as the unconditional write stores them,
	// and the condition holds inside a caller's own transaction.
	tx, err := dbx.BeginTx(ctx, db, nil)
	if err != nil {
		t.Fatal(err)
	}
	updated, err = store.UpdateMessagePartsIfUnchanged(ctx, tx, rowID, "   ", current)
	if err != nil || !updated {
		t.Fatalf("conditional write inside a transaction: updated=%v err=%v, want true", updated, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if got := partsOf(); got != "[]" {
		t.Fatalf("empty parts stored as %q, want []", got)
	}
}
```

**Verify**：

```bash
cd "$TREE"
go_env go test -tags fts5 ./pkg/state -run '^TestUpdateMessagePartsIfUnchangedRefusesAStaleRow$|^TestMessageRowWritesStayInsideTheBoundary$' -count=1 -v > /tmp/s640-step6.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/s640-step6.log; grep -c '^--- FAIL:' /tmp/s640-step6.log; grep -c 'no tests to run' /tmp/s640-step6.log
gofmt -l pkg/state/session_store.go pkg/state/session_store_test.go
```

判据：`exit=0`、`--- PASS:` = **2**（`TestUpdateMessagePartsIfUnchangedRefusesAStaleRow`、`TestMessageRowWritesStayInsideTheBoundary`）、`--- FAIL:` = 0、`no tests to run` = 0；`gofmt -l` 无输出。

### Step 7: `pkg/memory` 的残余窗口核测试（此步不改生产代码，块 7；本步不存在「先红」）

1 个 EDIT 块，在 `pkg/memory/citation_backfill_test.go` 的 `TestCitationBackfillWritesThroughTheConditionalStatement` 之后追加 `TestCitationBackfillRefusesAStaleRowWrite`。它按真实顺序复现残余窗口：读字节 → 并发写者（`store.UpdateMessageParts` 提交 `StripUnansweredToolCalls` 的字节）→ 用读到的那份字节当旧值做条件写 → 拒绝；随后真实 `Collect` 走该会话，验证已修行不再动、被改行不再被追加 part、`Counts.Cited` 如实。同样依赖 Step 3 的新 API，所以没有独立的红态。

<!-- EDIT pkg/memory/citation_backfill_test.go -->
Find:
```go
	if n := strings.Count(body, "store.UpdateMessageParts("); n != 0 {
		t.Fatalf("unconditional writes = %d, want 0: the repair must not overwrite a row another writer changed", n)
	}
}
```
Replace:
```go
	if n := strings.Count(body, "store.UpdateMessageParts("); n != 0 {
		t.Fatalf("unconditional writes = %d, want 0: the repair must not overwrite a row another writer changed", n)
	}
}

// TestCitationBackfillRefusesAStaleRowWrite covers the window the fresh read
// cannot close on its own: a writer that commits after the repair read a row
// and before its UPDATE. The repair's write is conditional on the bytes it
// read, so that writer keeps its update and the row is left alone, while the
// same write against the bytes the row really holds lands.
func TestCitationBackfillRefusesAStaleRowWrite(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	freezeManifest(t, collector.store, "s-main", "cf0|"+projectKey, "i", manifestWithLines(1, 4))
	appendStoredMessage(t, store, "s-main", partialCitationMessage(t, "first"))
	appendStoredMessage(t, store, "s-main", partialCitationMessage(t, "second"))

	rowsOf := func() []state.Message {
		t.Helper()
		rows, err := store.ListAllMessages(ctx, "s-main", 0)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	plannedParts := func(row state.Message) string {
		t.Helper()
		parsed, ok := state.ParseMessage(row.Role, row.Content, row.PartsJSON)
		if !ok {
			t.Fatalf("fixture: row %d does not parse: %s", row.RowID, row.PartsJSON)
		}
		citation := CitationFromToolCalls(parsed.ToolCalls)
		if citation == nil {
			t.Fatalf("fixture: row %d carries no citation call: %s", row.RowID, row.PartsJSON)
		}
		parts, err := appendMemoryCitationPart(row.PartsJSON, citation)
		if err != nil {
			t.Fatal(err)
		}
		return parts
	}
	rows := rowsOf()
	if len(rows) != 2 {
		t.Fatalf("fixture: %d rows, want 2", len(rows))
	}
	kept, moved := rows[0], rows[1]

	// The first row still holds the bytes the caller read, so its write lands.
	updated, err := store.UpdateMessagePartsIfUnchanged(ctx, store.DB(), kept.RowID, plannedParts(kept), kept.PartsJSON)
	if err != nil || !updated {
		t.Fatalf("conditional write on the bytes row %d holds: updated=%v err=%v, want true", kept.RowID, updated, err)
	}
	if got := rowsOf()[0].PartsJSON; got != plannedParts(kept) {
		t.Fatalf("row %d holds %s, want the repaired parts %s", kept.RowID, got, plannedParts(kept))
	}

	// A concurrent writer — the transcript repair stripping unanswered tool
	// calls — commits to the second row after its bytes were read.
	stale := plannedParts(moved)
	stripped, strippedCalls := state.StripUnansweredToolCalls(moved.PartsJSON, map[string]struct{}{})
	if !strippedCalls {
		t.Fatal("fixture: the second row carries no strippable tool call")
	}
	if err := store.UpdateMessageParts(ctx, store.DB(), moved.RowID, stripped); err != nil {
		t.Fatal(err)
	}

	updated, err = store.UpdateMessagePartsIfUnchanged(ctx, store.DB(), moved.RowID, stale, moved.PartsJSON)
	if err != nil || updated {
		t.Fatalf("the stale write against row %d: updated=%v err=%v, want false with no error", moved.RowID, updated, err)
	}
	if got := rowsOf()[1].PartsJSON; got != stripped {
		t.Fatalf("the refused write changed row %d:\n got %s\nwant %s", moved.RowID, got, stripped)
	}

	// The repair that walks the session afterwards reads the bytes that
	// survived: the first row is already repaired, the second no longer cites,
	// so neither is written and the counts report the one cited row.
	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if recall.Counts.Cited != 1 || len(recall.Cited) != 1 {
		t.Fatalf("cited = %d (%+v), want the one row the repair kept", recall.Counts.Cited, recall.Cited)
	}
	final := rowsOf()
	if got := final[1].PartsJSON; got != stripped {
		t.Fatalf("row %d changed during the pass:\n got %s\nwant %s", moved.RowID, got, stripped)
	}
	if strings.Contains(final[1].PartsJSON, `"`+state.PartTypeMemoryCitation+`"`) {
		t.Fatalf("row %d carries a memory_citation part a refused write appended: %s", moved.RowID, final[1].PartsJSON)
	}
}
```

**Verify**（焦点正则此时命中 5 条测试）：

```bash
cd "$TREE"
go_env go test -tags fts5 ./pkg/memory -run '^TestCitationBackfill' -count=1 -v > /tmp/g640-step7.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/g640-step7.log; grep -c '^--- FAIL:' /tmp/g640-step7.log; grep -c 'no tests to run' /tmp/g640-step7.log; grep '^--- PASS:' /tmp/g640-step7.log
gofmt -l pkg/memory/citation_backfill_test.go
```

判据：`exit=0`、`--- PASS:` = **5**（逐条列出：`TestCitationBackfillRepairsSessionsOutsideTheFirstTree`、`TestCitationBackfillKeepsAConcurrentPartsUpdate`、`TestCitationBackfillFailureLeavesRecallStanding`、`TestCitationBackfillWritesThroughTheConditionalStatement`、`TestCitationBackfillRefusesAStaleRowWrite`）、`--- FAIL:` = 0、`no tests to run` = 0；`gofmt -l` 无输出。

### Step 8: 收尾全量核对（不改代码）

```bash
cd "$TREE"
go_env go test -tags fts5 ./pkg/memory -count=1 -v > /tmp/full640-mem.log 2>&1; echo "mem exit=$?"; grep -c '^--- PASS:' /tmp/full640-mem.log; grep -c '^--- FAIL:' /tmp/full640-mem.log; grep -c 'no tests to run' /tmp/full640-mem.log; tail -1 /tmp/full640-mem.log
go_env go test -tags fts5 ./pkg/state -count=1 -v > /tmp/full640-state.log 2>&1; echo "state exit=$?"; grep -c '^--- PASS:' /tmp/full640-state.log; grep -c '^--- FAIL:' /tmp/full640-state.log; tail -1 /tmp/full640-state.log
go_env go test -tags fts5 ./pkg/architecture -count=1 > /tmp/full640-arch.log 2>&1; echo "arch exit=$?"; tail -1 /tmp/full640-arch.log
go_env go test -tags fts5 ./pkg/run -run '^TestMemoryCitationReminderAppendedAtTheAnswerRequest$|^TestMemoryCitationReminderStaysSilentWhenTheTurnAlreadyCited$|^TestMemoryCitationReminderStaysSilentOnANonMemoryTurn$|^TestMemoryCitationReminderFiresOncePerTurn$|^TestMemoryCitationReminderSkipsWhenTheToolIsNotOffered$|^TestMemoryCitationReminderIgnoresPreviousTurns$|^TestMemoryCitationReminderIdentityWhenMemoryIsOff$|^TestMemoryCitationReminderNoSessionNoReminder$' -count=1 -v > /tmp/full640-run.log 2>&1; echo "run exit=$?"; grep -c '^--- PASS:' /tmp/full640-run.log; grep -c '^--- FAIL:' /tmp/full640-run.log
go_env go vet -tags fts5 ./pkg/state ./pkg/memory ./pkg/architecture > /tmp/vet640.log 2>&1; echo "vet exit=$?"; cat /tmp/vet640.log
gofmt -l pkg/state/session_store.go pkg/state/session_store_test.go pkg/memory/citation_backfill.go pkg/memory/citation_backfill_test.go
git status --porcelain
```

判据（作者在等价回放树上实跑过的数字）：`./pkg/memory` `exit=0`、`--- PASS:` = **277**、`--- FAIL:` = 0、`no tests to run` = 0、末行 `ok  github.com/forebrain-harness/forebrain-harness/pkg/memory`；`./pkg/state` `exit=0`、`--- PASS:` = **471**、`--- FAIL:` = 0、末行 `ok  github.com/forebrain-harness/forebrain-harness/pkg/state`；`./pkg/architecture` `exit=0`、末行 `ok  github.com/forebrain-harness/forebrain-harness/pkg/architecture`；`./pkg/run` reminder 8 条 `exit=0`、`--- PASS:` = **8**、`--- FAIL:` = 0；`go vet` 无输出且 `exit=0`；`gofmt -l` 无输出；`git status --porcelain` 只列出本计划 5 个 In scope 文件（已提交时应为空）。

## Test plan

新增 3 个测试函数（`pkg/state` 1 个、`pkg/memory` 2 个），全部只在 SQLite 真库上跑真实 `state.SessionStore` 与真实 `Collect`，无 fake、无 sleep、无 goroutine。

1. **`pkg/memory`: `TestCitationBackfillWritesThroughTheConditionalStatement`**（接线守卫，参照 `pkg/memory/recall_test.go:1835` 的 `TestMemoryRecallCollectorReadsNarrowRows` 同型源码计数）
   - 正常路径：`citation_backfill.go` 源码里 `store.UpdateMessagePartsIfUnchanged(` 恰 1 次。
   - 缺陷回归：`store.UpdateMessageParts(` 恰 0 次（退回无条件写 → 红）。
   - 失败路径：`os.ReadFile` 失败即 `t.Fatal`（文件被改名/挪走会被立刻发现）。
   - 预期：Step 1 红（`conditional writes = 0, want 1`）→ Step 4 绿。
2. **`pkg/state`: `TestUpdateMessagePartsIfUnchangedRefusesAStaleRow`**（条件写原语，参照 `pkg/state/action_service_test.go:1505` 的 `TestMessageRowWritesStayInsideTheBoundary` 与 `TestListRecallMessagesNarrowsToAssistantAndToolRows` 的落库方式）
   - 正常路径：旧值 == 当前字节 → `(true, nil)`，行被写成新 `parts`。
   - 缺陷回归（本计划的核心语义）：旧值 != 当前字节 → `(false, nil)`，行保持并发写者的字节（去掉 SQL 里 `AND parts=?` 这条断言就红）。
   - 边界/失败路径：不存在的 row id → `(false, nil)`；另一个 agent 的行 → `(false, ErrSessionNotOwned)` 且行不变；`rowID <= 0` → 报错 `invalid message row id`；不可解析的 `parts` → 报错 `invalid parts json`；空/空白 `partsJSON` 存成 `[]`（与 `UpdateMessageParts` 一致）。
   - 事务传参：`dbx.BeginTx` 的 `*dbx.Tx` 作为 `q` 调用同样成立（`dbx.DialectOf` 认得它）。
3. **`pkg/memory`: `TestCitationBackfillRefusesAStaleRowWrite`**（残余窗口核，参照 632 的 `TestCitationBackfillKeepsAConcurrentPartsUpdate` 的落库与夹具）
   - 正常路径：第 1 行的旧值 == 当前字节 → 条件写落地，行上出现恰一个 `memory_citation` part（由 `plannedParts(kept)` 断言）。
   - 缺陷回归：第 2 行的字节被并发写者（`store.UpdateMessageParts` + `state.StripUnansweredToolCalls`，即转录修复会写的字节）改过之后，用「读到的那份字节」当旧值的条件写必须 `(false, nil)`，行保持 `stripped`。
   - 端到端：随后真实 `Collect(ctx, "s-main")` 不写已被修好的行、不写不再含引用调用的行，`Counts.Cited == 1` 且 `len(Cited) == 1`，被并发改过的行上没有 `memory_citation` part。
   - fixture 三问自检：`newRecallFixture` 只建 `s-main` 与一份 project scope 记忆根；`freezeManifest(..., "cf0|"+projectKey, "i", manifestWithLines(1, 4))` 让 `memory_summary.md` 1-2 行的引用与 1-4 行快照有交集（`Available=true` 不是偶然）；两条残缺行都由 `appendStoredMessage(partialCitationMessage(...))` 真实落库（`MemoryCitation == nil` → 真的没有 part），`plannedParts` 用真实 `state.ParseMessage`/`CitationFromToolCalls`/`appendMemoryCitationPart`，没有任何 stub 顶掉被测对象。

回归门（不新增，必须原样绿）：632 的三条 `TestCitationBackfill*`（尤其 `TestCitationBackfillKeepsAConcurrentPartsUpdate` 的触发器路径与 `TestCitationBackfillFailureLeavesRecallStanding` 的只读降级）；`pkg/memory/recall_test.go` 的 `TestRecallBackfillsMissingCitationPartRows` 与源码护栏 `TestMemoryRecallCollectorReadsNarrowRows`；`pkg/state` 的 `TestMessageRowWritesStayInsideTheBoundary`（无条件 `UpdateMessageParts` 的越界/不存在语义不变）与整包；`pkg/architecture` 整包（SQL 快照 + 方言臂 + 裸句柄 + 文件名/分层门禁）；`pkg/run` 的 8 条 `TestMemoryCitationReminder*`。

## Done criteria

- [ ] `git status --porcelain -- pkg/state/session_store.go pkg/state/session_store_test.go pkg/architecture/testdata/sqlite_sql_snapshot.json pkg/memory/citation_backfill.go pkg/memory/citation_backfill_test.go` 之外**没有**被本计划改动的文件（在干净 worktree 里 `git diff --name-only` 的输出 ⊆ 这 5 个路径）。
- [ ] 补丁块共 7 个（`python3 /tmp/memory-plans-gen/replay.py --plan <本计划> --tree <副本> --list-blocks` 报 7 块；`K_red = 2`、`K_total = 7`），全量回放到一棵干净的基线副本上不报错。
- [ ] 快照条数：`python3 -c "import json;print(len(json.load(open('pkg/architecture/testdata/sqlite_sql_snapshot.json'))))"` 输出 `300`；再生命令输出 `wrote 300 statements to pkg/architecture/testdata/sqlite_sql_snapshot.json`；`git diff --stat -- pkg/architecture/testdata/sqlite_sql_snapshot.json` 是 `1 insertion(+), 0 deletions(-)`。
- [ ] `cd "$TREE" && go_env go test -tags fts5 ./pkg/architecture -run '^TestSQLiteStatementsUnchanged$|^TestStatementsHaveDialectArms$|^TestEveryDBXSQLArmIsFilled$' -count=1 -v` → `exit=0`、`--- PASS:` = 3、`--- FAIL:` = 0、`no tests to run` = 0。
- [ ] `go_env go test -tags fts5 ./pkg/memory -run '^TestCitationBackfill' -count=1 -v` → `exit=0`、`--- PASS:` = 5、`--- FAIL:` = 0、`no tests to run` = 0，且 5 条名字都出现在输出里（`TestCitationBackfillRepairsSessionsOutsideTheFirstTree`、`TestCitationBackfillKeepsAConcurrentPartsUpdate`、`TestCitationBackfillFailureLeavesRecallStanding`、`TestCitationBackfillWritesThroughTheConditionalStatement`、`TestCitationBackfillRefusesAStaleRowWrite`）。
- [ ] `go_env go test -tags fts5 ./pkg/state -run '^TestUpdateMessagePartsIfUnchangedRefusesAStaleRow$|^TestMessageRowWritesStayInsideTheBoundary$' -count=1 -v` → `exit=0`、`--- PASS:` = 2、`--- FAIL:` = 0、`no tests to run` = 0。
- [ ] 整包回归：`./pkg/state`、`./pkg/memory`、`./pkg/architecture` 三条 `go_env go test -tags fts5 <pkg> -count=1` 各自 `exit=0` 且输出含 `ok  github.com/forebrain-harness/forebrain-harness/<pkg>`、`--- FAIL:` = 0（作者实跑参考计数：`pkg/memory` 277、`pkg/state` 471 条顶层 `--- PASS:`）。
- [ ] `go_env go test -tags fts5 ./pkg/run -run '<上面 citation reminder 正则>' -count=1 -v` → `exit=0`、`--- PASS:` = 8、`--- FAIL:` = 0、`no tests to run` = 0。
- [ ] `gofmt -l pkg/state/session_store.go pkg/state/session_store_test.go pkg/memory/citation_backfill.go pkg/memory/citation_backfill_test.go` 无输出；`go_env go vet -tags fts5 ./pkg/state ./pkg/memory ./pkg/architecture` 无输出且 `exit=0`。
- [ ] 源码计数（实跑核对过）：`pkg/state/session_store.go` 里 `updateMessagePartsIfUnchangedSQL` = **3**、`UpdateMessagePartsIfUnchanged` = **2**、`AND parts=?` = **2**、`updateMessagePartsSQL = dbx.SQL{` = **1**（旧常量未动）、`func (s *SessionStore) UpdateMessageParts(ctx context.Context, q dbtx, rowID int64, partsJSON string) error {` = **1**（旧签名未动）；`pkg/memory/citation_backfill.go` 里 `store.UpdateMessagePartsIfUnchanged(` = **1**、`store.UpdateMessageParts(` = **0**、`func repairCitationRow` = **1**；`pkg/memory/citation_backfill_test.go` 里 `func TestCitationBackfill` = **5**、`func TestCitationBackfillWritesThroughTheConditionalStatement` = **1**、`func TestCitationBackfillRefusesAStaleRowWrite` = **1**；`pkg/state/session_store_test.go` 里 `^func Test` = **68**、`func TestUpdateMessagePartsIfUnchangedRefusesAStaleRow` = **1**。
- [ ] 未新增文件、未新增依赖：`git status --porcelain --diff-filter=A` 无输出；`git diff -- go.mod go.sum` 无输出。

## STOP conditions

1. Step 0 的锚点计数或 `## Current state` 摘录与本计划写的内容**不一致**（内容漂移，不是行号移动）。
2. 632 的契约符号不存在或签名变了：`currentMessageRow`、`needsCitationPart`、`repairCitationRow`、`repairSessionCitationParts`、`appendMemoryCitationPart`、`CitationFromToolCalls`、`state.ParseMessage`、`state.StripUnansweredToolCalls`、`state.PartTypeMemoryCitation`、`(s *SessionStore) UpdateMessageParts`、`messageRowOwnershipError`、`type dbtx`、`dbx.SQL`、`dbx.DialectOf`、`dbx.BeginTx` 任一缺失。
3. 需要修改 Out of scope 文件才能完成（例如要动 `pkg/architecture` 的 allowlist/门禁、`pkg/memory/recall.go`、`pkg/memory/recall_test.go`、`pkg/state/message_parts.go`、`schema*`、`dbx/`）。
4. Step 5 的脚本输出不是 `wrote 300 statements`、快照条数不是 300、`git diff --stat` 不是恰好 `1 insertion(+), 0 deletions(-)`；或架构门禁要求改 schema/迁移、改方言臂数量、给出 SQL 快照之外的门禁例外。
5. 同一 Verify 修一次后第二次仍失败 —— 停止并附上两次完整输出。
6. 回归失败点落在非本计划改动的**对等文件**上（例如 `pkg/memory/recall_test.go` 的护栏、`pkg/run` 的 reminder 测试、`pkg/architecture` 中与 SQL 无关的门禁因别的原因红）—— 原样上报，不修、不回退、不绕过。
7. `pkg/architecture` 报出「`updateMessagePartsIfUnchangedSQL` 缺方言臂 / 新语句没有 MySQL 与 Postgres 翻译 / `store.UpdateMessagePartsIfUnchanged(` 被 `TestNoBareHandleWrites` 标记 / `TestSQLiteStatementsUnchanged` 报出本计划那条新语句之外的差异」—— 立即停止并上报，不擅自改 allowlist 或旧语句。

## Maintenance notes

- **残余窗口关闭说明（与 632 的边界）**：632 把窗口从「整段会话读 + 解析循环」缩到「一行重读 → 一次 UPDATE」，但那次 UPDATE 无条件（`updateMessagePartsSQL` 没有 `parts` 条件），所以窗口**仍在**。本计划在 `pkg/state` 加 `updateMessagePartsIfUnchangedSQL`（三方言）+ `UpdateMessagePartsIfUnchanged`，让 `repairCitationRow` 把重读到的字节当条件写：`UPDATE fb_messages SET parts=? WHERE id=? AND parts=? AND EXISTS(...)`。条件不成立 = 行已删/归属不符/字节已被别人改 → **不写、不报错、扫描继续**（WHERE 不含 visibility：重读后被隐藏但 `parts` 未变的行仍会被写入，无害——recall 与 `ListAllMessages` 只读 `visibility='visible'` 的行）。至此引用回填在两个并发写者（转录修复剥 tool call、live citation merge、另一进程的回填）面前都不再覆盖别人的提交。632 的闸门粒度、窄读预筛、只读失败降级（`slog.Warn` 一行、读取照常返回）全部保持原样，本计划不碰它们。
- **非功能权衡（延迟 / 资源 / 并发）**：稳态零新增成本 —— 只在「候选行」的写语句上多一个 WHERE 条件与一个按位置传的字符串参数（旧字节已在内存里，无额外读、无额外 SQL 语句数）；`RowsAffected()==0` 时沿用既有 `messageRowOwnershipError`（一次 `SELECT session_id`），与 `UpdateMessageParts` 的失败路径同型，且只在被拒绝的罕见情况下发生。没有新增 goroutine、连接、文件句柄或网络调用；`repairCitationRow` 仍在 `Collect` 的同步路径上、由 632 的每会话每进程闸门限流。
- **放弃（false）时不计入日志**：false 是正常竞争结果（不是失败），所以不产 `slog.Warn`，避免噪声；真正的失败（`json.Valid`、拼装、SQL 报错）仍由 `backfillMissingCitationParts` 记一条 `slog.Warn("memory citation backfill skipped", "session", <id>, "error", <err>)`，每 session 每进程最多一条（632 不变）。数据后果：该行此刻没有 `memory_citation` part → `Counts.Cited` 如实偏低，**不伪造**；下一个进程的扫描会从它当时读到的字节重算并补上（修复幂等）。
- **并发与可重试性**：本计划不做重试（理由见 `## Owner decisions` 第 3 条）。同一行被两个进程同时回填时，一方 `true`、另一方 `false`（被拒方放弃，不覆盖），不会出现两个 `memory_citation` part；`needsCitationPart` 先排除已有 part 的行，因此也不会重复追加。
- **跨平台（Windows/macOS/Linux + 三方言）**：新语句在 `dbx.SQL` 里写全 SQLite/MySQL/Postgres 三条臂（Postgres `$1..$4`、其余 `?`×4），`dbx.DialectOf(q)` 决定取哪条。旧值比较在三种数据库上都是逐字节：SQLite 默认 `BINARY`、Postgres `TEXT`、MySQL 的库与表都是 `utf8mb4_bin`（`schema_migrations.go:147`；注意 `utf8mb4_bin` 是 PAD SPACE collation，仅尾随空格差异会被视为相等——`parts` 写出的是 JSON、写前 `TrimSpace`，无实际影响）；另 MySQL 驱动未开 `clientFoundRows`，相同字节再写会报 `false`（本计划调用方每次都改变字节，见 Owner decisions 第 1 条）。`parts` 三方言都是 `NOT NULL DEFAULT '[]'`，所以不需要 `COALESCE`；**若将来有方言把 `parts` 改成可空，必须同步改这条条件写**（SQL 快照门禁会在改语句时提醒）。测试只用 SQLite 真库（仓库同一套驱动，三平台一致），没有平台相关分支。
- **可扩展性**：`UpdateMessagePartsIfUnchanged` 是「按旧值条件写一行 parts」的唯一实现，任何需要 CAS 写回的调用方（将来别的历史修补）复用它即可；`repairCitationRow` 是「怎么修一行」的唯一实现，注释已改成条件写语义，不会误导下一个读者。
- **reviewer 必查点**：① `previousPartsJSON` 是否原样传 `current.PartsJSON`（不是扫描时的旧字节、没有被 TrimSpace）；② SQL 参数顺序是否与新方法一致（parts、rowID、previous, agentID）且 Postgres 是 `$1..$4`；③ `UpdateMessageParts` / `updateMessagePartsSQL` 是否一字未动；④ `affected == 0` 是否走 `messageRowOwnershipError`（越界必须仍报 `ErrSessionNotOwned`）；⑤ 快照是否只多了 1 条且由脚本再生（不手改）；⑥ `pkg/memory/recall.go` 与 `pkg/memory/recall_test.go` 是否真的没动。
- **刻意延后的事项**：① 未把「`RecallMessage` 加 `id` 列以合并回填读与收集器读」（632 与 627 都把它记为后续计划；需要改 `pkg/state` 的 `recallMessagesSelectSQL` 与快照）；② 未改 `UpdateMessageParts` 本身（它的转录修复调用方依赖无条件语义，改成条件写需要给每个调用方一个旧值，属另一个计划）；③ 未给「被拒绝过一次」的行做任何标记或延后重放（会引入新的状态与 schema，收益不确定）。
- **回滚**：整体 `git revert` 一个提交即可，但**必须把 `pkg/architecture/testdata/sqlite_sql_snapshot.json` 一起回滚**（只回滚 `.go` 会让 `TestSQLiteStatementsUnchanged` 因快照多一条语句而红）。无 schema/数据迁移残留；已写入的 `parts` 都是正确数据，回滚后旧缺陷（残余窗口）复现，不需要清理数据。

## 评审记录

### 起草 dry-run 自验（作者实跑；下列临时树路径均为**历史记录**，那些树已在起草结束时删除，勿当现存目录使用）

- **基线与树**：基线树 `/private/tmp/memory-plans-gen/base/post-633`（= w1-src + 已 APPROVE 的 605–633 全部 29 份计划最终块 + 299 条 SQL 快照）。作者起过 4 棵临时树，都由 `python3 /tmp/memory-plans-gen/mktree.py <dst> --from-tree /private/tmp/memory-plans-gen/base/post-633 --go` 复制（`PKG_CONFIG_PATH="$TREE/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`、`CGO_ENABLED=1`、`-tags fts5`、`FOREBRAIN_HOME`/`GOTMPDIR` 指树内、默认共享 `GOCACHE`）：`/private/tmp/mech-640`（作者手改树，做绿态与首轮核对）、`/private/tmp/mech-640-probe`（基线探针树，复现盲写覆盖）、`/private/tmp/mech-640-red`（`replay.py --upto-block 2` 的红态树）、`/private/tmp/mech-640-full`（`replay.py` 全量 7 块回放树，做绿态与 mutation），外加 `check_plan.py` 自己建的复核树（见下）。
- **块与回放**：`replay.py --list-blocks` = **7**（1: edit `pkg/memory/citation_backfill_test.go`｜2: edit 同文件追加守卫测试｜3: edit `pkg/state/session_store.go` 语句常量｜4: edit 同文件新增方法｜5: edit `pkg/memory/citation_backfill.go` `repairCitationRow`｜6: edit `pkg/state/session_store_test.go`｜7: edit `pkg/memory/citation_backfill_test.go`），`K_red = 2`、`K_total = 7`；全量回放输出 `OK 640-message-parts-cas-update.md: edits=7 new_files=0 files=pkg/memory/citation_backfill.go,pkg/memory/citation_backfill_test.go,pkg/state/session_store.go,pkg/state/session_store_test.go`（目标文件 ⊆ In scope；快照由脚本再生，不在回放块里）。
- **红态验证（`--upto-block 2`，K_red = 2）**：把块 1–2 回放到 `/private/tmp/mech-640-red`（一棵干净的基线副本），跑 `go test -tags fts5 ./pkg/memory -run '^TestCitationBackfill' -count=1 -v` → `exit=1`、`--- PASS:` = **3**、`--- FAIL:` = **1**、`no tests to run` = **0**（不是 build failed），失败原文（逐字）：
  `citation_backfill_test.go:171: conditional writes = 0, want 1: an unconditional write overwrites a concurrent writer's commit`
  `--- FAIL: TestCitationBackfillWritesThroughTheConditionalStatement (0.00s)`
  （同批 632 的三条 `TestCitationBackfillRepairsSessionsOutsideTheFirstTree`/`TestCitationBackfillKeepsAConcurrentPartsUpdate`/`TestCitationBackfillFailureLeavesRecallStanding` 仍 PASS，证明红的是接线断言而不是环境）。
- **绿态验证（全量 7 块回放 `/private/tmp/mech-640-full`）**：焦点正则 `^TestCitationBackfill` → `exit=0`、`--- PASS:` = **5**（五条逐条列名，含 `TestCitationBackfillWritesThroughTheConditionalStatement` 与 `TestCitationBackfillRefusesAStaleRowWrite`）、`--- FAIL:` = **0**、`no tests to run` = **0**；`./pkg/state` 焦点 `^TestUpdateMessagePartsIfUnchangedRefusesAStaleRow$|^TestMessageRowWritesStayInsideTheBoundary$` → `exit=0`、`--- PASS:` = **2**；架构门禁焦点 → `exit=0`、`--- PASS:` = **3**、`no tests to run` = 0；整包 `./pkg/memory` `ok  github.com/forebrain-harness/forebrain-harness/pkg/memory 9.333s`（`--- PASS:` = 277、`--- FAIL:` = 0）、`./pkg/state` `ok … 3.839s`（`--- PASS:` = 471、`--- FAIL:` = 0）、`./pkg/architecture` `ok … 3.806s`；`./pkg/run` 的 `TestMemoryCitationReminder*` `--- PASS:` = **8** / `--- FAIL:` = 0（`ok … 0.601s`）；`gofmt -l pkg/state/session_store.go pkg/state/session_store_test.go pkg/memory/citation_backfill.go pkg/memory/citation_backfill_test.go` 无输出；`go vet -tags fts5 ./pkg/state ./pkg/memory ./pkg/architecture` 无输出且 exit 0。`## Done criteria` 的 grep 计数也都在该回放树上实跑核对：`pkg/state/session_store.go` 的 `updateMessagePartsIfUnchangedSQL` = 3、`UpdateMessagePartsIfUnchanged` = 2、`AND parts=?` = 2、`updateMessagePartsSQL = dbx.SQL{` = 1、旧签名 `func (s *SessionStore) UpdateMessageParts(ctx context.Context, q dbtx, rowID int64, partsJSON string) error {` = 1、新签名 = 1；`pkg/memory/citation_backfill.go` 的 `store.UpdateMessagePartsIfUnchanged(` = 1、`store.UpdateMessageParts(` = 0、`func repairCitationRow` = 1；`pkg/memory/citation_backfill_test.go` 的 `func TestCitationBackfill` = 5；`pkg/state/session_store_test.go` 的 `^func Test` = 68（基线 67 + 1）；快照条数 = 300。
- **快照再生**：`go run -tags fts5 ./scripts/sqlite-sql-snapshot -out pkg/architecture/testdata/sqlite_sql_snapshot.json` → `wrote 300 statements to pkg/architecture/testdata/sqlite_sql_snapshot.json`；条数 299 → **300**；与基线快照 `diff -u` 恰 **+1 行 / −0 行**，新增的唯一一条是 `UPDATE fb_messages SET parts=?\n\t\tWHERE id=? AND parts=? AND EXISTS (SELECT 1 FROM fb_sessions s WHERE s.id=fb_messages.session_id AND s.agent_id=?)`（集合比对：新增集合 = 那 1 条、消失集合 = 空）。
- **反证（mutation，三轮，在 `/private/tmp/mech-640-full` 上改完即从备份恢复、每轮恢复后复跑确认回到全绿）**：
  1. **中和 SQL 的旧值条件**（保持占位符数量不变）：把两条 `?` 臂的 `WHERE id=? AND parts=? AND EXISTS` 改成 `WHERE id=? AND (parts=? OR 1=1) AND EXISTS` → `pkg/state` 的 `TestUpdateMessagePartsIfUnchangedRefusesAStaleRow` 红（`session_store_test.go:3936: stale baseline: updated=true err=<nil>, want false with no error`），`pkg/memory` 的 `TestCitationBackfillRefusesAStaleRowWrite` 红（`citation_backfill_test.go:241: the stale write against row 2: updated=true err=<nil>, want false with no error`，该包 `--- PASS:` = 4 / `--- FAIL:` = 1，其余 4 条仍绿）。恢复后两条回绿。
     （附带观察：作者第一次先把整个 `AND parts=?` 删掉，占位符数量随之从 4 变 3，语句把 `agent_id` 绑到了旧值参数上，失败变成 `updated=false err=<nil>, want true` 与 632 两条 Collect 断言红 —— 那不是「条件被去掉」的等价变异，所以采用上面保持占位符数量的写法作为正式反证。）
  2. **退回无条件写入口**：把 `citation_backfill.go` 尾部改回 `return store.UpdateMessageParts(ctx, store.DB(), current.RowID, partsJSON)` → 只有 `TestCitationBackfillWritesThroughTheConditionalStatement` 红（`citation_backfill_test.go:171: conditional writes = 0, want 1: an unconditional write overwrites a concurrent writer's commit`，`--- PASS:` = 4 / `--- FAIL:` = 1），`TestCitationBackfillRefusesAStaleRowWrite` 与 632 三条仍绿；恢复后 5 条全绿。证明接线守卫只钉接线、窗口核只钉语义，两者不互相顶替。
  3. **传错的旧值**（验证「必须传重读到的字节」）：把 `repairCitationRow` 条件写的第四参 `current.PartsJSON` 改成 `""` → `TestCitationBackfillRepairsSessionsOutsideTheFirstTree` 红（`citation_backfill_test.go:63: first session not repaired: {Recalled:1 Cited:0 CitedPercent:0}`）与 `TestCitationBackfillKeepsAConcurrentPartsUpdate` 红（`citation_backfill_test.go:127: the repair overwrote the concurrent update to row 2:`），`--- PASS:` = 3 / `--- FAIL:` = 2；恢复后 5 条全绿。证明旧值传错会让修复静默失效并被 632 的既有断言抓住。
- **测试片段三问自检**：① helper 签名全部实读（`newRecallFixture`/`appendStoredMessage`/`freezeManifest`/`manifestWithLines`/`openStateDB`/`twoTenantStores`/`dbx.BeginTx`/`store.Append`/`store.ListAllMessages`，见 `## Current state`），三个新测试只调用真实 `state.SessionStore` API 与真实 `Collect`，没有手写 fake。② 触发前置真实：两条 memory 测试走的是 `state.MessagePartsJSON` + `AppendStructuredMessageForRun` 真实落库（残缺行**真的**没有 `memory_citation` part）、真实 `Collect` 触发回填、真实 SQLite 库上的 `UPDATE … WHERE parts=?`；`pkg/state` 测试走 `OpenStateForTest` 开的真 schema（含 `parts NOT NULL DEFAULT '[]'` 与 `fb_messages` 外键），不是内存 fake。③ 断言不被 fixture 默认值顶掉：`newRecallFixture` 只建 `s-main` 与一份 project scope 记忆根，`manifestWithLines(1, 4)` + 引用 `1-2` 的窗口交集非空（`Available` 为真不是偶然）；`store.Append` 落库的 `parts` 恒为 `"[]"`，因此「旧值 == 读到的字节」这一条的初始 `read` 值确定；`stripped` 由 `StripUnansweredToolCalls` 真算出来且断言 `strippedCalls` 为真，不会出现「两条相等而永远通过」的空断言。
- **独立复核**：`python3 /tmp/memory-plans-gen/check_plan.py --num 640 --scope pkg/state/session_store.go pkg/state/session_store_test.go pkg/architecture/testdata/sqlite_sql_snapshot.json pkg/memory/citation_backfill.go pkg/memory/citation_backfill_test.go --base /private/tmp/memory-plans-gen/base/post-633 --work-root <作者的 /tmp 目录> --red-prefix 2 --test-cmd "go test -tags fts5 ./pkg/memory -run '^TestCitationBackfill' -count=1 -v" --min-pass 5 --out-json <json>` → `ok: true`、`errors: []`、`block_count: 7`、`touched` = 4 个 `.go` 文件（无 out-of-scope 块）、`gofmt: ""`、`exact_test_names_checked: 14`；`RED SUMMARY: {"rc": 1, "fail_tests": ["TestCitationBackfillWritesThroughTheConditionalStatement"], "build_failed": false, "no_tests": false}`；`GREEN SUMMARY: {"rc": 0, "pass": 5, "fail": 0, "no_tests": 0}`。两条 warning 是预期：`pkg/architecture/testdata/sqlite_sql_snapshot.json` 没有回放块（脚本再生）、以及两句禁令文字里点名的用户主目录字面量（非可执行路径）。
- **哪些检查未跑及原因**：`./...` 全仓全量（耗时与磁盘预算；本计划只改 `pkg/state`/`pkg/memory` 两个包与一份快照，导出面只新增一个方法）；MySQL 与 PostgreSQL 真库（本机只有 SQLite；三方言臂由 `TestStatementsHaveDialectArms`/`TestEveryDBXSQLArmIsFilled` 与快照集合门禁守住，SQL 文本人工核对了占位符顺序）；`./pkg/gateway`、`./pkg/tui` 全量（不碰其代码；recall 结果的敏感路径用 `pkg/run` 的 8 条 reminder 测试守）；前端 `pnpm test`/`pnpm typecheck` 与 VS Code webview（本计划不碰任何 `.ts`/`.vue`）；Windows 真机与真实模型会话（无法在此环境起真机；新代码无平台相关分支）；未跑 `go clean -cache`（规则禁止）。
- **临时树**：起草完成后已删除作者的全部临时树（`/private/tmp/mech-640`、`/private/tmp/mech-640-probe`、`/private/tmp/mech-640-red`、`/private/tmp/mech-640-full`、`/private/tmp/check640`、`/private/tmp/check640b`）及 `/tmp` 下的日志/中间副本；保留 `/private/tmp/memory-plans-gen/base/`、`replay.py`、`mktree.py`、`plans.json`。主检出只写入了本计划这一个文件（未改任何源码/测试/`plans/README.md`/其它计划）。

### 第 1 轮独立冷读评审（VERDICT: APPROVE）

- **独立评审员（未参与起草）**：`VERDICT: APPROVE`，无 BLOCKER/MAJOR。独立在 `/tmp/rv640-a|b` 复跑：根因成立（`citation_backfill.go:148` 无条件 `store.UpdateMessageParts` → `session_store.go:293-300/3487`；自写探针复现盲写覆盖 `blind write clobbered the concurrent commit`）；`previousPartsJSON` 逐字节成立（`scanMessageWithRun`/`messageFromStored` 原样读出无 trim；三方言 `parts NOT NULL DEFAULT '[]'`，MySQL 库/表 `utf8mb4_bin`，`dbx.go` 缺臂 panic）；7 块/K_red=2/目标 ⊆ 5 文件；红态 `--upto-block 2` exit=1 / PASS=3 / FAIL=1（`citation_backfill_test.go:171` 原文一致）；全量绿 `^TestCitationBackfill` 5 PASS、state 焦点 2 PASS、`./pkg/state` ok 4.896s（471 PASS）、`./pkg/memory` ok 10.025s（277 PASS）、`./pkg/architecture` ok 3.345s、`./pkg/run` 8 PASS、gofmt/vet 空；快照再生 `wrote 300 statements`（299→300，+1/−0；未再生树上 `TestSQLiteStatementsUnchanged` 红，回滚须连快照）；mutation（`OR 1=1`→state/memory CAS 测试红、旧值传 `""`→632 两条红）与计划一致；接线守卫（源码 0/1/1 计数，同包先例）被接受且 mutation 2 证明 632 行为级测试同时钉住旧值参数；Done grep 全符；STOP 1–7 闭合；5 个 In scope 文件、无越界。
- **CR640-01（MINOR，Commands 表标签）**：`绿态（Step 4 之后…）` 改为 `绿态（Step 7 之后，Done criteria 用）`（第 5 条测试由块 7/Step 7 追加，数字 5 不动）。
- **CR640-02（MINOR，MySQL RowsAffected 语义）**：已在 Owner decisions 返回值语义、块 4 方法文档注释、Maintenance 跨平台各补一句：MySQL 驱动未开 `clientFoundRows`，相同字节改写在该方言返回 `false`（SQLite/Postgres 返回 `true`），本计划调用方每次改变字节故三方言一致；另注明 `utf8mb4_bin` 为 PAD SPACE（`parts` 写前 TrimSpace、无尾随空格，无实际影响）。
- **CR640-03（MINOR，条件失败成因措辞）**：Maintenance 的「行已删/已隐藏/归属不符/字节已被别人改」改为「行已删/归属不符/字节已被别人改」并注明 WHERE 不含 visibility（重读后被隐藏但 parts 未变的行仍会被写入，无害，recall 只读可见行）。
- **评审轮次**：full round = 1（首次冷读直接 APPROVE），无需闭环轮；3 条均为文档级（块 4 只改 Go 文档注释文字，不影响行为/计数/回放）。未跑项：`./...` 全仓、MySQL/PostgreSQL 真库（三方言由 `TestStatementsHaveDialectArms`/`TestEveryDBXSQLArmIsFilled` 与快照守住，占位符已人工核对）、前端、真机。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。架构 SQL 三件门禁 3 PASS（含 `TestSQLiteStatementsUnchanged`）、`^TestCitationBackfill` 5 PASS、state 两条焦点 2 PASS、`pkg/state` `ok 3.948s`、`pkg/memory` `ok 9.502s`、`pkg/architecture` `ok 3.029s`、`pkg/run -run TestMemoryCitationReminder` 8 PASS；契约 grep 全中（`updateMessagePartsIfUnchangedSQL` 3、`UpdateMessagePartsIfUnchanged` 2、`AND parts=?` 2、旧常量与旧签名各 1、新方法 1、新调用 1 / 旧无条件调用 0、测试 5/1/1、`^func Test`(state) 68）；无新增文件、`go.mod` / `go.sum` 零改动；reviewer 独立再生快照（`wrote 306 statements`）零差异。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-640-message-parts-cas`，提交 `9814061e`（`test(memory): pin the conditional write the citation backfill must go through`）+ `f73601c7`（`fix(state): add UpdateMessagePartsIfUnchanged and write citation repairs through it`），快照与 fix 同提交。
- **收口**：ff-only 落 dev `f73601c7`（未 push）；worktree/分支已删。
- **快照计数**：基线 305 → 306（`+1/−0`，本计划唯一新语句）。
- **执行器自证**：它另做 mutation（把两条 `?` 臂改成 `OR 1=1`）→ 两处断言转红、还原后复绿。
