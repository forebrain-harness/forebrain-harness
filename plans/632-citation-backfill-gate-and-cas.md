# Plan 632: 修复引用 part 回填跨会话闸门、无 CAS 覆盖与只读失败降级（F06）

- **Generated and delivered by**: qkey/deepseek-flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (第 1 轮冷读直接 APPROVE；4 条新增 MINOR 文档级清理已补)

> **Executor instructions**: 逐步执行本计划，每个 Step 末尾的 **Verify** 必须实跑并逐条确认输出与「Expected on success」一致（含 PASS 计数与 `no tests to run` 为 0）；任何 STOP 条件（见 `## STOP conditions`）一出现立即停止并在报告里附上原始输出，不得自行发挥或扩大范围。只许修改 `## Scope` 里列出的 3 个文件。不要修改 `plans/README.md`，不要修改本计划文件（状态由 reviewer 维护）。每个补丁块都是机器可回放的：`Find` 段必须原文命中且唯一，逐字照抄，不要手改空白与对齐（gofmt 结果已写入块内）。

> **Drift check (run first)**:
> 1. 在 worktree 根执行 `git status --porcelain -- pkg/memory/citation_backfill.go pkg/memory/citation_backfill_test.go pkg/memory/recall.go`，预期无输出（干净）或只有本计划自己的未提交改动。
> 2. 逐段对照 `## Current state` 的摘录（都在基线树 `/private/tmp/memory-plans-gen/base/for-632` 上实读）。允许行号移动；**内容**不符（函数签名、语句、注释段落变了）→ 触发 `STOP 1`。
> 3. 本计划 `Depends on` 的计划 630 以及基线树已含的 605/609/611/618/627 都只在基线树 `/private/tmp/memory-plans-gen/base/for-632` 里（属**预期**改动：`pkg/memory/recall.go` 已被它们改造过，`Current state` 的摘录就是改造后的文本，请照它核对）；worktree 必须由派发方从该基线树建，**从 dev/`7d193fea` 切出的干净 worktree 缺 627 的窄读与 630 的改动，必然触发 STOP 1**（CR632-02）。
> 4. 若 `pkg/memory/citation_backfill.go` 的 `func backfillMissingCitationParts(` 摘录、`pkg/memory/recall.go` 里 `if err := backfillMissingCitationParts(ctx, c.store, tree); err != nil {` 那三行、或 `pkg/memory/recall_test.go` 的 `TestMemoryRecallCollectorReadsNarrowRows` 三处计数断言与 `Current state` 不同 → `STOP 1`。
> 5. `pkg/memory/citation_backfill_test.go` **必须尚不存在**（本计划新建它）；若已存在 → `STOP 1`。

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED（改的是 recall 读取路径上的历史行修复：一次回收的写回策略、闸门粒度与只读库上的失败语义；不改 SQL/schema、不改任何导出签名、不改 recall 返回结构）
- **Depends on**: `plans/630-memories-read-line-aligned-truncation.md`（已 APPROVE；其最终 11 块与 605/609/611/618/627 已在基线树里）
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28）。**前置 605/609/611/618/627/630 目前只在基线树 `/private/tmp/memory-plans-gen/base/for-632` 里**（dev/`7d193fea` 上没有 627 的窄读、没有 630 的截断修复），worktree 必须由派发方从该基线树建（CR632-02）。

## Owner decisions

审计发现 F06 的三条缺陷在本计划里逐字定死修法，执行器不留二选一：

1. **闸门粒度（跨会话闸门，定死）**：`citationBackfillGates`（`sync.Map`，key 仍是 `*state.SessionStore`）里的 `citationBackfillGate` 由「单个 `done bool`」改成「**已扫描 session id 集合**」（`scanned map[string]bool`，配 `claim(sessionID string) bool`）。
   - 语义：`Collect` 走过的树里的每个 session，**每进程只扫描一次**；`claim` 在**尝试修复之前**就占位（成功与否都算已扫过），因此失败不会在每个 Collect 上重试、不会把一次全量读永久挂在读路径上。理由：修复是幂等的、下次进程启动会重来；而只读/权限类失败在一次进程生命周期里不会自愈。
   - 结果：凡是第一次 Collect 的会话树里没有的 session（例如之后新建的会话、另一个主会话树），在走进它的 Collect 上仍会被修复；同一 store 不再被一次 `done=true` 关死。
2. **重复全量读（定死做法与边界）**：回填的扫描**先读收集器本来就用的窄投影** `store.ListRecallMessages(ctx, sessionID)`（`role IN ('assistant','tool')` 四列）判断该 session 有没有候选行；**只有存在候选行**的 session 才追加一次 `store.ListAllMessages(ctx, sessionID, 0)` 拿 `RowID` 去写。因此：
   - 无 `report_memory_citations` 调用的 session（绝大多数）只付一次窄读，不再付一次全量读；
   - 有候选行的 session 需要 `RowID`（`state.RecallMessage` **没有** `RowID`，而唯一的写入口 `store.UpdateMessageParts` 以 `rowID` 为键），在 3 个 In scope 文件内**无法**把回填与 `collectSession` 的那次窄读合并：给 `RecallMessage` 加 `id` 列要改 `pkg/state` 的 `recallMessagesSelectSQL`（超出 In scope 且会改 SQL 快照），把 `collectSession` 改吃 `ListAllMessages` 的行会打破 `pkg/memory/recall_test.go:1835` 的源码护栏 `TestMemoryRecallCollectorReadsNarrowRows`（要求 `recall.go` 里 `c.store.ListAllMessages(` 出现 0 次、`c.store.ListRecallMessages(` 恰 1 次、`state.ParseMessage(` 恰 1 次，而该测试文件不在本计划 In scope）。**两条路都被这一节固定住：不合并、按上面「窄读预筛 + 必要时全量读」的形态实现**，并写进 `## Maintenance notes`。
3. **无 CAS 覆盖（写前重读 + 从最新字节重新拼装，定死）**：`store.UpdateMessageParts`（`pkg/state/session_store.go:3487`）是**无条件** `UPDATE fb_messages SET parts=? WHERE id=? AND EXISTS(...agent...)`（`updateMessagePartsSQL` 无 parts 条件），现有 `pkg/state` 导出 API 里**没有**任何按旧值条件更新的写入口。因此本计划定死的最小安全修法是：
   - 每一条候选行在**写之前**，用 `currentMessageRow`（`store.ListMessagesBefore(ctx, sessionID, rowID+1, 1)`——「比 rowID+1 小的最新一条可见行」就是这一行本身，代价一行而不是第二遍全量读）**重读该行当前的 `parts`**；
   - 只当**当前** `parts` 仍满足候选条件（assistant 行、含 `report_memory_citations`、且不含 `memory_citation` part）时，才用**这次重读到的字节**（`appendMemoryCitationPart(current.PartsJSON, citation)`）拼装并写回；行已删除/已被 `visibility` 隐藏、已被别人补上 part、已不再含引用调用 → **一律不写**（不重放旧扫描的字节，也不重复追加 part）；
   - 明确不做「比对基线后放弃」：放弃意味着该行在本进程内再也不会被修（闸门按 session 只扫一次），所以选择从最新字节重新拼装。
   - **残余窗口（如实写进 `## Maintenance notes`）**：真原子 CAS 需要 `UPDATE fb_messages SET parts=? WHERE id=? AND parts=?` 这一条新语句，它属于 `pkg/state` 的 `dbx.SQL` 并会改变 `pkg/architecture/testdata/sqlite_sql_snapshot.json`，**超出本计划 In scope**；本计划不越界，改为把窗口从「整段会话读 + 解析循环」缩到「一行重读到一次 UPDATE」之间。发现除此之外还需要动 `pkg/state` → 按 `STOP 3` 停下上报。
4. **只读失败降级（定死语义）**：`backfillMissingCitationParts` **不再返回 error**（签名改为无返回值，`pkg/memory/recall.go` 里的三行调用同步改成直接调用并补一句注释）。回填的任何失败（读失败、写失败、`ListMessagesBefore` 失败、JSON 拼装失败）都**不得**让 `Collect` 失败：失败时按本包既有约定记一条 `slog.Warn`（逐字定稿：`slog.Warn("memory citation backfill skipped", "session", node.id, "error", err)`），然后继续/放弃本次回填。
   - 统计如实：没修上的行照旧没有 `memory_citation` part → `ParseMessage` 不给 `MemoryCitation` → `Counts.Cited` 与 `Cited[i]` 如实偏低，**不伪造 cited、不让 `Available` 变真**（`Available` 仍只由 `citationWindow` 按快照交集决定，本计划不碰）。
   - 每次失败最多一条日志（`claim` 已占位，同 session 不会每 Collect 重复打）。
   - 导出签名不变：`RecallCollector.Collect`、`NewRecallCollector`、`MemoryRecall`/`RecallCounts`/`CitationRecord`/`RecalledEntry`/`SessionRef` 系列结构体与 JSON 字段、`CitationFromToolCalls`、`appendMemoryCitationPart` 都保持原签名；只改包内私有的 `backfillMissingCitationParts`。
5. **不新增文件（除测试）**：生产代码只改 `pkg/memory/citation_backfill.go` 与 `pkg/memory/recall.go`；新建的唯一文件是 `pkg/memory/citation_backfill_test.go`（In scope 已列）。不新增依赖（只用标准库 `log/slog`，本包 `pipeline.go`/`dictionary.go`/`tokenize.go` 早已在用）。不改 SQL / schema / `pkg/architecture/testdata/sqlite_sql_snapshot.json`。

## Why this matters

引用 part（`memory_citation`）是 recall 面板与 TUI footer「memories M/N」里 cited 计数的唯一来源，模型历史行缺这个 part 时会永久显示 0 cited。现在的实现用一个「每 store 一次」的布尔闸门关死修复：第一次 `Collect` 走过的会话树之外的会话（之后新建的会话、另一个主会话树、其子会话）**在整个进程生命周期里都补不上**，用户看到的是引用了却永远 0 cited。同一段代码还有两个被回填这份「历史修补」掩盖的现实风险：它读一次全会话、在很久之后无条件 `UPDATE parts`，把并发写者（转录修复剥掉未应答 tool call、实时引用合并、另一个进程的回填）刚落库的更新整段盖掉，可能让一条已被修复过的 assistant 行重新带上悬空 tool call；而在只读库/锁/权限失败时它把错误原样抛回 `Collect`，让整个 Recall（面板、footer、`/memories` 视图）直接失败——历史修补不该有权让只读查询挂掉。修后：每个 session 各修一次、写前按最新字节重算而不覆盖别人的提交、写不进去只记一条日志而读取照常返回、cited 数字如实。

## Root cause and evidence

因果链（行号均为基线树 `/private/tmp/memory-plans-gen/base/for-632` 实读）：

1. **缺陷 1（跨会话闸门）**
   - `pkg/memory/citation_backfill.go:19`：`var citationBackfillGates sync.Map // *state.SessionStore -> *citationBackfillGate`，`:21-24` 的 `type citationBackfillGate struct { mu sync.Mutex; done bool }` 只有**一个** `done`。
   - `citation_backfill.go:26-33`：`backfillMissingCitationParts` 取到 store 的 gate → 加锁 → `if gate.done { return nil }`。
   - `citation_backfill.go:34-60`：循环 `for _, node := range tree`，即**只扫描当次 Collect 的会话树**；`:61` 跑完直接 `gate.done = true`。
   - 调用点 `pkg/memory/recall.go:466` `func (c *RecallCollector) Collect` → `:486` `tree, err := c.sessionTree(ctx, sessionID)` → `:488` `if err := backfillMissingCitationParts(ctx, c.store, tree); err != nil {`。`sessionTree`（`recall.go:540`）只枚举 `ListChildSessions` 的同一棵树，所以别的根会话不在 `tree` 里。
   - 结果：任何第一次 Collect 树上不存在的 session，之后每次 Collect 都被 `gate.done` 直接 `return nil` 拦掉，历史行永远没有 `memory_citation` part；`state.ParseMessage`（`pkg/state/message_parts.go:382`，`:398-399` 才由 `ParseMemoryCitationPart` 赋 `msg.MemoryCitation`）因此永远给不出 `MemoryCitation` → `citationsOfMessage`（`pkg/memory/recall.go:1320`）零 seed → `Counts.Cited = 0`。
   - 重复读同环：`:35` 的 `store.ListAllMessages(ctx, node.id, 0)` 是整段会话全列读，而 `collectSession`（`pkg/memory/recall.go:676`）随后又 `c.store.ListRecallMessages(ctx, node.id)` 读同一批消息 → 同一次 Collect 对同一 session 两遍读。
2. **缺陷 2（无 CAS 覆盖）**
   - `pkg/memory/citation_backfill.go:44-58`：从**扫描时**的 `row.PartsJSON`（`:35` 一次读回，缓存在 `rows` 里）解析、拼 part，`:56` `store.UpdateMessageParts(ctx, store.DB(), row.RowID, partsJSON)`。
   - `pkg/state/session_store.go:3487` `func (s *SessionStore) UpdateMessageParts` 执行的 `updateMessagePartsSQL`（`:293-299`）是 `UPDATE fb_messages SET parts=? WHERE id=? AND EXISTS (SELECT 1 FROM fb_sessions s WHERE s.id=fb_messages.session_id AND s.agent_id=?)`——对 `parts` 旧值**没有任何条件**，是盲写。
   - 并发写者真实存在：`pkg/state/session_store.go:3794` 的转录修复在事务里 `s.UpdateMessageParts(ctx, tx, batch.row.ID, stripped)`，`stripped` 来自 `pkg/state/message_parts.go:646` `StripUnansweredToolCalls`（把悬空 tool call 从 parts 里剥掉）。回填写回扫描时的旧 parts + 新 part，就把这次剥离整段盖回去（悬空 tool call 复活，provider 侧报 `Invalid assistant message`）。
   - 窗口有多大：从 `:35` 的全会话读开始，一直到 `:56` 的 UPDATE 为止（中间还有整段解析与拼装），并发提交落在这段里就丢。
3. **缺陷 3（只读失败降级）**
   - `citation_backfill.go:36-38` `if err != nil { return err }`、`:53-55`、`:56-58` 三处把读/拼装/写的错误直接返回；
   - `pkg/memory/recall.go:488-490`：
     ```
     if err := backfillMissingCitationParts(ctx, c.store, tree); err != nil {
     	return nil, err
     }
     ```
     于是只读库、锁住、权限被撤这类「写不进去」的场景让**整个只读查询** `Collect` 返回错误，`/memories` 面板与 footer 的 cited 一起挂掉。而回填本身是纯修补：修不上时如实返回「未引用」才是正确答案。

**复现（探针测试即在基线树实跑，全绿补丁后仍逐字可重放）**：把本计划 Step 1 的 `pkg/memory/citation_backfill_test.go` 放进**未打补丁**的基线树运行：

```bash
go test -tags fts5 ./pkg/memory -run '^TestCitationBackfillRepairsSessionsOutsideTheFirstTree$|^TestCitationBackfillKeepsAConcurrentPartsUpdate$|^TestCitationBackfillFailureLeavesRecallStanding$' -count=1 -v
```

实测（基线树）输出原文：

```
=== RUN   TestCitationBackfillRepairsSessionsOutsideTheFirstTree
    citation_backfill_test.go:72: second session never repaired: counts={Recalled:1 Cited:0 CitedPercent:0} cited=[] parts=0
--- FAIL: TestCitationBackfillRepairsSessionsOutsideTheFirstTree (0.01s)
=== RUN   TestCitationBackfillKeepsAConcurrentPartsUpdate
    citation_backfill_test.go:126: the repair overwrote the concurrent update to row 2:
         got [{"text":"calling","type":"text"},{"tool_calls":[{"id":"call-cite-second","type":"function","function":{"name":"report_memory_citations","arguments":"{\"entries\":[{\"path\":\"memory_summary.md\",\"line_start\":1,\"line_end\":2,\"note\":\"second\"}]}"}}],"type":"tool_calls"},{"entries":[{"path":"memory_summary.md","line_start":1,"line_end":2,"note":"second"}],"rollout_ids":[],"type":"memory_citation"}]
        want [{"text":"calling","type":"text"}]
--- FAIL: TestCitationBackfillKeepsAConcurrentPartsUpdate (0.01s)
=== RUN   TestCitationBackfillFailureLeavesRecallStanding
    citation_backfill_test.go:150: a repair that cannot write must not fail the read: attempt to write a readonly database
--- FAIL: TestCitationBackfillFailureLeavesRecallStanding (0.00s)
FAIL
```

三条失败分别对上三环：①第二个会话 `parts=0`（闸门关死）；②并发写者（模拟 `session_store.go:3794` 的剥离）写的 `[{"text":"calling","type":"text"}]` 被回填的盲写盖成「旧 parts + memory_citation」；③只读库错误从 `Collect` 冒出来。

排查过的替代解释（都不成立）：
- *「第二会话由 t.Cleanup 之外的 fixture 共享 store 才失败」*：`newRecallFixture` 每个测试一套 `t.TempDir()` 里的 state 库 + 独立 store 指针，闸门 map 以 store 指针为 key，测试之间不串；探针里第二会话是在**同一个 store** 上新建的根会话，走的是真实路径。
- *「并发覆盖只是测试触发器自己写坏了」*：触发器只在回填写 row1 时触发一次，把 row2 的 `parts` 设成 `state.StripUnansweredToolCalls` 的真实产物（与 `pkg/state/session_store.go:3794` 同一函数、同一语义），断言要比的是「row2 最后是否还等于这份字节」；修后为真、修前为假。
- *「只读失败来自 `HasSession`/`ListRecallMessages`」*：探针的触发器只拦 `UPDATE`，`Collect` 的读全部成功；错误文本 `attempt to write a readonly database` 正是 `UpdateMessageParts` 抛出的那一条，且基线里它从 `recall.go:489` 原样返回。
- *「`ListMessagesBefore` 能不能当 CAS」*：不能，它是读；CAS 需要新 SQL（见 `## Owner decisions` 第 3 条），本计划只把它当「一行重读」。

同族入口核查（是否还有同样的错误假设）：
- `grep -n 'backfillMissingCitationParts\|citationBackfillGates' -r pkg --include=*.go` 只命中 `pkg/memory/citation_backfill.go` 与 `pkg/memory/recall.go:488` 一处调用 → 闸门只有一个入口，改这一处即可，别的包（`pkg/gateway/api_extra_sessions.go`、`pkg/tui/chat_slash.go`）只调 `Collect`；`pkg/run/citation_reminder.go` 只复用 memory 常量，不调 `Collect`（CR632-03）。
- `grep -n 'UpdateMessageParts(' -r pkg --include=*.go | grep -v _test` 只有 `pkg/memory/citation_backfill.go:56` 与 `pkg/state/session_store.go` 内部两处（`:3487` 定义、`:3794` 转录修复）→ 「盲写旧字节」的模式在本计划之外不存在第二处。
- `grep -n 'sync.Map' -r pkg/memory --include=*.go` 只命中本文件 → 没有第二个「每 store 一次」的闸门需要一起改。

## Current state

目标文件角色：`pkg/memory/citation_backfill.go` = 历史行 `memory_citation` part 的回填（闸门 + 写回 + part 拼装）；`pkg/memory/recall.go` = recall 收集器（`Collect` 调用回填、`collectSession` 读消息）；`pkg/memory/citation_backfill_test.go` = **尚不存在**，本计划新建。以下为基线树实读逐字摘录（行号仅作参考）。

`pkg/memory/citation_backfill.go`（全文 87 行）——导入与闸门、回填主体：

```go
import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// Rows a partial writer stored before mergeCitationToolCalls ran missed their
// memory_citation part because the row reconciler predated that merge. Recall
// and the footer's memories M/N both count cited from that part, so historical
// rows are repaired once per store here. The repair is also idempotent in the
// database (a row that already carries the part is skipped), so another process
// sharing the same database writes nothing either.
var citationBackfillGates sync.Map // *state.SessionStore -> *citationBackfillGate

type citationBackfillGate struct {
	mu   sync.Mutex
	done bool
}

func backfillMissingCitationParts(ctx context.Context, store *state.SessionStore, tree []sessionNode) error {
	actual, _ := citationBackfillGates.LoadOrStore(store, &citationBackfillGate{})
	gate := actual.(*citationBackfillGate)
	gate.mu.Lock()
	defer gate.mu.Unlock()
	if gate.done {
		return nil
	}
	for _, node := range tree {
		rows, err := store.ListAllMessages(ctx, node.id, 0)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.Role != llm.RoleAssistant || !strings.Contains(row.PartsJSON, MemoryCitationToolName) ||
				strings.Contains(row.PartsJSON, `"`+state.PartTypeMemoryCitation+`"`) {
				continue
			}
			parsed, ok := state.ParseMessage(row.Role, row.Content, row.PartsJSON)
			if !ok || parsed.MemoryCitation != nil {
				continue
			}
			citation := CitationFromToolCalls(parsed.ToolCalls)
			if citation == nil {
				continue
			}
			partsJSON, err := appendMemoryCitationPart(row.PartsJSON, citation)
			if err != nil {
				return err
			}
			if err := store.UpdateMessageParts(ctx, store.DB(), row.RowID, partsJSON); err != nil {
				return err
			}
		}
	}
	gate.done = true
	return nil
}
```

同文件尾部（**保持不变**，只是被下面的 EDIT 块保留原样）：

```go
// appendMemoryCitationPart appends one memory_citation part to the stored parts
// array without reserializing the other parts, leaving tool calls, carry parts
// and display metadata byte-identical.
func appendMemoryCitationPart(partsJSON string, citation *llm.MemoryCitation) (string, error) {
```

`pkg/memory/recall.go` 里的调用点（`Collect` 内，`:486-490`）：

```go
	tree, err := c.sessionTree(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if err := backfillMissingCitationParts(ctx, c.store, tree); err != nil {
		return nil, err
	}
```

`pkg/memory/recall.go` 的 `collectSession` 窄读（`:671-680`，**不改**，但它是本计划读次数权衡的一端）：

```go
func (c *RecallCollector) collectSession(ctx context.Context, node sessionNode, projectKey string, cwds map[string]*sessionDir) ([]recalledSeed, []citationSeed, error) {
	records, err := c.collectManifests(ctx, node, projectKey)
	if err != nil {
		return nil, nil, err
	}
	rows, err := c.store.ListRecallMessages(ctx, node.id)
	if err != nil {
		return nil, nil, err
	}
```

`pkg/memory/recall_test.go`（**Out of scope，不可改**）的源码护栏——它钉死了 `recall.go` 里三处计数，这是第 2 条 Owner decision 的直接依据：

```go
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
```

既有回填回归测试（`pkg/memory/recall_test.go:1001` `func TestRecallBackfillsMissingCitationPartRows`，本计划必须让它继续绿）：它在一个会话里造一条「有 `report_memory_citations` 调用、无 `memory_citation` part」的 assistant 行，`Collect` 后断言 `Counts.Recalled == 1 && Counts.Cited == 1`、库里恰 1 个 `memory_citation` part，且第二次 `Collect` 幂等。

本计划新测试用到的 helper（都在 `pkg/memory/recall_test.go` 实读，签名如下，可直接调用）：

```go
func newRecallFixture(t *testing.T) (context.Context, *state.SessionStore, *RecallCollector, string)
func appendStoredMessage(t *testing.T, store *state.SessionStore, session string, msg llm.Message)
func freezeManifest(t *testing.T, store *state.SessionStore, session, variant, instruction string, manifest *InstructionManifest)
func manifestWithLines(start, end int) *InstructionManifest
```

要点：`newRecallFixture` 建的是一个 `t.TempDir()` 里的真实 state 库 + `state.NewSessionStore(db, "main")` + 已 `EnsureAt(ctx, "s-main", "Main", state.SessionBirth{Cwd: cwd})` 的主会话，并返回该会话 `cwd` 派生的 `projectKey`；`appendStoredMessage` 走 `state.MessagePartsJSON(msg, msg.TextContent())` + `store.AppendStructuredMessageForRun(...)` 真实落库（因此 `msg.MemoryCitation == nil` 的行**不会**带 `memory_citation` part，正是我们要的「历史残缺行」）；`freezeManifest` 走 `store.FreezeSessionPromptStateWithManifest(...)` 冻结 `MemoryInstructionStateKey + "|" + variant` 与其 manifest 行，把 `memory_summary.md` 的注入行写进 recalled 集（variant 用 `<tag>|` + `projectKey`，照既有测试写法）。

本计划依赖的 `pkg/state` 既有 API（只读调用，**不改**）：

```go
func (s *SessionStore) ListAllMessages(ctx context.Context, sessionID string, limit int) ([]Message, error)
func (s *SessionStore) ListRecallMessages(ctx context.Context, sessionID string) ([]RecallMessage, error)
func (s *SessionStore) ListMessagesBefore(ctx context.Context, sessionID string, beforeRowID int64, limit int) ([]Message, bool, error)
func (s *SessionStore) UpdateMessageParts(ctx context.Context, q dbtx, rowID int64, partsJSON string) error
func (s *SessionStore) DB() *sql.DB
func StripUnansweredToolCalls(partsJSON string, answered map[string]struct{}) (string, bool)
```

要点（都在 `pkg/state` 实读）：`state.Message` 有 `RowID/Role/Content/PartsJSON`；`state.RecallMessage` 只有 `Role/Content/PartsJSON/CreatedAt`（**无 RowID**）；`ListMessagesBefore(ctx, sessionID, beforeRowID, limit)` 返回「id 严格小于 `beforeRowID` 的可见行、按时间正序、最多 limit 条」——传 `rowID+1, 1` 恰好取到那一行本身（行被隐藏或删除时返回空片）；三个读方法都先过 `requireOwned`（别的 agent 的 session 会返回 `ErrSessionNotOwned`）；`UpdateMessageParts` 对 `parts` **无**旧值条件、并以 `s.AgentID()` 收窄到本 agent 的行。

项目约定：Go 侧 `gofmt` 干净是硬要求；注释与日志用英文（沿用文件风格）；Conventional Commits + `git commit -s`（DCO）+ footer `Executed-by: <UI footer 模型显示名>@<effort>`（须过 `scripts/check-commit-message.sh`）；日志文案不用中点 `·`、不暴露内部字段/JSON；新增测试文件名最多 2 个下划线（`citation_backfill_test.go` 合规）；任何 SQL 字面量改动都必须再生 `pkg/architecture/testdata/sqlite_sql_snapshot.json`（本计划**不改 SQL**，所以不涉及）。

## Commands you will need

设 `WT` 为派发方给你的 worktree 根（如 `.worktrees/632-citation-backfill-gate-and-cas`），`MAIN_CHECKOUT` 为主检出路径（派发方告知；命令里**不要**写死 `/Users/...`）。

```bash
# worktree 准备（只在缺件时做一次）：Go 侧 go:embed 要 pkg/gateway/dist，third_party 是软链
cd "$WT"
cp -R "$MAIN_CHECKOUT/pkg/gateway/dist/." pkg/gateway/dist/    # 覆盖 .gitkeep，补齐真实构建产物（缺它 ./pkg/architecture 的 TestWebBuildLoadsNoExternalAsset 会红）
for n in libtokenizers pdfium; do [ -e "third_party/$n" ] || ln -sfn "$MAIN_CHECKOUT/third_party/$n" "third_party/$n"; done
```

```bash
# Go 测试的公共环境前缀。TREE / PKG_CONFIG_PATH 是 shell 状态：
# 每开一个新 shell 都要先跑一遍这三行，下面的命令与表格里的命令都依赖它们。
export TREE="$WT"
export PKG_CONFIG_PATH="$TREE/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
mkdir -p "$TREE/.home" "$TREE/.gotmp"
go_env() { FOREBRAIN_HOME="$TREE/.home" GOTMPDIR="$TREE/.gotmp" CGO_ENABLED=1 "$@"; }
```

| Purpose | Command | Expected on success |
|---|---|---|
| 基线漂移检查 | `git status --porcelain -- pkg/memory/citation_backfill.go pkg/memory/citation_backfill_test.go pkg/memory/recall.go` | 只列出本计划自己改的文件（或空） |
| 锚点存在性 | 见下方锚点 grep 代码块 | 每项计数与 Step 0 给的期望值一致 |
| 红态（Step 1 之后） | 用下方『焦点正则（Step 1 红态用）』那一行的正则，按下面「在树根跑测试」模板执行 | `exit=1`、`--- PASS:` = `0`、`--- FAIL:` = `3`、`no tests to run` = `0`，输出含 Step 1 列出的三条断言原文 |
| 绿态（Step 2 之后，Done criteria 用） | 同一条焦点正则 | `exit=0`、`--- PASS:` = `3`、`--- FAIL:` = `0`、`no tests to run` = `0` |
| 既有回填/窄读护栏 | 用下方『既有护栏正则（回归用）』那一行的正则 | `exit=0`、`--- PASS:` = `2`、`--- FAIL:` = `0`、`no tests to run` = `0` |
| 整包回归 | `go_env go test -tags fts5 ./pkg/memory -count=1` | `ok  github.com/forebrain-harness/forebrain-harness/pkg/memory` |
| 架构门禁（含 SQL 快照与文件名门禁） | `go_env go test -tags fts5 ./pkg/architecture -count=1` | `ok`（本计划不改 SQL，`TestSQLiteStatementsUnchanged` 必须仍绿） |
| 引用提醒路径回归 | 用下方『citation reminder 正则（./pkg/run，回归用）』那一行的正则（包为 `./pkg/run`） | `exit=0`、`--- PASS:` = `8`、`--- FAIL:` = `0`、`no tests to run` = `0` |
| 格式化 | `gofmt -l pkg/memory/citation_backfill.go pkg/memory/citation_backfill_test.go pkg/memory/recall.go` | 无输出 |
| 静态检查 | `go_env go vet -tags fts5 ./pkg/memory` | 无输出，exit 0 |

`-run` 正则统一放这里（**不要**在表格里写带竖线的正则，GFM 表格会吞掉它）：

```
# 焦点正则（Step 1 红态用 / Step 2 绿态用 / Done criteria 用）
'^TestCitationBackfillRepairsSessionsOutsideTheFirstTree$|^TestCitationBackfillKeepsAConcurrentPartsUpdate$|^TestCitationBackfillFailureLeavesRecallStanding$'
# 既有护栏正则（回归用）
'^TestRecallBackfillsMissingCitationPartRows$|^TestMemoryRecallCollectorReadsNarrowRows$'
# citation reminder 正则（./pkg/run，回归用）
'^TestMemoryCitationReminderAppendedAtTheAnswerRequest$|^TestMemoryCitationReminderStaysSilentWhenTheTurnAlreadyCited$|^TestMemoryCitationReminderStaysSilentOnANonMemoryTurn$|^TestMemoryCitationReminderFiresOncePerTurn$|^TestMemoryCitationReminderSkipsWhenTheToolIsNotOffered$|^TestMemoryCitationReminderIgnoresPreviousTurns$|^TestMemoryCitationReminderIdentityWhenMemoryIsOff$|^TestMemoryCitationReminderNoSessionNoReminder$'
```

在隔离树/worktree 里跑测试的模板（`cd "$TREE"` 并已设上面环境前缀）：

```bash
go_env go test -tags fts5 ./pkg/memory -run '<上面的正则>' -count=1 -v > /tmp/f632.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/f632.log; grep -c '^--- FAIL:' /tmp/f632.log; grep -c 'no tests to run' /tmp/f632.log
```

锚点 grep 代码块（Step 0 用）：

```bash
cd "$TREE"
grep -c 'func backfillMissingCitationParts(' pkg/memory/citation_backfill.go
grep -c 'func appendMemoryCitationPart(' pkg/memory/citation_backfill.go
grep -c 'citationBackfillGates' pkg/memory/citation_backfill.go
grep -c 'gate.done' pkg/memory/citation_backfill.go
grep -c 'func (c \*RecallCollector) Collect(' pkg/memory/recall.go
grep -c 'backfillMissingCitationParts' pkg/memory/recall.go
grep -c 'c.store.ListAllMessages(' pkg/memory/recall.go
grep -c 'c.store.ListRecallMessages(' pkg/memory/recall.go
grep -c 'state.ParseMessage(' pkg/memory/recall.go
grep -c 'func TestRecallBackfillsMissingCitationPartRows' pkg/memory/recall_test.go
grep -c 'func TestMemoryRecallCollectorReadsNarrowRows' pkg/memory/recall_test.go
grep -c 'func (s \*SessionStore) ListAllMessages(' pkg/state/session_store.go
grep -c 'func (s \*SessionStore) ListMessagesBefore(' pkg/state/session_store.go
grep -c 'func (s \*SessionStore) UpdateMessageParts(' pkg/state/session_store.go
grep -c 'func StripUnansweredToolCalls(' pkg/state/message_parts.go
grep -rn 'repairCitationRow\|needsCitationPart\|currentMessageRow' pkg/memory/citation_backfill.go | wc -l
ls pkg/memory/citation_backfill_test.go
```

（本计划不改 `pkg/gateway`，所以 `pkg/gateway/dist` 只在 `./pkg/architecture` 的 `TestWebBuildLoadsNoExternalAsset` 需要时补；命令里禁止写死 `/Users/...`；禁止 `git stash` / `git checkout --` / `git worktree`。）

## Scope

**In scope**（只许修改这些文件，3 个，不得增删）：

- `pkg/memory/citation_backfill.go`
- `pkg/memory/citation_backfill_test.go`（**新建**）
- `pkg/memory/recall.go`（只改 `Collect` 里那一处回填调用）

**Out of scope**（不要碰）：

- `plans/README.md` 与本计划文件 `plans/632-citation-backfill-gate-and-cas.md`（由 reviewer 维护）。
- `pkg/memory/recall_test.go`（内含 `TestRecallBackfillsMissingCitationPartRows` 与源码护栏 `TestMemoryRecallCollectorReadsNarrowRows`；本计划必须让它们原样变绿，**不可改**）。
- 任何 `pkg/state` 文件（含 `session_store.go` 的 `updateMessagePartsSQL`/`ListRecallMessages`、`message_parts.go`）与 `pkg/state/dbx`、任何 SQL 字面量、schema、迁移、`pkg/architecture/testdata/sqlite_sql_snapshot.json`。需要新增条件 UPDATE 或给 `RecallMessage` 加 `id` 列才算成立的方案，一律不上，按 `STOP 3` 上报。
- `pkg/memory/citations.go`（`CitationFromToolCalls`/`MemoryCitationToolName` 只被复用，不改）、`pkg/memory/recall.go` 里除那一处调用之外的任何函数（`collectSession`、`sessionTree`、`citationsOfMessage`、`citationWindow`、`countsOf`、`excerptOf` 都不动）。
- `pkg/memory/pipeline.go`、`pkg/memory/instruction.go`、`pkg/memory/ftsindex.go`、`pkg/memory/backend.go`、`pkg/memory/truncate.go`（630 的产物，不动）。
- `pkg/run`、`pkg/tool`、`pkg/gateway`、`pkg/tui`、`pkg/cardview`、`frontend`、`editors/vscode`（只跑回归，不改代码）。
- 兄弟计划的文件：`pkg/memory/ftsindex.go` 与搜索索引相关文件（计划 633）；本计划不碰它们。

## Git workflow

- 在派发方提供的 worktree（形如 `.worktrees/632-citation-backfill-gate-and-cas`）内工作，**不要自己创建 worktree**。
- 按逻辑单元提交，Conventional Commits：先 `test(memory): pin citation backfill gate, overwrite and read-only failure`（Step 1 的红态测试可单独提交，也可与修复合并提交，由你按 worktree 状态决定），再 `fix(memory): repair citation parts per session, re-read before writing, degrade on failure`。
- 提交一律 `git commit -s`（DCO），并带 footer `Executed-by: qkey/deepseek-flash@max`（必须能过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。
- **永不 push、永不 merge 到用户分支**；不要 `git stash`、不要 `git checkout --` 别人的改动。若派发简报要求留工作区不提交，按简报执行。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

在 worktree 根跑上面「锚点 grep 代码块」，并逐条对照下面期望值（都在基线树 `/private/tmp/memory-plans-gen/base/for-632` 实跑核对过）：

- `git status --porcelain -- pkg/memory/citation_backfill.go pkg/memory/citation_backfill_test.go pkg/memory/recall.go`：空（或只有本计划自己的改动）。
- `func backfillMissingCitationParts(` = `1`；`func appendMemoryCitationPart(` = `1`；`citationBackfillGates` = `2`；`gate.done` = `2`。
- `func (c *RecallCollector) Collect(` = `1`；`backfillMissingCitationParts`（`recall.go`）= `1`。
- `c.store.ListAllMessages(` = `0`；`c.store.ListRecallMessages(` = `1`；`state.ParseMessage(` = `1`（这三条就是护栏测试钉的计数，改完必须仍成立）。
- `func TestRecallBackfillsMissingCitationPartRows` = `1`；`func TestMemoryRecallCollectorReadsNarrowRows` = `1`。
- `pkg/state`：`func (s *SessionStore) ListAllMessages(` = `1`；`func (s *SessionStore) ListMessagesBefore(` = `1`；`func (s *SessionStore) UpdateMessageParts(` = `1`；`func StripUnansweredToolCalls(` = `1`。
- `repairCitationRow|needsCitationPart|currentMessageRow` 在 `pkg/memory/citation_backfill.go` = `0`（新符号尚未存在）。
- `ls pkg/memory/citation_backfill_test.go` → `No such file or directory`。
- 然后逐段对照 `## Current state` 的摘录（`citation_backfill.go` 的导入+闸门+`backfillMissingCitationParts`、`recall.go` 的 `tree, err := c.sessionTree(...)` 到 `backfillMissingCitationParts(...)` 三行、`collectSession` 窄读段、`TestMemoryRecallCollectorReadsNarrowRows` 正文）。**内容**不符 → `STOP 1`。
- 顺手跑一次既有护栏作为基线：既有护栏正则 → `--- PASS:` = `2`、`--- FAIL:` = `0`、`no tests to run` = `0`（基线树实跑：`TestRecallBackfillsMissingCitationPartRows` 与 `TestMemoryRecallCollectorReadsNarrowRows` 各 1 条 PASS，`ok …/pkg/memory 0.318s`）。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

三个测试都只用**现有** API（`collector.Collect`、`store.ListAllMessages`、`store.UpdateMessageParts`、`store.DB().ExecContext`、`state.StripUnansweredToolCalls`、`state.MessagePartsJSON`），所以在未打补丁的代码上是「编译通过 + 断言失败」，不是 build failed。新建唯一文件 `pkg/memory/citation_backfill_test.go`：

<!-- NEW FILE pkg/memory/citation_backfill_test.go -->
```go
package memory

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	state "github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// partialCitationMessage is the row a writer predating the citation merge
// stored: the report_memory_citations call sits in the parts, its
// memory_citation part does not.
func partialCitationMessage(t *testing.T, note string) llm.Message {
	t.Helper()
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("calling")})
	msg.ToolCalls = []llm.ToolCall{{
		ID:   "call-cite-" + note,
		Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{
			Name:      MemoryCitationToolName,
			Arguments: `{"entries":[{"path":"memory_summary.md","line_start":1,"line_end":2,"note":"` + note + `"}]}`,
		},
	}}
	return msg
}

func citationPartCount(t *testing.T, ctx context.Context, store *state.SessionStore, sessionID string) int {
	t.Helper()
	rows, err := store.ListAllMessages(ctx, sessionID, 0)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, row := range rows {
		total += strings.Count(row.PartsJSON, `"`+state.PartTypeMemoryCitation+`"`)
	}
	return total
}

func TestCitationBackfillRepairsSessionsOutsideTheFirstTree(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	cwd, _, _, err := store.SessionWorkingDir(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.EnsureAt(ctx, "s-other", "Other", state.SessionBirth{Cwd: cwd}); err != nil {
		t.Fatal(err)
	}
	freezeManifest(t, collector.store, "s-main", "cb0|"+projectKey, "i", manifestWithLines(1, 4))
	freezeManifest(t, collector.store, "s-other", "cb1|"+projectKey, "i", manifestWithLines(1, 4))
	appendStoredMessage(t, store, "s-main", partialCitationMessage(t, "first"))
	appendStoredMessage(t, store, "s-other", partialCitationMessage(t, "second"))

	first, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if first.Counts.Cited != 1 {
		t.Fatalf("first session not repaired: %+v", first.Counts)
	}

	// A second tree in the same store is its own session: it must be repaired
	// on the Collect that walks it, not left behind by the first tree's scan.
	second, err := collector.Collect(ctx, "s-other")
	if err != nil {
		t.Fatal(err)
	}
	if second.Counts.Cited != 1 || len(second.Cited) != 1 {
		t.Fatalf("second session never repaired: counts=%+v cited=%+v parts=%d", second.Counts, second.Cited, citationPartCount(t, ctx, store, "s-other"))
	}
	if got := citationPartCount(t, ctx, store, "s-other"); got != 1 {
		t.Fatalf("second session memory_citation parts = %d, want 1", got)
	}
	again, err := collector.Collect(ctx, "s-other")
	if err != nil {
		t.Fatal(err)
	}
	if again.Counts.Cited != 1 || citationPartCount(t, ctx, store, "s-other") != 1 {
		t.Fatalf("second session repair not idempotent: counts=%+v parts=%d", again.Counts, citationPartCount(t, ctx, store, "s-other"))
	}
}

func TestCitationBackfillKeepsAConcurrentPartsUpdate(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	freezeManifest(t, collector.store, "s-main", "cc0|"+projectKey, "i", manifestWithLines(1, 4))
	appendStoredMessage(t, store, "s-main", partialCitationMessage(t, "first"))
	appendStoredMessage(t, store, "s-main", partialCitationMessage(t, "second"))

	rows, err := store.ListAllMessages(ctx, "s-main", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("fixture: %d rows, want 2", len(rows))
	}
	first, second := rows[0], rows[1]
	stripped, strippedCalls := state.StripUnansweredToolCalls(second.PartsJSON, map[string]struct{}{})
	if !strippedCalls {
		t.Fatal("fixture: the second row should carry a strippable tool call")
	}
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

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	after, err := store.ListAllMessages(ctx, "s-main", 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := after[1].PartsJSON; got != stripped {
		t.Fatalf("the repair overwrote the concurrent update to row %d:\n got %s\nwant %s", second.RowID, got, stripped)
	}
	if !strings.Contains(after[0].PartsJSON, `"`+state.PartTypeMemoryCitation+`"`) {
		t.Fatalf("the repaired row carries no memory_citation part: %s", after[0].PartsJSON)
	}
	if recall.Counts.Cited != 1 {
		t.Fatalf("cited = %d, want the one row the repair kept: %+v", recall.Counts.Cited, recall.Cited)
	}
}

func TestCitationBackfillFailureLeavesRecallStanding(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	freezeManifest(t, collector.store, "s-main", "cd0|"+projectKey, "i", manifestWithLines(1, 4))
	appendStoredMessage(t, store, "s-main", partialCitationMessage(t, "first"))

	// Every write to the table is refused while reads still work, which is
	// what a read-only database, a lock or a revoked permission leaves.
	if _, err := store.DB().ExecContext(ctx, `CREATE TRIGGER citation_backfill_read_only BEFORE UPDATE ON fb_messages
BEGIN SELECT RAISE(ABORT, 'attempt to write a readonly database'); END`); err != nil {
		t.Fatal(err)
	}

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatalf("a repair that cannot write must not fail the read: %v", err)
	}
	if recall.Counts.Recalled != 1 || recall.Counts.Cited != 0 || len(recall.Cited) != 0 {
		t.Fatalf("counts must stay honest without the repair: %+v cited=%+v", recall.Counts, recall.Cited)
	}
}
```

**本步结束后累计补丁块数 = 1（K_red = 1）**：`python3 /tmp/memory-plans-gen/replay.py --plan <本计划> --tree <你的副本树> --upto-block 1` 必须能回放，回放后跑焦点正则即红。

**Verify**（先跑焦点正则，预期红）：

```bash
cd "$TREE" && go_env go test -tags fts5 ./pkg/memory -run '<焦点正则（Step 1 红态用）>' -count=1 -v > /tmp/f632-red.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/f632-red.log; grep -c '^--- FAIL:' /tmp/f632-red.log; grep -c 'no tests to run' /tmp/f632-red.log
```

Expected on success（此行是「红态正确」的判据）：`exit=1`、`--- PASS:` = `0`、`--- FAIL:` = `3`、`no tests to run` = `0`，且日志含这三条断言原文（基线树实跑逐字）：

- `citation_backfill_test.go:72: second session never repaired: counts={Recalled:1 Cited:0 CitedPercent:0} cited=[] parts=0`
- `citation_backfill_test.go:126: the repair overwrote the concurrent update to row 2:`
- `citation_backfill_test.go:150: a repair that cannot write must not fail the read: attempt to write a readonly database`

出现 `build failed` / `undefined:` / `panic` / `no tests to run`，或失败测试名不是 `TestCitationBackfillRepairsSessionsOutsideTheFirstTree`、`TestCitationBackfillKeepsAConcurrentPartsUpdate`、`TestCitationBackfillFailureLeavesRecallStanding` → `STOP 5`。

### Step 2: 落地产线修复（citation_backfill.go 重写回填 + recall.go 调用点降级）

两块**按顺序**在同一 Step 内应用：块 2 换掉 `citation_backfill.go` 的导入+闸门+回填主体（`backfillMissingCitationParts` 由返回 error 改成无返回值），块 3 同步改 `recall.go` 的调用点；两块都落地后包才重新可编译（中间态 `recall.go` 还在用返回 error 的旧签名，属预期，不要把两块拆到两个 Step 里各跑一次 Verify）。**本步结束后累计补丁块数 = 3（K_total = 3）**。

块 2（`pkg/memory/citation_backfill.go`，"Find" 段 = 导入块 + 旧闸门 + 旧回填主体，一次性替换；文件尾部的 `appendMemoryCitationPart` 原样保留）：

<!-- EDIT pkg/memory/citation_backfill.go -->
Find:
```go
import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// Rows a partial writer stored before mergeCitationToolCalls ran missed their
// memory_citation part because the row reconciler predated that merge. Recall
// and the footer's memories M/N both count cited from that part, so historical
// rows are repaired once per store here. The repair is also idempotent in the
// database (a row that already carries the part is skipped), so another process
// sharing the same database writes nothing either.
var citationBackfillGates sync.Map // *state.SessionStore -> *citationBackfillGate

type citationBackfillGate struct {
	mu   sync.Mutex
	done bool
}

func backfillMissingCitationParts(ctx context.Context, store *state.SessionStore, tree []sessionNode) error {
	actual, _ := citationBackfillGates.LoadOrStore(store, &citationBackfillGate{})
	gate := actual.(*citationBackfillGate)
	gate.mu.Lock()
	defer gate.mu.Unlock()
	if gate.done {
		return nil
	}
	for _, node := range tree {
		rows, err := store.ListAllMessages(ctx, node.id, 0)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.Role != llm.RoleAssistant || !strings.Contains(row.PartsJSON, MemoryCitationToolName) ||
				strings.Contains(row.PartsJSON, `"`+state.PartTypeMemoryCitation+`"`) {
				continue
			}
			parsed, ok := state.ParseMessage(row.Role, row.Content, row.PartsJSON)
			if !ok || parsed.MemoryCitation != nil {
				continue
			}
			citation := CitationFromToolCalls(parsed.ToolCalls)
			if citation == nil {
				continue
			}
			partsJSON, err := appendMemoryCitationPart(row.PartsJSON, citation)
			if err != nil {
				return err
			}
			if err := store.UpdateMessageParts(ctx, store.DB(), row.RowID, partsJSON); err != nil {
				return err
			}
		}
	}
	gate.done = true
	return nil
}
```
Replace:
```go
import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// Rows a partial writer stored before mergeCitationToolCalls ran missed their
// memory_citation part because the row reconciler predated that merge. Recall
// and the footer's memories M/N both count cited from that part, so historical
// rows are repaired here, once per session per process: a session is scanned
// the first time a Collect walks a tree that contains it, and one a tree left
// out is still repaired by the Collect that does walk it. The repair is also
// idempotent in the database (a row that already carries the part, or no
// longer carries a citation call, is left alone), so another process sharing
// the same database writes nothing either.
var citationBackfillGates sync.Map // *state.SessionStore -> *citationBackfillGate

// citationBackfillGate records the sessions this process already scanned in
// one store. The gate is per session, never per store: one bool for the whole
// store closed the repair for every session the first Collect's tree did not
// contain, and those sessions reported no citation for the life of the
// process.
type citationBackfillGate struct {
	mu      sync.Mutex
	scanned map[string]bool
}

// backfillMissingCitationParts repairs the rows of every session in tree this
// process has not scanned yet. It is best effort and reports nothing: a store
// that cannot be written (a read-only database, a lock, a permission) must not
// fail the read the caller asked for. A failure is logged and left behind, and
// the numbers the caller gets stay honest — a row nothing repaired still
// carries no citation part, so both surfaces keep counting it as uncited.
func backfillMissingCitationParts(ctx context.Context, store *state.SessionStore, tree []sessionNode) {
	gate := citationBackfillGateFor(store)
	for _, node := range tree {
		if !gate.claim(node.id) {
			continue
		}
		if err := repairSessionCitationParts(ctx, store, node.id); err != nil {
			slog.Warn("memory citation backfill skipped", "session", node.id, "error", err)
		}
	}
}

// citationBackfillGateFor returns the store's gate, creating it on first use.
func citationBackfillGateFor(store *state.SessionStore) *citationBackfillGate {
	actual, _ := citationBackfillGates.LoadOrStore(store, &citationBackfillGate{})
	return actual.(*citationBackfillGate)
}

// claim marks sessionID scanned, reporting whether this call is the one that
// claimed it. A session is claimed once per process whether or not its repair
// succeeded: a store that refused the write refuses it again, and retrying
// every Collect would put a transcript read back on the read path.
func (g *citationBackfillGate) claim(sessionID string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.scanned == nil {
		g.scanned = map[string]bool{}
	}
	if g.scanned[sessionID] {
		return false
	}
	g.scanned[sessionID] = true
	return true
}

// repairSessionCitationParts repairs one session's rows. The scan starts with
// the narrow projection the collector itself reads, so a session that carries
// no citation call at all — nearly every session — never pays a whole
// transcript read for the repair.
func repairSessionCitationParts(ctx context.Context, store *state.SessionStore, sessionID string) error {
	narrow, err := store.ListRecallMessages(ctx, sessionID)
	if err != nil {
		return err
	}
	candidate := false
	for _, row := range narrow {
		if needsCitationPart(row.Role, row.PartsJSON) {
			candidate = true
			break
		}
	}
	if !candidate {
		return nil
	}
	rows, err := store.ListAllMessages(ctx, sessionID, 0)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if !needsCitationPart(row.Role, row.PartsJSON) {
			continue
		}
		if err := repairCitationRow(ctx, store, sessionID, row.RowID); err != nil {
			return err
		}
	}
	return nil
}

// needsCitationPart reports whether a stored row is one the repair may write:
// an assistant row that carries the report_memory_citations call and whose
// parts hold no memory_citation part yet.
func needsCitationPart(role, partsJSON string) bool {
	return strings.TrimSpace(role) == llm.RoleAssistant &&
		strings.Contains(partsJSON, MemoryCitationToolName) &&
		!strings.Contains(partsJSON, `"`+state.PartTypeMemoryCitation+`"`)
}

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

// currentMessageRow reads one visible row by its id as the database holds it
// now: the newest visible row older than rowID+1 is the row itself, so the
// fresh read costs one row rather than a second transcript read. found is
// false once the row is gone or hidden.
func currentMessageRow(ctx context.Context, store *state.SessionStore, sessionID string, rowID int64) (state.Message, bool, error) {
	rows, _, err := store.ListMessagesBefore(ctx, sessionID, rowID+1, 1)
	if err != nil {
		return state.Message{}, false, err
	}
	for _, row := range rows {
		if row.RowID == rowID {
			return row, true, nil
		}
	}
	return state.Message{}, false, nil
}
```

块 3（`pkg/memory/recall.go`，`Collect` 里的回填调用改为最佳努力调用）：

<!-- EDIT pkg/memory/recall.go -->
Find:
```go
	if err := backfillMissingCitationParts(ctx, c.store, tree); err != nil {
		return nil, err
	}
```
Replace:
```go
	// Best effort: the stored rows are repaired when the store allows it, and a
	// store that refuses the write still owes the caller a read.
	backfillMissingCitationParts(ctx, c.store, tree)
```

**Verify**（绿态，逐条都要过）：

```bash
cd "$TREE" && go_env go test -tags fts5 ./pkg/memory -run '<焦点正则（Step 1 红态用）>' -count=1 -v > /tmp/f632.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/f632.log; grep -c '^--- FAIL:' /tmp/f632.log; grep -c 'no tests to run' /tmp/f632.log
```

Expected on success：`exit=0`、`--- PASS:` = `3`（`TestCitationBackfillRepairsSessionsOutsideTheFirstTree`、`TestCitationBackfillKeepsAConcurrentPartsUpdate`、`TestCitationBackfillFailureLeavesRecallStanding`）、`--- FAIL:` = `0`、`no tests to run` = `0`。

再把护栏与回归跑完（每条都要 `exit=0`，PASS 计数如上表）：

```bash
cd "$TREE"
go_env go test -tags fts5 ./pkg/memory -run '<既有护栏正则（回归用）>' -count=1 -v > /tmp/f632-guard.log 2>&1; echo "guard exit=$?"; grep -c '^--- PASS:' /tmp/f632-guard.log; grep -c '^--- FAIL:' /tmp/f632-guard.log
go_env go test -tags fts5 ./pkg/memory -count=1
go_env go test -tags fts5 ./pkg/architecture -count=1
go_env go test -tags fts5 ./pkg/run -run '<citation reminder 正则（./pkg/run，回归用）>' -count=1 -v > /tmp/f632-run.log 2>&1; echo "run exit=$?"; grep -c '^--- PASS:' /tmp/f632-run.log; grep -c '^--- FAIL:' /tmp/f632-run.log
gofmt -l pkg/memory/citation_backfill.go pkg/memory/citation_backfill_test.go pkg/memory/recall.go
go_env go vet -tags fts5 ./pkg/memory
```

Expected on success：guard `--- PASS:` = `2` / `--- FAIL:` = `0`；`./pkg/memory` 输出 `ok`；`./pkg/architecture` 输出 `ok`；`./pkg/run` 那 8 条 `--- PASS:` = `8` / `--- FAIL:` = `0`；`gofmt -l` 无输出；`go vet` 无输出且 exit 0。任一条失败 → `STOP 6`（同一 Verify 修一次后仍失败即停），失败点落在非本计划改动的 peer 文件上 → `STOP 7`。

## Test plan

新增 3 个测试函数（全在新建的 `pkg/memory/citation_backfill_test.go`）：

1. `TestCitationBackfillRepairsSessionsOutsideTheFirstTree`（**缺陷 1：跨会话闸门**）
   - 布局：同一个 store 上两个根会话 `s-main` 与 `s-other`（`EnsureAt` 时给 `s-other` 同一个 `cwd`，因此同一 `projectKey`），各自冻结 `memory_summary.md:1-4` 的 manifest，各自追加一条「有 `report_memory_citations` 调用、没有 `memory_citation` part」的历史 assistant 行。
   - 断言：`Collect("s-main")` 后 `Counts.Cited == 1`；随后 `Collect("s-other")` 必须 `Counts.Cited == 1 && len(Cited) == 1`，库里 `s-other` 的 `memory_citation` part 恰 `1` 个；第三次 `Collect("s-other")` 仍 `Cited == 1` 且 part 仍 `1` 个（幂等、不重复追加）。
   - 覆盖：正常路径 + 缺陷回归（基线红在 `second session never repaired: … parts=0`）。不依赖 `Collect("s-main")` 的时序：`s-other` 不在第一棵树上，闸门是否按会话直接决定结果。
2. `TestCitationBackfillKeepsAConcurrentPartsUpdate`（**缺陷 2：无 CAS 覆盖**）
   - 布局：`s-main` 两条候选行（`first`、`second`）；用一条 SQLite `AFTER UPDATE` 触发器在**回填写第一行的那一瞬间**把第二行的 `parts` 换成 `state.StripUnansweredToolCalls(second.PartsJSON, {})` 的产物（与 `pkg/state/session_store.go:3794` 的转录修复同一函数、同一语义），模拟「并发写者在我扫描之后、写这一行之前提交了更新」。触发器只在 `NEW.id = 第一行` 时触发，不需要 sleep、不需要 goroutine，完全确定性。
   - 断言：`Collect` 之后第二行的 `parts` 逐字节等于并发写者写下的 `stripped`（未被覆盖）；第一行带上了 `memory_citation` part；`Counts.Cited == 1`（只有第一行被修好，没有凭空多出第二条）。
   - 覆盖：缺陷回归（基线红在 `the repair overwrote the concurrent update to row 2`）+ 「被并发改过的行不再满足候选条件就不写」这一分支 + 「其它行照常修复」。
3. `TestCitationBackfillFailureLeavesRecallStanding`（**缺陷 3：只读失败降级**）
   - 布局：`s-main` 一条候选行；建一条 `BEFORE UPDATE ON fb_messages` 的 `RAISE(ABORT, 'attempt to write a readonly database')` 触发器，让读全部成功、写全部失败（只读库/锁/权限被撤的等价物）。
   - 断言：`Collect` 必须**不返回错误**；`Counts.Recalled == 1`、`Counts.Cited == 0`、`len(Cited) == 0`（如实偏低，不伪造 cited，也不让任何 `Available` 变真）。
   - 覆盖：失败路径 + 「统计仍如实」。基线红在 `a repair that cannot write must not fail the read: attempt to write a readonly database`。

参照的现有测试模式：`TestRecallBackfillsMissingCitationPartRows`（`pkg/memory/recall_test.go:1001`，同一 fixture 与同一「残缺行 → `Collect` → 数 part」思路）、`TestMemoryRecallCitationSubagentAttributionAndRecitation`（`EnsureAt` + `SetParentSessionID` 造第二个会话）、`newRecallFixture`/`appendStoredMessage`/`freezeManifest`/`manifestWithLines`/`citationMessage`（签名见 `## Current state`）。

回归包与预期（作者已在基线与补丁树上实跑，见 `## 评审记录`）：

- `./pkg/memory` 全量：`ok`（作者补丁树实跑：`--- PASS:` 256 条、`--- FAIL:` 0 条、`ok …/pkg/memory 7.716s`）。
- `./pkg/architecture` 全量：`ok`（`2.659s`；`TestSQLiteStatementsUnchanged`、`TestFileNamesHaveAtMostTwoUnderscores`、fan-out 预算全绿——本计划不改 SQL、不改导入包)。
- `./pkg/run` 的 8 条 `TestMemoryCitationReminder*`：`--- PASS:` = `8`、`--- FAIL:` = `0`（`ok …/pkg/run 0.623s`）。**不跑 `./pkg/run` 全量**：该包全量对本环境已有若干与 sandbox/提醒相关的既有失败（与 630 记录的环境依赖同型），本计划没有改它的任何代码；若执行器选择跑全量，判据是「失败测试名集合与未打补丁基线树逐条一致」，不一致按 `STOP 7` 上报。

## Done criteria

- [ ] `git status --porcelain -- pkg/memory/citation_backfill.go pkg/memory/citation_backfill_test.go pkg/memory/recall.go` 只列出这 3 个路径（提交后为空），且 `git diff --name-only` 不含这 3 个路径之外的未提交改动。
- [ ] 焦点命令 `go test -tags fts5 ./pkg/memory -run '<焦点正则（Step 1 红态用）>' -count=1 -v > /tmp/f632.log 2>&1; echo exit=$?; grep -c '^--- PASS:' /tmp/f632.log; grep -c '^--- FAIL:' /tmp/f632.log; grep -c 'no tests to run' /tmp/f632.log` → `exit=0`、`--- PASS:` = `3`、`--- FAIL:` = `0`、`no tests to run` = `0`。
- [ ] 护栏命令 `go test -tags fts5 ./pkg/memory -run '<既有护栏正则（回归用）>' -count=1 -v` → `--- PASS:` = `2`、`--- FAIL:` = `0`、`no tests to run` = `0`。
- [ ] `go test -tags fts5 ./pkg/memory -count=1` 输出 `ok`。
- [ ] `go test -tags fts5 ./pkg/architecture -count=1` 输出 `ok`（含 `TestSQLiteStatementsUnchanged`：SQL 未改）。
- [ ] `go test -tags fts5 ./pkg/run -run '<citation reminder 正则（./pkg/run，回归用）>' -count=1 -v` → `--- PASS:` = `8`、`--- FAIL:` = `0`。
- [ ] `gofmt -l pkg/memory/citation_backfill.go pkg/memory/citation_backfill_test.go pkg/memory/recall.go` 无输出；`go vet -tags fts5 ./pkg/memory` 无输出且 exit 0。
- [ ] 闸门按会话：`grep -c 'done bool' pkg/memory/citation_backfill.go` = `0`、`grep -c 'gate.done' pkg/memory/citation_backfill.go` = `0`、`grep -c 'scanned map\[string\]bool' pkg/memory/citation_backfill.go` = `1`、`grep -c 'func (g \*citationBackfillGate) claim(' pkg/memory/citation_backfill.go` = `1`。
- [ ] 回填不再返回错误：`grep -c 'func backfillMissingCitationParts(ctx context.Context, store \*state.SessionStore, tree \[\]sessionNode) {' pkg/memory/citation_backfill.go` = `1`、`grep -c 'if err := backfillMissingCitationParts' pkg/memory/recall.go` = `0`、`grep -c 'backfillMissingCitationParts' pkg/memory/recall.go` = `1`、`grep -c 'slog.Warn("memory citation backfill skipped"' pkg/memory/citation_backfill.go` = `1`。
- [ ] 写前重读 + 最新字节拼装：`grep -c 'func repairCitationRow(' pkg/memory/citation_backfill.go` = `1`、`grep -c 'func currentMessageRow(' pkg/memory/citation_backfill.go` = `1`、`grep -c 'currentMessageRow(ctx, store, sessionID, rowID)' pkg/memory/citation_backfill.go` = `1`、`grep -c 'ListMessagesBefore(' pkg/memory/citation_backfill.go` = `1`、`grep -c 'func needsCitationPart(' pkg/memory/citation_backfill.go` = `1`、`grep -c 'func repairSessionCitationParts(' pkg/memory/citation_backfill.go` = `1`。
- [ ] 窄读预筛保留：`grep -c 'store.ListRecallMessages(ctx, sessionID)' pkg/memory/citation_backfill.go` = `1`、`grep -c 'store.ListAllMessages(ctx, sessionID, 0)' pkg/memory/citation_backfill.go` = `1`。
- [ ] 护栏计数不被本计划打破：`grep -c 'c.store.ListAllMessages(' pkg/memory/recall.go` = `0`、`grep -c 'c.store.ListRecallMessages(' pkg/memory/recall.go` = `1`、`grep -c 'state.ParseMessage(' pkg/memory/recall.go` = `1`。
- [ ] 新测试落地：`grep -c 'func TestCitationBackfill' pkg/memory/citation_backfill_test.go` = `3`、`grep -c 'func Test' pkg/memory/citation_backfill_test.go` = `3`、`grep -c 'func partialCitationMessage(' pkg/memory/citation_backfill_test.go` = `1`、`grep -c 'func citationPartCount(' pkg/memory/citation_backfill_test.go` = `1`。
- [ ] Export 面未变：`git diff -- pkg/memory/recall.go` 只含 `Collect` 里那一处调用（无 `^func ` 签名行变化，可用 `git diff -U0 -- pkg/memory/recall.go | grep -c '^[-+]func '` = `0` 核对）。
- [ ] `pkg/state`、`pkg/memory/recall_test.go`、`pkg/memory/citations.go`、`pkg/architecture/testdata/sqlite_sql_snapshot.json` 未被改动（`git diff --name-only -- pkg/state pkg/memory/recall_test.go pkg/memory/citations.go pkg/architecture/testdata/sqlite_sql_snapshot.json` 为空）。
- [ ] 提交存在且合规：`git log -1 --format=%B` 含 `Executed-by: qkey/deepseek-flash@max` 与 `Signed-off-by:`，提交信息过 `scripts/check-commit-message.sh`；未 push。

## STOP conditions

1. Step 0 的锚点计数或 `## Current state` 摘录与工作树内容不符（**内容**漂移，不是行号移动）——例如 `citation_backfill.go` 的闸门/回填主体摘录、`recall.go` 里 `if err := backfillMissingCitationParts(ctx, c.store, tree); err != nil {` 那三行、`TestMemoryRecallCollectorReadsNarrowRows` 的三处计数断言对不上；或 `pkg/memory/citation_backfill_test.go` 已存在。
2. 前置计划（630 以及基线树里的 605/609/611/618/627）的契约符号缺失或签名不同：`RecalledEntry`/`RecallCounts`/`CitationRecord`/`MemoryRecall`、`RecallCollector.Collect`、`NewRecallCollector`、`ProjectKey`、`ResolveRootsForAgent`、`MemoryCitationToolName`、`CitationFromToolCalls`、`appendMemoryCitationPart`，或测试 helper `newRecallFixture`/`appendStoredMessage`/`freezeManifest`/`manifestWithLines` 任一不存在。
3. 光改 In scope 的 3 个文件无法完成——例如必须新增条件 `UPDATE fb_messages SET parts=? WHERE id=? AND parts=?` 的 SQL、必须给 `pkg/state` 的 `RecallMessage` 加 `id` 列、必须改 `pkg/memory/recall_test.go`（源码护栏 `TestMemoryRecallCollectorReadsNarrowRows` 挡住合并读）、或必须改 `pkg/memory/citations.go` 才成立。**立即停下报告并请求主控扩 scope**，不要越界改文件。
4. 需要改 SQL 字面量/schema/迁移，或 `./pkg/architecture` 的 `fanOutBudgets`、分层约束、文件名门禁（`TestFileNamesHaveAtMostTwoUnderscores`）、`TestSQLiteStatementsUnchanged` 要求与本计划契约冲突——本计划不改 SQL 与 schema，发现非改不可则停。
5. Step 1 的红不是断言失败（出现 `build failed`、`undefined:`、`panic`、`no tests to run`），或 `--- FAIL:` 不是恰 `3` 条 / `--- PASS:` 不是 `0` 条，或失败测试名不是本计划那 3 个。
6. 同一 Verify 修一次后第二次仍失败——停止并附上两次完整输出。
7. 回归失败点落在非本计划改动的 peer 文件上（例如 `pkg/memory/recall_test.go` 之外的既有测试、`pkg/architecture` 的 SQL 快照、`pkg/run` 的 sandbox 类既有失败），或 `./pkg/run` 若跑了全量、其失败测试名集合与未打补丁基线树不一致（集合相同即放行并在报告里列出）：原样上报，不修、不回退、不绕过。
8. 发现必须改变任何导出签名或 `MemoryRecall`/`RecallCounts`/`CitationRecord` 的 JSON 形状（本计划只改包内私有 `backfillMissingCitationParts`）。
9. `pkg/memory/citation_backfill_test.go` 的触发器方案在这台机器上不成立（`CREATE TRIGGER` 执行失败、或触发器没有在回填写第一行时改变第二行，即测试的设定断言 `fixture: %d rows, want 2` / `fixture: the second row should carry a strippable tool call` 先红）：说明被测路径与探针假设不符，停下报告，不要改成 sleep/goroutine 的竞态测试。

## Maintenance notes

- **非功能权衡（延迟）**：读路径上多了一次**每会话每进程一次**的窄读（`store.ListRecallMessages`）——只在某 session 第一次进入 Collect 的树时发生，之后闸门直接短路返回，稳态零额外成本。相比旧实现（第一次 Collect 对树里**每个**会话各做一次全列 `ListAllMessages`），绝大多数会话（无 `report_memory_citations` 调用）现在只付窄读；有候选行的会话仍付一次全列读（拿 `RowID` 所必需）。候选行本身还会各付一次「一行重读」（`ListMessagesBefore(rowID+1, 1)`，代价一行）+ 一次 UPDATE。**没有新增 goroutine、连接、文件句柄或网络调用**。
- **为什么没把回填读与 `collectSession` 的读合并（如实记录）**：`state.RecallMessage` 不带 `RowID`，而唯一的写入口 `store.UpdateMessageParts` 以 `rowID` 为键；给 `RecallMessage` 加 `id` 列要改 `pkg/state` 的 `recallMessagesSelectSQL`（Out of scope，且会动 SQL 快照 `pkg/architecture/testdata/sqlite_sql_snapshot.json`）；反向合并（让 `collectSession` 吃 `ListAllMessages` 的行）会打破 `pkg/memory/recall_test.go:1835` 的源码护栏（`c.store.ListAllMessages(` 必须为 0、`c.store.ListRecallMessages(` 必须为 1、`state.ParseMessage(` 必须为 1），而那个测试文件不在本计划 In scope。两条路都不可走，因此本计划把重复读收窄到「只有确需修复的会话才读第二遍全列」并在 `## Owner decisions` 第 2 条写死。**后续如果有计划能改 `pkg/state`，正确做法是给 `recallMessagesSelectSQL` 加 `id` 并让回填直接复用收集器已读的行**。
- **并发窗口（残余，如实记录）**：`store.UpdateMessageParts` 是无条件 UPDATE，`pkg/state` 没有任何按旧值条件写回的导出 API。本计划把丢更新的窗口从「整段会话读 + 解析循环」缩到「一行重读 → 一次 UPDATE」之间；在这个微秒级窗口内落库的并发写入仍可能被覆盖。真正关闭它需要在 `pkg/state` 里加一条 `dbx.SQL` 级语句（`UPDATE fb_messages SET parts=? WHERE id=? AND parts=?` + 三方言 + 再生 SQL 快照 + `TestSQLiteStatementsUnchanged`），**超出本计划 In scope**，已在 `## Owner decisions` 第 3 条与 `STOP 3` 里挂起；建议作为后续计划（本计划不越界）。
- **并发可见性变化（如实记录，CR632-01）**：旧实现的 `gate.mu` 覆盖整段扫描，同 store 上并发 `Collect` 被串行化（后到者必看到已修复的行）；新实现 `claim` 之后锁即释放，同 store 上并发的第二个 `Collect`（`pkg/gateway/api_extra_sessions.go:1917` 与 `pkg/tui/chat_slash.go:1448` 共用长寿 store）可能在该会话 repair UPDATE 落库前先读行，从而一次性少报 cited（下一次 Collect 自愈；跨进程本来就有同样的陈旧读）。要恢复旧串行保证需让 `claim` 返回 release 并在 repair 后释放，代价是重新串行化整段扫描，本计划不做。
- **失败语义与可观测性**：回填任何失败只产出一条 `slog.Warn("memory citation backfill skipped", "session", <id>, "error", <err>)`（沿用本包 `pipeline.go`/`dictionary.go` 的 `slog.Warn(..., "error", err)` 惯例；文案无中点、不暴露内部字段与 JSON）。每个 session 每进程最多一条（`claim` 在尝试前占位）。**刻意不重试**：只读/权限类失败在进程生命周期内不会自愈，而每次 Collect 重试会把一次全列读永久挂在读路径上；修复是幂等的，下次进程启动会重来。
- **数据安全/幂等**：不伪造 cited（没修上的行照旧没有 `memory_citation` part → `Counts.Cited` 如实偏低）；不伪造 `Available`（`citationWindow` 不碰）；不会追加第二个 `memory_citation` part（`needsCitationPart` 先排除已有 part 的行，且写前重读拿到的就是最新字节）；不改行内容/角色/其它 part 的字节（`appendMemoryCitationPart` 只 append 一个 part）。
- **跨平台**：只用 SQLite/MySQL/Postgres 都支持的既有 state API（`ListRecallMessages`/`ListAllMessages`/`ListMessagesBefore`/`UpdateMessageParts`），无新 SQL；`slog`/`sync`/`strings` 为纯 Go。测试里的触发器是 SQLite 专有语法，只在 `_test.go` 用（`_test.go` 不进 SQL 快照扫描），因此不影响 Windows/macOS/Linux 的生产行为；`go test` 用仓库同一套 SQLite 驱动，三平台一致。
- **可扩展性**：`needsCitationPart` 是「哪一行可修」的唯一判据，`repairCitationRow` 是「怎么修一行」的唯一实现，`claim` 是闸门的唯一入口；将来若 `pkg/state` 提供条件写，只需把 `repairCitationRow` 尾部那一行换成条件写，其余不动。
- **回滚**：整体回滚一个提交即可（`git revert`）。无 schema/数据迁移残留；回填只改 `fb_messages.parts`，回滚后旧缺陷复现（跨会话闸门、无 CAS 覆盖、只读失败让 Collect 失败），已写入的 `memory_citation` part 是正确数据，不需要清理。
- **reviewer 必查点**：① `claim` 是否在尝试之前占位（防「每 Collect 重试」）；② `repairCitationRow` 是否用**重读到的**`current.PartsJSON` 拼装（不是扫描时的旧字节）；③ `recall.go` 的 diff 是否只有那三行替换（护栏计数 0/1/1 不变）；④ 是否真的没有任何 SQL/schema/`pkg/state` 改动。

## 评审记录

### 起草 dry-run 自验（作者实跑；下列临时树路径均为**历史记录**，那些树已在起草结束时删除，勿当现存目录使用）

- **基线与树**：基线树 `/private/tmp/memory-plans-gen/base/for-632`（= w1-src + 605/609/611/618/627 + 630 最终 11 块，不含 633）。作者共起过 4 棵临时树，都由 `python3 /tmp/memory-plans-gen/mktree.py <dst> --from-tree /private/tmp/memory-plans-gen/base/for-632 --go` 从基线树复制（`PKG_CONFIG_PATH="$TREE/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`、`CGO_ENABLED=1`、`-tags fts5`、`FOREBRAIN_HOME`/`GOTMPDIR` 指树内、默认共享 `GOCACHE`）：`/private/tmp/plan632-work`（作者手改树，做红/绿与 mutation）、`/private/tmp/plan632-red`（`replay.py --upto-block 1` 的红态树）、`/private/tmp/plan632-full`（`replay.py` 全量回放树）、`/private/tmp/plan632-check`（`check_plan.py` 独立复核树，工具自己建）。
- **块与回放**：`replay.py --list-blocks` = `3`（1: new `pkg/memory/citation_backfill_test.go`｜2: edit `pkg/memory/citation_backfill.go`｜3: edit `pkg/memory/recall.go`），`K_red = 1`、`K_total = 3`；全量回放输出 `OK 632-citation-backfill-gate-and-cas.md: edits=2 new_files=1 files=pkg/memory/citation_backfill.go,pkg/memory/citation_backfill_test.go,pkg/memory/recall.go`（目标文件 ⊆ 3 个 In scope 文件）。独立复核 `check_plan.py --num 632 --scope <3 文件> --red-prefix 1 --min-pass 3`：`ok: true`、`errors: []`、`block_count: 3`、`untouched_scope: []`、`gofmt: ""`、`exact_test_names_checked: 3`；RED `{"rc":1,"fail_tests":[三条新测试],"build_failed":false,"no_tests":false}`；GREEN `{"rc":0,"pass":3,"fail":0,"no_tests":0}`（仅两条 `/Users/` 字面量 warning，是禁令句里的字面量，非可执行路径）。
- **红态验证（K_red = 1）**：把 Step 1 的 `pkg/memory/citation_backfill_test.go` 放进**未打补丁**的基线树（即 `--upto-block 1` 的回放结果），跑焦点正则：
  `go test -tags fts5 ./pkg/memory -run '^TestCitationBackfillRepairsSessionsOutsideTheFirstTree$|^TestCitationBackfillKeepsAConcurrentPartsUpdate$|^TestCitationBackfillFailureLeavesRecallStanding$' -count=1 -v`
  → `exit=1`、`--- FAIL:` = `3` 条、`--- PASS:` = `0` 条、`no tests to run` = `0`（不是 build failed，三条断言原文见 `## Root cause and evidence` 与 Step 1，行号 72 / 126 / 150 逐字一致）：
  1. `citation_backfill_test.go:72: second session never repaired: counts={Recalled:1 Cited:0 CitedPercent:0} cited=[] parts=0`
  2. `citation_backfill_test.go:126: the repair overwrote the concurrent update to row 2:`（`got` 为「旧 parts + `memory_citation`」，`want [{"text":"calling","type":"text"}]`）
  3. `citation_backfill_test.go:150: a repair that cannot write must not fail the read: attempt to write a readonly database`
- **绿态验证（K_total = 3：块 1 测试 + 块 2 `citation_backfill.go` + 块 3 `recall.go`）**：在**全量回放树** `/private/tmp/plan632-full` 上：焦点正则 `exit=0`、`--- PASS:` = `3`（`TestCitationBackfillRepairsSessionsOutsideTheFirstTree`、`TestCitationBackfillKeepsAConcurrentPartsUpdate`、`TestCitationBackfillFailureLeavesRecallStanding` 逐条 PASS）、`--- FAIL:` = `0`、`no tests to run` = `0`。既有护栏正则 `--- PASS:` = `2`（`TestRecallBackfillsMissingCitationPartRows`、`TestMemoryRecallCollectorReadsNarrowRows`）、`--- FAIL:` = `0`。整包与门禁（同一棵回放树）：`./pkg/memory` `ok … 7.748s`（`--- PASS:` 256 条、`--- FAIL:` 0 条）、`./pkg/architecture` `ok … 5.773s`、`./pkg/run` 的 8 条 `TestMemoryCitationReminder*` `--- PASS:` = `8` / `--- FAIL:` = `0`（`ok … 0.635s`）；`gofmt -l pkg/memory/citation_backfill.go pkg/memory/citation_backfill_test.go pkg/memory/recall.go` 无输出；`go vet -tags fts5 ./pkg/memory` 无输出且 exit 0。（作者手改树 `/private/tmp/plan632-work` 上同型复核过一次：`./pkg/memory` `ok … 7.716s`、`./pkg/architecture` `ok … 2.659s`、8 条 reminder `ok … 0.623s`。）`git` 之外的等价核对：回放树的 `recall.go` 与基线 `diff -u` 只有 Step 2 块 3 那三行替换（无 `func ` 行变化），`citation_backfill_test.go` 是基线树里不存在的新文件。`## Done criteria` 里的 grep 计数都在回放树实跑核对过：`scanned map[string]bool` = 1、`done bool` = 0、`gate.done` = 0、`claim(` = 1、`repairSessionCitationParts(` = 1、`needsCitationPart(` = 1、`repairCitationRow(` = 1、`currentMessageRow(` = 1、`ListMessagesBefore(` = 1、`slog.Warn("memory citation backfill skipped"` = 1、`func backfillMissingCitationParts(ctx context.Context, store *state.SessionStore, tree []sessionNode) {` = 1；`recall.go` 的 `if err := backfillMissingCitationParts` = 0、`backfillMissingCitationParts` = 1、`c.store.ListAllMessages(` = 0、`c.store.ListRecallMessages(` = 1、`state.ParseMessage(` = 1；新测试文件 `func TestCitationBackfill` = 3、`func Test` = 3、`partialCitationMessage(` = 1、`citationPartCount(` = 1。
- **反证（mutation，在验证树上改完即恢复，三轮各自只让预期的那条变红）**：
  1. 闸门退回「每 store 一次」：把 `claim` 里的 `if g.scanned[sessionID]` 改成 `if len(g.scanned) > 0` → `TestCitationBackfillRepairsSessionsOutsideTheFirstTree` 红（`citation_backfill_test.go:72: second session never repaired: counts={Recalled:1 Cited:0 CitedPercent:0} cited=[] parts=0`），另外两条仍绿（证明这条断言只钉闸门粒度）。
  2. 去掉写前重读：`repairCitationRow` 直接用扫描时那一行（`current := row`，删掉 `currentMessageRow` 调用）→ `TestCitationBackfillKeepsAConcurrentPartsUpdate` 红（`citation_backfill_test.go:126: the repair overwrote the concurrent update to row 2:`），另外两条仍绿（证明这条断言只钉 CAS 护栏）。
  3. 退回错误上抛：`backfillMissingCitationParts` 加回 `error` 返回值并在 `recall.go` 里 `return nil, err` → `TestCitationBackfillFailureLeavesRecallStanding` 红（`citation_backfill_test.go:150: a repair that cannot write must not fail the read: attempt to write a readonly database`），另外两条仍绿（证明这条断言只钉降级语义）。
- **测试片段三问自检**：① helper 签名全部实读（`newRecallFixture`/`appendStoredMessage`/`freezeManifest`/`manifestWithLines`，见 `## Current state`）；`TestCitationBackfill*` 只调用它们与真实 `state.SessionStore` API，没有手写 fake。② 触发前置真实——三条测试走的都是真实路径：`state.MessagePartsJSON` + `AppendStructuredMessageForRun` 真实落库（因此残缺行**真的**没有 `memory_citation` part）、真实 `Collect` 触发回填、真实 SQLite 触发器在真实 UPDATE 上制造并发与只读失败，不是手写返回值绕过缺陷。③ 断言不被 fixture 默认值顶掉——`newRecallFixture` 只建 `s-main` 与一份 project scope 记忆根，`s-other` 由测试自己 `EnsureAt`（带同一 `cwd`，因此与 `s-main` 同一 `projectKey`，manifest 的 `memory_summary.md` 能被引用匹配上）；`manifestWithLines(1, 4)` + 引用 `1-2` 的窗口交集非空，因此 `Available=true` 不是偶然；三条测试的「残缺行」都是自己追加的（`msg.MemoryCitation == nil` → 无 part），没有 stub 覆盖被测对象。
- **哪些检查未跑及原因**：`./...` 全仓全量（耗时与磁盘预算；本计划只改 `pkg/memory` 两个文件，无导出面变化）；`./pkg/run`、`./pkg/gateway`、`./pkg/tui` 全量（只跑了对 `Collect` 结果最敏感的那 8 条 `TestMemoryCitationReminder*`；这两个包的既有失败集合随环境变化，与 630 记录同型，判据写在 Test plan 与 `STOP 7`）；前端 `pnpm test`/`pnpm typecheck` 与 VS Code webview（本计划不碰任何 `.ts`/`.vue`）；Windows 真机与真实模型会话（无法在此环境起真机；测试里的 SQLite 触发器只在测试用，生产代码无平台相关分支）；未跑 `go clean -cache`（规则禁止）。
- **临时树**：起草完成后已删除全部 4 棵临时树（`/private/tmp/plan632-work`、`/private/tmp/plan632-red`、`/private/tmp/plan632-full`、`/private/tmp/plan632-check`）与 `/tmp` 下的日志/中间副本；保留 `/private/tmp/memory-plans-gen/base/`、`replay.py`、`mktree.py`、`plans.json`。主检出只写入了本计划这一个文件（未改任何源码/测试/`plans/README.md`/其它计划）。

### 第 1 轮独立冷读评审（VERDICT: APPROVE）

- **独立评审员（未参与起草）**：`VERDICT: APPROVE`，无 BLOCKER/MAJOR。评审在 /tmp 自建两棵树（红态树 `--upto-block 1`、全量回放树）实跑：红态 `exit=1` / `--- PASS:` 0 / `--- FAIL:` 3 / `no tests to run` 0，三条断言原文与计划逐字一致（`citation_backfill_test.go:72/126/150`）；全量绿焦点 3 PASS / 0 FAIL、既有护栏 2 PASS（`TestRecallBackfillsMissingCitationPartRows`、`TestMemoryRecallCollectorReadsNarrowRows`）、`./pkg/memory` ok(7.482s)、`./pkg/architecture` ok(2.478s)、`./pkg/run` 8 条 `TestMemoryCitationReminder*` 8 PASS、`gofmt -l` 3 文件空、`go vet` exit 0；Done criteria grep 逐条实跑全对；3 组 mutation 亲跑各自只红对应测试；`recall.go` diff 只有那三行替换；`ListMessagesBefore(rowID+1, 1)` 语义核对正确；`state.RecallMessage` 无 `RowID` 与 `recall_test.go:1835` 源码护栏核实属实（重复全量读合并不了的理由成立）。
- **评审新增 MINOR（CR632-01..04，文档级，主控已全部修净）**：① CR632-01 Maintenance「并发窗口」补记：`claim` 释锁后同 store 并发 Collect 可能在 repair 落库前读到旧行、一次性少报 cited（下次自愈；要恢复串行需 claim 返回 release，本计划不做）；② CR632-02 `Planned at` 与 Step 0 第 3 条改述为「前置 605/609/611/618/627/630 只在基线树 `for-632` 里，worktree 必须由派发方从该树建，dev 缺 627 窄读，从 dev 切树必 STOP 1」（并删去过期的「主树未提交 Excerpt 修复」现状描述）；③ CR632-03 同族入口举例删掉不实的 `pkg/run/citation_reminder.go`「只调 Collect」说法；④ CR632-04 `go_env()` 改为树内 `$TREE/.home`/`$TREE/.gotmp`（不再每次 `mktemp -d` 留空目录）。
- **评审轮次**：full round = 1（首次冷读直接 APPROVE），无需闭环轮；4 条文档级 MINOR 已随收口编辑修净（不改任何回放块、不改红绿计数）。未跑项：`./...` 全仓、`./pkg/run`/`./pkg/gateway`/`./pkg/tui` 全量、`go test -race`、`plans/README.md` 更新（收尾统一做）。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。3 条新回填测试 3 PASS、护栏 2 条 2 PASS、`pkg/memory` `ok 9.061s`、`pkg/architecture` `ok 2.621s`、`pkg/run -run TestMemoryCitationReminder` 8 PASS；闸门/回填契约 grep 全中（`done bool` 与 `gate.done` 均 0、`scanned map[string]bool` 1、`claim(` 1、`backfillMissingCitationParts` 新签名 1 且不再返回 error、`slog.Warn("memory citation backfill skipped"` 1、`repairCitationRow` / `currentMessageRow` / `ListMessagesBefore(` / `needsCitationPart` / `repairSessionCitationParts` 各 1、窄读预筛两处各 1、`recall.go` 三条护栏 0/1/1 且无 `func` 签名变化）。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-632-citation-backfill`，提交 `b0452c52`（`test(memory): pin citation backfill gate, overwrite and read-only failure`）+ `baccdda2`（`fix(memory): repair citation parts per session, re-read before writing, degrade on failure`）。
- **收口**：ff-only 落 dev `baccdda2`（未 push）；worktree/分支已删。
