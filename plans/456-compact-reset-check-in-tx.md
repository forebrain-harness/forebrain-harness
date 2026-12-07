# 456：压缩边界的 reset 核对搬进写事务（关掉 454 Step 3 的 TOCTOU 窗口）

Status: DONE
Priority: P2
Depends on: 454 已落地（dev `397a42bd` 起）。

## Why

454 Step 3 让一次压缩在 `/clear` 之后不再把已清空的上下文以摘要形式复活，但核对做在
**事务外**：

- `pkg/assembly/service.go` 的 `persistCheckpoint` 先调 `SessionContextResetRowID`
  （一次裸读）比较 `resetRowID >= coveredRowID`，然后才调 `AppendCompactCheckpoint`
  —— 而后者自己另开一个写事务。
- `/clear` 写 cursor 的 `SetSessionContextResetToLatest`（`pkg/state/session_store.go`）
  是裸 `dbx.Exec`，不在任何事务里。
- 窗口：reset 的 `UPDATE` 落在「assembly 预读」与「边界事务提交」之间时，预读看到旧值，
  边界照样写入，`modelContextFloor` 的 `useProjection = boundaryID > resetID` 成立 →
  投影交给模型的是「已清空历史」的摘要。454 的执行记录写明了这个窗口。

owner 2026-12-06：「是否可以修复」→ 可以，且便宜；「孤儿行会不会越积越多」→ 不会
（见 Maintenance 的量级），不必加清理。本计划把核对搬进 `AppendCompactCheckpoint`
**已经在用的那个写事务**，与 454 Step 2 的条件写同形。

## Current state（已在 dev `d1db6dfa` 上核实）

```go
// pkg/assembly/service.go:852-858（事务外预读）
resetRowID, err := s.Sessions.SessionContextResetRowID(ctx, sid)
if err != nil { return Result{}, err }
if resetRowID > 0 && resetRowID >= coveredRowID {
    return Result{}, errors.New("compact: the context was cleared while summarizing; no checkpoint written")
}
// …
previousRowID, previous, err := s.Sessions.LatestCompactBoundary(ctx, sid)
// …
s.Sessions.AppendCompactCheckpoint(ctx, sid, text, state.CompactBoundaryPart{…}, previousRowID)

// pkg/state/session_store.go:3732-3782（写事务，已持有 SQLite 写锁 / MySQL 命名锁 / PG advisory lock）
tx, err := dbx.BeginTx(ctx, s.db, nil)
// ensureSession → compactBoundaryRowID(ctx, tx, …) → != expectPreviousBoundaryRowID → ErrCompactBoundaryMoved
// insertMessage → setCompactBoundarySQL → Commit
```

`AppendCompactCheckpoint` 只有一个生产调用方（`persistCheckpoint`）；测试调用方 6 个
文件（`pkg/state/compact_parts_test.go`、`action_service_test.go`、`message_sync_test.go`、
`session_store_test.go`、`pkg/run/orchestration_llm_test.go`、`pkg/gateway/api_extra_test.go`）。

## Approach

- `AppendCompactCheckpoint(ctx, sessionID, text, part, expectPreviousBoundaryRowID, coveredRowID int64)`：
  在同一个事务里、读完 boundary 之后，用 `tx` 读 `context_reset_message_id`
  （已有 `sessionContextResetRowID(ctx, q dbtx, sessionID)`，直接传 `tx`），
  `reset > 0 && reset >= coveredRowID` → 返回新错误 `ErrContextResetDuringCompact`，
  不写行、不写指针。`coveredRowID <= 0` 表示调用方不声明覆盖范围 → 不核对（保持既有
  测试调用方的行为）。
- `persistCheckpoint` 删掉事务外的预读，把 `coveredRowID` 传下去。
- 结果处理不变：`persistCheckpoint` 返回错误 → `run.fail` → 不发完成事件。
  `/clear` 之后那条 `context_compact_failed` 事件与今天一致。

为什么关得上：边界事务持写锁期间，reset 的 `UPDATE` 要么已提交（事务内读得到 → 拒绝），
要么排在后面（提交时 `LastTranscriptRowID` 已经是边界行 → `resetID >= boundaryID` →
`modelContextFloor` 让投影从 reset 起算，边界不生效）。两种顺序下摘要都不会成为当前上下文。

## Scope

In scope（只允许改这些）：
- `pkg/state/session_store.go`（`ErrContextResetDuringCompact`、`AppendCompactCheckpoint`
  签名 + 事务内核对）
- `pkg/assembly/service.go`（`persistCheckpoint` 删预读、传 `coveredRowID`；**并把
  `reportCompactProgress(…, CompactPhaseSaving)` 下移到写事务之前**——见 Step 3，否则
  交错测试拿不到红）
- 上述包的测试，以及因签名变化必须跟着改的测试调用方：
  `pkg/state/compact_parts_test.go`、`action_service_test.go`、`message_sync_test.go`、
  `session_store_test.go`、`pkg/run/orchestration_llm_test.go`、`pkg/gateway/api_extra_test.go`
  （只加一个实参，不改语义）

Out of scope（明确不动）：
- `SetSessionContextResetToLatest` 的写路径（不让 reset 走写事务）
- 任何清理/迁移（owner 裁决：孤儿边界行量级可忽略，不加清理）
- `pkg/architecture/**`、`pkg/tui/**`、`pkg/turn/**` 生产代码

## Baseline 与 drift check

基线：dev `d1db6dfa`。执行前：

```bash
git log --oneline -1
git status --porcelain pkg/state pkg/assembly pkg/run pkg/gateway
grep -n "func (s Service) persistCheckpoint" -A 72 pkg/assembly/service.go
grep -n "func (s \*SessionStore) AppendCompactCheckpoint" -A 50 pkg/state/session_store.go
grep -n "ErrCompactBoundaryMoved" pkg/state/session_store.go
grep -n "func (s \*SessionStore) sessionContextResetRowID" -A 22 pkg/state/session_store.go
grep -n "func TestCompactionDoesNotResurrectAClearedContext" -A 42 pkg/assembly/service_test.go
grep -rn "AppendCompactCheckpoint(" --include=*.go pkg | grep -v "func (s \*SessionStore)"
```

STOP 条件：`persistCheckpoint` 的事务外预读不在了（已被别的改动搬进事务）；或
`AppendCompactCheckpoint` 的条件写结构变了（不再是 `BeginTx → ensureSession →
compactBoundaryRowID(ctx, tx, …) → insert → setCompactBoundarySQL → Commit`）；
或 `sessionContextResetRowID` 不再接受 `dbtx`。

## Steps

### Step 1 — 事务内核对

`pkg/state/session_store.go`：

```go
// ErrContextResetDuringCompaction reports that a checkpoint was refused because
// the session's context was cleared while the compaction was summarizing: the
// boundary would sit after the reset cursor, so the projection would hand the
// model a summary of history the user had just cleared. Nothing is written.
var ErrContextResetDuringCompact = errors.New("compact refused: the context was cleared while summarizing")
```

`AppendCompactCheckpoint` 加 `coveredRowID int64` 形参，在 `ErrCompactBoundaryMoved`
核对之后、`insertMessage` 之前：

```go
if coveredRowID > 0 {
    resetRowID, err := s.sessionContextResetRowID(ctx, tx, sessionID)
    if err != nil { return err }
    if resetRowID > 0 && resetRowID >= coveredRowID {
        return ErrContextResetDuringCompact
    }
}
```

Check：`TestAppendCompactCheckpointRefusesAClearedContext`（`pkg/state/compact_parts_test.go`，
加进既有文件）：真实 store，写 3 行 → `AppendCompactCheckpoint(…, coveredRowID = 第 3 行 id)`；
先 `SetSessionContextResetToLatest` 再 append → `errors.Is(err, ErrContextResetDuringCompact)`，
`LatestCompactBoundary` 为 0、`ListAllMessages` 里没有 system 边界行；`coveredRowID = 0`
时不核对（既有测试调用方的行为）。

### Step 2 — assembly 侧删预读、传 coveredRowID

`pkg/assembly/service.go` 的 `persistCheckpoint`：删掉 `SessionContextResetRowID` 那段
预读与它的错误分支，把 `coveredRowID` 作为最后一个实参传给 `AppendCompactCheckpoint`。
其余（`LatestCompactBoundary` → `previousRowID`、窗口号计算、错误原样返回）不变。

既有测试 `TestCompactionDoesNotResurrectAClearedContext` 必须仍然绿：它的
`resetDuringSummaryLLM` 在摘要请求里做 reset，现在由事务内的核对拒绝，断言不变
（`ManualCompactSession` 返回错误、`LatestCompactBoundary == 0`、投影为空、
最后一条事件是 `context_compact_failed`）。

Check：`CGO_ENABLED=1 go test -tags fts5 ./pkg/assembly -run TestCompactionDoesNotResurrectAClearedContext -count=1`。

### Step 3 — 确定性复现 TOCTOU（这是本计划存在的理由）

**2026-12-06 修订**：原写法「用 `Sessions` 包装器覆写 `AppendCompactCheckpoint`」写不出来——
`Service.Sessions` 是具体类型 `*state.SessionStore`（`pkg/assembly/service.go:67`），Go 无法
为持有具体类型的调用方覆写被嵌入类型的方法；改成接口是超出本计划的生产结构改动。
执行者 STOP 正确。改用**两个读之间的真实交错**，不需要包装器也不需要时序：

`pkg/assembly/service_test.go` 加 `TestCompactionRefusesAClearThatLandsAfterThePrecheck`：
`Service.Sessions` 是真实的 `*state.SessionStore`，但 `Service.Events` 是接口（`event.Sink`），
而 `persistCheckpoint` 会发 `reportCompactProgress(ctx, savingPercent, event.CompactPhaseSaving)`
—— `compaction.publish` 在调用方 goroutine 里**同步**调 `sink.Publish`。
执行者第二轮 STOP 指出：这个事件今天发在 `service.go:845`，位于预读 `:852` **之前**，
钩子落在预读的错误一侧，修前也是绿、拿不到红。**所以本步包含一处生产代码微调**：
把 `reportCompactProgress(ctx, savingPercent, event.CompactPhaseSaving)` 从预读位置**下移**到
`LatestCompactBoundary` / 窗口号计算之后、`AppendCompactCheckpoint` 之前（Step 2 删掉预读
之后，它就在 `persistCheckpoint` 的末尾、紧贴写事务）。这一句移动在 In scope 的
`pkg/assembly/service.go` 里；行为差异只是 95% 的 "saving" 进度事件晚两次 store 读才发、
这两次读失败时不再发——可忽略，且「saving」本来就描述的是写边界这一步，下移反而更准确。

然后用一个记录型 sink，在收到**第一条** phase 为 `"saving"` 的
`RunEventContextCompactProgress`（`event.ContextCompactProgressPayload{Phase: "saving"}`，
解码 `RunEvent.Payload`）时执行 `sess.SetSessionContextResetToLatest(ctx, "s1")` 再照常记录
—— 这正是「预读已过、边界事务未开」的交错，由代码路径上的真实钩子触发，确定性、
三种方言都成立。

- 修前（Step 1 之前、**下移之后**跑这条）：返回 nil、`LatestCompactBoundary != 0`、
  投影里有 `"summary of the cleared history"` → FAIL。
- 修后：返回错误（`errors.Is(err, state.ErrContextResetDuringCompact)`）、
  `LatestCompactBoundary == 0`、投影为空。

Check：`CGO_ENABLED=1 go test -tags fts5 ./pkg/assembly -run 'TestCompactionRefusesAClearThatLandsAfterThePrecheck|TestCompactionDoesNotResurrectAClearedContext' -count=1`。
**执行者必须先在下移之后、Step 1 之前写出这条并跑出红**，否则 Step 1 的绿证明不了窗口被关上。

### Step 4 — 签名跟进

六个测试文件里的 `AppendCompactCheckpoint(` 调用各加一个实参（绝大多数传 `0`：
不声明覆盖范围，行为与今天一致）。`pkg/gateway/api_extra_test.go` 的 checkpoint 夹具
与 `pkg/state` 的并发测试（`TestConcurrentCompactionsWriteOneCheckpoint`）传 `0` 即可。

Check：`CGO_ENABLED=1 go vet -tags fts5 ./pkg/state/... ./pkg/assembly/... ./pkg/run/... ./pkg/gateway/...`。

### Step 5 — 门禁

**构建前置**：与 450–455 相同（复制 `third_party/pdfium`、`third_party/libtokenizers`、
`pkg/gateway/dist` 到 worktree，改 `pdfium.pc` 的 `prefix`，`CGO_LDFLAGS` 带
`-Wl,-rpath,$PDFIUM/lib`；先 `df -h /System/Volumes/Data`，低于 8 GiB 则 `go clean -cache`）。

```bash
gofmt -l cmd pkg third_party plugins
CGO_ENABLED=1 go vet -tags fts5 ./pkg/state/... ./pkg/assembly/... ./pkg/run/... ./pkg/gateway/...
CGO_ENABLED=1 go test -tags fts5 ./pkg/state ./pkg/assembly ./pkg/run ./pkg/gateway -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1
```

## Verification

- Step 3 的交错测试：修前红（边界写入、摘要进投影）、修后绿 —— 这是「窗口被关上」的
  唯一直接证据；`TestCompactionDoesNotResurrectAClearedContext` 保持绿。
- Step 1 的 store 级单测钉住 `ErrContextResetDuringCompact` 与「什么都不写」。
- 454 Step 2 的并发测试 `TestConcurrentCompactionsWriteOneCheckpoint` 仍绿（核对在它之后、
  不影响它的交错）。

## Done criteria

- `persistCheckpoint` 不再有事务外的 `SessionContextResetRowID` 预读；核对在
  `AppendCompactCheckpoint` 的写事务内（grep 复核）。
- `TestCompactionRefusesAClearThatLandsAfterThePrecheck` 修前红、修后绿。
- `TestCompactionDoesNotResurrectAClearedContext`、`TestConcurrentCompactionsWriteOneCheckpoint`、
  `TestAppendCompactCheckpointRefusesAClearedContext` 绿。
- 门禁全绿；改动只在 In scope；六个测试调用方只加实参。

## STOP conditions

- `AppendCompactCheckpoint` 的条件写结构变了，或 `sessionContextResetRowID` 不再接受 `dbtx`
  （无法在事务内读到 cursor）。
- 需要改 `SetSessionContextResetToLatest` 的写路径或加清理/迁移。
- 与别的会话在 `pkg/assembly/service.go` / `pkg/state/session_store.go` 的未提交改动冲突。

## Maintenance

- **不留孤儿行清理**（owner 2026-12-06）：第 2 种顺序下写入的边界行与今天所有历史边界行
  同类，投影永不选中它，下一次压缩的新边界把它彻底孤立；会话删除时
  `ON DELETE CASCADE` 一并清掉。量级：事故库 707,300 条消息里 56 条边界行共 1.69 MB、
  单条 30–200 KB；而触发条件是「压缩摘要」与「/clear」落在同一个几毫秒窗口。
- 以后给「边界写入」加新的前置条件，一律放进 `AppendCompactCheckpoint` 的事务里，
  不要在 `pkg/assembly` 做事务外预读 —— 这正是本计划修的形状。

## Implementation Status

**APPROVE（2026-12-06，tech lead 复核），已合并进 dev**

- 执行者：`zhipuai/glm-5.4`（effort max）。worktree
  `/Users/doudou/workspace/unionj-cloud/forebrain-harness/.worktrees/456-reset-check-in-tx`
  （分支 `456-reset-check-in-tx`，基点 `d1db6dfa`），提交 `cd488afa`
  `fix(assembly): refuse a checkpoint the context reset overtook`。按 owner 指令由我
  `--ff-only` 合并进 dev；`graph.json` 重新生成 `05ae5515`。worktree 与分支已删，未 push。
- **两次 STOP，均成立、均由我修订计划后解除**：
  1. 原写法「用 `Sessions` 包装器覆写 `AppendCompactCheckpoint`」写不出来——
     `Service.Sessions` 是具体类型 `*state.SessionStore`（`service.go:67`）。改为用
     `Service.Events`（`event.Sink` 接口）在 `CompactPhaseSaving` 进度事件里插入 reset。
  2. 该事件原来发在 `service.go:845`，位于预读 `:852` **之前**，而 `compaction.publish`
     同步调 `sink.Publish` —— 钩子落在预读的错误一侧，修前也绿、拿不到红。采纳执行者的
     方案 (a)：把 `reportCompactProgress(…, CompactPhaseSaving)` 一句下移到写事务之前
     （`LatestCompactBoundary` / 窗口号计算之后）。行为差异只是 95% "saving" 事件晚两次
     store 读才发、这两次读失败时不再发；"saving" 本来描述的就是写边界这一步。
- 落地内容（9 文件 +176 −38）：`state.ErrContextResetDuringCompact`；
  `AppendCompactCheckpoint(…, expectPreviousBoundaryRowID, coveredRowID)` 在写事务内、
  `ErrCompactBoundaryMoved` 核对之后、`insertMessage` 之前用 `tx` 读
  `context_reset_message_id` 比对；`persistCheckpoint` 删事务外预读、传 `coveredRowID`、
  saving 事件下移；25 处调用 +1 实参（测试传 `0`）。
- **我亲自复跑**（worktree 内）：
  - 5 条点名测试全 PASS（`TestCompactionRefusesAClearThatLandsAfterThePrecheck`、
    `TestCompactionDoesNotResurrectAClearedContext`、`TestConcurrentCompactionsPersistOneBoundary`、
    `TestConcurrentCompactionsWriteOneCheckpoint`、`TestAppendCompactCheckpointRefusesAClearedContext`）
  - 突变复核：只删掉事务内那段核对（保留签名）→ `TestCompactionRefusesAClearThatLandsAfterThePrecheck`
    FAIL，输出 `compaction error = <nil>, want ErrContextResetDuringCompact` /
    `boundary = 7 … want none` / `model context after the clear = 4 messages, want none` /
    `last event = context_compacted, want the compaction reported as failed`；恢复后干净
  - `gofmt` 空；`go vet ./pkg/state/... ./pkg/assembly/... ./pkg/run/... ./pkg/gateway/...` exit 0；
    `./pkg/state` `ok 5.334s`、`./pkg/assembly` `ok 2.508s`、`./pkg/gateway` `ok 11.118s`、
    `./pkg/run` `ok 50.609s`、`./pkg/architecture` `ok 1.838s`
  - 合并后主 checkout：architecture `ok 2.045s`、5 条点名测试 `ok`（assembly 0.704s / state 0.638s）、
    4 个目录 gofmt 净
- 偏差与判断（均判为可接受）：
  1. 生产代码多了一处计划原未列出的微调（saving 事件下移），已由 STOP 2 的修订纳入 In scope。
  2. 执行者指出 brief 的 env 行陷阱：`export PDFIUM=… PKG_CONFIG_PATH="$PDFIUM/…"` 写在
     **同一条** export 里时 `$PDFIUM` 还未展开，得到 `-L/lib -lpdfium -Wl,-rpath,/lib`；
     RED 那次就是在这个坏环境下跑的（assembly 二进制不引用 pdfium 符号所以仍能跑，
     但 `go test ./pkg/state` 报 `ld: library 'pdfium' not found`）。pdfium 链接不影响压缩逻辑，
     RED/GREEN 的行为证据不受影响；之后全部用显式 `$PWD` 路径。**以后派发 brief 的 env 行
     必须分两条 export。**
  3. `coveredRowID <= 0` 不核对是计划明文设计；两个生产调用方都传 `LastTranscriptRowID`，
     只有「没有任何落库 transcript 行的压缩」才会是 0。
  4. 顺带发现、未动：公开方法 `SessionStore.SessionContextResetRowID` 全仓已无调用方，
     doc 注释还在描述旧的「压缩提交前预读」角色——留作后续清理（一行删除 + 注释）。
