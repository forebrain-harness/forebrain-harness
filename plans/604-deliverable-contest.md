# Plan 604: coding 交付物不再认领同树其他会话的文件（文件工具播报收口到唯一漏斗；同根并发时 shell-only 路径交给 `present_files`，并以持久标记杜绝后续补扫回捞）

- **Generated and delivered by**: forebrain-harness review-plan 会话（2026-12-28；按 owner 当日两次裁定重写，替代同号原稿）
- **Review rounds**: 3
- **Last review conclusion**: APPROVE（独立冷读门禁：第 1 轮 REVISE 1 BLOCKER+2 MAJOR+6 MINOR → 持久标记方案；第 2 轮 REVISE 1 MAJOR+1 MINOR → 内存弃权优先与边界 ⑪；第 3 轮闭环 APPROVE，见文末「评审记录」）

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in the "STOP conditions" section occurs, stop and report — do not
> improvise. 所有改动以本文的 `BEGIN EDIT` / `BEGIN FILE` 块为准：每个块都是
> 在 `7d193fea` 干净克隆里实跑过测试的原文字节（见文末「评审记录」）。
>
> **Drift check (run first)**: 先执行下方「Git workflow」的前置块，再逐条跑
> Step 0 的锚点 grep。锚点全部命中 → 继续；任一不符 → STOP 并上报实际输出。
> 不要用 `git diff <sha> -- <整文件>` 判红：共享检出里并行会话的无关改动会让它非空。


## Status

- **Priority**: P1
- **Effort**: M–L
- **Risk**: MED（改三处：文件工具写入的播报位置；「本轮交付物」自动补漏规则；台账 `origin` 新增一个取值——**不动 schema、不迁移**（`origin` 是无 CHECK 的 TEXT 列，旧行照旧可读），但要再生 `sqlite_sql_snapshot.json` 并跑方言矩阵）
- **Depends on**: 324 / 330（交付物语义与轮末补漏）、180 / 186（shell 卡片的播报减法）；与 603 协同（603 先于或同批于 604 落地，见 Maintenance ⑩）
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28）；锚点行号取自 `git show 7d193fea:<path>`；同一组锚点在 dev tip `3d6939ce` 上逐条核过

## Owner decisions（2026-12-28，评审后两次裁定）

原稿的「跨会话台账争用剔除」被三个确定性反例证伪（见文末评审记录），owner 选定方案 A；第 1 轮独立冷读又查出「轮末补扫回捞」与残余，owner 选定 B（持久标记）。本计划的契约：

1. **源头收口**：`noteToolFileWrite` 只在 `(*State).recordFileChange` 里调用一次——所有 `write_file`/`edit_file`/`apply_patch` 写入与删除的唯一漏斗，放在 savepoint 判断**之前**；删掉 `attachTurnDiff` 与 move-source 两处旧播报。
2. **精确证据恒兜底**：本会话台账里 `Origin == "file_tool"` 的路径（**任何回合**的）**永远**自动补漏——它们只可能来自本会话及其子代理，不受并发影响。
3. **快照猜测不替模型做**：候选里存在「只有 shell 快照证据」的路径、且**同项目根的另一会话有 run 与本回合时间窗重叠**时，这些路径不自动进交付物卡片，交给模型 `present_files`（603 的提醒协同）。没有同根并发 → shell-only 路径照旧自动补漏（单会话体验零变化）。
4. **弃权要留痕（owner 2026-12-28 裁定 B）**：弃权时把该路径在本会话台账里的 `shell` 行改标为 `shell_contested`（新 origin 取值，`(*SessionStore).MarkShellContested`），对**所有终态**（done / failed / cancelled）都执行；之后的轮末补扫看到 `shell_contested` 行且没有 `file_tool` 行就不再认领——对端 run 结束后也不会回捞。本会话的文件工具之后真写了它，`file_tool` 行是精确证据，路径自动恢复可交付。
5. **接受的代价**：并行会话同根活跃期间，模型纯用 shell 产出、又忘了 `present_files` 的文件不自动进 fallback 卡片，且**之后也不会**自动补上（除非本会话的文件工具再写它）。

## Why this matters

coding 会话的轮末补漏 `collectTurnDeliverables`（`pkg/turn/deliverables.go:227`，只对 coding）的候选集＝本会话台账行（`FileChangesForRunTree`，`:301`）＋本回合各 run 的 shell 步骤 `ChangedFiles`（`:311-319`）；本回合候选 settle 完之后，done 回合还有**第二段「轮末补扫」**（`:432-447`）：`UndeliveredTrackedPaths(ctx, sid)` 把会话台账里所有未交付路径再 `settle` 一遍（它只返回路径、不带 origin）。shell 这一半来自**整棵工作树的前后快照对**（`pkg/tool/shell_diff.go:1496`），唯一的减法表是共享 tool-writes 账本 `toolWritesBetween`（`pkg/tool/tool_writes.go:163`），而它只收文件工具的播报——别的会话用 shell 写出的文件（以及外部编辑器、构建工具）不在表里，于是被记进本会话 `fb_file_changes`（`origin=shell`），再登成 `origin=fallback` 交付物（`:400`），本回合没登的下一回合由补扫登。

真实库只读复核（2026-12-28）：`cli-4910b1d4…` 以 `origin=shell` 记了另一个会话写的 `plans/603-present-files-reminder.md` 并两次登成 fallback；本项目近 448 条 fallback 交付物里，51 条与本回合窗口内**其他会话**的台账行重叠（24 条对端有 `file_tool` 行、27 条只有对端 `shell` 行）。

为什么原稿的「争用剔除」不成立（三条，均已用测试复现）：
- 对端 `shell` 行的 `created_at_ms` 是**命令窗口的开始时间** `beforeAtMs`（`shell_diff.go:2024`），不是写入时间；用 `created_at_ms >= 回合起点` 过滤会漏掉「命令在我方回合开始前起跑、却在我方回合内写文件」的对端 shell。
- 把对端同样被污染的 `shell` 行当作者证据是循环论证：两个 shell 窗口重叠时双方都只快照到同一路径，规则会把**双方自己的真成品**都剔掉。
- 时间窗是「回合起点 → 轮末」：对端在我方 shell 结束 **9 分钟后**才写的文件也会剔掉我方成品。

shell 快照对**无法区分两个并发写者**——这是取证方式的极限。本计划只做能证明的事：文件工具的写在源头被正确减掉；交付层只对「文件工具行」无条件兜底，对「纯快照证据」在同根并发时不猜，并把「不猜」记进台账，免得之后的补扫替它猜。

## Current state（全部摘录来自 `7d193fea`）

- **文件工具的台账漏斗**：`(*State).recordFileChange`（`pkg/tool/state.go:2040-2052`）是 `file_tools.go:1195/1456/2080/2122/2130/2140` 六处 `recordFileChange` 调用的唯一入口。它先判 `savepointEnabled`，再把行交给 `FileChangeRecorder().RecordFileChange`。
- **播报的现状**：`noteToolFileWrite`（`pkg/tool/tool_writes.go:90`，文档注释自称「the one place every file-writing tool passes through」）实际只在 `attachTurnDiff`（`pkg/tool/workspace.go:31`）与 move-source 特判（`pkg/tool/file_tools.go:2115`）被调用；`attachTurnDiff` 在 `output == nil` 或 `event.Build` 出错时**先返回、不播报**（`workspace.go:19-32`）。既有守卫：`TestToolWritesLedgerCoversEveryFileToolPath`（`pkg/tool/tool_writes_test.go:23`）用真实 handler 跑 8 条路径并断言全部出现在 `toolWritesBetween`；`TestAttachTurnDiff`（`pkg/tool/request_permissions_test.go:4232`）只断言 `turn_diff` 字段。
- **台账行**：`RecordFileChanges` 把空 `Origin` 归一成 `"file_tool"`、拒绝空路径（`pkg/state/rewind.go:285-292`）；`origin` 列是无 CHECK 的 `TEXT NOT NULL DEFAULT 'file_tool'`（`schema.sql:154`）→ 新取值不需要 schema 变更或迁移；`FileChangesForRunTree` 外层谓词 `WHERE session_id=?`（`:187`、`:390`），子代理的行盖的是会话 id（`pkg/run/subagent.go:1934`、`pkg/run/supervisor.go:199`、`pkg/tool/state.go:2028`）→ **本会话的 `file_tool` 行只可能来自本会话及其子代理**；`AllFileChanges`（`:337`）读本会话全部行。`origin` 的取值没有任何展示侧消费者（全仓 grep：只有 state/turn/tool 的写入与判定）。
- **轮末补漏**：候选收集 `:288-319`、`sort.Strings(candidates)` `:327`、`settle` `:333`（本回合候选在任何终态都 settle）、`deliverablePathExcluded(label)` `:356`、`AddArtifact(Origin: fallback)` `:400`、补扫 `if endedNormally {…UndeliveredTrackedPaths…}` `:432-447`（`UndeliveredTrackedPaths` 的 SQL 在 `pkg/state/artifact_store.go:184-203`）；三个终态分支都调用它（`pkg/turn/submit.go:278/294/323`）；整段跑在 `turnDeliverableTimeout = 10s` 的 ctx 下（`:44`、`:262`）；`root` 在 `:274` 已规范化，`canonicalDeliverablePath`（`:109`）＝`EvalSymlinks` 失败则 `Clean`。
- **可复用的现成查询（零新读 SQL）**：`ListSessionsRecent`（`pkg/state/session_store.go:1631`：排除 cron/subagent 来源、要求会话已有消息、`ORDER BY updated_at DESC LIMIT`，走 `idx_fb_sessions_agent_updated`）；`ListRunsBySession`（`pkg/state/runrt.go:2172`：`ORDER BY updated_at DESC, created_at DESC LIMIT`，走 `idx_fb_runs_session`，排序右半用临时 B 树；`Run{ID, SessionID, ParentRunID, Status, CreatedAt, UpdatedAt}` 秒级，`:89-99`；`SetStatus` 每次都写 `updated_at=now`（`:1677-1700`）；`CreateRun` 保证一个会话至多一个活的主 run（`:778-783`））；`SessionProjectScope`（`pkg/state/artifact_store.go:436`，项目根在会话出生时冻结）。
- **`waiting_action` 与 reaper**：`ReapAbandonedRuns` 的选择 SQL 排除带 wait 行的 run（`runrt.go:668` `AND NOT EXISTS (SELECT 1 FROM fb_run_waits w WHERE w.run_id=fb_runs.id)`）——停在审批上的 run（含 owner 已死的）不会被回收，直到用户处理审批；而停泊中的 run 并不在写文件。所以「活跃到 now」只该给 `running`。
- **生产接线（可选接口断言在生产成立）**：`Deps.RunRT` 是 `*state.RunStore`（`pkg/run/runner.go:187`）；gateway `runSvc := h.Deps.RunRT` → `turn.WithRunEventStore(runSvc)`（`pkg/gateway/serve_run.go:98, :120`）；TUI `turn.WithRunEventStore(env.Deps.RunRT)`（`pkg/tui/notify.go:1848`）；全仓只有这两处生产接线。
- **SQL 快照守卫**：`TestSQLiteStatementsUnchanged`（`pkg/architecture/sqlite_sql_test.go:22`）把 `dbx.SQL{SQLite: <字面量>}` 与直接传给 `Exec/Query` 的字面量都收进 `pkg/architecture/testdata/sqlite_sql_snapshot.json`；新增字面量必须同步快照（`go run ./scripts/sqlite-sql-snapshot -out …`；快照在 `3d6939ce` 比 `7d193fea` 多 4 条会话速率语句，本计划的插入块两版都恰好命中一次）。本计划的 `UPDATE fb_file_changes SET origin='shell_contested' …` 是三方言 `dbx.SQL` 字面量。
- **方言矩阵**：`scripts/test-db.sh` 按 `engine_arms` 正则选测试跑 MySQL/PG（`./pkg/state` 行 `Dialect|Schema|Open|…|Artifact|…`，`./pkg/turn` 行 `Session|…|Approval`）；新 state 用例名含 `Artifact`、turn 行加 `DeliverableConcurrent`，否则矩阵腿选不中它们。`all` 会先跑全仓 `./...`，并需要本机有 `mysql:8.0`/`postgres:14` 镜像。
- **测试夹具**：`newDeliverableEnv`（`pkg/turn/submit_test.go:1273`）、`env.submitCodingTurn(t, outcome, prepare(parent))`（`:1425`，每次调用为本会话新建一个主 run；上一回合的 run 已终态）、`env.appendShellStep(runID, changed...)`（`:1808`）、`env.write`（`:1299`）、`rowsOf`（`:1856`）。`fb_file_changes.run_id` 无外键（合成 run id 合法）；`ListSessionsRecent` 只列**已有消息**的会话。
- **环境事实**（本轮实测）：`pkg/tool`、`pkg/turn`、`pkg/state` 依赖 `pkg/pdf`（cgo）；`third_party/pdfium/`、`third_party/libtokenizers/`、`pkg/gateway/dist/*` 是 gitignored；`third_party/silk` 是跟踪源码。

## Commands you will need

```bash
# 每个命令块自带的前导（shell 变量不跨块保留；每块都要带）。
# FOREBRAIN_HOME 必须是临时目录：绝不能继承指向真实安装的环境变量（FOREBRAIN.md House rules）。
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export FOREBRAIN_HOME="$(mktemp -d)"
export CGO_ENABLED=1
```

```bash
# 块 A：gofmt（只看本计划文件）
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export FOREBRAIN_HOME="$(mktemp -d)"
export CGO_ENABLED=1
gofmt -l pkg/tool/state.go pkg/tool/workspace.go pkg/tool/file_tools.go pkg/tool/tool_writes.go pkg/tool/state_test.go pkg/state/rewind.go pkg/state/rewind_test.go pkg/turn/deliverables.go pkg/turn/submit_test.go
# 块 B：vet
go vet -tags fts5 ./pkg/state ./pkg/turn ./pkg/tool
# 块 C：pkg/tool 焦点（1 个新用例 + 6 个既有漏斗/卡片减法用例 = 7）
go test -tags fts5 ./pkg/tool -run '^(TestRecordFileChangeAnnouncesBeforeSavepointGate|TestToolWritesLedgerCoversEveryFileToolPath|TestToolWritesLedgerIgnoresEntriesOutsideTheWindow|TestAttachTurnDiff|TestShellCardDoesNotClaimAFileAnotherToolWrote|TestShellCardDoesNotClaimAFileAnotherProcessWrote|TestShellCardStillClaimsWhatTheCommandWrote)$' -count=1 -v 2>&1 | tee /tmp/p604-tool.log | grep -E '^(--- FAIL|ok|FAIL)'
echo "PASS=$(grep -c '^--- PASS: ' /tmp/p604-tool.log) NOTESTS=$(grep -c 'no tests to run' /tmp/p604-tool.log)"
# 块 D：pkg/state 新用例（1）＋ pkg/turn 焦点（11）
go test -tags fts5 ./pkg/state -run '^TestMarkShellContestedArtifactOrigin$' -count=1 -v 2>&1 | tee /tmp/p604-state.log | grep -E '^(--- FAIL|ok|FAIL)'
echo "PASS=$(grep -c '^--- PASS: ' /tmp/p604-state.log)"
go test -tags fts5 ./pkg/turn -run '^TestDeliverableConcurrent' -count=1 -v 2>&1 | tee /tmp/p604-turn.log | grep -E '^(--- FAIL|ok|FAIL)'
echo "PASS=$(grep -c '^--- PASS: ' /tmp/p604-turn.log) NOTESTS=$(grep -c 'no tests to run' /tmp/p604-turn.log)"
# 块 E：既有交付物回归（基线实测 4 条，改动前后不变）
go test -tags fts5 ./pkg/turn -run '^TestSubmit(OfficeTurnRegistersNoFallbackArtifacts|KeepsModelPresentedArtifacts|CodingTurnRegisters.*)$' -count=1 -v 2>&1 | tee /tmp/p604-reg.log | grep -E '^(--- FAIL|ok|FAIL)'
echo "PASS=$(grep -c '^--- PASS: ' /tmp/p604-reg.log)"
# 块 F：全量（受影响包；每包一次调用，-count=1 禁缓存）
go test -tags fts5 ./pkg/state -count=1
go test -tags fts5 ./pkg/turn -count=1
go test -tags fts5 ./pkg/tool -count=1
go test -tags fts5 ./pkg/architecture -count=1
# 块 G：快照交叉核对（生成器输出必须与提交的快照逐字节相同）
go run ./scripts/sqlite-sql-snapshot -out /tmp/p604-snap.json >/dev/null && cmp /tmp/p604-snap.json pkg/architecture/testdata/sqlite_sql_snapshot.json && echo SNAPSHOT_IN_SYNC
# 块 H：方言矩阵（改了 pkg/state 的 house rule）；Docker/镜像不可用时如实上报未跑并写原因，不要跳过不说
bash scripts/test-db.sh check
bash scripts/test-db.sh up && bash scripts/test-db.sh all && bash scripts/test-db.sh down
```

期望：块 A 无输出；块 B exit 0；块 C 末行 `PASS=7 NOTESTS=0`；块 D `PASS=1` 与 `PASS=11 NOTESTS=0`；块 E `PASS=4`；块 F 四行 `ok`；块 G 输出 `SNAPSHOT_IN_SYNC`；块 H `check` 输出 `engine arms: 13 rows, every package with arms listed`，`up && all && down` exit 0。`./pkg/tool` 在高负载下的计时类抖动处理同 603（`TestShellLedgerCancelledCommandStillRecorded`、`TestStandaloneShellDiffBudgetOnManyFiles`）：只红它们 → 单独 `-count=3` 重跑全 PASS 视为环境抖动并上报两次输出，不要改测试。

## Scope

**In scope**（只许改这些）：
- `pkg/tool/state.go`、`pkg/tool/workspace.go`、`pkg/tool/file_tools.go`、`pkg/tool/tool_writes.go`（播报收口；Edit 1–4）
- `pkg/tool/state_test.go`（新用例 `TestRecordFileChangeAnnouncesBeforeSavepointGate`；Edit 5–6）
- `pkg/state/rewind.go`（`ShellContestedOrigin` 常量、`MarkShellContested`、`FileChange.Origin` 文档；Edit 7–8）
- `pkg/state/rewind_test.go`（新用例 `TestMarkShellContestedArtifactOrigin`；Edit 9–10）
- `pkg/turn/deliverables.go`（并发探测、整账本分类、打标、候选与补扫跳过；Edit 11–15）
- `pkg/turn/submit_test.go`（夹具 `projectID` 字段 + 11 个用例与辅助；Edit 16–19）
- `scripts/test-db.sh`（`./pkg/turn` 引擎行加 `DeliverableConcurrent`；Edit 20）
- `pkg/architecture/testdata/sqlite_sql_snapshot.json`（收录新 UPDATE 字面量；Edit 21，由生成器输出原样固化）
- `plans/README.md`：本计划的状态行

**Out of scope**（不要碰）：
- `pkg/state/schema.sql`、`schema_mysql.sql`、`schema_postgres.sql`、任何迁移与索引（`origin` 列无 CHECK，新取值零 schema 变更）
- `pkg/state/artifact_store.go`（`UndeliveredTrackedPaths` 不改：补扫的跳过在 Go 侧按 `abstained` 集合做）
- `pkg/tool/shell_diff.go`、`pkg/tool/shell_tool.go`（卡片与台账的窗口认领口径不动：卡片的 over-report 是 `tool_writes.go:1-27` 写明的取舍）
- `present_files` 的 handler/描述（`pkg/tool/artifacts.go`）、`registry.go`、`pkg/tool/testdata`、artifacts 展示、三端 UI、`agent/*DeliveryPrompt`
- `pkg/architecture/testdata/graph.json`（不新增包、不新增跨包 import）
- 被污染的历史 `fb_file_changes` 行与历史 fallback 交付物（不清理、不回滚）

## Git workflow

- 派发进 `.worktrees/<short-kebab-name>`（主检出的 git worktree，从 **HEAD** 切出；基线 `7d193fea` 之后 dev 已前进到 `3d6939ce`，本计划的 21 个 find 在两者上都恰好命中一次）；**先跑前置块**。
- **派发者前置**：`plans/604-deliverable-contest.md` 与它在 `plans/README.md` 的索引行在 `7d193fea`/`3d6939ce` 里都**尚未提交**（主检出里是 `??`/` M`）。从 HEAD 切出的 worktree 里没有它们，执行器会撞到自己的 STOP——派发前先把两者提交或拷入 worktree。
- 执行者核对：`grep -cF '604-deliverable-contest](604-deliverable-contest.md)' plans/README.md` → `1`；为 `0` → **STOP** 上报。
- 不 push、不合并；改动默认留在 worktree 未提交，除非派发者要求提交。要求提交时：`fix(deliverables): stop claiming other sessions' shell writes and mark contested rows`，正文 `Why/What/Verification` + `Executed-by:`，`git commit -s`。
- 漂移检查按 **Step 0 的内容锚点**：`pkg/state/runrt.go` 等文件在基线之后有并行会话的改动（已随 `3d6939ce` 进入 dev，与本计划无关），行号会漂，锚点以内容为准。

### 前置块（新 worktree 自举；每个计划各自执行一次）

```bash
# 仅在 .worktrees/<name> 这类新 worktree 里需要：gitignored 的原生依赖与前端构建产物不在版本库里。
# `git worktree list` 的第一行是主检出；在主检出里直接执行时 MAIN == 当前目录，下面全是空操作。
MAIN="$(git worktree list | head -1 | awk '{print $1}')"
for d in pdfium libtokenizers; do
  if [ ! -e "third_party/$d" ] && [ -d "$MAIN/third_party/$d" ]; then ln -s "$MAIN/third_party/$d" "third_party/$d"; fi
done
if [ ! -e pkg/gateway/dist/index.html ] && [ -f "$MAIN/pkg/gateway/dist/index.html" ]; then
  mkdir -p pkg/gateway/dist && cp -R "$MAIN/pkg/gateway/dist/." pkg/gateway/dist/
fi
if [ -e "third_party/pdfium/$(go env GOOS)_$(go env GOARCH)/pdfium.pc" ] \
   && [ -e "third_party/libtokenizers/$(go env GOOS)_$(go env GOARCH)" ] \
   && [ -f pkg/gateway/dist/index.html ]; then echo PREREQ_OK; else echo PREREQ_MISSING; fi
```

期望输出 `PREREQ_OK`。输出 `PREREQ_MISSING` → **STOP**：worktree 缺原生依赖/前端产物，报告派发者（主检出里 `make pdfium libtokenizers` 与 `make ui` 可重建，不要在新 worktree 里联网重拉）。

## Steps

### Step 0: 锚点核实（不做修改）

```bash
grep -rn 'noteToolFileWrite(' pkg/tool/*.go | grep -v _test | wc -l      # → 3（workspace.go:31 调用、file_tools.go:2115 调用、tool_writes.go:90 定义）
grep -c 'noteToolFileWrite(' pkg/tool/state.go                              # → 0
grep -cF 'func (s *State) recordFileChange(ctx context.Context, c state.FileChange) {' pkg/tool/state.go   # → 1
grep -cF 'output["turn_diff"] = summary' pkg/tool/workspace.go             # → 1
grep -cF 'noteToolFileWrite(abs, time.Now())' pkg/tool/file_tools.go       # → 1
grep -c '^func (s \*SessionStore) AllFileChanges(' pkg/state/rewind.go      # → 1
grep -c 'ShellContestedOrigin\|MarkShellContested' pkg/state/rewind.go     # → 0（尚未加）
grep -cF 'func (s *RunStore) ListRunsBySession(ctx context.Context, sessionID string, limit int) ([]Run, error) {' pkg/state/runrt.go   # → 1
grep -cF 'func (s *SessionStore) ListSessionsRecent(ctx context.Context, limit int) ([]SessionSummary, error) {' pkg/state/session_store.go   # → 1
grep -cF 'func (s *SessionStore) SessionProjectScope(ctx context.Context, sessionID string) (projectType, projectRoot string, err error) {' pkg/state/artifact_store.go   # → 1
grep -cF 'runSvc := h.Deps.RunRT' pkg/gateway/serve_run.go                  # → 1
grep -cF 'turn.WithRunEventStore(runSvc)' pkg/gateway/serve_run.go          # → 1
grep -cF 'turn.WithRunEventStore(env.Deps.RunRT)' pkg/tui/notify.go         # → 1
grep -rl '^func TestDeliverableConcurrent' pkg/turn/*_test.go | wc -l        # → 0
grep -c '^func TestRecordFileChangeAnnouncesBeforeSavepointGate' pkg/tool/state_test.go   # → 0
grep -c '^func TestMarkShellContestedArtifactOrigin' pkg/state/rewind_test.go            # → 0
grep -c '^func (s \*Service) hasConcurrentProjectRun(' pkg/turn/deliverables.go           # → 0
grep -c 'if rows, err := changes.FileChangesForRunTree(ctx, sid, runID); err != nil {' pkg/turn/deliverables.go   # → 1
grep -c 'artifacts.UndeliveredTrackedPaths(ctx, sid)' pkg/turn/deliverables.go            # → 1
grep -cF '"./pkg/turn|Session|Scheduler|Rewind|Events|Batch|Approval"' scripts/test-db.sh   # → 1
grep -c "UPDATE fb_file_changes SET origin='shell_contested'" pkg/architecture/testdata/sqlite_sql_snapshot.json   # → 0
```

全部相符 → 继续。`noteToolFileWrite(` 非 3 行（尤其 `state.go` 已有调用＝有人做过）、`ShellContestedOrigin`/`MarkShellContested` 已存在、任一现成查询的签名变了（可选接口断言会静默失效）、生产接线任一条不为 1 → **STOP** 并贴出实际输出。`grep -c` 计数为 0 时退出码是 1，属预期，不要因此中断。

### Step 1: 源头收口——文件工具写入只在 `recordFileChange` 播报一次（`pkg/tool`）

<!-- BEGIN EDIT 1 pkg/tool/state.go -->
#### Edit 1（`pkg/tool/state.go`）：Announce every file-tool write in recordFileChange before savepoint gate

找到（基线中恰好 1 处）：
```go
// recordFileChange reports one file-tool write to the recorder, stamped with
// the conversation, run, step and anchor message the context carries. A state
// with no recorder, a non-gated conversation, or a context with no
// conversation records nothing. The write itself already landed, so a failed
// ledger append is not turned into a failed tool call.
func (s *State) recordFileChange(ctx context.Context, c state.FileChange) {
	if !s.savepointEnabled(ctx) {
		return
	}
```

替换为：
```go
// recordFileChange announces one file-tool write to the shared tool-writes
// ledger and, when savepoints are on, records it to the file-change ledger
// stamped with the conversation, run, step and anchor message the context
// carries. The announcement runs before the savepoint gate so a concurrent
// shell window in any process of this user subtracts the write even when this
// conversation records no ledger rows. A state with no recorder or a context
// with no conversation still announces; it records no ledger row. The write
// itself already landed, so a failed ledger append is not turned into a failed
// tool call.
func (s *State) recordFileChange(ctx context.Context, c state.FileChange) {
	noteToolFileWrite(c.Path, time.Now())
	if !s.savepointEnabled(ctx) {
		return
	}
```
<!-- END EDIT 1 pkg/tool/state.go -->

<!-- BEGIN EDIT 2 pkg/tool/workspace.go -->
#### Edit 2（`pkg/tool/workspace.go`）：Remove noteToolFileWrite from attachTurnDiff

找到（基线中恰好 1 处）：
```go
	output["turn_diff"] = summary
	// One call == one tool just finished changing this path: the announcement
	// a concurrent shell card subtracts from its own window — in any forebrain
	// process of this user, not just this one (plan 186).
	noteToolFileWrite(absPath, time.Now())
}
```

替换为：
```go
	output["turn_diff"] = summary
	// The tool-writes announcement lives in (*State).recordFileChange, the one
	// funnel every file-tool write passes through; rendering a diff does not.
}
```
<!-- END EDIT 2 pkg/tool/workspace.go -->

<!-- BEGIN EDIT 3 pkg/tool/file_tools.go -->
#### Edit 3（`pkg/tool/file_tools.go`）：Remove move-source special-case noteToolFileWrite

找到（基线中恰好 1 处）：
```go
				// The moved-from path never reaches attachTurnDiff — the entry
				// below carries only the destination — so announce it here: a
				// concurrent shell card, in this process or another, must not
				// claim this deletion (plans 180, 186).
				noteToolFileWrite(abs, time.Now())
```

替换为：
```go
				// The moved-from deletion is announced by the recordFileChange
				// call below (the tool-writes funnel covers deletions too).
```
<!-- END EDIT 3 pkg/tool/file_tools.go -->

<!-- BEGIN EDIT 4 pkg/tool/tool_writes.go -->
#### Edit 4（`pkg/tool/tool_writes.go`）：Update noteToolFileWrite doc comment to recordFileChange funnel

找到（基线中恰好 1 处）：
```go
// noteToolFileWrite records that a tool (not a shell command) wrote absPath at
// at. Called from the one place every file-writing tool passes through.
```

替换为：
```go
// noteToolFileWrite records that a file tool (not a shell command) wrote or
// deleted absPath at at. Its one production caller is (*State).recordFileChange,
// the funnel every file-tool write passes through.
```
<!-- END EDIT 4 pkg/tool/tool_writes.go -->

**Verify**:

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export FOREBRAIN_HOME="$(mktemp -d)"
export CGO_ENABLED=1
grep -rn 'noteToolFileWrite(' pkg/tool/*.go | grep -v _test          # → 恰好 2 行：state.go 的调用、tool_writes.go 的定义
grep -c 'noteToolFileWrite(' pkg/tool/workspace.go pkg/tool/file_tools.go   # → 两个文件都是 0（退出码 1 属预期）
gofmt -l pkg/tool/state.go pkg/tool/workspace.go pkg/tool/file_tools.go pkg/tool/tool_writes.go   # → 无输出
go vet -tags fts5 ./pkg/tool                                             # → exit 0
```

### Step 2: 漏斗守卫用例（`pkg/tool/state_test.go`）

<!-- BEGIN EDIT 5 pkg/tool/state_test.go -->
#### Edit 5（`pkg/tool/state_test.go`）：Import state package in state_test.go

找到（基线中恰好 1 处）：
```go
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/testkit"
```

替换为：
```go
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/testkit"
```
<!-- END EDIT 5 pkg/tool/state_test.go -->

<!-- BEGIN EDIT 6 pkg/tool/state_test.go -->
#### Edit 6（`pkg/tool/state_test.go`）：Append TestRecordFileChangeAnnouncesBeforeSavepointGate

找到（基线中恰好 1 处）：
```go
	if err := st.GuardWrite(ctx, filepath.Join(link, "rules.json")); err == nil {
		t.Fatal("GuardWrite must refuse a symlink leading into operator rule files")
	}
}
```

替换为：
```go
	if err := st.GuardWrite(ctx, filepath.Join(link, "rules.json")); err == nil {
		t.Fatal("GuardWrite must refuse a symlink leading into operator rule files")
	}
}

func TestRecordFileChangeAnnouncesBeforeSavepointGate(t *testing.T) {
	t.Setenv(toolWriteDirEnv, t.TempDir())
	st := NewState(t.TempDir())
	ctx := context.Background()
	if st.savepointEnabled(ctx) {
		t.Fatal("fixture precondition: context without project root must be non-savepoint")
	}
	target := filepath.Join(t.TempDir(), "created.go")
	removed := filepath.Join(t.TempDir(), "removed.go")
	start := time.Now().Add(-time.Second)
	st.recordFileChange(ctx, state.FileChange{Path: target, Origin: "file_tool"})
	st.recordFileChange(ctx, state.FileChange{Path: removed, Origin: "file_tool", Deleted: true})
	got := toolWritesBetween(start, time.Now().Add(time.Second))
	for _, path := range []string{target, removed} {
		if _, ok := got[resolveForLedger(path)]; !ok {
			t.Fatalf("tool-writes ledger missing %s: %v", path, got)
		}
	}
}
```
<!-- END EDIT 6 pkg/tool/state_test.go -->

**Verify**（Commands 块 C 原样）：末行 `PASS=7 NOTESTS=0`。既有 `TestToolWritesLedgerCoversEveryFileToolPath` 必须仍然 PASS——它用真实 handler 证明 8 条文件工具路径（含删除与移动的源和目标）在收口后仍全部播报；新用例证明 **savepoint 关闭的上下文**（`NewState` + `context.Background()`，用例先断言 `savepointEnabled` 为假防空过）里直接调 `recordFileChange` 也播报写入与删除。

### Step 3: 持久标记的存储侧（`pkg/state/rewind.go`、`rewind_test.go`）

<!-- BEGIN EDIT 7 pkg/state/rewind.go -->
#### Edit 7（`pkg/state/rewind.go`）：Add ShellContestedOrigin and MarkShellContested after AllFileChanges

找到（基线中恰好 1 处）：
```go
func (s *SessionStore) AllFileChanges(ctx context.Context, sessionID string) ([]FileChangeRow, error) {
	return s.queryFileChanges(ctx, dbx.SQL{
		SQLite:   changedFileColumns + changedFileFromSQLite + ` ORDER BY created_at_ms ASC, id ASC`,
		MySQL:    changedFileColumns + changedFileFromSQLite + ` ORDER BY created_at_ms ASC, id ASC`,
		Postgres: changedFileColumns + changedFileFromPostgres + ` ORDER BY created_at_ms ASC, id ASC`,
	}, strings.TrimSpace(sessionID))
}
```

替换为：
```go
func (s *SessionStore) AllFileChanges(ctx context.Context, sessionID string) ([]FileChangeRow, error) {
	return s.queryFileChanges(ctx, dbx.SQL{
		SQLite:   changedFileColumns + changedFileFromSQLite + ` ORDER BY created_at_ms ASC, id ASC`,
		MySQL:    changedFileColumns + changedFileFromSQLite + ` ORDER BY created_at_ms ASC, id ASC`,
		Postgres: changedFileColumns + changedFileFromPostgres + ` ORDER BY created_at_ms ASC, id ASC`,
	}, strings.TrimSpace(sessionID))
}

// ShellContestedOrigin is the origin of a shell ledger row the turn-end
// deliverable top-up abstained from: when the row would have been auto-claimed,
// another session's run overlapped the turn in the same project root, and a
// whole-tree snapshot cannot say whose write it was. The row stays exactly as
// recorded for rewind; only deliverables stop treating it as this
// conversation's work. A file_tool row for the same path is exact authorship
// evidence and makes the path deliverable again.
const ShellContestedOrigin = "shell_contested"

var markShellContestedSQL = dbx.SQL{
	SQLite:   `UPDATE fb_file_changes SET origin='shell_contested' WHERE session_id=? AND path=? AND origin='shell'`,
	MySQL:    `UPDATE fb_file_changes SET origin='shell_contested' WHERE session_id=? AND path=? AND origin='shell'`,
	Postgres: `UPDATE fb_file_changes SET origin='shell_contested' WHERE session_id=$1 AND path=$2 AND origin='shell'`,
}

// MarkShellContested rewrites every shell row of path in the conversation to
// ShellContestedOrigin. Rows of another origin are left alone.
func (s *SessionStore) MarkShellContested(ctx context.Context, sessionID, path string) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("mark shell contested: session store unavailable")
	}
	_, err := s.db.ExecContext(ctx, markShellContestedSQL.For(dbx.DialectOf(s.db)),
		strings.TrimSpace(sessionID), strings.TrimSpace(path))
	return err
}
```
<!-- END EDIT 7 pkg/state/rewind.go -->

<!-- BEGIN EDIT 8 pkg/state/rewind.go -->
#### Edit 8（`pkg/state/rewind.go`）：Document the new origin value on FileChange.Origin

找到（基线中恰好 1 处）：
```go
	// Origin says what wrote the row: "file_tool" or "shell". Empty reads as
	// "file_tool".
	Origin string

```

替换为：
```go
	// Origin says what wrote the row: "file_tool" or "shell", or
	// ShellContestedOrigin once the deliverable top-up abstained from a shell
	// row. Empty reads as "file_tool".
	Origin string

```
<!-- END EDIT 8 pkg/state/rewind.go -->

<!-- BEGIN EDIT 9 pkg/state/rewind_test.go -->
#### Edit 9（`pkg/state/rewind_test.go`）：Import path/filepath in rewind_test.go

找到（基线中恰好 1 处）：
```go
	"fmt"
	"strings"
	"testing"
```

替换为：
```go
	"fmt"
	"path/filepath"
	"strings"
	"testing"
```
<!-- END EDIT 9 pkg/state/rewind_test.go -->

<!-- BEGIN EDIT 10 pkg/state/rewind_test.go -->
#### Edit 10（`pkg/state/rewind_test.go`）：Append TestMarkShellContestedArtifactOrigin

找到（基线中恰好 1 处）：
```go
	literal, err := store.ListVisibleUserMessagesPage(ctx, "s1", "100%", 20, 0)
	require.NoError(t, err)
	require.Len(t, literal, 1)
	require.Equal(t, "discount 100% off", literal[0].Content)
}
```

替换为：
```go
	literal, err := store.ListVisibleUserMessagesPage(ctx, "s1", "100%", 20, 0)
	require.NoError(t, err)
	require.Len(t, literal, 1)
	require.Equal(t, "discount 100% off", literal[0].Content)
}

func TestMarkShellContestedArtifactOrigin(t *testing.T) {
	ctx := context.Background()
	db, err := OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	store := NewSessionStore(db, "main")
	require.NoError(t, store.Ensure(ctx, "s-a", "s-a"))
	require.NoError(t, store.Ensure(ctx, "s-b", "s-b"))
	rec := func(sid, path, origin string) {
		require.NoError(t, store.RecordFileChange(ctx, FileChange{SessionID: sid, Path: path, Origin: origin}))
	}
	rec("s-a", "/w/shell.txt", "shell")
	rec("s-a", "/w/tool.txt", "file_tool")
	rec("s-b", "/w/shell.txt", "shell")
	require.NoError(t, store.MarkShellContested(ctx, "s-a", "/w/shell.txt"))
	origins := func(sid string) map[string]string {
		rows, err := store.AllFileChanges(ctx, sid)
		require.NoError(t, err)
		out := map[string]string{}
		for _, row := range rows {
			out[row.Path] = row.Origin
		}
		return out
	}
	got := origins("s-a")
	require.Equal(t, ShellContestedOrigin, got["/w/shell.txt"], "the conversation's shell row is marked")
	require.Equal(t, "file_tool", got["/w/tool.txt"], "a file-tool row is exact evidence and stays")
	require.Equal(t, "shell", origins("s-b")["/w/shell.txt"], "another session's rows are untouched")
	require.NoError(t, store.MarkShellContested(ctx, "s-a", "/w/tool.txt"))
	require.Equal(t, "file_tool", origins("s-a")["/w/tool.txt"], "marking never rewrites a file-tool row")
}
```
<!-- END EDIT 10 pkg/state/rewind_test.go -->

**Verify**:

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export FOREBRAIN_HOME="$(mktemp -d)"
export CGO_ENABLED=1
grep -c '^const ShellContestedOrigin = "shell_contested"$' pkg/state/rewind.go   # → 1
grep -c '^func (s \*SessionStore) MarkShellContested(' pkg/state/rewind.go                # → 1
grep -c '^func TestMarkShellContestedArtifactOrigin' pkg/state/rewind_test.go             # → 1
gofmt -l pkg/state/rewind.go pkg/state/rewind_test.go                                      # → 无输出
go vet -tags fts5 ./pkg/state                                                              # → exit 0
go test -tags fts5 ./pkg/state -run '^TestMarkShellContestedArtifactOrigin$' -count=1 -v 2>&1 | grep -E '^(--- FAIL|ok|FAIL)'   # → ok
```

新用例钉住四件事：本会话的 `shell` 行被改标；同路径的 `file_tool` 行不动；**别的会话**的行不动；对 `file_tool` 路径调用标记不会改写它。

### Step 4: 快照守卫同步（`pkg/architecture/testdata/sqlite_sql_snapshot.json`）

<!-- BEGIN EDIT 21 pkg/architecture/testdata/sqlite_sql_snapshot.json -->
#### Edit 21（`pkg/architecture/testdata/sqlite_sql_snapshot.json`）：Snapshot the new mark-shell-contested statement (generated by go run ./scripts/sqlite-sql-snapshot)

找到（基线中恰好 1 处）：
```json
  "SELECT value_json FROM fb_mcp_oauth WHERE project_key = ? AND server_name = ?",
  "UPDATE fb_leases SET expires_at_ms=? WHERE name=? AND holder=?",
```

替换为：
```json
  "SELECT value_json FROM fb_mcp_oauth WHERE project_key = ? AND server_name = ?",
  "UPDATE fb_file_changes SET origin='shell_contested' WHERE session_id=? AND path=? AND origin='shell'",
  "UPDATE fb_leases SET expires_at_ms=? WHERE name=? AND holder=?",
```
<!-- END EDIT 21 pkg/architecture/testdata/sqlite_sql_snapshot.json -->

**Verify**（Commands 块 G 原样）：输出 `SNAPSHOT_IN_SYNC`；且 `go test -tags fts5 ./pkg/architecture -run '^TestSQLiteStatementsUnchanged$' -count=1` → `ok`。这个块是 `go run ./scripts/sqlite-sql-snapshot` 在应用了 Step 3 的树上生成的原样输出（只多这一行，按排序落在 `fb_mcp_oauth` 与 `fb_leases` 两条之间；`7d193fea` 与 `3d6939ce` 两版快照里邻居行相同）。

### Step 5: 轮末补漏分层、打标与补扫跳过（`pkg/turn/deliverables.go`）

<!-- BEGIN EDIT 11 pkg/turn/deliverables.go -->
#### Edit 11（`pkg/turn/deliverables.go`）：Add optional interfaces and scan bounds

找到（基线中恰好 1 处）：
```go
type deliverableChangeSource interface {
	FileChangesForRunTree(ctx context.Context, sessionID, runID string) ([]state.FileChangeRow, error)
	RunTreeIDs(ctx context.Context, sessionID, runID string) ([]string, error)
}
```

替换为：
```go
type deliverableChangeSource interface {
	FileChangesForRunTree(ctx context.Context, sessionID, runID string) ([]state.FileChangeRow, error)
	RunTreeIDs(ctx context.Context, sessionID, runID string) ([]string, error)
}

// deliverableSessionListSource is the optional slice the concurrency probe uses
// to list recently updated primary sessions of this store's agent.
type deliverableSessionListSource interface {
	ListSessionsRecent(ctx context.Context, limit int) ([]state.SessionSummary, error)
}

// deliverableSessionRunsSource is the optional slice read off the run store to
// inspect one candidate session's recent primary runs.
type deliverableSessionRunsSource interface {
	ListRunsBySession(ctx context.Context, sessionID string, limit int) ([]state.Run, error)
}

// deliverableSessionLedgerSource is the optional slice the top-up reads the
// conversation's whole ledger through: a file_tool row from any turn is exact
// authorship evidence, a shell_contested row a shell claim it already abstained
// from.
type deliverableSessionLedgerSource interface {
	AllFileChanges(ctx context.Context, sessionID string) ([]state.FileChangeRow, error)
}

// deliverableContestedMarker is the optional slice the top-up marks the shell
// rows it abstains from.
type deliverableContestedMarker interface {
	MarkShellContested(ctx context.Context, sessionID, path string) error
}

const (
	// deliverableConcurrentSessionScan caps how many recent sessions the
	// concurrency probe inspects (ListSessionsRecent orders by updated_at DESC).
	deliverableConcurrentSessionScan = 50
	// deliverableSessionRunScan caps how many recent runs per candidate session
	// the probe reads. Subagent runs share the primary's session_id and are
	// updated more recently, so the primary run can sit behind many of them.
	deliverableSessionRunScan = 500
)
```
<!-- END EDIT 11 pkg/turn/deliverables.go -->

<!-- BEGIN EDIT 12 pkg/turn/deliverables.go -->
#### Edit 12（`pkg/turn/deliverables.go`）：Insert hasConcurrentProjectRun helper (running runs end at now; parked runs end at parking time)

找到（基线中恰好 1 处）：
```go
// CollectRunDeliverables settles one run's coding deliverables now: the turn-end
```

替换为：
```go
// hasConcurrentProjectRun reports whether another primary session bound to the
// same project root holds a primary run whose lifetime overlaps
// [sinceSec, nowSec]. It reuses only existing store queries (no new SQL): recent
// sessions from ListSessionsRecent, their recent runs from ListRunsBySession,
// and the session's birth project root from SessionProjectScope.
//
// A missing optional interface or a failed read returns false (fail open: the
// turn's deliverability is not broken by a failed concurrency probe). A running
// run is treated as ending at nowSec rather than at its last status write, so a
// long in-flight turn is never missed by a stale updated_at. A run parked on an
// approval is writing nothing: it ends at its parking time (SetStatus stamps
// updated_at then), so a parked peer does not silence other sessions for as
// long as the approval waits.
func (s *Service) hasConcurrentProjectRun(ctx context.Context, sid, root string, sinceSec, nowSec int64) bool {
	sessions, ok := s.sessionStore.(deliverableSessionListSource)
	if !ok || sessions == nil {
		return false
	}
	runs, ok := s.runEventStore.(deliverableSessionRunsSource)
	if !ok || runs == nil {
		return false
	}
	scope, ok := s.sessionStore.(deliverableScopeSource)
	if !ok || scope == nil {
		return false
	}
	summaries, err := sessions.ListSessionsRecent(ctx, deliverableConcurrentSessionScan)
	if err != nil {
		slog.WarnContext(ctx, "concurrent deliverable session scan not read", "session", sid, "err", err)
		return false
	}
	for _, sum := range summaries {
		peerID := strings.TrimSpace(sum.ID)
		if peerID == "" || peerID == sid {
			continue
		}
		peerRuns, err := runs.ListRunsBySession(ctx, peerID, deliverableSessionRunScan)
		if err != nil {
			slog.WarnContext(ctx, "concurrent deliverable run scan not read", "session", sid, "peer", peerID, "err", err)
			return false
		}
		for _, pr := range peerRuns {
			if strings.TrimSpace(pr.ParentRunID) != "" {
				continue
			}
			endSec := pr.UpdatedAt
			if pr.Status == state.RunStatusRunning {
				endSec = nowSec
			}
			if pr.CreatedAt > nowSec || endSec < sinceSec {
				continue
			}
			// A session's project root is fixed at birth, so the first
			// overlapping primary run decides for the whole session.
			_, peerRoot, err := scope.SessionProjectScope(ctx, peerID)
			if err == nil && strings.TrimSpace(peerRoot) != "" && canonicalDeliverablePath(peerRoot) == root {
				return true
			}
			break
		}
	}
	return false
}

// CollectRunDeliverables settles one run's coding deliverables now: the turn-end
```
<!-- END EDIT 12 pkg/turn/deliverables.go -->

<!-- BEGIN EDIT 13 pkg/turn/deliverables.go -->
#### Edit 13（`pkg/turn/deliverables.go`）：Document concurrency rule in collectTurnDeliverables comment

找到（基线中恰好 1 处）：
```go
// collectTurnDeliverables is the turn-end top-up itself: every tracked change
// the turn made that the conversation does not already hold as this version is
// registered as a fallback deliverable of the run. The turn is more than the
```

替换为：
```go
// collectTurnDeliverables is the turn-end top-up itself: every tracked change
// the turn made that the conversation does not already hold as this version is
// registered as a fallback deliverable of the run — except shell-snapshot-only
// paths while another session's run overlaps this one in the same project
// root, which are left to the model's present_files rather than guessed by
// snapshot, and whose shell rows are marked so a later sweep never claims them.
// The turn is more than the
```
<!-- END EDIT 13 pkg/turn/deliverables.go -->

<!-- BEGIN EDIT 14 pkg/turn/deliverables.go -->
#### Edit 14（`pkg/turn/deliverables.go`）：Classify the whole ledger, mark contested shell rows, build candidates from non-abstained paths

找到（基线中恰好 1 处）：
```go
	if rows, err := changes.FileChangesForRunTree(ctx, sid, runID); err != nil {
		slog.WarnContext(ctx, "turn deliverable ledger not read", "session", sid, "run_id", runID, "err", err)
	} else {
		for _, row := range rows {
			if row.Deleted {
				continue
			}
			addPath(row.Path)
		}
	}
	runIDs, err := changes.RunTreeIDs(ctx, sid, runID)
	if err != nil {
		slog.WarnContext(ctx, "turn deliverable run tree not read", "session", sid, "run_id", runID, "err", err)
	}
	for _, id := range runIDs {
		for _, path := range shellChangedPaths(ctx, events, id, since) {
			addPath(path)
		}
	}
```

替换为：
```go
	// The conversation's whole ledger classifies every path the top-up may
	// touch: a file_tool row from any turn is exact authorship evidence (owner
	// 2026-12-05: a stopped turn's file-tool writes are topped up by the next
	// turn that ends done), a shell_contested row a shell claim the top-up
	// already abstained from. session_id on these rows is this conversation's
	// own (subagents stamp the conversation id), so a file_tool row can only
	// be ours.
	oursFileTool := make(map[string]struct{})
	abstained := make(map[string]struct{})
	if ledger, ok := s.sessionStore.(deliverableSessionLedgerSource); ok && ledger != nil {
		if all, err := ledger.AllFileChanges(ctx, sid); err != nil {
			slog.WarnContext(ctx, "turn deliverable ledger origins not read", "session", sid, "run_id", runID, "err", err)
		} else {
			for _, row := range all {
				if row.Deleted {
					continue
				}
				key := canonicalDeliverablePath(row.Path)
				switch row.Origin {
				case "file_tool":
					oursFileTool[key] = struct{}{}
					delete(abstained, key)
				case state.ShellContestedOrigin:
					if _, exact := oursFileTool[key]; !exact {
						abstained[key] = struct{}{}
					}
				}
			}
		}
	}
	// This turn's shell evidence: ledger rows and shell-step reports whose path
	// has no file_tool row anywhere. RecordFileChanges normalizes an empty
	// Origin to "file_tool", so a stored origin is "file_tool", "shell" or
	// shell_contested. A fresh shell row clears an older abstention: the path
	// is judged again by this turn's concurrency.
	var ledgerRows []state.FileChangeRow
	if rows, err := changes.FileChangesForRunTree(ctx, sid, runID); err != nil {
		slog.WarnContext(ctx, "turn deliverable ledger not read", "session", sid, "run_id", runID, "err", err)
	} else {
		ledgerRows = rows
	}
	turnShell := make(map[string]string)
	for _, row := range ledgerRows {
		if row.Deleted || row.Origin != "shell" {
			continue
		}
		key := canonicalDeliverablePath(row.Path)
		if _, exact := oursFileTool[key]; !exact {
			turnShell[key] = row.Path
			delete(abstained, key)
		}
	}
	runIDs, err := changes.RunTreeIDs(ctx, sid, runID)
	if err != nil {
		slog.WarnContext(ctx, "turn deliverable run tree not read", "session", sid, "run_id", runID, "err", err)
	}
	var shellSteps []string
	for _, id := range runIDs {
		shellSteps = append(shellSteps, shellChangedPaths(ctx, events, id, since)...)
	}
	shellOnlySteps := make([]string, 0, len(shellSteps))
	for _, path := range shellSteps {
		if _, exact := oursFileTool[canonicalDeliverablePath(path)]; !exact {
			shellOnlySteps = append(shellOnlySteps, path)
		}
	}
	// Shell-only evidence comes from whole-tree snapshot pairs that cannot tell
	// our command's writes from a concurrent session's. While another session's
	// run overlaps this turn in the same project root the top-up abstains from
	// it — on every turn outcome, since the ledger rows outlive the turn — and
	// marks the shell rows, so the sweep a later done turn makes never claims
	// them either. A path our own file tool writes later is exact again.
	if (len(turnShell) > 0 || len(shellOnlySteps) > 0) &&
		s.hasConcurrentProjectRun(ctx, sid, root, since.Unix(), time.Now().Unix()) {
		marker, _ := s.sessionStore.(deliverableContestedMarker)
		for key, spelling := range turnShell {
			// Abstain in memory first: a row this turn cannot mark is still
			// not delivered by this turn; only the mark outlives it.
			abstained[key] = struct{}{}
			if marker == nil {
				continue
			}
			if err := marker.MarkShellContested(ctx, sid, spelling); err != nil {
				slog.WarnContext(ctx, "turn deliverable contested row not marked", "session", sid, "path", spelling, "err", err)
			}
		}
		for _, path := range shellOnlySteps {
			abstained[canonicalDeliverablePath(path)] = struct{}{}
		}
	}
	for _, row := range ledgerRows {
		if row.Deleted {
			continue
		}
		if _, skip := abstained[canonicalDeliverablePath(row.Path)]; skip {
			continue
		}
		addPath(row.Path)
	}
	for _, path := range shellSteps {
		if _, skip := abstained[canonicalDeliverablePath(path)]; skip {
			continue
		}
		addPath(path)
	}
```
<!-- END EDIT 14 pkg/turn/deliverables.go -->

<!-- BEGIN EDIT 15 pkg/turn/deliverables.go -->
#### Edit 15（`pkg/turn/deliverables.go`）：Earlier-path sweep skips abstained paths

找到（基线中恰好 1 处）：
```go
			sort.Strings(earlier)
			for _, path := range earlier {
				if _, inTurn := paths[canonicalDeliverablePath(path)]; inTurn {
					continue
				}
```

替换为：
```go
			sort.Strings(earlier)
			for _, path := range earlier {
				key := canonicalDeliverablePath(path)
				if _, inTurn := paths[key]; inTurn {
					continue
				}
				if _, skip := abstained[key]; skip {
					// A shell claim the top-up abstained from stays abstained,
					// whatever the concurrency looks like now.
					continue
				}
```
<!-- END EDIT 15 pkg/turn/deliverables.go -->

**Verify**:

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export FOREBRAIN_HOME="$(mktemp -d)"
export CGO_ENABLED=1
grep -c '^func (s \*Service) hasConcurrentProjectRun(' pkg/turn/deliverables.go   # → 1
grep -c '\.ListSessionsRecent(' pkg/turn/deliverables.go                        # → 1
grep -c '\.ListRunsBySession(' pkg/turn/deliverables.go                         # → 1
grep -c '\.AllFileChanges(' pkg/turn/deliverables.go                            # → 1
grep -c '\.MarkShellContested(' pkg/turn/deliverables.go                        # → 1
grep -c '\.SessionProjectScope(' pkg/turn/deliverables.go                       # → 2（既有 deliverableScope 一处 + 本计划一处）
grep -c 'if _, skip := abstained\[key\]; skip {' pkg/turn/deliverables.go       # → 1（补扫里的跳过）
gofmt -l pkg/turn/deliverables.go                                               # → 无输出
go vet -tags fts5 ./pkg/turn                                                    # → exit 0
```

规则一句话：先读整账本分类（`file_tool`＝任何回合的精确证据；`shell_contested`＝已弃权）；本回合只有 shell 证据的路径（台账 `shell` 行或 shell 步骤报告）在**同根另一会话 run 与本回合重叠**时弃权——把台账 `shell` 行改标 `shell_contested`（所有终态都做），候选与补扫都跳过 `abstained` 集合；`file_tool` 路径永远不弃权。补扫里 `abstained` 的判断就是「对端结束后也不回捞」的全部依据。

### Step 6: 行为测试（`pkg/turn/submit_test.go`，11 个顶层测试）

<!-- BEGIN EDIT 16 pkg/turn/submit_test.go -->
#### Edit 16（`pkg/turn/submit_test.go`）：Import dbx in submit_test.go

找到（基线中恰好 1 处）：
```go
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/telemetry"

```

替换为：
```go
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
	"github.com/forebrain-harness/forebrain-harness/pkg/telemetry"

```
<!-- END EDIT 16 pkg/turn/submit_test.go -->

<!-- BEGIN EDIT 17 pkg/turn/submit_test.go -->
#### Edit 17（`pkg/turn/submit_test.go`）：Add projectID field to deliverableEnv

找到（基线中恰好 1 处）：
```go
type deliverableEnv struct {
	projects *state.ProjectStore
	sessions *state.SessionStore
	runs     *state.RunStore
	root     string
	session  string
	runID    string
}

```

替换为：
```go
type deliverableEnv struct {
	projects  *state.ProjectStore
	sessions  *state.SessionStore
	runs      *state.RunStore
	projectID string
	root      string
	session   string
	runID     string
}

```
<!-- END EDIT 17 pkg/turn/submit_test.go -->

<!-- BEGIN EDIT 18 pkg/turn/submit_test.go -->
#### Edit 18（`pkg/turn/submit_test.go`）：Set projectID in newDeliverableEnv

找到（基线中恰好 1 处）：
```go
	return &deliverableEnv{projects: projects, sessions: sessions, runs: &state.RunStore{DB: db}, root: root, session: sid, runID: run.ID}

```

替换为：
```go
	return &deliverableEnv{projects: projects, sessions: sessions, runs: &state.RunStore{DB: db}, projectID: p.ID, root: root, session: sid, runID: run.ID}

```
<!-- END EDIT 18 pkg/turn/submit_test.go -->

<!-- BEGIN EDIT 19 pkg/turn/submit_test.go -->
#### Edit 19（`pkg/turn/submit_test.go`）：Append 10 DeliverableConcurrent tests and helpers

找到（基线中恰好 1 处）：
```go
func rowsOf(t *testing.T, path string) string {
	t.Helper()
	sum, _, _, _, _, _, err := hashArtifactFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return sum
}
```

替换为：
```go
func rowsOf(t *testing.T, path string) string {
	t.Helper()
	sum, _, _, _, _, _, err := hashArtifactFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return sum
}

func (e *deliverableEnv) openConcurrentPeer(t *testing.T, sid, projectID string) *state.Run {
	t.Helper()
	ctx := context.Background()
	if err := e.sessions.EnsureAt(ctx, sid, sid, state.SessionBirth{ProjectID: projectID}); err != nil {
		t.Fatal(err)
	}
	// ListSessionsRecent only lists sessions that already hold a message.
	if err := e.sessions.AppendMessageSequence(ctx, sid, []llm.Message{llm.UserMessage(llm.Text("peer turn"))}, "", ""); err != nil {
		t.Fatal(err)
	}
	// The row is created the way a live turn creates it (status running); it
	// carries no owner lease or heartbeat, so the system's own liveness rule
	// would already call it abandoned — the top-up only reads its status.
	run, err := e.runs.CreateRun(ctx, sid, "peer work")
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func (e *deliverableEnv) backdateConcurrentRun(t *testing.T, runID string, createdSec, updatedSec int64) {
	t.Helper()
	if _, err := e.runs.DB.ExecContext(context.Background(),
		dbx.Rebind(dbx.DialectOf(e.runs.DB), `UPDATE fb_runs SET created_at=?, updated_at=? WHERE id=?`),
		createdSec, updatedSec, runID); err != nil {
		t.Fatal(err)
	}
}

func (e *deliverableEnv) backdateConcurrentSessionTouch(t *testing.T, sessionID string, updatedSec int64) {
	t.Helper()
	if _, err := e.runs.DB.ExecContext(context.Background(),
		dbx.Rebind(dbx.DialectOf(e.runs.DB), `UPDATE fb_sessions SET updated_at=? WHERE id=?`),
		updatedSec, sessionID); err != nil {
		t.Fatal(err)
	}
}

func (e *deliverableEnv) backdateConcurrentLedgerRow(t *testing.T, path string, createdMs int64) {
	t.Helper()
	if _, err := e.runs.DB.ExecContext(context.Background(),
		dbx.Rebind(dbx.DialectOf(e.runs.DB), `UPDATE fb_file_changes SET created_at_ms=? WHERE session_id=? AND path=?`),
		createdMs, e.session, path); err != nil {
		t.Fatal(err)
	}
}

func recordConcurrentShellWrite(t *testing.T, e *deliverableEnv, runID, path string) {
	t.Helper()
	if err := e.appendShellStep(runID, path); err != nil {
		t.Fatal(err)
	}
	if err := e.sessions.RecordFileChange(context.Background(), state.FileChange{
		SessionID: e.session, RunID: runID, Path: path, Origin: "shell",
	}); err != nil {
		t.Fatal(err)
	}
}

func recordConcurrentOriginRow(t *testing.T, e *deliverableEnv, sid, runID, path, origin string) {
	t.Helper()
	if err := e.sessions.RecordFileChange(context.Background(), state.FileChange{
		SessionID: sid, RunID: runID, Path: path, Origin: origin,
	}); err != nil {
		t.Fatal(err)
	}
}

func concurrentFallbackRelSet(rows []state.Artifact) map[string]int {
	out := map[string]int{}
	for _, r := range rows {
		if r.Origin == state.ArtifactOriginFallback {
			out[r.RelPath]++
		}
	}
	return out
}

func assertShellRowsContested(t *testing.T, e *deliverableEnv, path string) {
	t.Helper()
	rows, err := e.sessions.AllFileChanges(context.Background(), e.session)
	if err != nil {
		t.Fatal(err)
	}
	marked := 0
	for _, row := range rows {
		if row.Path != path || row.Deleted {
			continue
		}
		if row.Origin != state.ShellContestedOrigin {
			t.Fatalf("row for %s still has origin %q, want %q", path, row.Origin, state.ShellContestedOrigin)
		}
		marked++
	}
	if marked == 0 {
		t.Fatalf("no ledger row for %s", path)
	}
}

func TestDeliverableConcurrentActivePeerDropsShellOnlyKeepsOwnFileTool(t *testing.T) {
	env := newDeliverableEnv(t, state.ProjectTypeCoding)
	peerRun := env.openConcurrentPeer(t, "s-peer", env.projectID)
	if peerRun.Status != state.RunStatusRunning {
		t.Fatalf("fixture: peer run status = %q, want running", peerRun.Status)
	}
	peerFile := env.write(t, "plans/peer.md", "peer content")
	shellOnly := env.write(t, "out/shell-only.md", "shell out")
	mineFileTool := env.write(t, "src/mine.go", "package main\n")
	rows, _ := env.submitCodingTurn(t, nil, func(parent *state.Run) error {
		recordConcurrentShellWrite(t, env, parent.ID, peerFile)
		recordConcurrentOriginRow(t, env, "s-peer", peerRun.ID, peerFile, "file_tool")
		recordConcurrentShellWrite(t, env, parent.ID, shellOnly)
		recordConcurrentOriginRow(t, env, env.session, parent.ID, mineFileTool, "file_tool")
		// Even when a shell window also listed mine.go, our file_tool row wins.
		return env.appendShellStep(parent.ID, mineFileTool)
	})
	fb := concurrentFallbackRelSet(rows)
	if fb["plans/peer.md"] != 0 || fb["out/shell-only.md"] != 0 {
		t.Fatalf("concurrent shell-only paths must not be auto-topped-up: fallback=%v rows=%+v", fb, rows)
	}
	if len(rows) != 1 || rows[0].RelPath != "src/mine.go" || rows[0].Origin != state.ArtifactOriginFallback {
		t.Fatalf("own file_tool row must still be topped up: rows=%+v", rows)
	}
}

func TestDeliverableConcurrentNoPeerRunKeepsShellOnly(t *testing.T) {
	env := newDeliverableEnv(t, state.ProjectTypeCoding)
	shellOnly := env.write(t, "out/shell-only.md", "shell out")
	rows, _ := env.submitCodingTurn(t, nil, func(parent *state.Run) error {
		recordConcurrentShellWrite(t, env, parent.ID, shellOnly)
		return nil
	})
	if len(rows) != 1 || rows[0].RelPath != "out/shell-only.md" || rows[0].Origin != state.ArtifactOriginFallback {
		t.Fatalf("solo shell output must still be topped up: rows=%+v", rows)
	}
}

func TestDeliverableConcurrentOtherProjectPeerKeepsShellOnly(t *testing.T) {
	env := newDeliverableEnv(t, state.ProjectTypeCoding)
	otherRoot := t.TempDir()
	otherProj, err := env.projects.Create(context.Background(), state.CreateProjectInput{
		Name: "other", Root: otherRoot, ProjectType: state.ProjectTypeCoding,
	})
	if err != nil {
		t.Fatal(err)
	}
	env.openConcurrentPeer(t, "s-peer-other", otherProj.ID)
	_, peerRoot, err := env.sessions.SessionProjectScope(context.Background(), "s-peer-other")
	if err != nil || peerRoot == "" || canonicalDeliverablePath(peerRoot) == canonicalDeliverablePath(env.root) {
		t.Fatalf("fixture: peer must belong to a different project root: peerRoot=%q err=%v", peerRoot, err)
	}
	shellOnly := env.write(t, "out/shell-only.md", "shell out")
	rows, _ := env.submitCodingTurn(t, nil, func(parent *state.Run) error {
		recordConcurrentShellWrite(t, env, parent.ID, shellOnly)
		return nil
	})
	if len(rows) != 1 || rows[0].RelPath != "out/shell-only.md" {
		t.Fatalf("peer in another project must not suppress our shell output: rows=%+v", rows)
	}
}

func TestDeliverableConcurrentFinishedEarlierRunKeepsShellOnly(t *testing.T) {
	env := newDeliverableEnv(t, state.ProjectTypeCoding)
	peerRun := env.openConcurrentPeer(t, "s-peer", env.projectID)
	if err := env.runs.SetStatus(context.Background(), peerRun.ID, state.RunStatusDone); err != nil {
		t.Fatal(err)
	}
	shellOnly := env.write(t, "out/shell-only.md", "shell out")
	rows, _ := env.submitCodingTurn(t, nil, func(parent *state.Run) error {
		// Peer run ended 5 minutes before our run began; peer session's own
		// updated_at stays recent (now), proving the probe checks run windows.
		env.backdateConcurrentRun(t, peerRun.ID, parent.CreatedAt-600, parent.CreatedAt-300)
		recordConcurrentShellWrite(t, env, parent.ID, shellOnly)
		return nil
	})
	if len(rows) != 1 || rows[0].RelPath != "out/shell-only.md" {
		t.Fatalf("peer run finished before our turn must not suppress shell output: rows=%+v", rows)
	}
}

func TestDeliverableConcurrentModelPresentedPathUntouched(t *testing.T) {
	env := newDeliverableEnv(t, state.ProjectTypeCoding)
	env.openConcurrentPeer(t, "s-peer", env.projectID)
	delivered := env.write(t, "out/model.md", "final")
	rows, _ := env.submitCodingTurn(t, nil, func(parent *state.Run) error {
		recordConcurrentShellWrite(t, env, parent.ID, delivered)
		if _, err := env.sessions.AddArtifact(context.Background(), state.Artifact{
			SessionID: env.session, RunID: parent.ID, Path: delivered,
			RelPath: "out/model.md", Name: "model.md", Kind: "document",
			SHA256: rowsOf(t, delivered), Origin: state.ArtifactOriginModel,
		}); err != nil {
			return err
		}
		return nil
	})
	if len(rows) != 1 || rows[0].Origin != state.ArtifactOriginModel || rows[0].RelPath != "out/model.md" {
		t.Fatalf("model's own present_files rows must be untouched: rows=%+v", rows)
	}
}

func TestDeliverableConcurrentOldSessionTouchWithLiveRunStillBlocks(t *testing.T) {
	env := newDeliverableEnv(t, state.ProjectTypeCoding)
	peerRun := env.openConcurrentPeer(t, "s-peer", env.projectID)
	shellOnly := env.write(t, "out/shell-only.md", "shell out")
	mineFileTool := env.write(t, "src/mine.go", "package main\n")
	rows, _ := env.submitCodingTurn(t, nil, func(parent *state.Run) error {
		// Both the peer session's updated_at and its live run's updated_at are
		// 30 minutes old (< since-120s): only run status=running proves it is live.
		env.backdateConcurrentRun(t, peerRun.ID, parent.CreatedAt-1800, parent.CreatedAt-1800)
		env.backdateConcurrentSessionTouch(t, "s-peer", parent.CreatedAt-1800)
		recordConcurrentShellWrite(t, env, parent.ID, shellOnly)
		recordConcurrentOriginRow(t, env, env.session, parent.ID, mineFileTool, "file_tool")
		return nil
	})
	if len(rows) != 1 || rows[0].RelPath != "src/mine.go" || rows[0].Origin != state.ArtifactOriginFallback {
		t.Fatalf("long in-flight peer run must still be detected and only file_tool topped up: rows=%+v", rows)
	}
}

func TestDeliverableConcurrentSweepSkipsPeerFileWhilePeerRuns(t *testing.T) {
	env := newDeliverableEnv(t, state.ProjectTypeCoding)
	peerRun := env.openConcurrentPeer(t, "s-peer", env.projectID)
	peerFile := env.write(t, "plans/peer.md", "peer content")
	shellOnly := env.write(t, "out/shell-only.md", "shell out")
	rows, _ := env.submitCodingTurn(t, nil, func(parent *state.Run) error {
		recordConcurrentShellWrite(t, env, parent.ID, peerFile)
		recordConcurrentOriginRow(t, env, "s-peer", peerRun.ID, peerFile, "file_tool")
		recordConcurrentShellWrite(t, env, parent.ID, shellOnly)
		return nil
	})
	if got := concurrentFallbackRelSet(rows); len(got) != 0 {
		t.Fatalf("turn 1 under an active peer must top up nothing: %v", got)
	}
	assertShellRowsContested(t, env, peerFile)
	assertShellRowsContested(t, env, shellOnly)
	// Turn 2 while the peer still runs has only file-tool evidence: the
	// earlier-path sweep must not claim the abstained paths.
	mine := env.write(t, "src/mine.go", "package main\n")
	rows, _ = env.submitCodingTurn(t, nil, func(parent *state.Run) error {
		recordConcurrentOriginRow(t, env, env.session, parent.ID, mine, "file_tool")
		return nil
	})
	if fb := concurrentFallbackRelSet(rows); len(fb) != 1 || fb["src/mine.go"] != 1 {
		t.Fatalf("turn 2 sweep claimed an abstained path or missed mine.go: %v rows=%+v", fb, rows)
	}
}

func TestDeliverableConcurrentCancelledTurnStaysAbstainedAfterPeerEnds(t *testing.T) {
	env := newDeliverableEnv(t, state.ProjectTypeCoding)
	peerRun := env.openConcurrentPeer(t, "s-peer", env.projectID)
	peerFile := env.write(t, "plans/peer.md", "peer content")
	rows, _ := env.submitCodingTurn(t, context.Canceled, func(parent *state.Run) error {
		recordConcurrentShellWrite(t, env, parent.ID, peerFile)
		return nil
	})
	if len(rows) != 0 {
		t.Fatalf("a cancelled turn delivers nothing: %+v", rows)
	}
	assertShellRowsContested(t, env, peerFile)
	if err := env.runs.SetStatus(context.Background(), peerRun.ID, state.RunStatusDone); err != nil {
		t.Fatal(err)
	}
	// The next done turn sweeps what the stopped turn left — except the rows
	// marked contested, now that the peer has ended and nothing is concurrent.
	rows, _ = env.submitCodingTurn(t, nil, func(parent *state.Run) error {
		env.backdateConcurrentRun(t, peerRun.ID, parent.CreatedAt-600, parent.CreatedAt-300)
		return nil
	})
	if len(rows) != 0 {
		t.Fatalf("a marked shell row must stay abstained after the peer ends: %+v", rows)
	}
}

func TestDeliverableConcurrentContendedTurnStillTopsUpEarlierFileTool(t *testing.T) {
	env := newDeliverableEnv(t, state.ProjectTypeCoding)
	env.openConcurrentPeer(t, "s-peer", env.projectID)
	// An earlier turn's file-tool write no turn has delivered yet: its row sits
	// outside this turn's run tree, so only the earlier-path sweep can reach it.
	earlier := env.write(t, "src/earlier.go", "package earlier\n")
	if err := env.sessions.RecordFileChange(context.Background(), state.FileChange{
		SessionID: env.session, RunID: "earlier-run", Path: earlier, Origin: "file_tool",
	}); err != nil {
		t.Fatal(err)
	}
	shellOnly := env.write(t, "out/shell-only.md", "shell out")
	rows, _ := env.submitCodingTurn(t, nil, func(parent *state.Run) error {
		env.backdateConcurrentLedgerRow(t, earlier, (parent.CreatedAt-600)*1000)
		recordConcurrentShellWrite(t, env, parent.ID, shellOnly)
		return nil
	})
	fb := concurrentFallbackRelSet(rows)
	if len(fb) != 1 || fb["src/earlier.go"] != 1 {
		t.Fatalf("contended done turn must sweep the earlier file-tool write and skip its shell-only path: %v rows=%+v", fb, rows)
	}
}

// concurrentMarkerlessStore is SessionRepository plus the optional read
// interfaces the top-up probes for, but deliberately NOT the marker interface.
type concurrentMarkerlessStore struct {
	SessionRepository
	inner *state.SessionStore
}

func (w concurrentMarkerlessStore) FileChangesForRunTree(ctx context.Context, sid, runID string) ([]state.FileChangeRow, error) {
	return w.inner.FileChangesForRunTree(ctx, sid, runID)
}
func (w concurrentMarkerlessStore) RunTreeIDs(ctx context.Context, sid, runID string) ([]string, error) {
	return w.inner.RunTreeIDs(ctx, sid, runID)
}
func (w concurrentMarkerlessStore) SessionProjectScope(ctx context.Context, sid string) (string, string, error) {
	return w.inner.SessionProjectScope(ctx, sid)
}
func (w concurrentMarkerlessStore) ListSessionsRecent(ctx context.Context, limit int) ([]state.SessionSummary, error) {
	return w.inner.ListSessionsRecent(ctx, limit)
}
func (w concurrentMarkerlessStore) AllFileChanges(ctx context.Context, sid string) ([]state.FileChangeRow, error) {
	return w.inner.AllFileChanges(ctx, sid)
}

func TestDeliverableConcurrentAbstainsEvenWhenMarkerMissing(t *testing.T) {
	env := newDeliverableEnv(t, state.ProjectTypeCoding)
	peerRun := env.openConcurrentPeer(t, "s-peer", env.projectID)
	shellOnly := env.write(t, "out/shell-only.md", "shell out")
	// The store cannot mark rows (no deliverableContestedMarker on it): this
	// turn must still abstain in memory, and the row stays plain "shell".
	store := concurrentMarkerlessStore{SessionRepository: env.sessions, inner: env.sessions}
	ctx := context.Background()
	var parentRunID string
	svc := New(
		WithSessionStore(store),
		WithRunEventStore(env.runs),
		WithBatchTasks(nil, env.sessions, nil),
		WithRunExecutor(runFunc(func(context.Context, TurnRequest, func(string)) (*agent.Result, error) {
			return &agent.Result{}, nil
		})),
	)
	svc.runner = runFunc(func(runCtx context.Context, _ TurnRequest, started func(string)) (*agent.Result, error) {
		parent, err := env.runs.CreateRun(runCtx, env.session, "work")
		if err != nil {
			return nil, err
		}
		parentRunID = parent.ID
		// Ledger shell row without a shell-step report (e.g. a card-skipped command):
		// only the ledger loop, not shellOnlySteps, could abstain it.
		recordConcurrentOriginRow(t, env, env.session, parent.ID, shellOnly, "shell")
		started(parent.ID)
		return &agent.Result{}, nil
	})
	out, err := svc.Submit(ctx, TurnRequest{SessionID: env.session}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out.RunID != parentRunID || out.RunID == "" {
		t.Fatalf("run id mismatch: out=%q parent=%q", out.RunID, parentRunID)
	}
	rows := env.runArtifacts(t, out.RunID)
	if len(rows) != 0 {
		t.Fatalf("a store that cannot mark rows must still abstain this turn, got %+v", rows)
	}
	all, err := env.sessions.AllFileChanges(context.Background(), env.session)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range all {
		if row.Path == shellOnly {
			found = true
			if row.Origin != "shell" {
				t.Fatalf("row marked unexpectedly on a markerless store: %q", row.Origin)
			}
		}
	}
	if !found {
		t.Fatal("expected a shell ledger row for shellOnly")
	}
	_ = peerRun
}

func TestDeliverableConcurrentParkedPeerBeforeTurnDoesNotBlock(t *testing.T) {
	env := newDeliverableEnv(t, state.ProjectTypeCoding)
	parked := env.openConcurrentPeer(t, "s-peer", env.projectID)
	if err := env.runs.SetStatus(context.Background(), parked.ID, state.RunStatusWaitingAction); err != nil {
		t.Fatal(err)
	}
	shellOnly := env.write(t, "out/shell-only.md", "shell out")
	rows, _ := env.submitCodingTurn(t, nil, func(parent *state.Run) error {
		// Parked before our turn began (SetStatus stamped the parking time):
		// an approval-parked peer is writing nothing, so it is not contention.
		env.backdateConcurrentRun(t, parked.ID, parent.CreatedAt-600, parent.CreatedAt-300)
		recordConcurrentShellWrite(t, env, parent.ID, shellOnly)
		return nil
	})
	if len(rows) != 1 || rows[0].RelPath != "out/shell-only.md" {
		t.Fatalf("a peer parked before our turn must not suppress shell output: rows=%+v", rows)
	}
	// Parked inside our turn: its parking time is the run's end inside our
	// window, so it counts as contention.
	parkedNow := env.openConcurrentPeer(t, "s-peer-2", env.projectID)
	second := env.write(t, "out/second.md", "second")
	rows, _ = env.submitCodingTurn(t, nil, func(parent *state.Run) error {
		if err := env.runs.SetStatus(context.Background(), parkedNow.ID, state.RunStatusWaitingAction); err != nil {
			return err
		}
		recordConcurrentShellWrite(t, env, parent.ID, second)
		return nil
	})
	if len(rows) != 0 {
		t.Fatalf("a peer parked inside our turn must still count as concurrent: rows=%+v", rows)
	}
}
```
<!-- END EDIT 19 pkg/turn/submit_test.go -->

**Verify**（Commands 块 D 第二条原样）：末行 `PASS=11 NOTESTS=0`，且 `grep -c '^func TestDeliverableConcurrent' pkg/turn/submit_test.go` → 11。十一个用例分别钉住：

| 用例 | 场景 | 期望 |
|---|---|---|
| `…ActivePeerDropsShellOnlyKeepsOwnFileTool` | 同根对端 run 活跃；我方 shell 认领了对端的 `plans/peer.md` 与自己的 `out/shell-only.md`；`src/mine.go` 既有 `file_tool` 行又在 shell 窗口里 | 只有 `src/mine.go` 进 fallback |
| `…NoPeerRunKeepsShellOnly` | 同上但无对端 | `out/shell-only.md` 照常进 fallback（证明上一条的差异来自并发而非夹具） |
| `…OtherProjectPeerKeepsShellOnly` | 对端 run 活跃但属于另一个项目根（用例先断言根不同） | shell-only 照常进 fallback |
| `…FinishedEarlierRunKeepsShellOnly` | 对端 run 在我方回合开始前 5 分钟已结束，但**会话** `updated_at` 仍是现在 | 照常进 fallback（证明判的是 run 时间窗，不是会话 `updated_at`） |
| `…ModelPresentedPathUntouched` | 并发下模型自己 `present_files` 了的文件 | 模型行原样保留，零 fallback |
| `…OldSessionTouchWithLiveRunStillBlocks` | 对端会话 `updated_at` 与 run `updated_at` 都是 30 分钟前，但 run 仍 `running` | 仍判并发：shell-only 不补，`file_tool` 照补 |
| `…SweepSkipsPeerFileWhilePeerRuns` | 回合 1 两路径被弃权且台账行已改标；回合 2（对端仍活跃）只有 `file_tool` 写入 | 回合 1 零 fallback；回合 2 补扫**不**捞回弃权路径，只有 `src/mine.go` |
| `…CancelledTurnStaysAbstainedAfterPeerEnds` | 回合 1 **被取消**（对端活跃）时弃权并改标；对端 run 结束；回合 2 done 且已无并发 | 回合 2 的补扫仍不认领该路径（持久标记关闭了「对端结束后回捞」的残余） |
| `…ContendedTurnStillTopsUpEarlierFileTool` | 早先回合的 `file_tool` 行挂在本回合 run 树之外、只有补扫能捞到；本回合并发且有 shell-only 路径 | 早先的 `file_tool` 成品照补，本回合 shell-only 不补 |
| `…ParkedPeerBeforeTurnDoesNotBlock` | 对端 run 停在审批上（`waiting_action`）：一次在我方回合前停泊，一次在我方回合内停泊 | 前者不算并发（shell-only 照补）；后者算并发（不补） |
| `…AbstainsEvenWhenMarkerMissing` | 会话 store 实现了只读接口但**没有** marker 接口；台账有 `origin=shell` 行但没有 shell 步骤报告；对端 running | 本轮仍弃权（零 fallback），台账行保持 `origin=shell` 未被改标 |

夹具说明：`openConcurrentPeer` 建的对端 run 没有 owner 租约/心跳——按系统自己的活跃定义它已是「被遗弃」的，补漏规则只读 `status`，所以用例成立；若将来规则对齐心跳，夹具要改成 `HoldOwnerLease`。两回合之间不需要 `sleep`：回合 1 的行即使因同秒落进回合 2 的窗口，也因 `shell_contended` 被跳过；需要把某行移出本回合窗口的用例用 `backdateConcurrentLedgerRow` 直接改 `created_at_ms`。

### Step 7: 方言矩阵登记（`scripts/test-db.sh`）

<!-- BEGIN EDIT 20 scripts/test-db.sh -->
#### Edit 20（`scripts/test-db.sh`）：Run the DeliverableConcurrent tests in the dialect matrix

找到（基线中恰好 1 处）：
```bash
  "./pkg/turn|Session|Scheduler|Rewind|Events|Batch|Approval"

```

替换为：
```bash
  "./pkg/turn|Session|Scheduler|Rewind|Events|Batch|Approval|DeliverableConcurrent"

```
<!-- END EDIT 20 scripts/test-db.sh -->

**Verify**: `bash scripts/test-db.sh check` → `engine arms: 13 rows, every package with arms listed`。

### Step 8: 回归（Commands 块 E、块 F、块 G、块 H）

块 E → `PASS=4`；块 F → `./pkg/state ./pkg/turn ./pkg/tool ./pkg/architecture` 四行 `ok`；块 G → `SNAPSHOT_IN_SYNC`；块 H → 方言矩阵 exit 0（Docker/镜像不可用：在报告里写明「未跑，原因：…」，不要跳过不说）。

### Step 9: 真机验收（有真实凭据时做；没有则如实上报未做）

在**真实 `~/.forebrain` home + 真实模型**下，同一项目根开两个 coding 会话 A、B：

1. A：让模型用 `write_file` 写 `a.md`，再用 shell（例如 `printf > gen.txt`）产出一个文件，不要主动 `present_files`。
2. B：在 A 的那一轮进行中，用 shell 往同树写 `b.txt`（例如让 B 的模型执行一条 `printf hi > b.txt`）。
3. A 轮末：A 的交付物卡片里有 `a.md`（file_tool 恒兜底）、没有 `b.txt`；`gen.txt` 不自动出现（并发期间交给 `present_files`——若 A 的模型按 603 提醒调用了 `present_files`，则以模型交付为准）。
4. B 的那一轮结束后，A 再跑一个 done 回合（随便什么请求）：A 的卡片里**仍不**出现 `b.txt`（持久标记让补扫不再回捞）。
5. 只读核对：`sqlite3 -readonly ~/.forebrain/state/forebrain.state.sqlite "select session_id, path, origin from fb_file_changes where created_at_ms > (strftime('%s','now')-900)*1000 order by created_at_ms"`——A 会话下 `b.txt`/`gen.txt` 的 `shell` 行应已变成 `shell_contested`，B 会话下不得出现 `a.md`/`gen.txt`；`select session_id, rel_path, origin from fb_artifacts where created_at > strftime('%s','now')-900`——A 下不得出现 `b.txt`。
6. 单会话对照：另开一个没有并发会话的 coding 会话，用 shell 产出一个文件、不 `present_files` → 轮末它照常出现在 fallback 卡片里。

环境没有可用凭据 → 报告里明写「未跑，原因：…」，不要伪造。

## Test plan

- Step 2：`TestRecordFileChangeAnnouncesBeforeSavepointGate`（1）＋ 6 个既有漏斗/卡片减法用例不变（块 C = 7）。
- Step 3：`TestMarkShellContestedArtifactOrigin`（1，名字含 `Artifact` 以进入 `./pkg/state` 的引擎正则）。
- Step 6：11 个 `TestDeliverableConcurrent*`（块 D）；既有交付物回归 4 条不变（块 E）；四包全量（块 F）；`-race` 下新用例与既有交付物用例 0 条 `DATA RACE`（评审已跑，执行器可选）。
- 反证（评审已做，执行器不必重做）：播报挪到 savepoint 判断之后 → 漏斗守卫用例与 `TestToolWritesLedgerCoversEveryFileToolPath` 红；`shellContended`/探测恒 false → `ActivePeer…` 与 `OldSessionTouch…` 红；去掉 `file_tool` 豁免 → `ActivePeer…` 红；加回会话 `updated_at` 预筛 → `OldSessionTouch…` 红；根不规范化 → `ActivePeer…` 红（macOS 的 `/var` vs `/private/var`）；去掉补扫里的 `abstained` 跳过 → `SweepSkips…` 与 `CancelledTurnStaysAbstained…` 红；只在内存弃权不落库 → 同两条红；`waiting_action` 回退为活跃到 now → `ParkedPeer…` 红；回到「打标失败就 `continue`、不置内存弃权」的旧写法 → `AbstainsEvenWhenMarkerMissing` 红。

## Done criteria

- [ ] 块 A 无输出；块 B exit 0。
- [ ] 块 C → `PASS=7 NOTESTS=0`；块 D → `PASS=1` 与 `PASS=11 NOTESTS=0`；块 E → `PASS=4`；块 F → 四包 `ok`；块 G → `SNAPSHOT_IN_SYNC`。
- [ ] `grep -rn 'noteToolFileWrite(' pkg/tool/*.go | grep -v _test | wc -l` → 2；`grep -c '^const ShellContestedOrigin = "shell_contested"$' pkg/state/rewind.go` → 1；`grep -c '^func (s \*Service) hasConcurrentProjectRun(' pkg/turn/deliverables.go` → 1；`grep -c '^func TestDeliverableConcurrent' pkg/turn/submit_test.go` → 11；`grep -c '^func TestRecordFileChangeAnnouncesBeforeSavepointGate' pkg/tool/state_test.go` → 1；`grep -c '^func TestMarkShellContestedArtifactOrigin' pkg/state/rewind_test.go` → 1。
- [ ] `git status --porcelain -- pkg/tool/state.go pkg/tool/workspace.go pkg/tool/file_tools.go pkg/tool/tool_writes.go pkg/tool/state_test.go pkg/state/rewind.go pkg/state/rewind_test.go pkg/turn/deliverables.go pkg/turn/submit_test.go scripts/test-db.sh pkg/architecture/testdata/sqlite_sql_snapshot.json` 恰好 11 行，全部是 ` M`。
- [ ] 不得触碰清单为零改动：在从 HEAD 切出的 worktree 里 `git diff --name-only HEAD -- pkg/state/schema.sql pkg/state/schema_mysql.sql pkg/state/schema_postgres.sql pkg/state/artifact_store.go pkg/state/runrt.go pkg/state/session_store.go pkg/tool/shell_diff.go pkg/tool/shell_tool.go pkg/tool/artifacts.go pkg/tool/registry.go pkg/tool/testdata pkg/architecture/testdata/graph.json` → 无输出；非空 → STOP（worktree 里没有别人的未提交改动，非空只可能是本计划改的）。本计划不支持在共享主检出里执行。
- [ ] 块 H：`scripts/test-db.sh check` 通过；`up && all && down` exit 0，或报告里明写「未跑，原因：…」。
- [ ] Step 9 真机验收：报告里明写「已跑，证据 …」或「未跑，原因：…」。
- [ ] `plans/README.md` 本计划行状态更新。

## STOP conditions

- Step 0 任一锚点与期望不符（尤其：`state.go` 已调用 `noteToolFileWrite`；`ShellContestedOrigin`/`MarkShellContested` 已存在；`ListSessionsRecent`/`ListRunsBySession`/`SessionProjectScope`/`AllFileChanges` 任一签名变了；gateway/TUI 任一 `WithRunEventStore` 接线不再是 `*state.RunStore`）。
- 前置块输出 `PREREQ_MISSING`，或 `plans/README.md` 里没有本计划的索引行。
- 需要改 `pkg/state/schema*.sql`、迁移或索引（`origin` 新取值不需要），或 `pkg/tool/shell_diff.go`、`present_files` 的 handler/描述，或 `pkg/architecture/testdata/graph.json` 才能实现。
- 块 G 的 `cmp` 不一致且不是「只多出本计划那一条 UPDATE」；或 `TestSQLiteStatementsUnchanged` 以外的 `pkg/architecture` 用例变红（fan-out、分层、文件名、测试文件对应）——停止并报告，不要抬预算。
- 既有交付物用例（块 E 的 4 条）或 `TestToolWritesLedgerCoversEveryFileToolPath`、两条 `TestShellCardDoesNotClaimAFile…` 需要改期望才能过：停止并报告，不要放宽。
- 同一验证在修正一次后第二次仍失败：停止并上报两次输出。全量失败点不在 Scope 文件里（或只是点名的两条计时用例）：原样上报，不修、不回退、不绕过。

## Maintenance notes

- **成本/时延**：整账本分类每个 coding 回合末多一次 `AllFileChanges`（按 `session_id` 索引；真实库最忙会话 1,477 行）；并发探测只在「本回合有 shell-only 证据」时跑，全部在既有的 10 秒 `turnDeliverableTimeout` 之内（查询都走 ctx）。探测上界：1 次 `ListSessionsRecent(50)`＋最多 50 次 `ListRunsBySession(500)`（索引 `idx_fb_runs_session`；`ORDER BY … created_at DESC` 右半用临时 B 树，单会话真实最多 83 个 run）＋最多 50 次 `SessionProjectScope`（两次索引点查）；遇到第一个同根重叠 run 即返回。弃权时每个 shell-only 路径一条 `UPDATE`（走 `idx_fb_file_changes_session_path`）。真实库量级（只读实测）：`fb_runs` 1,209 行、`fb_file_changes` 10,389 行、agent `main` 564 个会话里 120 秒内更新过的 13 个。不新增 goroutine、文件、连接。
- **稳健性**：可选接口缺失或任一查询出错 → 不判并发（fail-open：保持原自动补漏，不因探测失败丢交付物），只记一条 `slog.WarnContext`；标记失败或 marker 可选接口缺失 → **本轮仍弃权**（`abstained` 在调标记之前已写入内存，有 `AbstainsEvenWhenMarkerMissing` 单测钉住），行未改标时**之后 done 回合的补扫**仍可能认领；真正的 fail-open（照常补漏）只发生在并发探测本身失败时（那时无法判定是否并发）；`present_files` 的行与 `file_tool` 行永不受并发规则影响；`recordFileChange` 的播报在 savepoint 判断之前，非 gated 会话与 `attachTurnDiff` 早退的路径不再漏播报。
- **数据**：`shell_contested` 是 `origin` 列的新取值，旧行、旧库照读；不改 schema、不迁移、不加索引。rewind 与「改动文件」列表照旧读这些行（它们记录的是当时磁盘的真实前后状态），只是交付物不再认领；全仓没有任何展示侧按 `origin` 取值分支。
- **跨平台**：两侧项目根都过 `canonicalDeliverablePath`（`EvalSymlinks` 失败回退 `Clean`），macOS `/var`→`/private/var` 这类符号链接根不会误判成「不同项目」；Windows/Linux 同一条路径。
- **已知边界（如实，写进最终报告）**：① 跨 `FOREBRAIN_HOME` 的会话不在同一状态库，并发探测看不见；但它们的**文件工具**写仍经共享 tool-writes 账本在 shell 快照层被减掉（跨 home 生效），只有「跨 home＋纯 shell 写＋与我方 shell 窗口重叠」仍可能串入。② 外部编辑器/构建工具等非 forebrain 写者没有任何证据来源，探测也看不见；单会话时仍按快照认领（既有行为）。③ `ListSessionsRecent` 不列 `source` 为 cron/subagent 的会话、也不列尚无消息的会话：cron 会话同根并发的 shell 写可能漏判；子代理的 run 挂在父会话下，按父会话探测覆盖。④ `fb_runs` 的时间是秒级，边界 1 秒内的重叠保守判为并发（只多不少）。⑤ `running` 的对端 run 一律视为活跃到 now：被遗弃未收尾的 run 在有 TUI/gateway 进程时约两个租约周期内被 `ReapAbandonedRuns` 收掉；停在审批上的 run 以停泊时刻为终点，不再无限期压住同根其他会话——但 reaper 不收带 wait 行的 run，它恢复执行后会重新算并发。⑥ 会话扫描上限 50（按 `fb_sessions.updated_at`）：一个长回合对端的会话 `updated_at` 可能很旧（`CreateRun` 不碰会话行），若另有 50 个更新过的会话就会漏判（fail-open）。⑦ 项目根按**相等**比较：嵌套根（`repo` 与 `repo/sub`）不算同根。⑧ shell 卡片与 rewind 台账行仍按窗口认领（卡片 over-report 是既有取舍，本计划不改）；被污染的历史行与历史 fallback 交付物不清理、不回滚。⑨ 弃权是永久的：并发期间纯 shell 产出的文件之后不会自动补上，只能由模型 `present_files` 或本会话的文件工具再写它（owner 裁定 B 的代价）。⑩ 执行顺序：603 先于或同批于 604 落地——否则并发期间被弃权的 shell-only 产物既无回合内提醒、也不进卡片。⑪ 只有 shell 步骤报告、台账里**没有**对应行的路径（savepoint 关闭的会话，或 `addGap` 因预算/大文件跳过的行）无法被 `MarkShellContested` 留痕，只在当轮内存弃权：若紧接的下一 done 回合与本回合的 run `created_at` 落在同一秒（`RunTreeIDs` 取 `updated_at>=runSince`、`shellChangedPaths` 用秒级 `since`），该回合会把上一回合 run 的 shell 步骤再读进候选并登成 fallback；间隔一秒以上不复现。有台账行的路径不受此限（`shell_contested` 行在整账本分类里持久）。
- **reviewer 要看**：`noteToolFileWrite` 在 `recordFileChange` 里位于 `savepointEnabled` 之前；`oursFileTool` 只收 `Origin == "file_tool"`（库里空值已被归一）；打标对所有终态执行且在候选构建之前；补扫的跳过只凭 `abstained`；`hasConcurrentProjectRun` 不按会话 `updated_at` 预筛、只有 `running` 以 now 为终点、根两侧规范化；快照块与生成器输出逐字节一致。
- **后续（未做，另立计划）**：shell-vs-shell 的真实归属需要按命令级的写追踪（而非整树快照）；串台率统计（`fb_artifacts` 里 fallback 与跨会话同路径重叠的条数）可在落地后复核；被污染的历史行不清理。
- 回滚＝回退本提交；无数据迁移（已改标的行保留 `shell_contested`，回滚后它们只是普通 `shell` 行之外的一个取值——旧代码把非 `file_tool` 的行当 shell 处理，不会出错）。

## 评审记录

- **本轮（2026-12-28，`review-plan plans/603 + 604`，基线 `7d193fea`，只读主树源码；全部实证在 `/private/tmp/fb-rv-603604` 与 `/Volumes/ORICO/fb-rv-603604` 的一次性克隆里）**：原稿（qkey/qwen4-max 两轮 APPROVE）的根因与两条证据复核**成立**——评审自写 overlay 探针：窗口内对端 shell 写被认领（`claimed files = [mine.txt peer.txt]`）、对端文件工具写被排除；真实库只读复核：`cli-4910b1d4…` 两次把 `cli-eb980b1f…` 写的 `plans/603-…md` 登成 fallback。但原稿的修法被实测证伪，且有多处照抄即红：
  - P604-01 **BLOCKER（导致方案重写）**：核心「争用剔除」三个确定性反例全错——(T1) 对端 shell 命令在我方回合起点前 30 秒起跑、回合内写文件：其台账行 `created_at_ms = beforeAtMs < sinceMs` 被行过滤直接丢掉，`peer.txt` 仍登成我方 fallback（`count=1`）；(T2) 双方 shell 窗口重叠、都只快照到 `ours.md`：我方真成品被剔（`count=0`）；(T3) 对端在我方 shell 结束 9 分钟后才写同路径：我方成品被剔（`count=0`）。根因＝把被同一 bug 污染的对端 `shell` 行当作者证据＋时间窗无上界。owner 据此裁定方案 A。
  - P604-02 **BLOCKER（随方案 A 消失）**：Step 1 的 `SELECT id FROM fb_sessions WHERE …` 字面量实跑 `TestSQLiteStatementsUnchanged` 必红，而计划禁改快照、又要求 `pkg/architecture` 绿并「变红即 STOP」。
  - P604-03 **MAJOR（随方案 A 消失）**：直读 `s.agentID` 与 `BindPrimaryAgent` 的写并发，`go test -race` 实测 `WARNING: DATA RACE`。
  - P604-04 **MAJOR（随方案 A 消失）**：`TestOtherSessionFileChangesSince` 不匹配 `scripts/test-db.sh` 的 `./pkg/state/` 引擎正则，MySQL/PG 腿选不中；`all` 还先跑全仓 `./...` 并需本机没有的镜像。
  - P604-05/06/07 **MINOR（已修）**：场景 A 给对端写 `file_tool` 而事故里是 `shell`；表格内 `-run 'A|B'` 裸 `|` 拆单元格、`go test` 缺 `CGO_ENABLED`/`-tags fts5`/scratch home/`PKG_CONFIG_PATH`；每会话一次 N+1 且每条 `USE TEMP B-TREE FOR ORDER BY`。
  - 方案 A 的评审实测（规格树 `s604`，串行低负载）：`go vet` 0；`./pkg/turn` ok（8.1s）、`./pkg/tool` ok（53.3s）、`./pkg/architecture` ok（4.6s）；焦点 7/7＋6/6、既有回归 4/4；5 项反证变异全部被捕获。
- **独立冷读门禁 · 第 1 轮（2026-12-28，全新上下文 `plan` 评审者；克隆 `/private/tmp/cr604`，只读主树；9 项突变全部被捕获，`-race` 0 条）**：对方案 A 版给出 **REVISE**，1 BLOCKER + 2 MAJOR + 6 MINOR，处置如下：
  - G604-B1 **BLOCKER（已修，owner 裁定 B）**：`collectTurnDeliverables` 在本回合候选之后还有**轮末补扫**（`deliverables.go:432-447`，`UndeliveredTrackedPaths` 只返回路径不带 origin）——方案 A 的守卫只盖本回合候选，对端文件会在下一 done 回合被补扫捞回来登成我方 fallback（评审用真实 store 两回合实跑复现，含「对端仍 running、回合 2 只有 file_tool」与「并发回合把早先回合的 file_tool 成品一并压掉」两种形态）。owner 裁定 B：新增 `ShellContestedOrigin`/`MarkShellContested`（零 schema 变更），弃权时对所有终态改标台账行，候选与补扫统一跳过；整账本分类让早先回合的 `file_tool` 行也算精确证据。评审同时指出方案 A 无法在零 `pkg/state` 改动下消除「对端结束后回捞」的残余——持久标记正是为它而加。
  - G604-M1 **MAJOR（已修）**：`waiting_action` 被视为活跃到 now，而 reaper 不收带 wait 行的 run（`runrt.go:668`）——停在审批上的对端会无限期压住同根所有会话的 shell-only 补漏。改为只有 `running` 延到 now，停泊以停泊时刻为终点；加 `ParkedPeerBeforeTurnDoesNotBlock` 用例（前停泊不算并发、回合内停泊算）。
  - G604-M2 **MAJOR（已写入 Git workflow）**：计划与索引行在主检出未提交，从 HEAD 切 worktree 会撞自己的 STOP——派发者前置。
  - G604-m1 **MINOR（已修）**：Done 的「不得触碰」改为 `git diff --name-only HEAD`。
  - G604-m2 **MINOR（已修/已记）**：边界补会话扫描上限 50、每会话 run 数（30→500，子代理 run 会把主 run 挤出窗口）、嵌套根不算同根、`ORDER BY` 临时 B 树的成本措辞。
  - G604-m3 **MINOR（已修）**：`notify.go:1861`→`:1848`、`rowsOf :1857`→`:1856`。
  - G604-m4 **MINOR（已记）**：夹具对端 run 无 owner 租约/心跳，规则只读 status——写入测试说明。
  - G604-m5 **MINOR（已记）**：603 未落地时并发期间被弃权的 shell-only 产物既无提醒也不进卡片——Maintenance ⑩ 写明执行顺序。
  - G604-m6 **MINOR（已修）**：`grep -c` 计数 0 时退出码 1——Step 0 注明属预期。
  - 评审实测（方案 A 版）：回放 16 块全部命中；块 A–F 全部与期望一致（C 7/7、D 6/6、E 4/4、F 三包 ok）；9/9 突变被捕获；`-race` 0 条 `DATA RACE`；边界推演 9 条逐条给出（见 Maintenance ①–⑩ 的改写）。
  - 本版（v2，持久标记）的评审实测：见下一行。
  - 评审实测（最终版 v2，规格树 `/Volumes/ORICO/fb-rv-603604/s604b` @`7d193fea`）：`gofmt` 净；`go vet ./pkg/state ./pkg/turn ./pkg/tool` 0；`TestSQLiteStatementsUnchanged` ok 且快照与生成器输出逐字节一致（`SNAPSHOT_IN_SYNC`）；state 用例 1/1；回合用例 10/10；工具 7/7；既有回归 4/4；`scripts/test-db.sh check` 通过。反证变异（方案 A 的 5 项＋本版新增 3 项：去掉补扫跳过、只在内存弃权不落库、`waiting_action` 回退）全部被捕获；第 4 项新增变异「精确证据只看本回合」在 v2 行为等价（旧 settle 守卫已删、早先 `file_tool` 成品不再可能被压掉），无断言可红，不计入。全量与 `-race` 实测：v2 初版全量四包 ok（state 7.5s、turn 5.1s、tool 55.1s、arch 3.5s）、`-race` 下新用例与既有交付物用例 ok（0 条 `DATA RACE`）；含 CR604-2-01 修复与第 11 个用例的最终版，清缓存冷构建下 `go vet ./pkg/state ./pkg/turn ./pkg/tool` exit 0、`./pkg/state ./pkg/turn ./pkg/tool ./pkg/architecture` 四包全量 ok（state 12.4s、turn 8.7s、tool 95.6s、arch 14.8s）。
- **独立冷读门禁 · 第 2 轮（2026-12-28，更换冷读者：全新上下文 `plan` 评审，模型 `qoqo/DeepSeek-Flash`；克隆 `/Volumes/ORICO/cr604-v2` @`3d6939ce`，计划 sha256 `89187cee…` 首尾一致）**：上一任评审（先撞 glm 配额、续跑又卡死）已关闭作废，本轮从零独立复核 → **REVISE（1 MAJOR + 1 MINOR）**，处置如下：
  - CR604-2-01 **MAJOR（已修，附反证用例）**：打标失败或 marker 接口缺失时旧代码先 `continue`、后置 `abstained`——只经台账 `shell` 行而不经 `shellOnlySteps` 的路径本轮仍被自动补漏，与 Maintenance「本轮仍不补」和契约 3 矛盾。修法：`abstained[key]` 在调标记前无条件置位，打标尽力而为（新增 `marker, _ :=` 断言 + `if marker == nil { continue }`）。加 `TestDeliverableConcurrentAbstainsEvenWhenMarkerMissing`（包一层只暴露只读接口、不暴露 marker 接口的 `SessionRepository`；台账只写 `origin=shell` 行、不注入步骤报告）：在旧代码上红（`got` 含 1 条 fallback），修后绿。
  - CR604-2-02 **MINOR（已记）**：无台账行的 shell 步骤路径无法持久打标，同秒下一 done 回合会重读其 run 的 shell 步骤并登成 fallback（评审探针：同秒红、`sleep 1.2s` 绿）→ 新增 Maintenance ⑪ 如实写明；代码不改。
  - 评审实跑（v2 修订前版）：21 块回放唯一命中；块 A/B/C/D/E/G 与 `TestSQLiteStatementsUnchanged` 全绿（C `PASS=7`、D `1`+`10`、E `4`、G `SNAPSHOT_IN_SYNC`），块 F 四包 ok（state 5.9s、turn 5.4s、tool 41.5s、arch 3.4s），`test-db.sh check` 通过；Step 0 在 `3d6939ce` 与 `7d193fea` 都相符；Done `git status` 恰 11 行、不得触碰 diff 为空；5 条闭环探针 PASS（done 回捞、running 下仅 file_tool、取消终态打标、早先 file_tool 补扫、停泊前后），另 1 条触发 CR604-2-02；6 项突变全部被计划用例捕获。
- **独立冷读门禁 · 第 3 轮（闭环复核，同一 `qoqo/DeepSeek-Flash` 评审者，克隆 `/Volumes/ORICO/cr604-r3` @`3d6939ce`）**：**APPROVE**——CR604-2-01、CR604-2-02 均 CLOSED：打标段已是「先置 `abstained` 再尽力打标」；`AbstainsEvenWhenMarkerMissing` 正确做到「台账 shell 行、无 shell 步骤报告」从而只由台账循环裁决；Maintenance 稳健性句与代码逐句相符；计数四处一致（块 D、Step 6、表格、Done）；评审记录里第 2 轮登记与实跑一致。评审实跑：回放 21 块（11 个 ` M`）；块 A 无输出、块 B exit 0、块 C `PASS=7`、块 D1 `PASS=1`、块 D2 `PASS=11`、块 E `PASS=4`；`git status` 11 行全 ` M`、不得触碰 diff 为 0 行；两项突变（改回旧 continue 写法 → `AbstainsEvenWhenMarkerMissing` 唯一红；去掉打标调用 → `SweepSkips…` 与 `Cancelled…` 红）被捕获且恢复后 diff 不变。评审首轮 vet 曾因内部盘满失败，指向 ORICO 的 `TMPDIR`/`GOCACHE` 后通过（环境原因，非计划问题）；计划 sha256 `f0f3dd27a469…` 首尾一致。建议执行器最终报告原样带上 Maintenance ⑪。

## 执行记录（2026-12-28）

- **评审**：reviewer 亲跑 worktree 复验 → **APPROVE**（11 个提交文件与计划被测树逐字节相同，快照相对基点恰好 +1 行且与生成器一致；gofmt 净、`go vet` 0；块 C 7/7、块 D `1` + `11`、块 E 4/4、块 F 四包 ok（state 11.4s、turn 9.7s、tool 55.1s、arch 11.6s）、块 G `SNAPSHOT_IN_SYNC`、`test-db.sh check` 通过、不得触碰清单 diff 为空）。
- **执行者**：`qoqo/DeepSeek-Flash@max`，worktree `.worktrees/604-deliverable-contest`（分支同名，原基线 `3d6939ce`）；原提交 `2df4ffad`，rebase 到 603 之后的 dev tip（`97c0449f`）为 `6909bc3a`；rebase 后五包全量 ok（state 9.5s、turn 7.2s、tool 50.4s、run 82.0s、arch 5.6s）、gofmt/vet 干净。执行起点的已知小插曲：执行者首次查目录时 worktree 尚未创建完，它自建了同路径 worktree（基点同为 `3d6939ce`）且未在主检出留下源码改动（reviewer 已核对主检出干净）。
- **收口**：`git merge --ff-only` 落 dev `6909bc3a`（未 push）；worktree 与同名分支已删；README 本行状态更新（留工作区未提交）；合并后主检出五包全量 ok（state 9.6s、turn 8.1s、tool 47.4s、run 82.9s、arch 7.5s）。
- **未跑（按计划允许并写明）**：① 方言矩阵 `scripts/test-db.sh up && all && down`——本机无 `mysql:8.0`/`postgres:14` 镜像且不拉取（`check` 已过，新 UPDATE 的三方言 `dbx.SQL` 在代码里核过 Postgres `$1/$2` 占位符；建议在有镜像的 CI 跑矩阵）；② Step 9 真机验收——留待 owner 在真实 `~/.forebrain` 按 Step 9 六步验收（尤其第 4 步「B 结束后 A 再跑一个 done 回合仍不出现 `b.txt`」与台账 `shell_contested` 核对）。
- **已知边界**（按计划 Maintenance，转达 reviewer/owner）：并发期间纯 shell 产出且模型未 `present_files` 的文件不自动进卡片、且被持久标记后之后也不会自动补（除非本会话文件工具再写它）；跨 `FOREBRAIN_HOME` 的纯 shell 写、外部写者、cron 会话不在并发探测覆盖内；Maintenance ⑪ 的无台账行步骤路径同秒窗口（建议执行后最终报告原样带上）。
