# Plan 602: 作答前把记忆引用提醒送进请求（模型忘记调用 `report_memory_citations` 不再无补救）

- **Generated and delivered by**: qkey/qwen4-max@xhigh
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in the "STOP conditions" section occurs, stop and report — do not
> improvise.
>
> **Drift check (run first)**:
> `git diff --stat 730efd3b -- pkg/memory/recall.go pkg/memory/citation_backfill.go pkg/run/config.go pkg/run/runner.go pkg/run/memory_llm.go`
> and `git status --porcelain` on the same paths（同目录另有会话在改 `pkg/tui/recall_panel.go`/`render.go`，与本计划无关，不要动它们）。Content mismatch → STOP。

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: LOW–MED（只往请求尾部追加一条已存在的 reminder 消息类型，不写库、不迁数据；回滚 = 回退提交）
- **Depends on**: 583（结构化引用工具，DONE）、584（收集器，DONE）
- **Category**: bug（记忆引用的运行时契约缺口）
- **Planned at**: commit `730efd3b`（dev，2026-12-28）

## Owner decisions（2026-12-28，本计划的契约，已带推荐请示）

1. **触发口径**：本回合的请求里出现过「模型真去读记忆内容」的工具调用，才算「看过记忆」——`memories_read`、`memories_search` 的命中，以及 `read_file` / `shell` grep 命中落在记忆根目录里的情形（与 `pkg/memory` 收集器 `recordOfToolCall` 的 recalled 口径一致）。注入摘要本身不触发（否则每回合都往对话里插一条提醒）。
2. **不兜底**：提醒发出后模型仍不调用 `report_memory_citations`，运行时**不**代它把读过的行记成 cited（`cited` 永远只来自模型自述）；也**不**按 cadence 重复提醒。**每回合最多一条提醒**。
3. 不改 `report_memory_citations` 的 schema、收集器语义、三端展示；不改折叠进系统提示的冻结记忆指令（`pkg/memory/instruction.go:89`）。

## Why this matters

`report_memory_citations`（`pkg/memory/citations.go:19` 的 `MemoryCitationToolName`；工具实现 `pkg/tool/memory_citation.go:90`）是「这次回答用了哪几条记忆」的唯一通道，收集器（`pkg/memory/recall.go`）与 TUI/Web/VS Code 三端的 memory recall 面板的 `cited` 全部来自它。今天这个契约**只写在两个地方**：会话开场冻结一次的记忆指令里一句（`pkg/memory/instruction.go:89`），以及工具描述里一句（`pkg/tool/memory_citation.go:35`）。作答那一刻的请求里没有任何东西再提这件事，运行时也不检查——所以模型一旦想不起来，这一轮 `cited` 就静默为 0，`N cited / M recalled` 与「cited%」直接失真，而且没有任何补救。

owner 2026-12-28 给的一份真实会话 transcript 就是这个失效：模型确实用了 `MEMORY.md` 第 1274/1286/1823–1827 行作答，直到被指出来才说「我用过记忆但没在答复时调用 report_memory_citations，这是我的疏漏」。本计划把这条契约**搬到作答前的那一次请求尾部**：本回合读过记忆、而这次回答还没上报引用，就给同一请求追加一条 `<system-reminder>`（与 plan-mode / 迟到诊断 / 对等感知 / checklist 四种既有提醒同一机制），列出本回合读过的记忆路径，并要求作答前调用一次引用工具。

## Evidence the defect is real（先看，再看代码）

- `grep -rn "MemoryCitationToolName" pkg/run/*.go | grep -v _test` 今天在**非测试代码 0 命中**（只有 `pkg/run/memory_llm_test.go` 与 `pkg/run/orchestration_llm_test.go` 的夹具构造行）；`pkg/run/memory_llm.go:591` 的 `mergeCitationToolCalls` 折引用走的是 `memory.CitationFromToolCalls`（`pkg/memory/citations.go:116`）——**pkg/run 里没有任何一处是在请求里提示模型**。
- 失效链（真实会话 transcript）：模型在工具循环里搜索并打开 `MEMORY.md` 行区间 → 用这些行作答，全程没调用引用工具 → 该轮 `cited` 为 0 → 被追问时自认疏漏。《MEMORY.md》记的 owner 口径（2026-11-30）已经证明过本条通用规律：「reported sessions ignored a single instruction across 61 tool results」——只写一次的长程指令被忽略，正是 checklist 提醒（`pkg/run/config.go` 的 `sessionTodoReminderLLM`）存在的原因，本计划与它同一修法。
- 这**不是**能靠单测复现的 bug（失效方是真实模型对冻结指令的服从率）。可单测的是提醒逻辑本身：本计划的红证＝把 Step 3 的接线从 `runner.go` 摘掉时，`pkg/run` 里不会出现任何提醒（`grep -n "wrapMemoryCitationReminderLLM" pkg/run/runner.go` 从 1 命中变 0），而提醒一旦接上，Step 1/2 的测试逐条转绿。真机验收见 Step 4。

## Current state

全部摘录来自 `730efd3b`。

- **引用工具与契约文本**
  - `pkg/memory/citations.go:19` `const MemoryCitationToolName = "report_memory_citations"`；`pkg/memory/citations.go:37` `ValidateCitationToolArgs`（validator）。
  - `pkg/tool/memory_citation.go:35` `memoryCitationToolDescription = "Report the memory files your answer actually used. Call it once, when you relied on a memory file (…) …"`；`:90` `newMemoryCitationTool`。
  - `pkg/memory/instruction.go:89`（冻结进开发者指令的那句）：
    `Memory citations: when your answer actually used a memory file, call \`report_memory_citations\` once with every memory file you used. Cite an injected summary or pending note by the line numbers shown beside its lines (if none are shown, do not guess — cite only what you read with \`memories_read\`).`
  - 工具注册闸门 `pkg/tool/session_tools.go:1336-1341`：`citation` 与 `memories_add/list/read/search` 同一族返回，batch 项目不注册。
- **收集器怎么算「读过记忆」**（本计划复用它，不许另写一份口径）
  - `pkg/memory/recall.go:433` `NewRecallCollector(store *state.SessionStore, roots Roots) (*RecallCollector, error)`（store 或 roots 缺失报错）。
  - `pkg/memory/recall.go:759` `recordOfToolCall(ctx, node, projectKey, agent, call llm.ToolCall, result string, at int64, cwds map[string]*sessionDir) []recalledSeed`：`memories_read` → `recordMemoryRead`（`:799`，解析结果 JSON 的 `path`/`start_line_number`/`content`，再 `NormalizeMemoryPath`）；`memories_search` → `recordMemorySearch`（`:824`，按 `matches[].path` 每窗口一条 seed）；`read_file` → `recordFileRead`（`:852`，要求结果是 `NN| text` 编号行，经 `resolveFileToolPath`）；`shell` → `recordShellGrep`（`:870`，先 `looksLikeGrepCommand` 再 `parseGrepHits`，命中路径经 `resolveFileToolPath`）；其余工具（含 `memories_list`，`:757` 注释写明「shows paths, not content」）返回 nil。
  - `resolveFileToolPath`（`:941`）：绝对路径直接 `NormalizeMemoryPath`；相对路径按会话自己的持久化工作目录（`sessionWorkingDir`，`:918`，读 `c.store.SessionWorkingDir(ctx, node.id)`，按 `node.id` 缓存进 `cwds`）拼接，**绝不**按 workspace root 猜。
  - `sessionNode`（`:506`）`{id, role, title}`；`recall.go:136/139/142` 的 `RecallSourceRead`/`RecallAgentMain`/`RecallRoleMain` 常量。
- **既有提醒机制（本计划照抄的四个先例）**
  - 分发点 `pkg/run/runner.go:1073-1091`：`wrapLSPDiagnosticsReminderLLM`（:1080）→ `wrapPeerAwarenessReminderLLM`（:1085）→ `wrapSessionTodoReminderLLM`（:1089），都在 `summaryChain` 建好（:1064）之后，注释写明「只属于本对话的下一次请求，压缩摘要的请求既不消费也不确认」。记忆指令的闸门在 `pkg/run/runner.go:1027-1029`：`if r.ProjectType() != state.ProjectTypeBatch { llmClient = wrapMemoryInstructionLLM(llmClient, r.workspaceRoot(), r.ProjectKey, r.Config(), r.SessionStore, r.ProjectMemoryOnly()) }`。
  - 消息形状 `pkg/run/config.go:1643` `planReminderMessage(reminder string) llm.Message` = `Role: User, IsMeta: true, Parts: [Text("<system-reminder>\n"+reminder+"\n</system-reminder>")]`；`:1636` `recordReminderAdoption(ctx, message, len(msgs))` 把提醒交给编排循环采纳进会话。
  - 样板包装器 `pkg/run/config.go:1914-1940` `sessionTodoReminderLLM`（`Execute` 里 `reminder(...)` → `planReminderMessage` → `recordReminderAdoption` → `w.inner.Execute(ctx, append(copy, message), tools)`）；去重靠**通知文本里的 marker 在对话里计数**（`:1879-1882` 注释：marker 随 IsMeta 消息落库，resume 与压缩都安全）。
  - 回合边界判定 `pkg/run/config.go:2040` `isSessionTodoTaskTurn(m llm.Message) bool`：`Role == user` 且文本不以 `<system-reminder>` 开头、不以 `promptCacheEnvironmentPrefix` 开头。
  - 记忆侧构造 `pkg/run/memory_llm.go:558` `memory.ResolveRootsForAgent(w.workspaceRoot)`；项目键 `pkg/run/memory_llm.go:449-452`（`tool.ProjectKeyFromContext(ctx)` 优先，其次 `w.projectKey`）；闸门 `memory.InstructionOptionsFromConfig(cfg).Empty()`（`pkg/memory/settings.go:45`，记忆关闭即空）。
  - 工具名查询：`pkg/llm/tool.go:40` `type Tool struct`、`:61` `func (t *Tool) Name() string`；`pkg/run/orchestration_llm.go:3299` **已有** `func hasToolNamed(tools []*llm.Tool, want string) bool`（大小写不敏感，nil 工具跳过）——直接用，不要再写一个；`pkg/run/config.go:805` `withoutTool(tools, name)` 是遍历工具表的另一处样板。会话 id 取 `llm.AgentSessionIDFromContext(ctx)`（`pkg/run/config.go:1947`）。
- **测试样板**：`pkg/run/config_test.go:645` `TestLSPReminderAppendedAndAcked`（断言 inner 收到 `len+1` 条、最后一条 IsMeta user、正文恰为 `<system-reminder>\n…\n</system-reminder>`、调用方切片未被改、`sink.take()` 有一条 `insertAt == len(msgs)`）；`config_test.go:2542` 起是 peer 感知提醒一组用例；`pkg/memory/recall_test.go:20` `newRecallFixture(t)` + `:365/:393/:448/:476/:672` 分别是 memories_read / search / read_file / shell grep / list 被排除的既有用例；`pkg/run/abandon_test.go:23` 是 `state.OpenStateForTest` + `state.NewSessionStore(db, "main").Ensure(ctx, sid, sid)` 的夹具样板。

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory ./pkg/run` | exit 0 |
| 焦点测试 | 下表代码块里的 `-run` | ok，且新增用例真的跑到（`-v` 里能看到 N 个新测试名） |
| 全量（受影响包） | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/run -count=1` | ok |
| 架构门禁 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | ok |

```
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/run -run 'TurnMemoryReads|MemoryCitationReminder' -count=1 -v
```

（`-run` 是 RE2：交替写未转义的 `|`。）

## Scope

**In scope**（只许改这些）：
- `pkg/memory/turn_reads.go`（新建）：`(*RecallCollector).TurnMemoryReads`
- `pkg/memory/turn_reads_test.go`（新建）
- `pkg/run/citation_reminder.go`（新建）：`memoryCitationReminderLLM` / `wrapMemoryCitationReminderLLM` + 提醒文本与 marker
- `pkg/run/runner.go`：只在 `:1089` 之后加这一段接线（一句 `llmClient = …` + 注释 + batch 闸门）
- `pkg/run/citation_reminder_test.go`（新建）
- `plans/README.md`：本计划的状态行

**Out of scope**（不要碰，哪怕看起来相关）：
- `pkg/memory/instruction.go`、`pkg/memory/templates/*`（冻结指令措辞与模板字节守卫）、`pkg/memory/citations.go`、`pkg/memory/recall.go`（收集器既有函数一律不改，只新增一个调它的入口）
- `pkg/tool/**`（引用工具描述、schema、卡片、`session_tools.go` 的注册闸门）
- `pkg/tui/**`、`frontend/**`、`editors/**`（三端展示与 `cited` 语义；同目录另有会话在改 `pkg/tui/recall_panel.go`/`render.go`，**绝对不要动**）
- `pkg/run/config.go` 里既有的提醒实现与 `isSessionTodoTaskTurn`/`planReminderMessage`/`recordReminderAdoption`（只调用，不改）
- 任何「运行时自动把读过的行记成 cited」或「重复提醒 cadence」（owner 裁决 ②）

## Steps

### Step 0: 30 秒核实（不做修改）

```bash
grep -rn "MemoryCitationToolName" pkg/run/*.go
grep -n "wrapLSPDiagnosticsReminderLLM\|wrapPeerAwarenessReminderLLM\|wrapSessionTodoReminderLLM" pkg/run/runner.go
```

期望：第一条只命中**测试文件**里的夹具构造行（`memory_llm_test.go`、`orchestration_llm_test.go`；`grep -rn "MemoryCitationToolName" pkg/run/*.go | grep -v _test | wc -l` → 0），pkg/run 非测试代码里没有任何提醒实现；第二条命中 `:1080/:1085/:1089` 三行。若出现**非测试**文件的命中——**STOP**（本计划已被别人做过，先报告）。

### Step 1: `pkg/memory` 给出「本回合读了哪些记忆」的唯一入口

新建 `pkg/memory/turn_reads.go`，**只**新增一个方法，内部复用 `recordOfToolCall`，不复制任何一条口径：

```go
// TurnMemoryReads returns the memory paths one turn's tool calls showed the
// model, by the collector's own rules (recordOfToolCall): a memories_read
// result, a memories_search match window, a read_file inside a memory root, or
// a shell grep whose shown hits land in one. memories_list shows paths rather
// than content and is not a read. Paths are the normalized model-visible
// paths, deduped in first-seen order.
func (c *RecallCollector) TurnMemoryReads(ctx context.Context, sessionID, projectKey string, msgs []llm.Message) []string
```

实现要点（照这个形状写）：

1. `c == nil || len(msgs) == 0` → `nil`。
2. 先建 `results := map[string]string`：遍历 `msgs`，`m.Role == llm.RoleTool && strings.TrimSpace(m.ToolCallID) != ""` 时把 `llm.TextContent(m.Parts...)` 记进 `results[m.ToolCallID]`（与 `recall.go:738` `toolResultsOf` 的语义一致，只是数据源是 `llm.Message` 而不是 `state.Message`）。
3. `node := sessionNode{id: strings.TrimSpace(sessionID), role: RecallRoleMain}`，`cwds := map[string]*sessionDir{}`（每次调用新建；`sessionWorkingDir` 自带 `node.id` 命中缓存）。
4. 按顺序遍历 `msgs`：只处理 `m.Role == llm.RoleAssistant`，对它 `m.ToolCalls` 里的每个 `call` 调
   `c.recordOfToolCall(ctx, node, projectKey, RecallAgentMain, call, results[call.ID], 0, cwds)`，
   把每条 seed 的 `seed.entry.Path` 去重后按首次出现顺序收进返回值。`at` 传 0 即可（返回值只用路径）。
5. 只经由 `recordOfToolCall` 触达存储：`read_file` / `shell` 分支会走 `recordFileRead`（`:852`）/ `recordShellGrep`（`:870`）→ `resolveFileToolPath`（`:941`）→ `sessionWorkingDir`（`:918`），做**最多一次** `c.store.SessionWorkingDir(ctx, node.id)` 读库（结果缓存在本次调用的 `cwds` 里，错误被吞、不写库）；其余工具路径不读库；本方法本身不调 `HasSession`、不读消息行、不写库。`NewRecallCollector` 对 store 的非空校验保持原样。

**Verify**: `pkg/memory/turn_reads_test.go` 新测试（夹具照 `recall_test.go:20` `newRecallFixture`，断言样板照 `:365` `TestMemoryRecallCollectMemoriesRead`、`:393`、`:448`、`:476`、`:672`）：

- `TestTurnMemoryReadsFromMemoriesRead`：一条 `memories_read` 调用 + 其结果 JSON（`path`/`start_line_number`/`content`）→ 恰好 1 条路径，等于 `memories_read` 那条用例断言的归一化路径。
- `TestTurnMemoryReadsFromSearchAndFileTools`：`memories_search` 命中两个文件 → 2 条路径（顺序＝命中顺序）；`read_file` 命中记忆根的绝对路径 → 该路径；`shell` grep 命中记忆根 → 该路径（用 `recall_test.go:448/:476` 的同款夹具参数）。
- `TestTurnMemoryReadsDedupesAndSkipsNonReads`：同一路径 `memories_read` 两次 → 1 条；只调用 `memories_list` → 0 条；无工具调用 → 0 条；`read_file` 指向工作区普通文件 → 0 条。

`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run 'TurnMemoryReads' -count=1 -v` → 3 个测试 PASS。

### Step 2: `pkg/run` 加提醒包装器（照抄既有四个提醒的形状）

新建 `pkg/run/citation_reminder.go`（package `run`；**不要**往 `config.go` 里塞——它已 2000+ 行，四个既有 reminder 都住在里面）：

```go
// memoryCitationReminderMarker is the reminder's own text marker. Reminders are
// persisted as IsMeta user messages, so counting this marker inside the turn's
// messages is what keeps it to one per turn, resume- and compaction-safe.
const memoryCitationReminderMarker = "Memory citation required"

// memoryCitationReminderMaxPaths caps how many paths the reminder lists.
const memoryCitationReminderMaxPaths = 8

// memoryCitationReminderText names the memory files this turn read and asks for
// the citation call before the reply. A reply that used none of them calls
// nothing: the reminder must never make the model invent a citation.
func memoryCitationReminderText(paths []string) string
```

- 文本形状（`paths` 按 Step 1 的顺序，超过 8 条时列前 8 条 + ` and N more`）：
  `Memory citation required: this turn you read memory files (<p1>, <p2> and N more) and have not reported which of them your reply used. Before you send the reply, call \`report_memory_citations\` once with one entry per memory file the reply actually relies on — that file's model-visible path, the 1-indexed inclusive line range you used, and a short note on how it shaped the reply. A reply that relies on none of them calls nothing.`
  工具名用 `memory.MemoryCitationToolName` 拼，不要写字面量。
- 包装器形状（与 `sessionTodoReminderLLM` 同构）：

```go
type memoryCitationReminderLLM struct {
	inner         llm.LLM
	workspaceRoot string
	projectKey    string
	sessions      *state.SessionStore
}

// wrapMemoryCitationReminderLLM returns inner unchanged when memory is off, when
// there is no session store to resolve roots with, or when inner is nil — the
// same gate the memory instruction itself is built under.
func wrapMemoryCitationReminderLLM(inner llm.LLM, workspaceRoot, projectKey string, cfg *appcfg.Root, sessions *state.SessionStore) llm.LLM

func (w *memoryCitationReminderLLM) Execute(ctx context.Context, msgs []llm.Message, tools []*llm.Tool) (*llm.Result, error)
```

  `Execute`：`reminder(ctx, msgs, tools)` 返回 `(text, ok)`；`ok` 时 `message := planReminderMessage(text)`、`recordReminderAdoption(ctx, message, len(msgs))`、再 `w.inner.Execute(ctx, append(append([]llm.Message(nil), msgs...), message), tools)`；否则原样 `w.inner.Execute(ctx, msgs, tools)`（**不要改调用方的切片**）。

  `reminder` 的判定按顺序（任一不满足即 `("", false)`）：
  1. `hasToolNamed(tools, memory.MemoryCitationToolName)`——本次请求的工具表里没有引用工具（batch 项目、被过滤的子代理）就不提醒。**直接调用已有的 `pkg/run/orchestration_llm.go:3299` `func hasToolNamed(tools []*llm.Tool, want string) bool`**（大小写不敏感、nil 工具跳过）；**不要**再新写一个同名 helper——同包重复声明会编译失败。
  2. `sid := strings.TrimSpace(llm.AgentSessionIDFromContext(ctx))` 非空。
  3. 取本回合的消息：从 `msgs` 末尾往前找最后一个 `isSessionTodoTaskTurn(m)` 为真的消息，取它之后的所有消息（找不到就把整个 `msgs` 当本回合）。若本回合为空则返回 false。
  4. **本回合已经提醒过**：本回合任一 user 消息（`IsMeta` 且文本含 `memoryCitationReminderMarker`）→ false。**本回合已经引用过**：本回合任一 assistant 消息的 `ToolCalls` 里有 `memory.MemoryCitationToolName` → false。
  5. `roots, err := memory.ResolveRootsForAgent(w.workspaceRoot)`；`collector, err := memory.NewRecallCollector(w.sessions, roots)`；任一 err → false（不报错、不阻断请求）。
  6. `projectKey`：`tool.ProjectKeyFromContext(ctx)` 非空优先，否则 `w.projectKey`（与 `pkg/run/memory_llm.go:449-452` 同一规则）。
  7. `paths := collector.TurnMemoryReads(ctx, sid, projectKey, turn)`；`len(paths) == 0` → false；否则 `memoryCitationReminderText(paths), true`。

**Verify**: `gofmt -l pkg/run` 空；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/run` exit 0（此刻还没接线，编译通过即可）。

### Step 3: 接进会话链（`pkg/run/runner.go` 加一段接线，只有一句 `llmClient = …`）

`pkg/run/runner.go:1089`（`wrapSessionTodoReminderLLM` 那一行）之后加：

```go
	// The memory-citation reminder joins here for the same reason the other
	// four do: it belongs to this conversation's next request, and a
	// compaction's summary request must neither consume nor acknowledge it.
	// A batch task has no memory instruction and no citation tool (see the
	// gate above), so it gets nothing to remind it with.
	if r.ProjectType() != state.ProjectTypeBatch {
		llmClient = wrapMemoryCitationReminderLLM(llmClient, r.workspaceRoot(), r.ProjectKey, r.Config(), r.SessionStore)
	}
```

**Verify**: `grep -n "wrapMemoryCitationReminderLLM" pkg/run/runner.go` → 恰好 1 命中（且它是 `llmClient = …` 那一行，不是注释）。`gofmt`/`vet` 同上 exit 0。

### Step 4: 行为测试（`pkg/run/citation_reminder_test.go`）

夹具：`state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.db"))` + `state.NewSessionStore(db, "main").Ensure(ctx, sid, sid)`（照 `pkg/run/abandon_test.go:23-30`）；`workspaceRoot := t.TempDir()`（`memory.ResolveRootsForAgent` 要非空目录）；一个记录收到的 `msgs` 的 fake inner LLM（照 `config_test.go` 里 `lspRecordingLLM` 形状自己写 6 行，或复用它）；ctx 用 `llm.WithAgentSessionID(context.Background(), sid)`，包一层 `withReminderAdoptionSink`。

一个本回合内读记忆的对话骨架（每例复用）：`[user("查一下") , assistant(ToolCalls: memories_read{path:"MEMORY.md"}) , tool(ToolCallID, <memories_read 结果 JSON>)]`；工具表给 `[]*llm.Tool{<引用工具>}`——用 `llm.NewRawTool` 造一个名字为 `memory.MemoryCitationToolName` 的假工具即可（真工具由 `pkg/process` 装配、测试里不构造它）。

- `TestMemoryCitationReminderAppendedAtTheAnswerRequest`：↑骨架 → inner 收到 `len+1` 条，最后一条 `IsMeta` user 且正文恰为 `<system-reminder>\n` + `memoryCitationReminderText([]string{<归一化路径>})` + `\n</system-reminder>`；调用方切片未被改；`sink.take()` 恰一条 `insertAt == len(msgs)`。同一测试里另断言文本构造器的上限分支：`memoryCitationReminderText` 传 9 条路径 → 正文含前 8 条与 ` and 1 more`，不含第 9 条（`memoryCitationReminderMaxPaths = 8`）。
- `TestMemoryCitationReminderStaysSilentWhenTheTurnAlreadyCited`：本回合 assistant 里已有 `report_memory_citations` 调用 → inner 收到原样 `len` 条。
- `TestMemoryCitationReminderStaysSilentOnANonMemoryTurn`：本回合只有 `shell{"ls"}` 一类与记忆无关的工具 → 不追加。
- `TestMemoryCitationReminderFiresOncePerTurn`：`msgs` 末尾已经有上一步注入的本回合提醒（`planReminderMessage(memoryCitationReminderText(...))`）→ 不再追加。
- `TestMemoryCitationReminderSkipsWhenTheToolIsNotOffered`：`tools` 里没有引用工具（传 `nil` 或只有一个别的工具）→ 不追加。
- `TestMemoryCitationReminderIgnoresPreviousTurns`：读记忆的调用在**上一个**回合（其后面还有一条新的真人 user 消息，本回合只有 `shell{"ls"}`）→ 不追加。
- `TestMemoryCitationReminderIdentityWhenMemoryIsOff`：配置就用 `&appcfg.Root{Features: appcfg.FeaturesSection{Memories: boolPtr(false)}}`（同 `pkg/run/memory_llm_test.go:591` 的写法；`boolPtr` 在 `pkg/run/orchestration_llm_test.go:5011`）→ `wrapMemoryCitationReminderLLM(inner, root, key, cfg, store) == inner`。**记忆默认是开的**（`pkg/config/config.go:181` `Memories: boolValue(f.Memories, true)`），空的 `&appcfg.Root{}` 等于「开」——拿它写这个断言必红，其它用例也不要靠零值 cfg 表达「关闭」。
- `TestMemoryCitationReminderNoSessionNoReminder`：ctx 无 session id → 不追加。

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run 'MemoryCitationReminder' -count=1 -v` → 8 个测试 PASS。

### Step 5: 真机验收（有真实凭据时做，没有则如实上报未做）

在**真实 `~/.forebrain` home + 真实模型**下开一个会话，发一条需要查记忆的问题（例如「…之前我们定过 X 吗？」迫使模型 `memories_search`/`memories_read`）。期望：本回合的 transcript 里，作答前出现一条 `<system-reminder> Memory citation required: this turn you read memory files (…) …</system-reminder>`；并且该轮 `cited` 不再静默为 0（TUI footer memories 读数或机器 recall 面板 `cited ≥ 1`）。**这是本计划唯一能证明模型服从率改善的观测**，单元测试证明不了它。环境没有可用凭据 → 如实写「未跑」，不要伪造。

## Test plan

- Step 1：`pkg/memory` 3 个测试，钉住「读过的路径 = 收集器 recalled 口径的输出」，含 `memories_list` 与工作区普通文件被排除、同路径去重。
- Step 2–4：`pkg/run` 8 个测试，钉住触发/静默的每一个条件（已引用、非记忆回合、同回合第二次、工具表缺工具、上回合的读、无会话、记忆关闭恒等）与提醒消息的形状/采纳位置。
- 回归：`./pkg/memory ./pkg/run` 全量 + `./pkg/architecture`（`pkg/run` 的 fan-out 预算里新增的 import 只有 `pkg/memory`/`pkg/tool`/`pkg/state`/`pkg/llm`/`pkg/config`，均为既有 import；若 `fanOutBudgets` 因新文件涨了计数 → **STOP** 并报告，不要改预算表）。

## Done criteria

- [ ] `gofmt -l cmd pkg third_party plugins` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory ./pkg/run` exit 0。
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/run -run 'TurnMemoryReads|MemoryCitationReminder' -count=1 -v` → 11 个新测试全 PASS（`-v` 输出里逐个可见）。
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/run ./pkg/architecture -count=1` → ok。
- [ ] `grep -n "wrapMemoryCitationReminderLLM" pkg/run/runner.go` → 恰好 1 命中；`grep -c "TurnMemoryReads" pkg/memory/recall.go` → 0（口径只在 `turn_reads.go`，没往收集器里塞）；`grep -c "c.recordOfToolCall(" pkg/memory/turn_reads.go` → 1 命中（调的是收集器本身，没有第二份口径）；`grep -n "func hasToolNamed" pkg/run/*.go | wc -l` → 1（没再写第二个）。
- [ ] `git status --porcelain -- pkg/memory pkg/run plans` 只列出 Scope 里的文件（`pkg/memory/turn_reads.go`、`pkg/memory/turn_reads_test.go`、`pkg/run/citation_reminder.go`、`pkg/run/citation_reminder_test.go`、`pkg/run/runner.go`、`plans/README.md`、`plans/602-memory-citation-reminder.md`）；`git diff --stat 730efd3b -- frontend editors pkg/tool pkg/memory/instruction.go pkg/memory/citations.go` → **空**。（`pkg/tui/recall_panel.go`、`pkg/tui/recall_panel_test.go`、`pkg/tui/render.go` 的未提交改动属同目录 peer 会话：全仓 `git status` 会列出它们，**预期非空、不判红、不要动**——判据只看带路径限定的 `git status` 与上面的 diff。）
- [ ] `plans/README.md` 本计划行状态更新（TODO → DONE / BLOCKED 一句话理由）。
- [ ] Step 5 真机验收：报告里明写「已跑，证据 …」或「未跑，原因：无可用凭据」。

## STOP conditions

- Step 0 的两个 grep 与期望不符（pkg/run 里已经有记忆引用提醒，或 `runner.go` 的三条提醒接线不在 `:1080/:1085/:1089`）。
- `TurnMemoryReads` 需要改 `recordOfToolCall` 或任何收集器既有函数的签名/行为才能实现（例如为了拿 `cwds` 而修改 `sessionWorkingDir`）——停止并报告，不要改既有口径。
- 新文件让 `pkg/architecture` 的 `fanOutBudgets` 或分层规则变红：停止并报告，不要抬预算、不要加 import 例外。
- 测试证明「提醒会破坏既有 reminder 的采纳顺序/去重」或「同一条请求里出现两条提醒」：停止并报告。
- 同一验证在修正一次后第二次仍失败：停止并上报两次输出。
- 全量回归失败但失败点不在 Scope 的文件里（同目录有 peer 会话在改 `pkg/tui/recall_panel.go`/`render.go`）：原样上报，不修、不回退、不绕过。

## Maintenance notes

- **成本/取舍**：每条触发提醒的回合会往会话里多一条 `IsMeta` user 消息（约 80–110 tok），它随对话保留、后续每次请求都会重发——与 plan-mode / 迟到诊断 / 对等感知 / checklist 四种提醒同一代价，是「每回合至多一条」这条 owner 裁决换来的。事后若要省钱，方向是把提醒做成 `Ephemeral`（每请求重推导、不落库），但那等于「读记忆后每一步都提醒」，与本次裁决 ② 冲突，需要 owner 重新裁决。
- **已知覆盖边界（明说，不假装已覆盖）**：触发只看「本回合有读记忆的工具调用」。只靠**注入摘要**（不调用任何工具）作答、或上一回合读过本回合接着用，都不会提醒——前者每回合都有注入，提醒它等于每回合插一条消息；后者与今天行为一致。若将来要补，改动点在 `memoryCitationReminderLLM.reminder` 的判定 7。
- **reviewer 要看**：`recordReminderAdoption` 的 `insertAt` 是 `len(msgs)`（请求末尾）；提醒正文里没有任何 `cited` 的断言式措辞（不能让模型编造引用）；`TurnMemoryReads` 没有新口径（真调 `recordOfToolCall`）；`runner.go` 的接线在 `summaryChain` 之后；batch 闸门在。
- **未做（留给后续）**：模型仍忽略提醒时数一数忽略率（`grep` 会话库里的 marker 后紧跟无引用调用的轮次）；`cited` 面板要把自述与派生分开的说法本计划不采用（owner 裁决 ②）。
- 回滚 = 回退本提交；无数据迁移，已冻结的记忆指令与会话 transcript 不受影响（已写的提醒消息仍在历史里，无害）。

## 评审记录（execute 前独立冷读门禁）

- **第 1 轮**（独立冷读 `plan`，基线 `730efd3b`，只读源码 + overlay 实跑，未写工作树）：**REVISE**，4 MAJOR + 3 MINOR，全部收到本版：
  - P602-01 MAJOR：`hasToolNamed` 已存在于 `pkg/run/orchestration_llm.go:3299`，照原计划再写一个会 `redeclared in this block` 编译失败（评审 overlay 实跑出来）→ 改为直接调用既有函数，并在 Done criteria 加 `grep -n "func hasToolNamed" pkg/run/*.go | wc -l` → 1。
  - P602-02 MAJOR：`grep -rn "MemoryCitationToolName" pkg/run/*.go` 在非测试代码 **0 命中**（`mergeCitationToolCalls` 走 `memory.CitationFromToolCalls`），原「Step 0 期望」与绑在一起的 STOP 条件会让守规矩的执行者当场停机 → 期望改为「只有测试夹具命中，非测试 0 命中」。
  - P602-03 MAJOR：Done criteria 的全仓 `git status --porcelain` 与含 `pkg/tui` 的 diff 恒红（peer 会话在改 `pkg/tui/recall_panel.go`/`recall_panel_test.go`/`render.go`）→ 命令改为带路径限定的 `git status --porcelain -- pkg/memory pkg/run plans`，diff 去掉 `pkg/tui` 并明写预期非空、不判红。
  - P602-04 MAJOR：记忆默认**开**（`pkg/config/config.go:181` `Memories: boolValue(f.Memories, true)`），空 `&appcfg.Root{}` 是「开」，原 identity 用例写法必红 → 给死 `&appcfg.Root{Features: appcfg.FeaturesSection{Memories: boolPtr(false)}}`（样板 `pkg/run/memory_llm_test.go:591`，`boolPtr` 见 `pkg/run/orchestration_llm_test.go:5011`）。
  - P602-05 MINOR：Done criteria 的 `grep -n "recordOfToolCall"` → 1 命中与计划自己的注释草稿矛盾（注释里也有该标识符）→ 改为 `grep -c "c.recordOfToolCall("` → 1。
  - P602-06 MINOR：「本方法不碰存储，只做纯推导」与事实相反——`read_file`/`shell` 分支经 `resolveFileToolPath` → `sessionWorkingDir` 会做一次 `SessionWorkingDir` 读库（`recall.go:918`，按 `cwds` 缓存、错误吞掉）→ 措辞与成本描述改正。
  - P602-07 MINOR：`memoryCitationReminderMaxPaths = 8` 的截断分支零覆盖 → 用例 1 补一条 9 路径断言。
  - 评审同时**实跑证实**（overlay，未落工作树）：`TurnMemoryReads` 按计划形状写到 `/tmp` 后 `go vet ./pkg/memory` exit 0；包装器去掉重复 helper 后 `go vet ./pkg/run` exit 0；`TestP602ReminderAppended`（追加 `len+1` 条、IsMeta user、正文形状、`sink.take()` 一条 `insertAt==len(base)`、调用方切片未被改、同回合第二请求不再追加）PASS、`TestP602NoCitationToolSilent` PASS、`TestP602IdentityDisabled` PASS、`TestP602IdentityZeroCfg` 印出 `identity=false (Empty=false)`；`pkg/run` fan-out = 15 且新文件不引入新包；链位核实：插入点在 `summaryChain`(:1064) 与 `r.summaryLLM`(:1069) 之后、`WrapRecoverableLLM`(:1156) 之下 → 只进会话链（含子代理/plan-mode），不进压缩摘要链与 /btw 旁问。

- **第 2 轮**（同一冷读者闭环复核，结论以本节为准；文件头 `Review rounds` 由写入钩子维护，可能落后于本节）：**APPROVE**——P602-01…07 逐条 CLOSED（评审亲跑判据复核：`grep -n "func hasToolNamed" pkg/run/*.go | wc -l` → 1；`grep -rn "MemoryCitationToolName" pkg/run/*.go | grep -v _test | wc -l` → 0，`mergeCitationToolCalls` 在 `memory_llm.go:591`、`CitationFromToolCalls` 在 `memory/citations.go:116`；修订后的两条 Done 判据实跑均为绿 [`git status --porcelain -- pkg/memory pkg/run plans` 只有规划文件、`git diff --stat 730efd3b -- frontend editors pkg/tool pkg/memory/instruction.go pkg/memory/citations.go` 为空]；`pkg/config/config.go:181` `Memories: boolValue(f.Memories, true)` 与 `pkg/run/memory_llm_test.go:591`、`orchestration_llm_test.go:5011` 两处样板在位；对按 Step 1 草稿写的临时文件跑 `grep -c "c.recordOfToolCall("` → 1；`recall.go:852/870/918/941` 的读库路径与「最多一次、吞错、不写」措辞一致；9 路径断言与文本形状自洽）。新增仅 1 条 MINOR（P602-08：计划头 `Review rounds: 0 / none` 与评审记录段矛盾——头部由写入钩子重置，以本节为准，无需再改）。本轮未重跑 overlay 编译（修订只改措辞与锚点，代码形状未动）；`./pkg/memory ./pkg/run ./pkg/architecture` 全量与 Step 5 真机验收仍未跑（计划未实施、且全量会被 peer 的 `pkg/tui` 改动污染），由执行器按 Done criteria 承担。

## Implementation Status（execute，基线 `730efd3b`，工作树在 `1744f29b` 之上未提交）

- 落地文件：`pkg/memory/turn_reads.go`（+113）+ `pkg/memory/turn_reads_test.go`（3 测试）、`pkg/run/citation_reminder.go`（+139）+ `pkg/run/citation_reminder_test.go`（8 测试）、`pkg/run/runner.go`（+8，一段接线在 `:1096`）；`plans/README.md` 状态行。**源码改动只在 Scope 内**，其余零改动。
- **文档化偏差（1 条，已接受）**：计划原写的新文件名 `pkg/run/memory_citation_reminder.go` / `memory_citation_reminder_test.go` 被既有架构门禁 `pkg/architecture/cache_test.go:1559` `TestFileNamesHaveAtMostTwoUnderscores` 拒绝（测试文件名 3 个下划线；注释写明「文件名是 concern 数，`_test` 不能吃名额」）→ 改名为 `pkg/run/citation_reminder.go` / `citation_reminder_test.go`（生产文件 1 个下划线、测试 2 个），**没有**动门禁、没有加例外；计划正文里的文件名同步改过。
- **Done 判据实测**（工作树实跑）：11 个新测试全 PASS（`./pkg/memory -run TurnMemoryReads` 3 个、`./pkg/run -run MemoryCitationReminder` 8 个）；全量 `./pkg/memory` ok 5.1s、`./pkg/run` ok 75.0s、`./pkg/architecture` ok 4.3s；`gofmt -l cmd pkg third_party plugins` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory ./pkg/run` exit 0；`grep -n "wrapMemoryCitationReminderLLM" pkg/run/runner.go` → 1 命中（`:1096`，`llmClient = …` 行）；`grep -c "TurnMemoryReads" pkg/memory/recall.go` → 0；`grep -c "c.recordOfToolCall(" pkg/memory/turn_reads.go` → 1；`grep -n "func hasToolNamed" pkg/run/*.go | wc -l` → 1；`git status --porcelain -- pkg/memory pkg/run plans` 只列出 Scope 的 7 个文件；`git diff --stat -- frontend editors pkg/tool pkg/memory/instruction.go pkg/memory/citations.go` → 空。
- **未跑（Step 5 真机验收）**：需要真实 `~/.forebrain` home + 真实模型的会话，本次执行没有开这种会话。要看的东西固定为两条：① 一个用工具读过记忆的回合里，作答那次请求的 transcript 尾部出现 `<system-reminder> Memory citation required: this turn you read memory files (…) …`；② 该轮 `cited ≥ 1`（TUI footer memories 读数或机器 recall 面板）。步 4 的单测证明不了模型服从率，这一条只能真跑。
- 提交状态：改动留在工作区未提交（`git log` 顶部 `1744f29b` 是 peer 会话的 tui 提交，不含本计划的文件）；是否合并/提交由 owner 决定。
