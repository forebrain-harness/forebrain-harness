# Plan 634: 修复 MarkGlobalPhase2Failed 的 SQL 拼接缺 AND 与占位符序号（既有缺陷，619 相邻报告）

- **Generated and delivered by**: qkey/deepseek-flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (第 1 轮冷读直接 APPROVE；CR634-01..04 文档级 MINOR 已修)

> **Executor instructions**: 逐步执行本计划，每一步的 Verify 都要看到预期结果再进下一步。遇到 `STOP conditions` 任何一条立即停止，在报告里附上命令与完整输出，不得自行发挥、不得顺手改别的文件/别的符号。不要改 `plans/README.md` 与本计划文件（由 reviewer 维护状态）。不要 `git stash` / `git checkout --` / `git worktree` / `git push` / `git merge`。所有补丁都以「EDIT 块」的形式写在 Steps 里，逐块照抄执行（`replay.py` 可机械回放）。
>
> **Drift check (run first)**:
> `git status --porcelain -- pkg/memory/jobs.go pkg/memory/jobs_test.go pkg/architecture/testdata/sqlite_sql_snapshot.json`
> 必须为空（干净 worktree；若派发简报说明主检出里有别的未提交修复，那些文件不在本清单里，属预期）。
> 再对照 `## Current state` 的逐段函数/常量摘录（`func (...)` 签名 + 摘录文本）核对这三个文件；摘录内容（不是行号）对不上 → `STOP 1`。
> `Depends on: plans/611-memory-reset-extraction-watermark.md`、`plans/619-memory-reset-phase2-isolation.md`：619 合入后 `pkg/memory/pipeline.go` 的 `fail` 闭包调 `MarkGlobalPhase2Failed(ctx, scope, claim.OwnershipToken, reason, false)`、`!updated` 时再调一次 `..., true`；611 合入后 `ResetScope(global)` 把全局 consolidation 行关成 `done`、清 `ownership_token`，且快照里已含 611 的语句 —— 这些是**预期状态**，Step 0 有逐条核对命令；缺失 → `STOP 2`。
> 从 `7d193fea` 切出的干净 worktree 不含主检出里未提交的「Recall 未引用 Excerpt 单行改多行」修复（`pkg/memory/recall.go`、`pkg/tui/recall_panel.go`、`frontend/...`）属**预期**；本计划 `Current state` 摘录不涉及 `excerptOf` 段，也不碰那三个文件。

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW（只改一条 `dbx.SQL` 三方言 arm 的尾部文本 + 一个纯字符串渲染函数 + 调用点；不改 schema/表结构、不新增 SQL 语句、不改任何其它 jobs.go 函数语义；SQLite 有真实 `Store` 用例先红后绿，MySQL/Postgres 由纯函数断言钉住；`pkg/architecture/testdata/sqlite_sql_snapshot.json` 由官方脚本再生）
- **Depends on**: `plans/611-memory-reset-extraction-watermark.md`、`plans/619-memory-reset-phase2-isolation.md`
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树 `/private/tmp/memory-plans-gen/base/post-633` = w1-src + 已 APPROVE 的 605–633 全部 29 份计划最终块 + 再生的 `pkg/architecture/testdata/sqlite_sql_snapshot.json`（299 语句））

## Owner decisions

- **缺陷归属**：本计划修 619 在 `## Owner decisions` 里作为「相邻既有缺陷（不修，只报告）」记下的那一条（原话：「`MarkGlobalPhase2Failed`（`pkg/memory/jobs.go:911-933`）在所有方言上都执行失败 —— `memPhase2FailSQL` 的 SQL 已以 `ownership_token=?` 结尾，`ownershipClause` 又直接拼上 `ownership_token=?`，中间**缺 ` AND `**……`dbx.Placeholder(d, 9)` 的序号与三方言 arm 也要一起修」）。本计划把它修净，**不给执行器二选一**：
  1. **去掉三方言 arm 尾部的 ownership 条件**（`memPhase2FailSQL` 的 SQLite/MySQL arm 结尾由 `AND status=? AND ownership_token=?` 改为 `AND status=?`，Postgres arm 由 `AND status=$8 AND ownership_token=$9` 改为 `AND status=$8`），把 ownership 条件交给调用处统一拼。**理由**：`allowUnowned` 的两种形态（`ownership_token=?` 与 `(ownership_token=? OR ownership_token IS NULL)`）互斥——arm 自带一个 `AND ownership_token=?` 时，`OR NULL` 那一支永远不可能成立（`ownership_token=?` 先把 NULL 行挡掉），也就会让 `pkg/memory/pipeline.go` 在 `!updated` 之后的第二次调用形同废码；而「保留 arm 尾巴 + 追加第 10 个占位符 + 补第 10 个参数」不仅多传一个重复参数，还让 `allowUnowned` 彻底失效。所以 arm 收在 `status` 守卫（8 个参数），追加的 ownership 条件正好是第 9 个参数。
  2. **拼接结果**：SQLite/MySQL `memPhase2FailSQL.For(d) + " AND ownership_token=?"`（`allowUnowned=false`）或 `+ " AND (ownership_token=? OR ownership_token IS NULL)"`（`allowUnowned=true`）；Postgres `... + " AND ownership_token=$9"` / `+ " AND (ownership_token=$9 OR ownership_token IS NULL)"`。`dbx.Placeholder(d, 9)`（`pkg/state/dbx/dbx.go:69`：Postgres 返回 `$n`，SQLite/MySQL 返回 `?`）继续是 `9` 而不是 10，因为 arm 只剩 8 个参数；Postgres 的 `$1..$9` 连续无缺号、无重复，与 `dbx.Exec` 传的 9 个参数一一对应。
  3. **渲染收在一个纯函数里**：新增包内未导出函数 `memPhase2FailQuery(d dbx.Dialect, allowUnowned bool) string`，`MarkGlobalPhase2Failed` 只调它取语句。**理由**：三方言拼装是本缺陷本体，MySQL/Postgres 在本仓库测试里没有真库可连，只有把它做成纯字符串函数才能在单元测试里逐方言断言占位符个数与 Postgres 序号，而不是把拼接逻辑重写一份进测试。
  4. **不动的东西**：`MarkGlobalPhase2Failed` 的签名、返回值语义、9 个参数顺序与取值一字不改；`retry_remaining=retry_remaining-1`、`lease_until=NULL`、`finished_at`、`retry_at` 的更新语义照旧；`memJobMarkFailedSQL`（stage-1 的 `MarkStage1Failed`，`jobs.go:158-165`）**不改**——它与 `memPhase2FailSQL` 现状逐字相同，stage-1 没有 `allowUnowned`，改成同样形状会越出本计划契约。`memPhase2SucceedSQL`、`MarkGlobalPhase2Succeeded`、`MarkStage1*`、`TryClaimGlobalPhase2`、`HeartbeatGlobalPhase2` 一行不改。
  5. **SQLite 字面量改动是刻意的**：owner 裁定 209 §3.5「SQLite 语句不得改动」的例外只由官方脚本再生开启（`TestSQLiteStatementsUnchanged` 的失败信息原文：`regenerate with go run ./scripts/sqlite-sql-snapshot only for a deliberate change`）。本计划改的正是 `memPhase2FailSQL.SQLite` arm 的尾文本，因此 **Step 3 必须用 `go run -tags fts5 ./scripts/sqlite-sql-snapshot -out pkg/architecture/testdata/sqlite_sql_snapshot.json` 再生快照**，绝不手改一行。快照语句条数 **299 → 300**：旧文本（`memJobMarkFailedSQL` 那条）仍在，新文本作为独立一条加入（实测 `wrote 300 statements`，diff 恰 1 行新增、0 行删除）。
  6. **不新增 SQL 语句、不改 schema / 表结构 / 迁移**；`ownership_token` 列不加不删。
  7. **已知但不在本计划范围（只记录，见 Maintenance notes）**：`allowUnowned` 的 `OR ownership_token IS NULL` 分支要求一行「`status='running'` 且 `ownership_token IS NULL`」的作业行，而当前生产路径里 `TryClaimGlobalPhase2` 每次认领都会写入 token、`ResetScope(project)` 直接删行、`ResetScope(global)` 把行关成 `done`，因此这个形态目前不能由真实路径产生（测试用直接清空 token 的行来钉住契约）。是否删掉这个 flag 属于另一条发现，本计划不裁决。

## Why this matters

阶段二整合是记忆流水线里唯一会花几分钟、写多份 markdown 的步骤。它失败时（模型报错、产物校验失败、失去所有权、被取消）唯一留下的可观测记账就是这条 `UPDATE fb_memory_jobs`：把作业行从 `running` 改成 `error`、写明 `last_error`、把 `retry_at` 推到一小时后再重试并扣一次重试额度。现在这条语句在三个方言上**全部**语法错误（SQLite 实测 `near "ownership_token": syntax error`），于是失败的整合既不留错误原因、也不退租约：作业行在整整一小时的租约里停在 `running`，同一 scope 的下一次整合（用户点「立即整合」或下一次启动）被 `Phase2Running` 挡掉，用户看到「记忆没动、也没报错」。修后：失败的 pass 一次就落库（状态 `error` + `last_error` + `retry_at` + 扣掉一次重试），下一次可以按 `retry_at` 正常重试，MySQL/Postgres 上的同一条语句也一并合法。

## Root cause and evidence

**触发 → 中间函数 → 症状（逐环源码，均在基线树核对；行号取自基线树，只作参考）**：

1. **触发**：任何让阶段二失败的路径都走 `pkg/memory/pipeline.go:468-473` 的 `fail` 闭包：
   ```go
   fail := func(reason string, cause error) error {
       updated, _ := p.Store.MarkGlobalPhase2Failed(ctx, scope, claim.OwnershipToken, reason, false)
       if !updated {
           _, _ = p.Store.MarkGlobalPhase2Failed(ctx, scope, claim.OwnershipToken, reason, true)
       }
       return cause
   }
   ```
   （`runStage2` 的准备/模型/校验/心跳失主等等出口都走它。）
2. **中间函数**：`pkg/memory/jobs.go:911-933` 的 `MarkGlobalPhase2Failed`：
   ```go
   d := dbx.DialectOf(s.DB)
   token := dbx.Placeholder(d, 9)
   ownershipClause := `ownership_token=` + token
   if allowUnowned {
       ownershipClause = `(ownership_token=` + token + ` OR ownership_token IS NULL)`
   }
   now := time.Now().Unix()
   result, err := dbx.Exec(ctx, s.DB, memPhase2FailSQL.For(d)+ownershipClause, ...)
   ```
3. **缺陷本体（两处，同一句拼接上的两个错）**：
   - `pkg/memory/jobs.go:257-264` 的 `memPhase2FailSQL` 三方言 arm **本身已经以 ownership 条件结尾**（SQLite/MySQL `... AND status=? AND ownership_token=?`，Postgres `... AND status=$8 AND ownership_token=$9`），全句已是 9 个参数；
   - 调用处拼的是 `memPhase2FailSQL.For(d)+ownershipClause`，**中间没有 ` AND `**（`ownershipClause` 里也没有前导 ` AND `），于是语句变成 `... AND ownership_token=?ownership_token=?`（`allowUnowned=true` 时是 `... AND ownership_token=?(ownership_token=? OR ownership_token IS NULL)`）；
   - 同一拼接还让参数个数错位：拼好的语句有 10（strict）或 11（allowUnowned）个标记，而 `dbx.Exec` 只传了 9 个参数；`dbx.Placeholder(d, 9)` 的 `9` 也因此不再是追加占位符应处的序号（arm 若保留尾巴就该是 10）。
4. **症状**：`dbx.Exec(ctx, s.DB, ...)` 在 SQLite 上返回错误，`MarkGlobalPhase2Failed` 原样往上返回 `(false, err)`，`fail` 闭包丢弃该 error（`updated, _ :=`），于是：
   - 作业行 `fb_memory_jobs` 的该 `kind='consolidate'` 行**停在 `running`**，`last_error`/`retry_at`/`retry_remaining` 全部没落库；
   - `lease_until` 仍是认领时写的 `now+3600`，`TryClaimGlobalPhase2` 在这一小时内读到 `status=running && lease_until>now` → `Phase2Running`（`jobs.go:808-810`），同一 scope 的整合被挡住一小时。
5. **作者在基线树上的探针复现**（基线 = `/private/tmp/memory-plans-gen/base/post-633` 的 `/tmp` 副本树，生产代码当时还是基线行为；探针直接打印三方言拼装结果并跑两条路径）：

   ```
   $ go test -tags fts5 ./pkg/memory -run TestProbeFailSQL -count=1 -v   # 历史探针（临时测试文件已删，非交付测试）
   dialect=sqlite  assembled-owned="UPDATE fb_memory_jobs SET status=?,finished_at=?,lease_until=NULL,retry_at=?,retry_remaining=retry_remaining-1,last_error=?\n\t\tWHERE kind=? AND job_key=? AND agent_id=? AND status=? AND ownership_token=?ownership_token=?"
   dialect=mysql   assembled-owned="... AND status=? AND ownership_token=?ownership_token=?"
   dialect=postgres assembled-owned="... AND status=$8 AND ownership_token=$9ownership_token=$9"
   dialect=sqlite  assembled-unowned="... AND ownership_token=?(ownership_token=? OR ownership_token IS NULL)"
   dialect=postgres assembled-unowned="... AND ownership_token=$9(ownership_token=$9 OR ownership_token IS NULL)"
   owned path: updated=false err=near "ownership_token": syntax error
   unowned path: updated=false err=near "(": syntax error
   ```
   （完整探针原文在下方「起草 dry-run 自验」的 Step 1 红态输出里：真实 `Store` 调用 `TryClaimGlobalPhase2(GlobalScope())` 后分别以 `allowUnowned=false/true` 调 `MarkGlobalPhase2Failed`，两次都拿到 `err != nil`、`updated == false`。）
6. **竞争解释已排除**：
   - 「是不是参数值/顺序传错了」—— 不是：`dbx.Exec` 的参数顺序与 arm 的 `?` 顺序一致（SET 4 个 + WHERE 4 个 + ownership 1 个），错的是 SQL 文本本身，SQLite 在解析阶段就报语法错，根本没走到绑定。
   - 「是不是 `pipeline.go` 的 `fail` 忽略了错误才看起来没报错」—— 部分是「没报错」的原因，但不是根因：即使 `fail` 把错误往上报，`MarkGlobalPhase2Failed` 自身也拿不到 `updated=true`（探针里唯一调用方就是 `Store` 方法本身）。
   - 「是不是 619/611 引入的」—— 不是：619 已核实 `jobs.go` 与 `7d193fea` 逐字一致，且 `git log -S allowUnowned -- pkg/memory/jobs.go` 只有初始导入一个提交（`4d4dea18`）。
7. **同族路径清点**：`MarkGlobalPhase2Failed` 是 `memPhase2FailSQL` 的**唯一**使用点（`grep -rn 'memPhase2FailSQL' pkg/ --include=*.go` = `jobs.go:257` 定义 + `jobs.go:926` 使用，共 2 处，没有测试引用）。`memJobMarkFailedSQL`（stage-1，`jobs.go:158-165`）是**另一条**语句（`MarkStage1Failed`，`jobs.go:723-738`），它的拼接是直接 `memJobMarkFailedSQL.For(...)` 单次调用、没有追加子句，所以没有同一个缺陷，本计划不动它。三方言循环里每条 arm 都被 `memPhase2FailQuery` 覆盖，没有第二条生成这条语句的路径。

## Current state

### 目标文件角色

- `pkg/memory/jobs.go`：记忆作业表 `fb_memory_jobs` 的全部语句与操作（stage-1 与 phase-2 的认领/续租/成功/失败标记）。本计划只改其中 `memPhase2FailSQL` 的三方言 arm、新增 `memPhase2FailQuery` 渲染函数、改 `MarkGlobalPhase2Failed` 的拼接。
- `pkg/memory/jobs_test.go`：上面这些作业操作的测试集（基线 4 条 `func Test...`：`TestStage1SkipsBatchSessionsEvenWhenMemoryIsOn`、`TestResetCancelsInFlightStageOneExtraction`、`TestResetClosesTheJobOfARowWhoseCwdNoLongerResolves`、`TestResetGlobalRecordsConsumptionEpoch`；基线里**没有**任何 `MarkGlobalPhase2Failed` 的用例——619 刻意避开了它，见 619 的 Owner decisions 第 10 条）。
- `pkg/architecture/testdata/sqlite_sql_snapshot.json`：全仓 SQLite 字面量语句快照（299 条，`scripts/sqlite-sql-snapshot` 生成，`pkg/architecture/sqlite_sql_test.go:22` 的 `TestSQLiteStatementsUnchanged` 比对集合）。**脚本再生，无回放块。**

### `pkg/memory/jobs.go`（基线摘录，行号只作参考）

`memPhase2FailSQL`（`:257-264`，本计划第一步要改的就是这三行 arm 的尾部）：

```go
	memPhase2FailSQL = dbx.SQL{
		SQLite: `UPDATE fb_memory_jobs SET status=?,finished_at=?,lease_until=NULL,retry_at=?,retry_remaining=retry_remaining-1,last_error=?
		WHERE kind=? AND job_key=? AND agent_id=? AND status=? AND ownership_token=?`,
		MySQL: `UPDATE fb_memory_jobs SET status=?,finished_at=?,lease_until=NULL,retry_at=?,retry_remaining=retry_remaining-1,last_error=?
		WHERE kind=? AND job_key=? AND agent_id=? AND status=? AND ownership_token=?`,
		Postgres: `UPDATE fb_memory_jobs SET status=$1,finished_at=$2,lease_until=NULL,retry_at=$3,retry_remaining=retry_remaining-1,last_error=$4
		WHERE kind=$5 AND job_key=$6 AND agent_id=$7 AND status=$8 AND ownership_token=$9`,
	}
```

`MarkGlobalPhase2Failed`（`:911-933`，缺 ` AND ` 与占位符序号都在这里）：

```go
func (s *Store) MarkGlobalPhase2Failed(ctx context.Context, scope Scope, ownershipToken, reason string, allowUnowned bool) (bool, error) {
	if s == nil || s.DB == nil {
		return false, nil
	}
	agentID, err := s.agent()
	if err != nil {
		return false, err
	}
	d := dbx.DialectOf(s.DB)
	token := dbx.Placeholder(d, 9)
	ownershipClause := `ownership_token=` + token
	if allowUnowned {
		ownershipClause = `(ownership_token=` + token + ` OR ownership_token IS NULL)`
	}
	now := time.Now().Unix()
	result, err := dbx.Exec(ctx, s.DB, memPhase2FailSQL.For(d)+ownershipClause,
		jobStatusError, now, now+phase2RetryDelay, reason, JobKindConsolidate, consolidateJobKey(agentID, scope), agentID, jobStatusRunning, ownershipToken)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	return affected > 0, err
}
```

相邻常量与同族语句（只读参考，不修改）：

```go
	jobStatusRunning = "running"      // :21
	jobStatusError   = "error"        // :23
	defaultRetryRemaining  = 3        // :25
	phase2RetryDelay       = 3600     // :29
```

`memJobMarkFailedSQL`（`:158-165`）的 SQLite/MySQL/Postgres 文本与 `memPhase2FailSQL` 现状逐字相同 —— 因此快照里那条语句只出现一次（299 条全部唯一）；本计划改 `memPhase2FailSQL` 后两者分叉，快照变成两条各一份（300 条）。

`pkg/state/dbx` 的契约（只读）：

```go
// dbx.go:69
func Placeholder(d Dialect, n int) string { if d == Postgres { return "$" + strconv.Itoa(n) }; return "?" }
// dbx.go:49 (SQL.For) 空 arm 会 panic：dbx: no %s statement for %q
// tx.go:144
func Exec(ctx context.Context, db *sql.DB, q string, args ...any) (sql.Result, error)
```
`dbx.Exec` 在 MySQL/Postgres 上自建短事务并取全局写锁，SQLite 直接 `db.ExecContext`；三种方言都是 `args...` 按占位符出现顺序传参（Postgres 的 `$n` 必须连续存在、与参数个数一致）。

`pkg/memory/jobs.go:777` 的 `TryClaimGlobalPhase2` 每次认领都会把新 token 写进 `ownership_token`（`memPhase2InsertSQL` / `memPhase2ClaimUpdateSQL`）；`pkg/memory/store.go:772-790` 的 `ResetScope`：项目 scope 直接删掉该 scope 的 consolidation job 行，全局 scope 用 `memResetJobSQL`（`store.go:251-260`）把行关成 `done` 并 `ownership_token=NULL`。

### 测试片段用到的真实 helper（`pkg/memory`，基线已有）

```go
// store_test.go:27 —— 新建一个 SQLite 状态库上的 *Store（t.Cleanup 关库）
func newTestStore(t *testing.T) *Store
// store_test.go:21-25
const testCwd = "/project"
var testProjectKey = ProjectKey(testCwd)
// jobs.go:70
func consolidateJobKey(agentID string, scope Scope) string
// jobs_test.go 既有用法（TestResetGlobalRecordsConsumptionEpoch，:163-194）
claim, err := store.TryClaimGlobalPhase2(ctx, GlobalScope())   // 返回 Phase2Claim{Outcome, OwnershipToken}
if err != nil || claim.Outcome != Phase2Claimed { ... }
store.DB.QueryRowContext(ctx, `SELECT status,COALESCE(ownership_token,''),... FROM fb_memory_jobs WHERE kind=? AND job_key=? AND agent_id=?`, JobKindConsolidate, consolidateJobKey(store.AgentID(), GlobalScope()), store.AgentID())
```

`jobs_test.go` 的 import 块当前只有 `context` / `testing` / `time` + `pkg/state`（别名 `state`）+ `pkg/state/dbx`；本计划只新增 `strings`（用于 arm 文本断言），放在 `context` 与 `testing` 之间（gofmt 字母序）。

### 项目约定

- Go 侧 `gofmt -l <改动的 .go>` 必须无输出；`go vet -tags fts5 ./pkg/memory` 必须 exit 0。
- 注释用英文（沿用文件风格），说明「为什么」而不是复述代码；不要写中点 `·`。
- 测试只用真实 SQLite `Store`（`newTestStore`），不要新建 fake；测试失败信息要写清「期望什么 / 实际是什么」（沿用 `jobs_test.go` 现有 `t.Fatalf("... = %q, want ...", ...)` 风格）。
- Conventional Commits + `git commit -s`（DCO）+ footer `Executed-by: <UI footer 模型显示名>@<effort>`（须过 `scripts/check-commit-message.sh`）。
- 新建 Go 文件名最多 2 个下划线（`TestFileNamesHaveAtMostTwoUnderscores`）；本计划不新建文件。

## Commands you will need

设 `WT` 为派发方给你的 worktree 根（如 `.worktrees/plan-634`），`MAIN_CHECKOUT` 为主检出路径（派发方告知；命令里不要写死 `/Users/...`）。

```bash
# worktree 准备（只在缺件时做一次）：Go 侧 go:embed 要 pkg/gateway/dist，third_party 是软链
cd "$WT"
cp -R "$MAIN_CHECKOUT/pkg/gateway/dist/." pkg/gateway/dist/    # 缺它 ./pkg/architecture 的 TestWebBuildLoadsNoExternalAsset 会红
for n in libtokenizers pdfium; do [ -e "third_party/$n" ] || ln -sfn "$MAIN_CHECKOUT/third_party/$n" "third_party/$n"; done
```

```bash
# Go 测试的公共环境前缀。TREE / PKG_CONFIG_PATH / go_env 都是 shell 状态：
# 每开一个新 shell 都要先跑一遍这三行，下面全部命令都依赖它们。
export TREE="$WT"
export PKG_CONFIG_PATH="$TREE/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
go_env() { FOREBRAIN_HOME="$(mktemp -d)" GOTMPDIR="${TMPDIR:-/tmp}" CGO_ENABLED=1 "$@"; }
```

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `cd "$TREE" && gofmt -l pkg/memory/jobs.go pkg/memory/jobs_test.go` | 无输出（exit 0） |
| vet | `cd "$TREE" && go_env go vet -tags fts5 ./pkg/memory` | exit 0，无输出 |
| SQLite 快照再生 | `cd "$TREE" && go_env go run -tags fts5 ./scripts/sqlite-sql-snapshot -out pkg/architecture/testdata/sqlite_sql_snapshot.json` | `wrote 300 statements to pkg/architecture/testdata/sqlite_sql_snapshot.json` |
| 快照条数 | `cd "$TREE" && grep -c '^  "' pkg/architecture/testdata/sqlite_sql_snapshot.json` | `300`（基线 299） |
| 新 arm 文本在快照里 | `cd "$TREE" && grep -c 'AND agent_id=? AND status=?",' pkg/architecture/testdata/sqlite_sql_snapshot.json` | `1`（基线 0；新 arm 收在 status 守卫） |
| 失败语句两条都在 | `cd "$TREE" && grep -c 'retry_remaining=retry_remaining-1,last_error' pkg/architecture/testdata/sqlite_sql_snapshot.json` | `2`（基线 1：stage-1 带 ownership 尾的那条 + 本计划改后的 phase-2 那条） |
| 快照守卫 | `cd "$TREE" && go_env go test -tags fts5 ./pkg/architecture -run '^TestSQLiteStatementsUnchanged$' -count=1 -v` | exit 0、`--- PASS: TestSQLiteStatementsUnchanged` 计数 = 1、`no tests to run` 计数 = 0 |
| 架构整包 | `cd "$TREE" && go_env go test -tags fts5 ./pkg/architecture -count=1` | `ok  .../pkg/architecture`（含 `TestSQLiteStatementsUnchanged`、`TestStatementsHaveDialectArms`、`TestEveryDBXSQLArmIsFilled`） |
| 记忆整包回归 | `cd "$TREE" && go_env go test -tags fts5 ./pkg/memory -count=1` | `ok  .../pkg/memory`（约 60–90 秒；超时就把 `-count=1` 拆成两步跑同一命令） |
| `pkg/run` 记忆冒烟 | 先按下方代码块设 `RUN2`，再 `cd "$TREE" && go_env go test -tags fts5 ./pkg/run -run "$RUN2" -count=1 -v` | `--- PASS` 计数 = 2 |

新增测试的精确 `-run` 正则（GFM 表格会吞裸竖线，所以统一放这里；Step 1 红态只跑前三条，全量绿态跑全部四条）：

```bash
# 三条已在 Step 1 就位的测试（红态与绿态都跑这三条）
NEW3='^TestMarkGlobalPhase2FailedRecordsTheFailure$|^TestMarkGlobalPhase2FailedClosesAnUnownedRow$|^TestPhase2FailArmsLeaveOwnershipToTheCaller$'
# 四条（Step 3 加完第四条之后）
NEW4='^TestMarkGlobalPhase2FailedRecordsTheFailure$|^TestMarkGlobalPhase2FailedClosesAnUnownedRow$|^TestPhase2FailArmsLeaveOwnershipToTheCaller$|^TestPhase2FailStatementMatchesItsArguments$'
# pkg/run 记忆冒烟（表格行 RUN2 用，两条）
RUN2='^TestMaybeLaunchMemoryStartupGating$|^TestMemPipelineHolderResetDropsTheCachedPipeline$'
```

## Scope

**In scope**（只许修改这些文件）：

- `pkg/memory/jobs.go`
- `pkg/memory/jobs_test.go`
- `pkg/architecture/testdata/sqlite_sql_snapshot.json`（**脚本再生，无回放块**：只在 Step 3 用官方脚本再生，绝不手改）

**Out of scope**（不要碰）：

- `plans/README.md` 与本计划文件（由 reviewer 维护状态）。
- `pkg/memory/jobs.go` 里除 `memPhase2FailSQL` 三方言 arm、新增 `memPhase2FailQuery`、`MarkGlobalPhase2Failed` 拼接之外的任何一行（含 `memJobMarkFailedSQL`、`MarkStage1Failed`、`MarkGlobalPhase2Succeeded`、`MarkStage1Succeeded*`、`TryClaimGlobalPhase2`、`HeartbeatGlobalPhase2`、`ResetScope` 的调用点）。
- 同领域兄弟计划的文件：`pkg/memory/pipeline.go`、`pkg/memory/store.go`、`pkg/memory/instruction.go`（635）、`pkg/memory/recall.go`、`pkg/memory/control.go`、`pkg/memory/storage.go`、`pkg/tui/*`、`pkg/gateway/*`、`frontend/*`。
- 其它 `dbx.SQL` 语句与其它 `pkg/architecture` 门禁（`fanOutBudgets`、分层、schema 迁移）：本计划不新增 import、不新增语句、不改 schema/表结构。

## Git workflow

在派发方提供的 worktree（形如 `.worktrees/<name>`，已含 605–633 的提交或由其 HEAD 切出）内工作，**不要自己创建 worktree**。按逻辑单元提交（Conventional Commits，建议一条提交：`fix(memory): join the phase-2 failure statement and its ownership guard`），提交用 `git commit -s`（DCO）并带 footer `Executed-by: <你的 UI footer 模型显示名>@<effort>`（必须能过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。本计划改了 SQLite 字面量，**必须**在同一提交里带上 Step 3 再生的 `pkg/architecture/testdata/sqlite_sql_snapshot.json`。**永不 push、永不 merge 到用户分支**。若派发简报要求留工作区不提交则按简报执行。

```bash
git status --porcelain -- pkg/memory/jobs.go pkg/memory/jobs_test.go pkg/architecture/testdata/sqlite_sql_snapshot.json
git diff --name-only
```

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

在 worktree 根（`$TREE`）逐条实跑，输出必须与右列一致（计数均已在基线树实跑核对）：

```bash
git status --porcelain -- pkg/memory/jobs.go pkg/memory/jobs_test.go pkg/architecture/testdata/sqlite_sql_snapshot.json   # 空
grep -c 'func (s \*Store) MarkGlobalPhase2Failed' pkg/memory/jobs.go                       # 1
grep -c 'memPhase2FailSQL = dbx.SQL{' pkg/memory/jobs.go                                   # 1
grep -c 'memPhase2FailSQL.For(d)+ownershipClause' pkg/memory/jobs.go                       # 1
grep -c 'ownershipClause' pkg/memory/jobs.go                                               # 3
grep -c 'dbx.Placeholder(d, 9)' pkg/memory/jobs.go                                         # 1
grep -c 'func memPhase2FailQuery' pkg/memory/jobs.go                                       # 0
grep -c 'ownership_token=?' pkg/memory/jobs.go                                             # 16
grep -c 'AND status=? AND ownership_token' pkg/memory/jobs.go                              # 11
grep -rn 'memPhase2FailSQL' pkg/ --include=*.go | grep -v _test | wc -l                    # 2（jobs.go:257 定义 + jobs.go:926 使用）
grep -c 'func Test' pkg/memory/jobs_test.go                                                # 4
grep -c 'MarkGlobalPhase2Failed' pkg/memory/jobs_test.go                                   # 0
grep -c 'parameterMarks' pkg/memory/jobs_test.go                                           # 0
wc -l pkg/memory/jobs.go pkg/memory/jobs_test.go                                           # 940 / 194
grep -c '^  "' pkg/architecture/testdata/sqlite_sql_snapshot.json                          # 299
grep -c 'func TestSQLiteStatementsUnchanged' pkg/architecture/sqlite_sql_test.go           # 1
```

前置计划契约（缺失 → `STOP 2`）：

```bash
grep -c 'MarkGlobalPhase2Failed(ctx, scope, claim.OwnershipToken, reason, false)' pkg/memory/pipeline.go   # 1
grep -c 'MarkGlobalPhase2Failed(ctx, scope, claim.OwnershipToken, reason, true)' pkg/memory/pipeline.go    # 1
grep -c 'memResetJobSQL = dbx.SQL{' pkg/memory/store.go                                                    # 1
grep -c 'ownership_token=NULL' pkg/memory/store.go                                                         # 1
```

再逐段对照 `## Current state` 的三段摘录（`memPhase2FailSQL` 三方言 arm、`MarkGlobalPhase2Failed` 全文、`jobs_test.go` 的 import 块）。摘录内容对不上（不是行号移动）→ `STOP 1`。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

本步只有 **2 个 EDIT 块**，都在 `pkg/memory/jobs_test.go`：块 1 给 import 块加 `strings`；块 2 在文件末尾追加 `parameterMarks` helper 与三条测试（`TestMarkGlobalPhase2FailedRecordsTheFailure`、`TestMarkGlobalPhase2FailedClosesAnUnownedRow`、`TestPhase2FailArmsLeaveOwnershipToTheCaller`）。本步结束后**累计补丁块数 = 2**（= `K_red`），包可编译、这三条必红。

<!-- EDIT pkg/memory/jobs_test.go -->
Find:
```go
import (
	"context"
	"testing"
	"time"

	state "github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
)
```
Replace:
```go
import (
	"context"
	"strings"
	"testing"
	"time"

	state "github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
)
```

<!-- EDIT pkg/memory/jobs_test.go -->
Find:
```go
	if finishedAt < before || finishedAt > now || leaseUntil != 0 || ownership != "" {
		t.Fatalf("global job after reset = finished_at=%d lease_until=%d ownership=%q, want a closed, unowned row", finishedAt, leaseUntil, ownership)
	}
}
```
Replace:
```go
	if finishedAt < before || finishedAt > now || leaseUntil != 0 || ownership != "" {
		t.Fatalf("global job after reset = finished_at=%d lease_until=%d ownership=%q, want a closed, unowned row", finishedAt, leaseUntil, ownership)
	}
}

// parameterMarks returns the parameter markers of one statement in the order
// they appear: one "?" per placeholder on SQLite and MySQL, one "$n" per
// numbered placeholder on PostgreSQL.
func parameterMarks(statement string) []string {
	var marks []string
	for i := 0; i < len(statement); i++ {
		switch {
		case statement[i] == '?':
			marks = append(marks, "?")
		case statement[i] == '$':
			j := i + 1
			for j < len(statement) && statement[j] >= '0' && statement[j] <= '9' {
				j++
			}
			if j == i+1 {
				continue
			}
			marks = append(marks, statement[i:j])
			i = j - 1
		}
	}
	return marks
}

// TestMarkGlobalPhase2FailedRecordsTheFailure pins the bookkeeping a failed
// consolidation pass leaves on its job row. The statement is assembled from a
// shared arm plus the ownership condition a call may match, and before the two
// were joined correctly every dialect failed the call with a SQL syntax error:
// the row stayed running with no last_error and no retry spent.
func TestMarkGlobalPhase2FailedRecordsTheFailure(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	claim, err := store.TryClaimGlobalPhase2(ctx, GlobalScope())
	if err != nil || claim.Outcome != Phase2Claimed {
		t.Fatalf("setup claim=%#v err=%v", claim, err)
	}
	jobKey := consolidateJobKey(store.AgentID(), GlobalScope())
	type jobRow struct {
		status, ownership, lastError string
		retryAt                      int64
		retryRemaining               int
	}
	read := func() jobRow {
		t.Helper()
		var row jobRow
		if err := store.DB.QueryRowContext(ctx,
			`SELECT status,COALESCE(ownership_token,''),COALESCE(last_error,''),COALESCE(retry_at,0),retry_remaining
			FROM fb_memory_jobs WHERE kind=? AND job_key=? AND agent_id=?`,
			JobKindConsolidate, jobKey, store.AgentID()).Scan(&row.status, &row.ownership, &row.lastError, &row.retryAt, &row.retryRemaining); err != nil {
			t.Fatalf("read the consolidation job row: %v", err)
		}
		return row
	}
	// A failure reported under a token the row does not carry — a reset
	// re-enqueued the pass, or another pass owns it now — changes nothing.
	if updated, err := store.MarkGlobalPhase2Failed(ctx, GlobalScope(), "a-token-the-row-does-not-carry", "superseded", false); err != nil || updated {
		t.Fatalf("failure reported for a foreign token: updated=%v err=%v, want false and no error", updated, err)
	}
	if row := read(); row.status != jobStatusRunning || row.ownership != claim.OwnershipToken || row.lastError != "" || row.retryAt != 0 || row.retryRemaining != defaultRetryRemaining {
		t.Fatalf("row after a foreign token = %+v, want the running row left alone", row)
	}
	before := time.Now().Unix()
	updated, err := store.MarkGlobalPhase2Failed(ctx, GlobalScope(), claim.OwnershipToken, "model returned nothing", false)
	after := time.Now().Unix()
	if err != nil || !updated {
		t.Fatalf("failure reported for the owning token: updated=%v err=%v, want the row stamped", updated, err)
	}
	row := read()
	if row.status != jobStatusError || row.lastError != "model returned nothing" || row.retryRemaining != defaultRetryRemaining-1 {
		t.Fatalf("row after the failure = %+v, want status=%q last_error=%q retry_remaining=%d", row, jobStatusError, "model returned nothing", defaultRetryRemaining-1)
	}
	if row.retryAt < before+phase2RetryDelay || row.retryAt > after+phase2RetryDelay {
		t.Fatalf("retry_at=%d, want now+%d inside [%d,%d]", row.retryAt, phase2RetryDelay, before+phase2RetryDelay, after+phase2RetryDelay)
	}
	if row.ownership != claim.OwnershipToken {
		t.Fatalf("ownership_token=%q after the failure, want %q kept", row.ownership, claim.OwnershipToken)
	}
}

// TestMarkGlobalPhase2FailedClosesAnUnownedRow pins the allowUnowned path: a
// pass whose reset cleared the row's ownership token can still close its own
// row, while a row that carries a token still has to match — the two forms of
// the appended ownership condition are not interchangeable, and the shared arm
// must not carry one of its own.
func TestMarkGlobalPhase2FailedClosesAnUnownedRow(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	scope := Scope{Kind: ScopeProject, Key: testProjectKey}
	claim, err := store.TryClaimGlobalPhase2(ctx, scope)
	if err != nil || claim.Outcome != Phase2Claimed {
		t.Fatalf("setup claim=%#v err=%v", claim, err)
	}
	jobKey := consolidateJobKey(store.AgentID(), scope)
	read := func() (status, ownership, lastError string) {
		t.Helper()
		if err := store.DB.QueryRowContext(ctx,
			`SELECT status,COALESCE(ownership_token,''),COALESCE(last_error,'') FROM fb_memory_jobs WHERE kind=? AND job_key=? AND agent_id=?`,
			JobKindConsolidate, jobKey, store.AgentID()).Scan(&status, &ownership, &lastError); err != nil {
			t.Fatalf("read the consolidation job row: %v", err)
		}
		return status, ownership, lastError
	}
	// allowUnowned still requires the token when the row carries one.
	if updated, err := store.MarkGlobalPhase2Failed(ctx, scope, "a-token-the-row-does-not-carry", "superseded", true); err != nil || updated {
		t.Fatalf("allowUnowned against a row owned by another token: updated=%v err=%v, want false and no error", updated, err)
	}
	// A reset that closes the row leaves no token behind; only the
	// allowUnowned form can close it.
	if _, err := store.DB.ExecContext(ctx, `UPDATE fb_memory_jobs SET ownership_token=NULL WHERE kind=? AND job_key=? AND agent_id=?`,
		JobKindConsolidate, jobKey, store.AgentID()); err != nil {
		t.Fatalf("clear the row's ownership token: %v", err)
	}
	if updated, err := store.MarkGlobalPhase2Failed(ctx, scope, claim.OwnershipToken, "lost ownership", false); err != nil || updated {
		t.Fatalf("strict failure on an unowned row: updated=%v err=%v, want false and no error", updated, err)
	}
	if status, _, lastError := read(); status != jobStatusRunning || lastError != "" {
		t.Fatalf("unowned row after the strict failure = status=%q last_error=%q, want it left running", status, lastError)
	}
	if updated, err := store.MarkGlobalPhase2Failed(ctx, scope, claim.OwnershipToken, "lost ownership", true); err != nil || !updated {
		t.Fatalf("allowUnowned failure on an unowned row: updated=%v err=%v, want the row stamped", updated, err)
	}
	if status, _, lastError := read(); status != jobStatusError || lastError != "lost ownership" {
		t.Fatalf("unowned row after the failure = status=%q last_error=%q, want status=%q last_error=%q", status, lastError, jobStatusError, "lost ownership")
	}
}

// TestPhase2FailArmsLeaveOwnershipToTheCaller pins the seam the failure
// statement needs on every dialect: the shared arm carries the eight parameters
// up to the status guard and the ownership condition is appended by the caller,
// so the allowUnowned form (ownership_token IS NULL) can replace it instead of
// colliding with it. SQLite and MySQL write every marker as "?", PostgreSQL
// numbers them, so the arm's last marker is $8.
func TestPhase2FailArmsLeaveOwnershipToTheCaller(t *testing.T) {
	for _, tc := range []struct {
		dialect dbx.Dialect
		last    string
	}{
		{dbx.SQLite, "?"},
		{dbx.MySQL, "?"},
		{dbx.Postgres, "$8"},
	} {
		arm := memPhase2FailSQL.For(tc.dialect)
		if strings.Contains(arm, "ownership_token") {
			t.Fatalf("%s arm carries an ownership condition of its own, which the appended one then collides with: %q", tc.dialect, arm)
		}
		marks := parameterMarks(arm)
		if len(marks) != 8 || marks[7] != tc.last {
			t.Fatalf("%s arm markers = %v, want 8 markers ending in %q", tc.dialect, marks, tc.last)
		}
	}
}
```

**Verify**（此时是**预期失败**，不是 build failed / 不是 no tests to run）：

```bash
cd "$TREE" && gofmt -l pkg/memory/jobs_test.go            # 无输出
cd "$TREE" && go_env go test -tags fts5 ./pkg/memory -run "$NEW3" -count=1 -v > /tmp/p634-red.log 2>&1; echo "exit=$?"
grep -c '^--- FAIL:' /tmp/p634-red.log                     # 3
grep -c '^--- PASS:' /tmp/p634-red.log                     # 0
grep -c 'no tests to run' /tmp/p634-red.log                # 0
grep -c 'build failed' /tmp/p634-red.log                   # 0
```
预期：`exit=1`、三条 `--- FAIL`、零 `--- PASS`；失败关键字是 `syntax error`（两条行为用例：`failure reported for the foreign token: updated=false err=near "ownership_token": syntax error` / `allowUnowned against a row owned by another token: updated=false err=near "(": syntax error`）与 arm 断言（`sqlite arm carries an ownership condition of its own, ...`）。失败原因必须是这三条；任何编译错误、`no tests to run` 或失败关键字不是这三条（属第一次就无效的红态）→ `STOP 5`（该类无效红态第一次即可停，不必先修再重跑）。

### Step 2: 生产修复（三方言 arm 收在 status 守卫 + 渲染函数 + 调用点）

本步 **2 个 EDIT 块**，都在 `pkg/memory/jobs.go`：块 3 改 `memPhase2FailSQL` 的三方言 arm 尾部并补一段「为什么 arm 不带 ownership」的注释；块 4 新增 `memPhase2FailQuery` 并把 `MarkGlobalPhase2Failed` 的拼接换成它。两块一起应用后包编译通过。本步结束后**累计补丁块数 = 4**。

<!-- EDIT pkg/memory/jobs.go -->
Find:
```go
	memPhase2FailSQL = dbx.SQL{
		SQLite: `UPDATE fb_memory_jobs SET status=?,finished_at=?,lease_until=NULL,retry_at=?,retry_remaining=retry_remaining-1,last_error=?
		WHERE kind=? AND job_key=? AND agent_id=? AND status=? AND ownership_token=?`,
		MySQL: `UPDATE fb_memory_jobs SET status=?,finished_at=?,lease_until=NULL,retry_at=?,retry_remaining=retry_remaining-1,last_error=?
		WHERE kind=? AND job_key=? AND agent_id=? AND status=? AND ownership_token=?`,
		Postgres: `UPDATE fb_memory_jobs SET status=$1,finished_at=$2,lease_until=NULL,retry_at=$3,retry_remaining=retry_remaining-1,last_error=$4
		WHERE kind=$5 AND job_key=$6 AND agent_id=$7 AND status=$8 AND ownership_token=$9`,
	}
```
Replace:
```go
	// memPhase2FailSQL stops at the status guard: the ownership condition is
	// appended by memPhase2FailQuery, because a pass whose scope was reset can
	// close the row it abandoned (ownership_token IS NULL) as well as the row
	// it still owns, and only one of the two forms can match a given call.
	memPhase2FailSQL = dbx.SQL{
		SQLite: `UPDATE fb_memory_jobs SET status=?,finished_at=?,lease_until=NULL,retry_at=?,retry_remaining=retry_remaining-1,last_error=?
		WHERE kind=? AND job_key=? AND agent_id=? AND status=?`,
		MySQL: `UPDATE fb_memory_jobs SET status=?,finished_at=?,lease_until=NULL,retry_at=?,retry_remaining=retry_remaining-1,last_error=?
		WHERE kind=? AND job_key=? AND agent_id=? AND status=?`,
		Postgres: `UPDATE fb_memory_jobs SET status=$1,finished_at=$2,lease_until=NULL,retry_at=$3,retry_remaining=retry_remaining-1,last_error=$4
		WHERE kind=$5 AND job_key=$6 AND agent_id=$7 AND status=$8`,
	}
```

<!-- EDIT pkg/memory/jobs.go -->
Find:
```go
func (s *Store) MarkGlobalPhase2Failed(ctx context.Context, scope Scope, ownershipToken, reason string, allowUnowned bool) (bool, error) {
	if s == nil || s.DB == nil {
		return false, nil
	}
	agentID, err := s.agent()
	if err != nil {
		return false, err
	}
	d := dbx.DialectOf(s.DB)
	token := dbx.Placeholder(d, 9)
	ownershipClause := `ownership_token=` + token
	if allowUnowned {
		ownershipClause = `(ownership_token=` + token + ` OR ownership_token IS NULL)`
	}
	now := time.Now().Unix()
	result, err := dbx.Exec(ctx, s.DB, memPhase2FailSQL.For(d)+ownershipClause,
		jobStatusError, now, now+phase2RetryDelay, reason, JobKindConsolidate, consolidateJobKey(agentID, scope), agentID, jobStatusRunning, ownershipToken)
```
Replace:
```go
// memPhase2FailQuery renders the failure statement for d: the shared arm plus
// the ownership condition this call is allowed to match. The appended
// condition is the statement's ninth parameter, the ownership token the caller
// passes last.
func memPhase2FailQuery(d dbx.Dialect, allowUnowned bool) string {
	token := dbx.Placeholder(d, 9)
	ownership := ` AND ownership_token=` + token
	if allowUnowned {
		ownership = ` AND (ownership_token=` + token + ` OR ownership_token IS NULL)`
	}
	return memPhase2FailSQL.For(d) + ownership
}

func (s *Store) MarkGlobalPhase2Failed(ctx context.Context, scope Scope, ownershipToken, reason string, allowUnowned bool) (bool, error) {
	if s == nil || s.DB == nil {
		return false, nil
	}
	agentID, err := s.agent()
	if err != nil {
		return false, err
	}
	now := time.Now().Unix()
	result, err := dbx.Exec(ctx, s.DB, memPhase2FailQuery(dbx.DialectOf(s.DB), allowUnowned),
		jobStatusError, now, now+phase2RetryDelay, reason, JobKindConsolidate, consolidateJobKey(agentID, scope), agentID, jobStatusRunning, ownershipToken)
```

**Verify**（三条测试必须转绿，且 `gofmt`/`vet`/新计数齐）：

```bash
cd "$TREE" && gofmt -l pkg/memory/jobs.go pkg/memory/jobs_test.go    # 无输出
cd "$TREE" && go_env go vet -tags fts5 ./pkg/memory                  # exit 0，无输出
cd "$TREE" && go_env go test -tags fts5 ./pkg/memory -run "$NEW3" -count=1 -v > /tmp/p634-green3.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/p634-green3.log          # 3
grep -c '^--- FAIL:' /tmp/p634-green3.log          # 0
grep -c 'no tests to run' /tmp/p634-green3.log     # 0
grep -c 'func memPhase2FailQuery' pkg/memory/jobs.go     # 1
grep -c 'ownershipClause' pkg/memory/jobs.go             # 0
grep -c 'ownership_token=?' pkg/memory/jobs.go           # 14
grep -c 'AND status=? AND ownership_token' pkg/memory/jobs.go  # 9
```
（`grep -c 'ownership_token=?'` 由 16 降到 14、`grep -c 'AND status=? AND ownership_token'` 由 11 降到 9：少的正是 `memPhase2FailSQL` 的 SQLite/MySQL 两行 arm 尾；`ownershipClause` 从 3 处降到 0 处。）任一计数不符或测试没转绿 → 先按 `STOP 5` 停手。

**此时 `TestSQLiteStatementsUnchanged` 预期变红**（`memPhase2FailSQL.SQLite` 文本已改、快照未再生）——Step 3 处理，不要手改快照。

### Step 3: 方言拼装断言 + SQL 快照再生

先加第 4 条测试（块 5）把拼接结果的占位符个数、Postgres 序号与两种 ownership 后缀钉住；再再生快照并跑架构门禁。

> 说明：这条测试引用 `memPhase2FailQuery`，它在 Step 2 才存在（先红要求的是「缺陷行为先红」，而函数还不存在时引用只能得到编译错误，不是有效红态），所以放在 Step 2 之后。它的承重性由 mutation 证明（见评审记录：把 `dbx.Placeholder(d, 9)` 改成 `10` → 该测试在 Postgres arm 上变红，而 SQLite 行为用例全绿；去掉 ` AND ` → 行为用例与该测试同时变红）。

本步 **1 个 EDIT 块**（累计补丁块数 = 5 = `K_total`），在 `pkg/memory/jobs_test.go` 末尾追加第四条测试：

<!-- EDIT pkg/memory/jobs_test.go -->
Find:
```go
		marks := parameterMarks(arm)
		if len(marks) != 8 || marks[7] != tc.last {
			t.Fatalf("%s arm markers = %v, want 8 markers ending in %q", tc.dialect, marks, tc.last)
		}
	}
}
```
Replace:
```go
		marks := parameterMarks(arm)
		if len(marks) != 8 || marks[7] != tc.last {
			t.Fatalf("%s arm markers = %v, want 8 markers ending in %q", tc.dialect, marks, tc.last)
		}
	}
}

// TestPhase2FailStatementMatchesItsArguments pins the statement the caller
// assembles in every dialect: nine parameter markers — the arm's eight plus the
// appended ownership condition — with PostgreSQL numbering them $1..$9 in
// order, so the nine arguments MarkGlobalPhase2Failed passes line up one for
// one. Both ownership forms are checked, since only the appended one differs.
func TestPhase2FailStatementMatchesItsArguments(t *testing.T) {
	const argCount = 9
	numbered := []string{"$1", "$2", "$3", "$4", "$5", "$6", "$7", "$8", "$9"}
	for _, d := range []dbx.Dialect{dbx.SQLite, dbx.MySQL, dbx.Postgres} {
		token := dbx.Placeholder(d, 9)
		for _, tc := range []struct {
			allowUnowned bool
			suffix       string
		}{
			{false, ` AND ownership_token=` + token},
			{true, ` AND (ownership_token=` + token + ` OR ownership_token IS NULL)`},
		} {
			statement := memPhase2FailQuery(d, tc.allowUnowned)
			marks := parameterMarks(statement)
			if len(marks) != argCount {
				t.Fatalf("%s allowUnowned=%v: %d parameter markers, want %d: %q", d, tc.allowUnowned, len(marks), argCount, statement)
			}
			if d == dbx.Postgres {
				for i, mark := range marks {
					if mark != numbered[i] {
						t.Fatalf("postgres allowUnowned=%v: marker %d is %q, want %q: %q", tc.allowUnowned, i+1, mark, numbered[i], statement)
					}
				}
			}
			if len(statement) < len(tc.suffix) || statement[len(statement)-len(tc.suffix):] != tc.suffix {
				t.Fatalf("%s allowUnowned=%v: statement ends %q, want it to end %q", d, tc.allowUnowned, statement[len(statement)-len(tc.suffix):], tc.suffix)
			}
		}
	}
}
```

再再生 SQLite 快照（**必须**用官方脚本，绝不手改快照任何一行）：

```bash
cd "$TREE" && cp pkg/architecture/testdata/sqlite_sql_snapshot.json /tmp/p634-snap-before.json
cd "$TREE" && go_env go run -tags fts5 ./scripts/sqlite-sql-snapshot -out pkg/architecture/testdata/sqlite_sql_snapshot.json
# 期望：wrote 300 statements to pkg/architecture/testdata/sqlite_sql_snapshot.json
cd "$TREE" && diff /tmp/p634-snap-before.json pkg/architecture/testdata/sqlite_sql_snapshot.json
# 期望：恰 1 行新增（`>` 一行，新的 8 参数 SQLite arm），0 行删除
# 注：有差异时 diff 退出码为 1 属预期（不是失败）；只看输出是否恰 1 行 `>`（`259a260`）、0 行 `<`，或写成 `diff ... || true`）
cd "$TREE" && grep -c '^  "' pkg/architecture/testdata/sqlite_sql_snapshot.json    # 300
```

**Verify**：

```bash
cd "$TREE" && gofmt -l pkg/memory/jobs.go pkg/memory/jobs_test.go     # 无输出
cd "$TREE" && go_env go test -tags fts5 ./pkg/memory -run "$NEW4" -count=1 -v > /tmp/p634-green4.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/p634-green4.log      # 4
grep -c '^--- FAIL:' /tmp/p634-green4.log      # 0
grep -c 'no tests to run' /tmp/p634-green4.log # 0
cd "$TREE" && go_env go test -tags fts5 ./pkg/architecture -run '^TestSQLiteStatementsUnchanged$' -count=1 -v > /tmp/p634-sql.log 2>&1; echo "exit=$?"
grep -c '^--- PASS: TestSQLiteStatementsUnchanged' /tmp/p634-sql.log    # 1
grep -c 'no tests to run' /tmp/p634-sql.log                             # 0
cd "$TREE" && go_env go test -tags fts5 ./pkg/architecture -count=1    # ok .../pkg/architecture
```
预期：4 条新测试全 PASS；`TestSQLiteStatementsUnchanged` 恰 1 条 PASS；`./pkg/architecture` 整包 `ok`（含 `TestStatementsHaveDialectArms`、`TestEveryDBXSQLArmIsFilled`）。快照条数不是 300、或 diff 不止 1 行新增（说明动了别处或手改了文件）→ `STOP 4`。

### Step 4: 回归与收尾

```bash
cd "$TREE" && gofmt -l pkg/memory/jobs.go pkg/memory/jobs_test.go   # 无输出
cd "$TREE" && go_env go vet -tags fts5 ./pkg/memory                 # exit 0
cd "$TREE" && go_env go test -tags fts5 ./pkg/memory -count=1       # ok .../pkg/memory
cd "$TREE" && go_env go test -tags fts5 ./pkg/run -run '^TestMaybeLaunchMemoryStartupGating$|^TestMemPipelineHolderResetDropsTheCachedPipeline$' -count=1 -v > /tmp/p634-run.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/p634-run.log          # 2
grep -c 'no tests to run' /tmp/p634-run.log     # 0
git status --porcelain -- pkg/memory/jobs.go pkg/memory/jobs_test.go pkg/architecture/testdata/sqlite_sql_snapshot.json   # 这 3 个文件
git diff --name-only                                                                                                        # 只有这 3 个文件
```
`./pkg/memory` 整包出现任何 FAIL → 若失败点落在本计划改的两个文件上，按 `STOP 5` 停手；若落在 Out of scope 的 peer 文件上，按 `STOP 6` 原样上报（不修、不回退、不绕过）。

## Test plan

参照 `pkg/memory/jobs_test.go` 现有 `TestResetGlobalRecordsConsumptionEpoch`（`TryClaimGlobalPhase2` + 直接读 `fb_memory_jobs` 断言行字段）与 `TestResetCancelsInFlightStageOneExtraction`（真 `Store` + 真 SQLite、`t.Fatalf` 写清期望/实际）两条模式；不引入 fake、不新建测试文件。

1. `TestMarkGlobalPhase2FailedRecordsTheFailure`（Step 1，红→绿）—— **缺陷回归（正常路径 + 失败路径）**：`TryClaimGlobalPhase2(GlobalScope())` 拿到 `Phase2Claimed` 后
   - 先用「行上没有的 token」调 `MarkGlobalPhase2Failed(..., false)` → 必须 `updated=false, err=nil`，且行保持 `running` + 原 token + `last_error=''` + `retry_at=0` + `retry_remaining=defaultRetryRemaining`（**不误伤别的 pass 的行**）；
   - 再用真 token 调一次 → 必须 `updated=true, err=nil`，且行变成 `status='error'`、`last_error='model returned nothing'`、`retry_remaining = defaultRetryRemaining-1`、`retry_at ∈ [before+phase2RetryDelay, after+phase2RetryDelay]`、`ownership_token` 仍是原 token（成功语句只动 SET 里那几列）。
   - 红态命中的正是根因：`updated=false err=near "ownership_token": syntax error`。
2. `TestMarkGlobalPhase2FailedClosesAnUnownedRow`（Step 1，红→绿）—— **`allowUnowned=true` 路径 + 互斥语义**：
   - `allowUnowned=true` 但 token 不匹配（行仍有 token）→ `updated=false, err=nil`（`OR NULL` 不能变成「随便匹配」）；
   - 直接 `UPDATE fb_memory_jobs SET ownership_token=NULL` 造出「运行中、无主」的行后：`allowUnowned=false` → `updated=false, err=nil` 且行仍 `running`（strict 形态不许碰它）；`allowUnowned=true` → `updated=true, err=nil`，行变 `status='error'`、`last_error='lost ownership'`。
   - 红态命中的是 `err=near "(": syntax error`。
3. `TestPhase2FailArmsLeaveOwnershipToTheCaller`（Step 1，红→绿）—— **三方言结构断言（不依赖真库）**：`memPhase2FailSQL.For(d)` 三个方言的 arm 都不含 `ownership_token`，且参数标记恰 8 个、最后一个分别是 `?`（SQLite/MySQL）与 `$8`（Postgres）。红态命中：`sqlite arm carries an ownership condition of its own, ...`。
4. `TestPhase2FailStatementMatchesItsArguments`（Step 3，绿；承重性由 mutation 证明）—— **三方言拼装断言**：对 `memPhase2FailQuery(d, false/true)` × 三方言：参数标记恰 9 个；Postgres 的标记按序是 `$1..$9`（连续、无 `$10`、无重复）；语句后缀恰为 ` AND ownership_token=?` 或 ` AND (ownership_token=? OR ownership_token IS NULL)`（Postgres 为 `$9` 形态）。

边界与失败路径覆盖：无主行（`ownership_token IS NULL`）、外来 token、`allowUnowned` 两种取值、三方言 × 两种后缀、参数个数（9）与 Postgres 连续性。

回归包与预期：`./pkg/memory` 整包 `ok`（含不在 In scope 的 `pipeline_test.go` / `instruction_test.go` / `store_test.go` 中调用 `MarkGlobalPhase2Succeeded` 与经 `runStage2` 走到 `fail` 的用例）；`./pkg/architecture` 整包 `ok`（SQLite 快照 + 三方言 arm 门禁）；`./pkg/run` 两条记忆冒烟 `--- PASS` 2 条。

## Done criteria

- [ ] 只有 3 个 In scope 文件被改动：`git status --porcelain -- pkg/memory/jobs.go pkg/memory/jobs_test.go pkg/architecture/testdata/sqlite_sql_snapshot.json` 只列出这三个（提交后为空）；`git diff --name-only` 里没有任何 Scope 外的文件。
- [ ] `gofmt -l pkg/memory/jobs.go pkg/memory/jobs_test.go` 无输出；`go vet -tags fts5 ./pkg/memory` exit 0。
- [ ] 新测试 4 条全绿：`-run "$NEW4"` 后 `grep -c '^--- PASS:'` = **4**、`grep -c '^--- FAIL:'` = **0**、`grep -c 'no tests to run'` = **0**；树内 `grep -c 'func TestMarkGlobalPhase2Failed' pkg/memory/jobs_test.go` = **2**、`grep -c 'func TestPhase2FailArmsLeaveOwnershipToTheCaller' pkg/memory/jobs_test.go` = **1**、`grep -c 'func TestPhase2FailStatementMatchesItsArguments' pkg/memory/jobs_test.go` = **1**、`grep -c 'func parameterMarks' pkg/memory/jobs_test.go` = **1**、`grep -c 'func Test' pkg/memory/jobs_test.go` = **8**。
- [ ] 生产侧计数：`grep -c 'func memPhase2FailQuery' pkg/memory/jobs.go` = **1**；`grep -c 'ownershipClause' pkg/memory/jobs.go` = **0**；`grep -c 'ownership_token=?' pkg/memory/jobs.go` = **14**；`grep -c 'AND status=? AND ownership_token' pkg/memory/jobs.go` = **9**；`grep -c 'memPhase2FailQuery(' pkg/memory/jobs.go` = **2**（定义 1 + 调用 1）；`grep -c 'func (s \*Store) MarkGlobalPhase2Failed' pkg/memory/jobs.go` = **1**；`grep -c 'dbx.Placeholder(d, 9)' pkg/memory/jobs.go` = **1**。
- [ ] SQL 快照：`go run -tags fts5 ./scripts/sqlite-sql-snapshot -out pkg/architecture/testdata/sqlite_sql_snapshot.json` 打印 `wrote 300 statements to pkg/architecture/testdata/sqlite_sql_snapshot.json`；`grep -c '^  "' pkg/architecture/testdata/sqlite_sql_snapshot.json` = **300**（基线 299）；`grep -c 'AND agent_id=? AND status=?",' pkg/architecture/testdata/sqlite_sql_snapshot.json` = **1**（基线 0，新的 8 参数 arm）；`grep -c 'retry_remaining=retry_remaining-1,last_error' pkg/architecture/testdata/sqlite_sql_snapshot.json` = **2**（基线 1：stage-1 带 ownership 尾的那条 + phase-2 新 arm 那条）；再生前后 `diff` 恰 1 行新增、0 行删除。快照是脚本再生的产物，**手改任何一行都是失败**。
- [ ] `./pkg/architecture` 整包 `ok`；其中 `-run '^TestSQLiteStatementsUnchanged$' -v` 恰 **1** 条 `--- PASS: TestSQLiteStatementsUnchanged`、`no tests to run` 计数 0。
- [ ] `./pkg/memory` 整包 `ok`（无 FAIL）；`./pkg/run -run '^TestMaybeLaunchMemoryStartupGating$|^TestMemPipelineHolderResetDropsTheCachedPipeline$'` 恰 **2** 条 `--- PASS`。
- [ ] 提交按 `## Git workflow`：Conventional Commit + `git commit -s` + footer `Executed-by: <显示名>@<effort>`，且同一条提交里带上了再生的 `pkg/architecture/testdata/sqlite_sql_snapshot.json`；未 push。

## STOP conditions

1. Step 0 的锚点/摘录与 `## Current state` 不符（内容漂移，不是行号移动）：例如 `memPhase2FailSQL` 三方言 arm 文本、`MarkGlobalPhase2Failed` 函数体、或 `jobs_test.go` 的 import 块与摘录对不上。
2. 前置计划的契约缺失：`pkg/memory/pipeline.go` 里 `fail` 闭包不再以 `MarkGlobalPhase2Failed(..., false)` / `(..., true)` 成对调用，或 `ResetScope` 的 `ownership_token=NULL` 语句不在，或 `pkg/state/dbx` 的 `Placeholder`/`Exec` 签名变了。
3. 需要修改 Out of scope 文件才能让测试变绿 —— 尤其 `pkg/memory/pipeline.go`（`fail` 闭包）、`pkg/memory/store.go`、`pkg/memory/jobs.go` 里本计划点名的三处之外的任何函数（含 `memJobMarkFailedSQL`/`MarkStage1Failed`）、`pkg/architecture` 的任何门禁代码。**发现必须改它们 → 停下来报告，不要越界**。
4. SQL 快照再生后语句数不是 **300**，或 `diff` 除新增的 `memPhase2FailSQL.SQLite` 那 1 行之外还有别的差异（删除/改动其它语句），或 `TestSQLiteStatementsUnchanged` / `TestStatementsHaveDialectArms` / `TestEveryDBXSQLArmIsFilled` 变红 —— 停止并报告，不要手改快照、不要给方言加例外。
5. 同一处 Verify 修一次后第二次仍失败（例如三条行为用例仍是 `syntax error`、或 `--- PASS` 计数不足 4、或 `gofmt`/`vet` 不干净）→ 停止并附两次完整输出；**编译错误、`no tests to run`、或红态失败关键字不是预期三条，属第一次就无效的红态，第一次即可按本条停下、不必先修再重跑**。
6. 回归失败点落在非本计划改动的 peer 文件上（`pipeline_test.go`、`instruction_test.go`、`store_test.go` 等 Out of scope 测试文件）→ 原样上报，不修、不回退、不绕过。
7. 需要改 schema / 加迁移 / 新增 `dbx.SQL` 语句才能实现（例如要给 `fb_memory_jobs` 加列、或想把 allowUnowned 变成第二条语句）→ 停止并报告，本计划契约是「只改 `memPhase2FailSQL` 文本 + 一处拼接」。
8. 发现 `MarkGlobalPhase2Failed` 的别的语义问题（例如 `retry_remaining` 减到负数、`ownership_token` 未清）需要一并改 → 停止并报告，不要顺手改语义。

## Maintenance notes

- **非功能**：改动只在失败路径上多一条已存在的 UPDATE（语句数不变、无新增查询、无额外锁）；`memPhase2FailQuery` 是纯字符串拼接，每次调用分配一个小字符串（失败路径，频率极低，可忽略）；无 goroutine、无事务、无超时/取消语义改动；`dbx.Exec` 在 MySQL/Postgres 上仍走它自带的短事务写锁。三方言语义一致：同一条件、同一参数顺序，只是占位符拼写不同（`?` vs `$n`）。
- **reviewer 必查点**：① `memPhase2FailSQL` 三方言 arm 是否都收在 `status=?`/`$8`（8 个参数），`memPhase2FailQuery` 追加的 ` AND ` 与第 9 个占位符是否与 `dbx.Exec` 的 9 个参数一一对应（参数顺序 `status, finished_at, retry_at, last_error, kind, job_key, agent_id, status, ownership_token`）；② `memJobMarkFailedSQL`（stage-1）是否被误改（**必须没改**）；③ 快照 diff 是否恰 1 行新增，`grep -c '^  "'` 是否 = 300、`grep -c 'retry_remaining=retry_remaining-1,last_error'` 是否 = 2；④ 新测试是否真钉住缺陷（Step 1 红态必须是 `syntax error` 与 arm 断言，不是 no tests）。
- **刻意延后 / 只记录**：
  - `allowUnowned` 的 `OR ownership_token IS NULL` 分支目前没有真实生产路径能产生「`status='running'` 且 `ownership_token IS NULL`」的行（认领必写 token；`ResetScope(project)` 删行；`ResetScope(global)` 关成 `done`）。也就是说 `pipeline.go` 里 `!updated` 之后那次 `allowUnowned=true` 的调用今天仍是空转。是否删掉这个 flag、以及 `fail` 闭包是否该记录 `MarkGlobalPhase2Failed` 返回的错误（现在 `updated, _ :=` 把 SQL 错误整个吞掉，正是它让本缺陷静默了这么久）——都属于另开一份计划，本计划只把语句修对。
  - `MarkGlobalPhase2Failed` 不会清 `ownership_token`（语句 SET 里没有它），失败的旧 token 会留在行上直到下次认领覆盖；这是既有语义，按契约不改。
  - `memJobMarkFailedSQL` 与修好后的 `memPhase2FailSQL` 曾经逐字相同、现在分叉（一条带 ownership 尾、一条不带）：这是刻意保留的（stage-1 没有 `allowUnowned`），换来快照 299 → 300 两条各自独立。
- **回滚**：单条提交，`git revert` 即可；回滚时务必把 `pkg/architecture/testdata/sqlite_sql_snapshot.json` 一起回滚，否则 `TestSQLiteStatementsUnchanged` 会在回滚后的源码上假红。

## 评审记录

### 起草 dry-run 自验（作者实跑）

- **作者隔离树**：`python3 /tmp/memory-plans-gen/mktree.py /tmp/mem634 --from-tree /private/tmp/memory-plans-gen/base/post-633 --go`（真实路径 `/private/tmp/mem634`）。跑测试的环境：`PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`、`FOREBRAIN_HOME="$PWD/.home"`、`GOTMPDIR="$PWD/.gotmp"`、`CGO_ENABLED=1`、`-tags fts5`，默认共享 `GOCACHE`。
- **块清单**（`replay.py --list-blocks` 实跑）：`1: edit pkg/memory/jobs_test.go (import)`、`2: edit pkg/memory/jobs_test.go (append tests)`、`3: edit pkg/memory/jobs.go (memPhase2FailSQL arms)`、`4: edit pkg/memory/jobs.go (memPhase2FailQuery + MarkGlobalPhase2Failed)`、`5: edit pkg/memory/jobs_test.go (append composition test)` —— 共 **5 块**，目标文件全部在 In scope 内；`K_red = 2`、`K_total = 5`。
- **红态验证**（干净基线副本 + `replay.py --upto-block 2`，`OK 634-global-phase2-failed-sql.md: edits=2 new_files=0 files=pkg/memory/jobs_test.go`）：
  ```
  gofmt -l pkg/memory/jobs_test.go  → 无输出
  go test -tags fts5 ./pkg/memory -run "$NEW3" -count=1 -v  → exit=1
  --- FAIL 计数 3 / --- PASS 计数 0 / 'no tests to run' 0 / 'build failed' 0
  jobs_test.go:253: failure reported for a foreign token: updated=false err=near "ownership_token": syntax error, want false and no error
  --- FAIL: TestMarkGlobalPhase2FailedRecordsTheFailure (0.01s)
  jobs_test.go:301: allowUnowned against a row owned by another token: updated=false err=near "(": syntax error, want false and no error
  --- FAIL: TestMarkGlobalPhase2FailedClosesAnUnownedRow (0.01s)
  jobs_test.go:340: sqlite arm carries an ownership condition of its own, which the appended one then collides with: "UPDATE fb_memory_jobs SET status=?,finished_at=?,lease_until=NULL,retry_at=?,retry_remaining=retry_remaining-1,last_error=?\n\t\tWHERE kind=? AND job_key=? AND agent_id=? AND status=? AND ownership_token=?"
  --- FAIL: TestPhase2FailArmsLeaveOwnershipToTheCaller (0.00s)
  ```
  三条失败都命中根因（两处 `syntax error` 来自真实 SQLite `Exec`，一条来自 arm 文本断言），不是编译失败、不是 no tests。
- **绿态验证**（把两文件恢复成基线内容后 `replay.py` 全量回放：`OK 634-global-phase2-failed-sql.md: edits=5 new_files=0 files=pkg/memory/jobs.go,pkg/memory/jobs_test.go`）：
  - `gofmt -l pkg/memory/jobs.go pkg/memory/jobs_test.go` → 无输出；
  - `go vet -tags fts5 ./pkg/memory` → exit 0；
  - `go test -tags fts5 ./pkg/memory -run "$NEW4" -count=1 -v` → `exit=0`、`--- PASS` 计数 **4**、`--- FAIL` 计数 **0**、`no tests to run` 计数 **0**（4 条：`TestMarkGlobalPhase2FailedRecordsTheFailure` / `TestMarkGlobalPhase2FailedClosesAnUnownedRow` / `TestPhase2FailArmsLeaveOwnershipToTheCaller` / `TestPhase2FailStatementMatchesItsArguments`）；
  - SQL 快照再生：`go run -tags fts5 ./scripts/sqlite-sql-snapshot -out pkg/architecture/testdata/sqlite_sql_snapshot.json` → `wrote 300 statements to pkg/architecture/testdata/sqlite_sql_snapshot.json`；`grep -c '^  "'` = **300**（基线 299）；`diff` 前后恰 **1 行新增、0 行删除**（新 arm 文本 `... AND status=?`）；`grep -c 'retry_remaining=retry_remaining-1,last_error'` = **2**（基线 1）；`grep -c 'AND agent_id=? AND status=?",'` = **1**（基线 0）；
  - `./pkg/architecture -run '^TestSQLiteStatementsUnchanged$' -v` → `exit=0`、`--- PASS: TestSQLiteStatementsUnchanged` 计数 **1**、`no tests to run` **0**；`./pkg/architecture` 整包 → `ok  github.com/forebrain-harness/forebrain-harness/pkg/architecture  8.831s`；
  - `./pkg/memory` 整包 → `ok  github.com/forebrain-harness/forebrain-harness/pkg/memory  19.776s`（无 FAIL）；
  - `./pkg/run` 冒烟 `-run '^TestMaybeLaunchMemoryStartupGating$|^TestMemPipelineHolderResetDropsTheCachedPipeline$'` → `exit=0`、`--- PASS` **2**、`no tests to run` **0**、`ok .../pkg/run 0.574s`；
  - Done criteria 的生产/测试侧计数实跑：`func Test` = 8、`func TestMarkGlobalPhase2Failed` = 2、`func TestPhase2FailArmsLeaveOwnershipToTheCaller` = 1、`func TestPhase2FailStatementMatchesItsArguments` = 1、`func parameterMarks` = 1、`func memPhase2FailQuery` = 1、`ownershipClause` = 0、`grep -c 'ownership_token=?'` = 14（基线 16）、`AND status=? AND ownership_token` = 9（基线 11）、`memPhase2FailQuery(` = 2、`func (s *Store) MarkGlobalPhase2Failed` = 1、`dbx.Placeholder(d, 9)` = 1。
  - 环境注记（如实记录）：`./pkg/memory` 整包第一次跑时本机数据卷恰好被并发构建写满，报 `TempDir: mkdir ... no space left on device`、随后一次 `go test` 因共享 `GOCACHE` 条目被裁掉而 `build failed`；空间释放后重跑即得上面的绿态结果，代码未改动。执行器遇到同类环境性 `no space left on device` / `could not import ... <cache>-d` 时先看 `df -h` 并重跑一次，不要据此改代码。
- **反证（3 组 mutation，都在绿树副本上改生产代码、跑 `$NEW4` 后恢复）**：
  1. 把 `memPhase2FailQuery` 里两个后缀的 ` AND ` 前缀删掉（把两个后缀字符串开头的 ` AND ` 删掉，即 `ownership :=` 后面直接接 ownership_token=… 与 (ownership_token=…）→ **3 FAIL**：`TestMarkGlobalPhase2FailedRecordsTheFailure`（`jobs_test.go:253 ... err=near "ownership_token": syntax error`）、`TestMarkGlobalPhase2FailedClosesAnUnownedRow`（`jobs_test.go:301 ... err=near "(": syntax error`）、`TestPhase2FailStatementMatchesItsArguments`（`jobs_test.go:379 sqlite allowUnowned=false: statement ends "tus=?ownership_token=?", want it to end " AND ownership_token=?"`）。证明「` AND ` 必须在后缀里」是承重守卫。
  2. 把 `dbx.Placeholder(d, 9)` 改成 `dbx.Placeholder(d, 10)` → **1 FAIL / 3 PASS**：只有 `TestPhase2FailStatementMatchesItsArguments` 红（`jobs_test.go:374 postgres allowUnowned=false: marker 9 is "$10", want "$9"`）。证明占位符序号这件事**只有**第 4 条静态断言能抓到（SQLite 行为用例看到的一直是 `?`，抓不到），也证明该断言不是摆设。
  3. 把 ` AND ownership_token=?` 加回 `memPhase2FailSQL` 的 SQLite arm（模拟「arm 保留自己的 ownership 尾」那种错修法）→ **4 FAIL**：两条行为用例 `err=not enough args to execute query: want 10 got 9`、arm 断言 `sqlite arm carries an ownership condition of its own ...`、拼装断言 `10 parameter markers, want 9`。证明本计划选定的「arm 收在 status 守卫」方向不是可选项之一，而是唯一能让 9 个参数与语句对齐的形态。
- **测试片段三问自检**：
  1. helper 签名实读：`newTestStore(t)`（`store_test.go:27`，SQLite 状态库 + `t.Cleanup` 关库）、`TryClaimGlobalPhase2(ctx, scope)`（`jobs.go:777`，返回 `Phase2Claim{Outcome, OwnershipToken}`；`Outcome` 期望 `Phase2Claimed`）、`consolidateJobKey(agentID, scope)`（`jobs.go:70`）、`store.AgentID()`、`markGlobalPhase2Failed` 的 5 个参数顺序与语义、`jobStatusRunning`/`jobStatusError`/`defaultRetryRemaining`/`phase2RetryDelay`（`jobs.go:21/23/25/29`）；`memPhase2FailSQL`、`memPhase2FailQuery`、`dbx.Placeholder` 均为包内可见。
  2. fake/触发前置：全部用例用**真实 SQLite `Store`**，不引 fake、不 stub `dbx`；全局 scope 与项目 scope 各认领一次（`TryClaimGlobalPhase2` 只动 `fb_memory_jobs`，项目 scope 不需要 stage-1 行）；`allowUnowned` 的「运行中无主行」靠 `UPDATE fb_memory_jobs SET ownership_token=NULL` 直接造（该状态当前无生产路径可产生，见 Owner decisions 第 7 条，测试里显式造出来正是为了钉住契约）。
  3. 默认值不顶掉被测对象：`retry_remaining` 不从默认值断言「变了」而是从 `defaultRetryRemaining`（3）断言 `== 2`；`retry_at` 用「调用前后 `now+phase2RetryDelay` 的区间」判，不写死时间戳；外来 token 的那次调用断言的是「行完全没动」（含 `last_error=''`、`retry_at=0`），避免「随便改了什么也绿」；两条 `syntax error` 用例都是**先失败在 `err`**，不是只在 `updated` 上兜圈。
- **未跑项及原因**：`./...` 全仓全量（只按风险跑了 `./pkg/memory`、`./pkg/architecture`、`./pkg/run` 冒烟；磁盘配额紧张，全仓耗时与体积都不成比例）；MySQL 8 / PostgreSQL 14 真库（本机无服务；由第 4 条静态断言覆盖参数个数与 `$1..$9` 连续性）；Windows / Linux 真机（本计划不改路径/换行/大小写相关行为，SQL 文本无平台分支）；真实模型会话（本计划不改 prompt、不改模型可见文案，无模型侧验证需要）；`go test ./pkg/memory -race`（不改并发结构，未跑）。

### 第 1 轮独立冷读评审（VERDICT: APPROVE）

- **独立评审员（未参与起草）**：`VERDICT: APPROVE`，无 BLOCKER/MAJOR。独立在 `/tmp/rev634-tree` 复跑：根因与计划一致（全仓 `.For(x)+` 拼接仅 `jobs.go:926` 一处）；5 块/K_red=2/目标 ⊆ 3 文件（快照无块属预期）；红态 `--upto-block 2` 3 FAIL/0 PASS/0 no-tests，原文 `jobs_test.go:253 err=near "ownership_token": syntax error`、`:301 err=near "(": syntax error`、`:340 sqlite arm carries an ownership condition of its own`；绿态焦点 4 PASS、`./pkg/memory` ok 16.571s、`./pkg/architecture` ok 4.500s、`./pkg/run` 冒烟 2 PASS、gofmt/vet 空；快照脚本再生 `wrote 300 statements`、diff `259a260`（+1/−0）；mutation 2 组（删 ` AND ` → 3 FAIL/1 PASS；`Placeholder(d,9)`→`10` → 仅静态断言 FAIL）；PG `$1..$9` 连续无缺号、三方言 9 参数对齐；Step 2 中间态（299 快照 + 修后源码）`TestSQLiteStatementsUnchanged` FAIL 按预期。
- **CR634-01（MINOR，`diff` 退出码 1 是预期）**：已在 Step 3 的 diff 注释写明「有差异时 diff 退出码为 1 属预期（不是失败）；只看输出是否恰 1 行 `>`（`259a260`）、0 行 `<`，或写成 `diff ... || true`」。
- **CR634-02（MINOR，表格行 `-run` 占位串不可执行）**：Commands 表该行改为「先按下方代码块设 `RUN2`，再 `... -run "$RUN2" ...`」。
- **CR634-03（MINOR，只读引用行号偏差）**：已改 `dbx.go:44`→`:49`、`jobs_test.go:161-176`→`:163-194`、`store.go:771-790`→`:772-790`。
- **CR634-04（MINOR，编译错误/无测试挂 STOP 5 的语义）**：Step 1 Verify 与 STOP 5 条目均补「编译错误、`no tests to run`、或红态失败关键字不是预期三条，属第一次就无效的红态，第一次即可停下、不必先修再重跑」。
- **评审轮次**：full round = 1（首次冷读直接 APPROVE），无需闭环轮；4 条均为文档级。未跑项：MySQL/PostgreSQL 真库（本机无服务，PG 序号由静态断言覆盖）、`-race`、全仓 `./...`、真实模型会话。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。`-run 'MarkGlobalPhase2Failed|Phase2Fail'` 4 PASS、`pkg/memory` `ok 8.872s`、`pkg/architecture` `ok 2.920s`、`pkg/run` 指定 2 条 PASS；形状 grep 全中（`func memPhase2FailQuery` 1、`ownershipClause` 0、`ownership_token=?` 14、`AND status=? AND ownership_token` 9、`memPhase2FailQuery(` 2、`MarkGlobalPhase2Failed` 定义 1、`dbx.Placeholder(d, 9)` 1；测试侧 2/1/1/1/8）；reviewer 独立再生快照（`wrote 305 statements`）与提交零差异。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-634-phase2-failed-sql`，提交 `311b2013`（`fix(memory): join the phase-2 failure statement and its ownership guard`），快照同提交。
- **收口**：ff-only 落 dev `311b2013`（未 push）；worktree/分支已删。
- **快照计数**：基线 304 → 再生 305（`+1/−0`）。原因是快照是「去重后的 SQLite 字面量集合」，本计划把 `memPhase2FailSQL.SQLite` 改成新文本而旧文本仍被 `memJobMarkFailedSQL` 使用 → 净增 1 条；与计划 Owner decision 5 预言的同形态增量一致（它写 299→300）。`TestSQLiteStatementsUnchanged` 随整包绿。
