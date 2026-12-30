# Plan 484: 记忆索引刷新在树未变时先走只读预检，不再为「什么都不改」抢整库写锁

- **Generated and delivered by**: qoqo/Kimi-K3.2-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise.

> **执行顺序（严格按顺序执行，不得跳步、不得调换红绿顺序）**：
> 顶部 Drift 代码块（输出 `DRIFT_OK`）→ Git workflow 的 Bootstrap 代码块（输出 `BOOTSTRAP_OK`，幂等）→
> Step 0 基线（输出 `STEP0_BASELINE_OK`）→ Step 1（应用组 `s1` + 红态 Verify，输出 `S1_RED_CONFIRMED`）→
> Step 2（应用组 `s2` 三块 + Verify，输出 `S2_VERIFY_OK`）→ Step 3（应用组 `s3` + Verify，输出 `S3_VERIFY_OK`）→
> Step 4（应用组 `s4` + Verify，输出 `S4_VERIFY_OK`）→ Step 5（运行 Done D1、D2 两个门禁块，提交前全绿）→
> Done D3 `done-live-db`（提交前跑一次，记录 `LIVE_DB_SUMMARY` 供报告与可选 commit body 行使用）→
> Step 6 一笔本地提交（输出 `COMMIT_OK`）→ 提交后依次重跑 Done D1、D2 与 D4 `done-scope`
> （D4 先按规则核对/替换唯一一行字面 `BASE=`，末行输出 `DONE_SCOPE_OK base=<START_BASE> commits=1`）。
>
> **本计划是刷新后的自包含版本**：不要参考或合并旧稿（`10a49b81` 版）的任何步骤。正文所有 `:行号`
> 只是阅读定位参考（均指刷新基线 `2be6d7c0`），**严禁按行号编辑**；所有源码修改一律用下方机器可读 `EDIT` 块逐字替换。
>
> **怎么落地机器可读修改块**：每个修改写成 `BEGIN EDIT` 注释行（带 `id`、`path`、`group`），下一行依次是
> `Find:` 与它的围栏代码块、`Replace with:` 与它的围栏代码块，最后 `END EDIT` 注释行，中间没有空行。
> 你**用普通文件编辑工具**（`edit_file` 等）按组顺序应用：组顺序固定为 `s1` → `s2` → `s3` → `s4`；
> 同一组内按块在文件中出现的顺序全部应用完，再运行该 Step 的 Verify 代码块。
> 每次替换前确认 `Find` 围栏里的完整文本（含制表符 tab 与末尾换行）在目标文件中
> **恰好出现 1 次**（等价于 `strings.Count(content, find) == 1`）。**你不需要 Python，也不需要任何解析脚本**。
> 注意 `s2` 的 3 个块是一组纯重构：单独应用其中一块时包可能暂时编译不过，这是正常的——必须等 `s2` 三块
> 全部应用完再跑 Step 2 的 `go vet` 与测试。
>
> **Shell 规则**：文中所有 `bash` 围栏代码块都是自包含的 POSIX `/bin/sh` 脚本，在 executor worktree 根目录执行。
> 每个块首行是 `# plan484: <slug>` 唯一标记；绿色门禁块带 `set -eu`，预期失败的 `go test` 一律用
> `rc=0; ... || rc=$?` 显式捕获退出码再断言（不靠 `pipefail`，不用 `<(...)`/`>(...)`）。不要依赖上一次 shell 调用
> 留下的任何环境变量或 `/tmp` 状态文件：每个涉及 Go 的块都重新导出 `PKG_CONFIG_PATH`、`CGO_ENABLED=1`、
> `GOPROXY=off`（**绝不设置 `GOSUMDB=off`**），自建 `/private/tmp` 下的临时 `GOTMPDIR` 与 `FOREBRAIN_HOME`
> 并用 `trap` 清理。每个可执行块在预期结果满足时 **exit 0** 并打印约定的 `*_OK` 标记。
> Go 测试输出里若出现 `ld: warning: ... was built for newer 'macOS' version`，那是本机预编译 `libtokenizers.a`
> 的既有链接器警告，不是测试失败；判据只看脚本断言的 `rc`、`ok`/`--- PASS:`/`--- FAIL:`/`build failed`/`DATA RACE` 计数与指定文本。
>
> **所有权边界**：`plans/README.md` 和本计划文件都由 **advisor 维护**。你绝不编辑、stage 或 commit 任何 `plans/`
> 下的文件，也不更新 README 状态行（所以模板里「完成后更新 `plans/README.md` 状态行」一句在本计划**不适用**）。
> 最终 `git status --porcelain` 必须完全为空，且从开工起点 `START_BASE` 到 `HEAD` 的已提交 diff 恰好只有 2 个 in-scope 文件、恰好 1 笔提交。
>
> **Drift check (run first)**：在 dispatch 给你的干净 worktree 里、**任何编辑与 Bootstrap 之前**运行下面这一块。
> 只对 2 个 in-scope 文件（`pkg/memory/ftsindex.go`、`pkg/memory/ftsindex_test.go`）与
> `002ae1f22d7a488e944b4d78c701adefac55974b` 做零 diff 检查，并核对 pre-fix 内容锚与预检尚不存在。
> **不要**对 `sqlite_sql_snapshot.json` 与 `002ae1f2` 做零 diff 检查，也**不要**断言快照条数等于某个固定数字：
> 串行顺序里 plan 490 排在 484 **之前**落地，490 会往快照里新增语句（其刷新时预计 306→308，以实际落地为准），
> 那是 484 开工前就已经合法存在的基线状态。成功时倒数第二行打印 `START_BASE=<40位hex>`（你开工时的 `HEAD`）、
> 最后一行 `DRIFT_OK`。**把 `START_BASE` 原样记下来**，最后填进 D4 `done-scope` 的 `BASE=`。

```bash
# plan484: drift-check
set -eu
FILES="pkg/memory/ftsindex.go pkg/memory/ftsindex_test.go"
git ls-files --error-unmatch $FILES >/dev/null || { echo "STOP #1: in-scope files not tracked"; exit 1; }
git merge-base --is-ancestor 002ae1f22d7a488e944b4d78c701adefac55974b HEAD || { echo "STOP #1: 002ae1f2 is not ancestor of HEAD"; exit 1; }
test -z "$(git diff 002ae1f22d7a488e944b4d78c701adefac55974b -- $FILES)" || { echo "STOP #1: in-scope files drifted vs 002ae1f2"; git diff --stat 002ae1f22d7a488e944b4d78c701adefac55974b -- $FILES; exit 1; }
test -z "$(git status --porcelain)" || { echo "STOP #1: worktree not clean at start"; git status --porcelain; exit 1; }
test "$(grep -cF 'tx, err := dbx.BeginTx(ctx, s.db, nil)' pkg/memory/ftsindex.go || true)" = "1" || { echo "STOP #1: BeginTx anchor != 1"; exit 1; }
test "$(grep -cF 'stored, err := storedFiles(ctx, tx, root)' pkg/memory/ftsindex.go || true)" = "1" || { echo "STOP #1: 3-arg storedFiles call anchor != 1"; exit 1; }
test "$(grep -cF 'func storedFiles(ctx context.Context, tx *dbx.Tx, root string)' pkg/memory/ftsindex.go || true)" = "1" || { echo "STOP #1: old storedFiles signature != 1"; exit 1; }
test "$(grep -cF 'prev.mtime == indexMtime(file.modTime)' pkg/memory/ftsindex.go || true)" = "1" || { echo "STOP #1: indexMtime skip predicate != 1"; exit 1; }
test "$(grep -cF 'prev.revision == termsRevisionInForce()' pkg/memory/ftsindex.go || true)" = "1" || { echo "STOP #1: revision skip predicate != 1"; exit 1; }
test "$(grep -cF 'func indexMtime(modTime time.Time) int64 {' pkg/memory/ftsindex.go || true)" = "1" || { echo "STOP #1: indexMtime func anchor != 1"; exit 1; }
test "$(grep -cF 'return modTime.UnixNano()' pkg/memory/ftsindex.go || true)" = "1" || { echo "STOP #1: indexMtime UnixNano anchor != 1"; exit 1; }
test "$(grep -cF 'func termsRevisionInForce() int64 {' pkg/memory/tokenize.go || true)" = "1" || { echo "STOP #1: termsRevisionInForce anchor != 1"; exit 1; }
test "$(grep -cF 'if err := b.index.sync(ctx, b.Root, files); err != nil {' pkg/memory/backend.go || true)" = "1" || { echo "STOP #1: backend sync caller anchor != 1"; exit 1; }
test -z "$(grep -rnE 'indexAlreadyCovers|func storedFiles\(ctx context\.Context, q ' pkg/memory/ || true)" || { echo "STOP #1: pre-check or queryer storedFiles already present in pkg/memory"; exit 1; }
test "$(grep -cF 'type queryer interface' pkg/memory/ftsindex.go || true)" = "0" || { echo "STOP #1: queryer already present in ftsindex.go"; exit 1; }
test "$(grep -cF 'func TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock(' pkg/memory/ftsindex_test.go || true)" = "0" || { echo "STOP #1: lock test already exists"; exit 1; }
test "$(grep -cF 'func TestSyncReindexesWhenTheTermsRevisionFlips(' pkg/memory/ftsindex_test.go || true)" = "0" || { echo "STOP #1: revision test already exists"; exit 1; }
echo "START_BASE=$(git rev-parse HEAD)"
echo "DRIFT_OK"
```

预期：exit 0，倒数第二行 `START_BASE=<40位hex>`，最后一行 `DRIFT_OK`。任一检查失败触发 STOP #1（不要改用别的历史 SHA 硬闯）。

## Status

- **Priority**: P2（不丢数据、不出错答案，但它把一个本质上是**只读**的刷新变成了**抢全局写锁**的操作，
  而且发生在模型每个回合都可能调用的 `memories_search` 热路径上）
- **Effort**: M（生产代码只动 `pkg/memory/ftsindex.go` 一个文件、净增约 50 行：预检方法 + 窄 `queryer` 接口 +
  `storedFiles` 放宽 + `sync` 三行早退；测试在 `pkg/memory/ftsindex_test.go` 新增 2 个测试函数）
- **Risk**: MED（改的是索引一致性路径。核心风险不在新增的只读 SELECT，而在于
  **预检的判据必须与 `sync` 循环体里的跳过判据完全等价**——少一个条件或用错 mtime 单位，
  就会有一类变更被静默跳过，症状是「刚写的记忆搜不到」；以及预检早退绝不能跳过 `sync` 或调用方需要的任何副作用）
- **Depends on**: 串行批次顺序（owner/advisor 既定）：`573 → 476 → 478 → 479 → 480 → 481 → 482 → 483 → 490 → 484 → 485 → 569`，
  本计划紧跟 **490** 之后执行（`476` 指 `476-fanout-success-ran-for-measures-the-task.md`，不是已 DONE 的 Windows 路径计划）。
  已逐一核对前序串行计划 scope 均**不触碰** `pkg/memory/ftsindex.go` 与 `pkg/memory/ftsindex_test.go`：
  570/573（gateway/channel/slack 等）、476（`pkg/run/subagent*`）、478（`pkg/tool`/`pkg/run/runner*` 等）、
  479（`pkg/run/supervisor*`/`subagent*`/`run_control*`）、480（`pkg/turn/scheduler*`/`events*`）、
  481（`pkg/event/notify*`/`pkg/session/lock*` 或通知订阅槽文件，均非 memory）、482（`pkg/tool/orchestration*`/`pkg/run/orchestration_llm*`/`pkg/agent/*`）、
  483（`pkg/run/image_input*`）、490（`pkg/migrate/*` 与 `pkg/architecture/testdata/sqlite_sql_snapshot.json`）。
  因此 `002ae1f2` 到 484 开工时这 2 个 `ftsindex*` 文件应保持零 diff（顶部 Drift 机械断言）。
  **关键交互**：490 在 484 之前会更新 `sqlite_sql_snapshot.json`（新增 SQL 语句），所以 484 的快照零 diff
  **只对 484 自己的 `START_BASE`**（`done-scope` 的 `$BASE`）断言，绝不相对 `002ae1f2` 断言快照不变。
- **Category**: perf（memory / SQLite 锁争用）
- **Planned at**: 刷新核对基线 commit `2be6d7c0db1226537f21f7fd8b8f8cfd22f92536`（dev，2026-12-30，本计划在 detached dry worktree 上完整端到端干跑验证）；
  原稿基线为 `10a49b81`（2026-12-10）。下文未特别说明的行号均指刷新基线 `2be6d7c0`。
  原稿基线后 mtime 存储已改为纳秒（提交 `1a534236`、`2a20fc08`/`a78c19af` 引入 `indexMtime()`），
  本刷新版已全部改用 `indexMtime`，并把 2 个新测试改为**只测 `sync` 与 DB 可观察状态、绝不直接调用预检方法**，
  使测试在 BASE 上就能编译并跑出真实的红→绿。

## Why this matters

`memories_search` 是模型每个回合都可能用的工具。它每次搜索前都先刷新 FTS 索引，而刷新入口
`searchIndex.sync` **无条件**调用 `dbx.BeginTx` 打开写事务——即使记忆树一个字节都没变。
在这个仓库里 SQLite 状态库 DSN 带 `_txlock=immediate`：「打开写事务」等于在 `BEGIN` 那一刻就抢下
**整个状态库**的写锁。于是一次树没变的记忆搜索会和所有写方（落 transcript、写 run 状态、写 `output_records`）
互相排队；终端与 gateway 还共享同一个状态库。排在锁后面的事务最多等 `busy_timeout`（5000ms = 5 秒），
等不到就拿 `SQLITE_BUSY`（`database is locked`），不是「稍后重试」。

记忆树在两次搜索之间**通常一个字都没变**：路径集合不变、size 不变、纳秒 mtime 不变、`termsRevisionInForce()`
也没变。此时 `sync` 两个循环对所有文件都 `continue`、一行都不写，实际做的全部事情就是：
**拿整库写锁 → 在锁内读一次 bookkeeping → 提交空事务 → 放锁**。

本计划落地后：树未变时 `sync` 在事务外用一次只读 `SELECT` 完成等价判据检查并直接 `return nil`，
**完全不打开写事务、不碰写锁**；树有任何变化（增、改 size/mtime、删文件、在役 revision 翻转）或只读预检
本身出错时，原样落入现有写事务路径。事务内那次 `storedFiles` 读取原样保留。

**与已有 deferral 的边界**：本计划**不**解决「`TermsRevision` 常量升级导致全库重索引本身很慢、持写锁时间长」
（那是 `plans/README.md` 里「memory FTS 重建整库持写锁」deferral 项——按标题检索，行号会漂——它需要分批提交与持久化
next-rowid 计数器，是另一项 M 级设计）。本计划只修**明明一行都不用写却仍然抢写锁**这一种情况，两者完全正交。

## Current state

### 1. SQLite 状态库每个 `dbx.BeginTx` 都是 `BEGIN IMMEDIATE`，`busy_timeout` 为 5000ms

`pkg/state/db.go` 的 SQLite 写库 DSN（`:444-465`）与 `stateBusyTimeoutMs`（`:467-471`）：

```go
456: 		// _txlock=immediate makes every write transaction take the write lock
457: 		// up front, so a reader-turned-writer queues behind busy_timeout
458: 		// instead of failing with SQLITE_BUSY_SNAPSHOT mid-transaction, which
459: 		// busy_timeout does not retry (R1). _synchronous=NORMAL states the
460: 		// driver's default explicitly: durable through process crashes, and
461: 		// the fastest safe level under WAL.
462: 		RawQuery: fmt.Sprintf("mode=rwc&_busy_timeout=%d&_journal_mode=WAL&_synchronous=NORMAL&_foreign_keys=1&_txlock=immediate", stateBusyTimeoutMs),
463: 	}
464: 	return u.String()
465: }
466: 
467: // stateBusyTimeoutMs is how long an ordinary statement waits for another
468: // writer's lock before it fails. Every pooled connection is opened with it,
469: // and a connection that raised it for a migration puts it back before the
470: // pool hands it to anyone else.
471: const stateBusyTimeoutMs = 5000
```

`pkg/state/dbx/tx.go:49-66`（`BeginTx` 的 SQLite 分支就是 `db.BeginTx`，driver 按 DSN `_txlock=immediate` 执行 `BEGIN IMMEDIATE`）：

```go
49: // BeginTx opens a write transaction. Every dialect ends up serialised the way
50: // SQLite's immediate transactions are: SQLite's DSN takes the write lock at
51: // BEGIN, PostgreSQL takes a transaction-scoped advisory lock, and MySQL takes
52: // a named lock on an exclusive connection before beginning.
53: func BeginTx(ctx context.Context, db *sql.DB, opts *sql.TxOptions) (*Tx, error) {
54: 	switch DialectOf(db) {
55: 	case MySQL:
56: 		return beginMySQL(ctx, db, opts)
57: 	case Postgres:
58: 		return beginPostgres(ctx, db, opts)
59: 	default:
60: 		tx, err := db.BeginTx(ctx, opts)
61: 		if err != nil {
62: 			return nil, err
63: 		}
64: 		return &Tx{Tx: tx, dialect: SQLite}, nil
65: 	}
66: }
```

`*dbx.Tx` 内嵌 `*sql.Tx` 并自带 `Dialect()` 方法（`pkg/state/dbx/tx.go:90-97`）：

```go
90: 
91: // Dialect reports which dialect opened the transaction.
92: func (t *Tx) Dialect() Dialect {
93: 	if t == nil {
94: 		return SQLite
95: 	}
96: 	return t.dialect
97: }
```

而 `*sql.DB` **没有** `.Dialect()` 方法；`s.db` 的方言用 `dbx.DialectOf(s.db)` 取（`pkg/state/dbx/dbx.go:153-170`）。
`dbx.Dialect` 是 `type int` 枚举，常量 `dbx.SQLite`、`dbx.MySQL`、`dbx.Postgres`（`dbx.go:15-23`）：

```go
153: // DialectOf answers only for a *sql.DB registered by Open and a *Tx from
154: // BeginTx, so what it remembers is bounded by the databases the process opens,
155: // not by the connections it hands out. A hand-driven *sql.Conn deliberately
156: // reads as the default: no caller asks one for its dialect, and every caller
157: // that needs one holds the *sql.DB or the *Tx.
158: func DialectOf(q any) Dialect {
159: 	switch v := q.(type) {
160: 	case *Tx:
161: 		if v != nil {
162: 			return v.dialect
163: 		}
164: 	case *sql.DB:
165: 		if d, ok := dbDialects.Load(v); ok {
166: 			return d.(Dialect)
167: 		}
168: 	}
169: 	return SQLite
170: }
```

`state.Open`（SQLite，`pkg/state/db.go:79` 调 `dbx.Register(db, dbx.SQLite)`）与 `state.OpenFromConfig`
（MySQL/PG，`db.go:165` 的 `finishOpen` 调 `dbx.Register`）打开的 `*sql.DB` 都已注册进 `dbx`，所以 `dbx.DialectOf`
返回真实方言。MySQL/PG 的写锁语义（`pkg/state/dbx/tx.go` 的 `beginMySQL`/`beginPostgres`，`:99` 起）：MySQL 在独占连接上 `GET_LOCK('forebrain_state_write', 5)`
再开普通事务；PG 在事务内 `SET LOCAL lock_timeout = '5s'` 后 `SELECT pg_advisory_xact_lock($1)`（`WriteLockKey`）。
它们都不执行 `BEGIN IMMEDIATE` 这条 SQLite 语句——所以下面钉 SQLite 文件写锁模型的测试在非 SQLite 方言上必须 `t.Skip`。

### 2. `sync` 无论树有没有变都无条件开写事务，且除写表行外没有任何其它副作用

`searchIndex` 结构体只有一个字段（`pkg/memory/ftsindex.go:109-119`）：

```go
109: // searchIndex is the FTS5 index over one state database. It is addressed by
110: // memory root, so each project's and the global scope's memories stay separate
111: // rows of one table and a search never sees another scope's lines.
112: type searchIndex struct{ db *sql.DB }
113: 
114: func newSearchIndex(db *sql.DB) *searchIndex {
115: 	if db == nil {
116: 		return nil
117: 	}
118: 	return &searchIndex{db: db}
119: }
```

`indexMtime` 与 `sync` 全文（`pkg/memory/ftsindex.go:141-202`）——注意现在比较与写入 mtime 都用 **`indexMtime`（`UnixNano()` 纳秒）**，
**不是** `.Unix()` 秒：

```go
141: // indexMtime is the modification time the index records for a file and
142: // compares on the next sync: the time in nanoseconds, not in seconds.
143: //
144: // A second is not enough to notice a rewrite. A file rewritten to the same
145: // length inside the same second keeps both the size the index recorded and
146: // the second, and the index went on answering for the version that was gone.
147: // The column has always held a whole integer, so the nanoseconds go there
148: // unchanged; a row an older version wrote carries the second instead, which no
149: // file's nanoseconds can equal, so that file is re-indexed once on the next
150: // search and the store migrates itself.
151: func indexMtime(modTime time.Time) int64 {
152: 	return modTime.UnixNano()
153: }
154: 
155: // sync brings the index for root in line with the files just read.
156: //
157: // A file is re-indexed when its size or mtime moved, when the rules that cut a
158: // line into terms changed under it, and dropped when it is
159: // gone. Because the caller passes the very content it is about to search, the
160: // index can never describe a version of a file the search is not looking at —
161: // including a file, or a whole scope, that was erased: the walk stops finding
162: // it and this drops it, so nothing has to remember to invalidate the index.
163: //
164: // files is the whole root, every time, so a path no longer in it is a path that
165: // is gone.
166: //
167: // What the index already holds is read inside the write transaction. Two
168: // searches of the same root (the terminal and the gateway share the index)
169: // would otherwise both plan from the same stale rowid ranges, and the second
170: // would re-index a file over the first's rows without deleting them — rows no
171: // file record points at any more, returned by every later search.
172: func (s *searchIndex) sync(ctx context.Context, root string, files []indexedFile) error {
173: 	tx, err := dbx.BeginTx(ctx, s.db, nil)
174: 	if err != nil {
175: 		return err
176: 	}
177: 	defer func() { _ = tx.Rollback() }()
178: 	stored, err := storedFiles(ctx, tx, root)
179: 	if err != nil {
180: 		return err
181: 	}
182: 	present := make(map[string]struct{}, len(files))
183: 	for _, file := range files {
184: 		present[file.path] = struct{}{}
185: 		prev, known := stored[file.path]
186: 		if known && prev.size == file.size && prev.mtime == indexMtime(file.modTime) && prev.revision == termsRevisionInForce() {
187: 			continue
188: 		}
189: 		if err := replaceFileRows(ctx, tx, root, file, prev); err != nil {
190: 			return err
191: 		}
192: 	}
193: 	for path, prev := range stored {
194: 		if _, kept := present[path]; kept {
195: 			continue
196: 		}
197: 		if err := deleteFileRows(ctx, tx, root, path, prev); err != nil {
198: 			return err
199: 		}
200: 	}
201: 	return tx.Commit()
202: }
```

`storedFileState` 与 `storedFiles` 全文（`pkg/memory/ftsindex.go:211-240`）——当前签名第二参写死 `*dbx.Tx`：

```go
211: type storedFileState struct {
212: 	size  int64
213: 	mtime int64
214: 	// revision is the term-splitting revision the rows were written under. A
215: 	// file whose bytes never moved still has to be re-indexed when that
216: 	// changes: its rows spell terms by rules the query no longer uses.
217: 	revision int64
218: 	// firstRowid and lineCount locate the file's rows in fb_memory_fts, so a
219: 	// re-index drops its own rows by range instead of scanning the whole index.
220: 	firstRowid int64
221: 	lineCount  int64
222: }
223: 
224: func storedFiles(ctx context.Context, tx *dbx.Tx, root string) (map[string]storedFileState, error) {
225: 	rows, err := tx.QueryContext(ctx, memIndexFilesSelectSQL.For(tx.Dialect()), root)
226: 	if err != nil {
227: 		return nil, err
228: 	}
229: 	defer rows.Close()
230: 	stored := map[string]storedFileState{}
231: 	for rows.Next() {
232: 		var path string
233: 		var state storedFileState
234: 		if err := rows.Scan(&path, &state.size, &state.mtime, &state.revision, &state.firstRowid, &state.lineCount); err != nil {
235: 			return nil, err
236: 		}
237: 		stored[path] = state
238: 	}
239: 	return stored, rows.Err()
240: }
```

`storedFiles` 用的 `memIndexFilesSelectSQL` 已经是三方言 `dbx.SQL`（`pkg/memory/ftsindex.go:38-42`，其 SQL 字面量已在当前快照里）：

```go
38: 	memIndexFilesSelectSQL = dbx.SQL{
39: 		SQLite:   `SELECT path, size, mtime_unix, terms_revision, first_rowid, line_count FROM fb_memory_index_files WHERE root = ?`,
40: 		MySQL:    `SELECT path, size, mtime_unix, terms_revision, first_rowid, line_count FROM fb_memory_index_files WHERE root = ?`,
41: 		Postgres: `SELECT path, size, mtime_unix, terms_revision, first_rowid, line_count FROM fb_memory_index_files WHERE root = $1`,
42: 	}
```

写循环里 `replaceFileRows` 的 upsert 也已经在写 `indexMtime(file.modTime)` 与 `termsRevisionInForce()`（`ftsindex.go:280-282`）。
全仓 `storedFiles(` 调用点**只有两处**：定义处（`:224`）和 `sync` 内部调用（`:178`），没有任何包外或其它文件调用方
（`storedFiles`、`queryer`、`indexAlreadyCovers` 在 `pkg/memory` 中均未定义，顶部 Drift 已断言）。

### 3. 调用链：walk 在 `sync` 之外，`signals` 查询也在 `sync` 返回之后

`Backend.Search` 走目录遍历 `filepath.WalkDir`（`pkg/memory/backend.go:555`，每个文件系统路径恰好回调一次，
`:578` 算出相对路径 `rel := displayPath(b.Root, path)`，`:605` 追加一个 `indexedFile`——所以传入 `sync` 的 `files` 路径互不相同）。
随后 `:611` 调 `b.indexSignals(files, queries)`。`indexSignals`（`pkg/memory/backend.go:1172-1186`）全文：

```go
1172: // indexSignals refreshes the index from the files just read and asks it which
1173: // lines share a term with the queries. Recall is the index's alone, so an index
1174: // that cannot be read or written fails the search: answering with no matches
1175: // would claim the memory holds nothing about the question.
1176: func (b Backend) indexSignals(files []indexedFile, queries []string) (map[string]fileSignals, error) {
1177: 	ctx := context.Background()
1178: 	if err := b.index.sync(ctx, b.Root, files); err != nil {
1179: 		return nil, fmt.Errorf("memory search index sync failed: %w", err)
1180: 	}
1181: 	signals, err := b.index.signals(ctx, b.Root, queries)
1182: 	if err != nil {
1183: 		return nil, fmt.Errorf("memory search index query failed: %w", err)
1184: 	}
1185: 	return signals, nil
1186: }
```

关键事实：`b.index.signals`（`backend.go:1181`）是在 `b.index.sync` 返回 `nil` **之后**在 `sync` 外面调用的。
因此只要预检早退返回的 `nil` 与「空写事务 `tx.Commit()` 成功」返回的 `nil` 相同，`indexSignals` 后续的 `signals` 查询
就会照常执行，一个环节都不会少。

### 4. `termsRevisionInForce()` 是动态值，`unsegmentedSearching` 是进程级原子标志

`pkg/memory/tokenize.go`（常量 `TermsRevision = 4` 在 `:41`，`unsegmentedTermsRevision = TermsRevision + 1_000_000` 在 `:50`）：

```go
60: func termsRevisionInForce() int64 {
61: 	if unsegmentedSearching.Load() {
62: 		return unsegmentedTermsRevision
63: 	}
64: 	return TermsRevision
65: }
``````go
298: // dictionary that could not be read never becomes readable again in this
299: // process — and read from every index write (termsRevisionInForce).
300: var (
301: 	unsegmentedOnce      sync.Once
302: 	unsegmentedSearching atomic.Bool
303: )
304: 
305: // noteUnsegmentedSearch reports, once, that a dictionary could not be read, so
306: // the reader knows why Chinese or Japanese results are coarser than usual: the
307: // text is cut into character pairs instead of words, and a pair occurs inside
308: // unrelated words too.
309: func noteUnsegmentedSearch(err error) {
310: 	unsegmentedSearching.Store(true)
311: 	unsegmentedOnce.Do(func() {
312: 		slog.Warn("memory search dictionaries are unavailable; cutting Chinese and Japanese text without word segmentation, which lowers precision",
313: 			"err", err)
314: 	})
```
`unsegmentedSearching.Store(true)` 的生产触发点在 `noteUnsegmentedSearch`（`tokenize.go:310`）——词典加载失败时置位，
**不在 `sync` 里**（`sync` 全文没有任何 `unsegmentedSearching.Store`）。它是进程级 `atomic.Bool`，包内测试串行运行
（`pkg/memory` 没有任何 `t.Parallel()`），测试临时置位后用 `t.Cleanup` 恢复原值即可不影响其它测试。

### 5. 测试夹具与既有并发守卫测试

`pkg/memory/ftsindex_test.go` 的 imports（`:3-19`）**已经包含**本计划两个新测试需要的全部包：
`context`、`database/sql`、`fmt`、`io/fs`、`os`、`path/filepath`、`reflect`、`sort`、`strings`、`testing`、`time`
以及 `home`、`state`、`dbx`——**新增测试不需要新增任何 import**；生产文件 `ftsindex.go` 的 imports（`:3-10`）
也已经包含 `context`、`database/sql`、`strings`、`time`、`dbx`——**生产改动同样零新增 import**。

`testSearchIndexDB`（`ftsindex_test.go:72-80`）与 `state.OpenStateForTest`（`pkg/state/db.go:281-299`）：

```go
72: func testSearchIndexDB(t *testing.T) *sql.DB {
73: 	t.Helper()
74: 	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
75: 	if err != nil {
76: 		t.Fatalf("open state: %v", err)
77: 	}
78: 	t.Cleanup(func() { _ = db.Close() })
79: 	return db
80: }
``````go
281: // OpenStateForTest opens a scratch state database for a test. With no
282: // FOREBRAIN_TEST_DATABASE_URL it is the SQLite file at absSQLitePath, as it
283: // always was. When the variable names a MySQL or PostgreSQL server, the test
284: // gets a database of its own on that server — named after a hash of
285: // absSQLitePath, dropped and recreated — and the same store code runs against
286: // it: that is what lets the suite run on all three engines without a test file
287: // changing.
288: func OpenStateForTest(ctx context.Context, absSQLitePath string) (*sql.DB, error) {
289: 	url, ok, err := testDatabaseURLFor(absSQLitePath)
290: 	if err != nil {
291: 		return nil, err
292: 	}
293: 	if !ok {
294: 		return Open(ctx, absSQLitePath, nil)
295: 	}
296: 	return OpenFromConfig(ctx, "", url, nil)
297: }
298: 
299: // testDatabaseURLFor reports the URL of a fresh scratch database on the test
```
`OpenStateForTest` 在 `FOREBRAIN_TEST_DATABASE_URL` 未设置时打开 `absSQLitePath` 指定的 SQLite 文件；
设置时按路径哈希在对应 MySQL/PG server 上 drop/create 一个独立 scratch 库 `fbt_<hash>` 并通过 `OpenFromConfig`
建表迁移（`db.go:336-373` 的 `recreateMySQLDatabase`/`recreatePostgresDatabase` 只连 `127.0.0.1` 对应 server 地址，不碰 Docker）。
所以两个新测试都用这条 server-aware 路径（锁测试用 `dbPath` 调 `state.OpenStateForTest`，与 `testSearchIndexDB` 内部逐字相同，
以便在同一 SQLite 文件上再开第二个独立 pool `state.Open` 持写锁；revision 测试直接用 `testSearchIndexDB(t)`）。

既有并发守卫 `TestConcurrentReindexesOfOneRootLeaveNoOrphanRows` 在 `ftsindex_test.go:724-759`：
它先 `sync` 索引 `a.md`（size 100、mtime 1s），再把内存里的 `a` 改成 **size 200、mtime 2s、2000 行新内容**，
并发跑 8 个 `sync`。接入预检后，8 个预检都会看到 stored 的 size/mtime 与新 `a` 不一致而返回 false，全部落入写事务路径，
因此这个测试在 `s2`（未加预检）、`s3`（有预检未接线）和 `s4`（已接线）下行为一致，必须始终 PASS。
本计划新测试统一插入在它后面、`// calibrationCorpora are the stores the relevance floor is calibrated on: the`（`:761`，全文件唯一）之前。

## Approach

在 `sync` 开头、`dbx.BeginTx` **之前**加一个**纯只读的过滤器** `indexAlreadyCovers`：直接在 `s.db`（`*sql.DB`）
上用普通 `QueryContext` 读出该 root 的 bookkeeping（不进事务，WAL 下与写方并发共存），用与 `sync` 循环里
`continue` 条件**逐字等价**的判据判断「索引是否已经正好覆盖这批文件」。是 → 直接 `return nil`，一个事务都不开。
否（包括读取出错）→ 原样走下面的写事务路径，事务内再次调用 `storedFiles` 重新读取并决定写什么。

### 三条设计约束（不可改动）

**1. 预检是过滤器，不是决定者（`bool` 返回，绝不把预检错误上报给搜索）。**
返回值类型是 `bool` 而不是 `(bool, error)`：预检自己 `storedFiles` 读失败、行数不等、某个 `file.path` 不在 `stored` 里、
size 变了、`indexMtime` 纳秒 mtime 变了、在役 revision 变了——全部返回 `false` 掉回写路径（写路径里若真有 DB 故障，
会在 `BeginTx` 或事务内查询里照常报错返回）。预检**绝不能**因为一次只读失败就让 `memories_search` 失败，
也**绝不能**替代事务内那次 `storedFiles` 读取。

**2. 预检判据必须是 `sync` 跳过判据的精确德摩根否定，且 mtime 用 `indexMtime`。**
`sync` 循环跳过条件（`ftsindex.go:186`）是：
`known && prev.size == file.size && prev.mtime == indexMtime(file.modTime) && prev.revision == termsRevisionInForce()`。
其否定是：`!known || prev.size != file.size || prev.mtime != indexMtime(file.modTime) || prev.revision != revision`
（其中 `revision := termsRevisionInForce()` 在每次调用预检时读一次，不缓存；在单次无写入调用内它等价于每次读，
因为 `unsegmentedSearching` 在生产里只会由 false 变 true，且写路径本就会在下一循环按同一 revision 重写）。
**严禁**把 `indexMtime(file.modTime)` 写成 `file.modTime.Unix()`（库里存的是纳秒 `UnixNano()`，用秒比会永远不相等，
预检恒 false，悄悄退化成「从来不跳过写锁」——本计划的 mutation 实测专门验证了这个陷阱会被锁测试抓住），
也**严禁**拿 `TermsRevision` 常量代替 `termsRevisionInForce()`（词典丢失降级时 `termsRevisionInForce()` 从
`TermsRevision`=4 跳到 `unsegmentedTermsRevision`=1_000_004，拿常量去比会在最该重索引时宣布「无需重索引」——
本计划的 revision 测试与 mutation 专门钉死这一点）。

**3. 事务内的 `storedFiles` 读取与写路径一行不动（除签名放宽与调用参数）。**
`sync` 注释（`:167-171`）与 `TestConcurrentReindexesOfOneRootLeaveNoOrphanRows` 解释了原因：两个并发搜索若都按
事务外的旧快照规划 `first_rowid` 区间，后提交的会覆盖前一个刚写的行而不删旧行，留下孤儿 FTS 行。
预检只是在事务外多加一次过滤读；一旦进入写事务，仍然在**事务内**用 `tx` 调
`storedFiles(ctx, tx, tx.Dialect(), root)` 重新读最新 bookkeeping，并原样走 `replaceFileRows`/`deleteFileRows`/`tx.Commit()`。

### 为什么预检早退不会跳过任何 `sync` 需要的副作用（逐行证明）

把 `2be6d7c0` 的 `sync`（`:172-202`）逐段拆开核对，并假设 `indexAlreadyCovers(ctx, root, files)` 返回 `true`：

| `sync` 阶段 | 代码（行号在 `:172-202` 内） | 预检为 true 时会发生什么 | 早退是否跳过必要工作 |
|---|---|---|---|
| 1. 开写事务 | `:173-177` `dbx.BeginTx(ctx, s.db, nil)` + `defer tx.Rollback()` | 被跳过——这正是本计划要省掉的写锁获取 | 不跳过业务工作，只跳过锁获取与空事务开销 |
| 2. 读 bookkeeping | `:178-181` `storedFiles(ctx, tx, root)` | 预检刚在 `s.db` 上读过同一 `storedFiles`（同一 SQL、同一 `root` 参数，只读无副作用）；进写路径时事务内仍会再读 | 无副作用被跳过（`storedFiles` 只有 `SELECT` 与 `Scan`） |
| 3. 构建 `present` | `:182` `make(map[string]struct{}, len(files))` | 纯局部内存 map，只服务第 4 步循环，函数返回即销毁 | 局部变量，外部不可见，无需保留 |
| 4. 新增/更新循环 | `:183-192`：对每个 `file` 若 `:186` 条件成立则 `continue`，否则 `replaceFileRows` | 预检 true 保证：行数相等、每个 `file.path` 都 `known`、且 `prev.size == file.size && prev.mtime == indexMtime(file.modTime) && prev.revision == revision`（`revision` 就是本次调用读的 `termsRevisionInForce()`）——即 `:186` 对**每个** file 都为 true，循环会全部 `continue`，`replaceFileRows` 被调 **0** 次 | 早退与执行循环写入次数完全相同（0 次写表、0 次 `searchTerms` 切词），唯一差别是不拿锁 |
| 5. 删除消失文件循环 | `:193-200`：`stored` 里不在 `present` 的 `path` 调 `deleteFileRows` | `files` 路径互不相同（`backend.go:555` `WalkDir` 每个路径回调一次），且 `len(stored) == len(files)` 又每个 `file.path` 都在 `stored` 中 ⇒ `present` 键集与 `stored` 键集**完全相等** ⇒ 没有任何 `path` 走到 `deleteFileRows` | 没有已删除文件需要清理（若有，则 `len(stored) > len(files)` 或键集不同，预检早已返回 false） |
| 6. 提交事务 | `:201` `return tx.Commit()` | 空写事务提交到数据表的修改为空，返回值是 `nil`；预检早退同样 `return nil` | 返回值逐字相同（`nil`）；仅少了空事务 commit |
| 7. 结构体内存状态 | 全文核对：`searchIndex` 只有 `db *sql.DB` 一个字段（`:112`），`sync` 不写任何 struct 字段、不写任何缓存 map、不碰 `unsegmentedSearching` 等 atomic 标志 | 预检同样只读 `s.db` 与 `termsRevisionInForce()`，不写任何内存状态 | 内外存状态完全一致 |
| 8. 调用方后续动作 | `Backend.indexSignals`（`backend.go:1178-1185`）：`sync` 返回 `nil` 后立刻调 `b.index.signals(ctx, b.Root, queries)` | 预检早退 `sync` 返回 `nil`（不是 error），`indexSignals` 照常进入 `b.index.signals` | 搜索召回查询 `signals` 照常执行，不会跳过 |

还有一个边界细节：`replaceFileRows` 内调 `searchTerms` 在词典损坏时可能间接触发 `noteUnsegmentedSearch`
（`tokenize.go:310` 的 `unsegmentedSearching.Store(true)`），但如上表第 4 步所示，在**修复前**的 `sync` 里，
只要跳过条件成立就会先 `continue`，根本不会走到 `replaceFileRows`/`searchTerms`——所以修复前的不变树同步同样不会触发
这条间接路径。两种代码路径的可观察副作用严格一致。

**并发线性化说明**：预检在某个只读快照 T0 看到「全部匹配」并返回 `nil`，等价于把这次「空操作 sync」线性化在 T0 时刻完成
（T0 时刻 DB 已存有与 `files` size/mtime/revision 一致的索引）。若另一个并发写方在 T0 之后提交新树，它的提交晚于我们这次
空操作，数据库反映后提交者——这与无预检时两个空操作/写操作按锁顺序串行执行的结果一致。若预检在 T0 看到不匹配而进入写事务，
真正决定写什么的依据仍是**拿到写锁后事务内重读的** `storedFiles`（`storedFiles(ctx, tx, tx.Dialect(), root)` 保留在锁内），
因此并发改树不会漏写也不会留下孤儿行。

### 代价与跨方言说明（诚实记账）

- **有变更时的代价**：bookkeeping 表被读两次（事务外预检一次、写事务内一次）。该表每个 root 一个文件一行，几百行量级的一次
  主键前缀 SELECT，代价极小；换来的是**没变时完全不碰写锁**（绝大多数搜索）。代码注释已写明这笔交换，不是疏漏。
- **SQL 字面量与快照零改动**：生产代码**不新增任何 SQL 字符串**。预检复用 `storedFiles` → `memIndexFilesSelectSQL.For(dialect)`，
  其 `dbx.SQL` 三个字面量（`ftsindex.go:39-41`）逐字不动，本来就已在 `sqlite_sql_snapshot.json` 中。`storedFiles` 内部只是把
  `tx.QueryContext(ctx, memIndexFilesSelectSQL.For(tx.Dialect()), root)` 换成 `q.QueryContext(ctx, memIndexFilesSelectSQL.For(dialect), root)`。
- **跨方言可移植性**：`memIndexFilesSelectSQL` 已有 SQLite/MySQL（`?`）与 Postgres（`$1`）三种 arms（`ftsindex.go:38-42`），
  预检用 `dbx.DialectOf(s.db)` 取方言后 `.For(dialect)`，在 MySQL/PG 上执行的是各自已翻译的 SELECT。
  新测试里的 4 条只读查询（见 Test plan 下方清单）全部包在 `dbx.Rebind(dbx.DialectOf(db), ...)` 里，`?` 会自动改写成 PG 的 `$n`，
  在 SQLite、MySQL、PG 上都能跑。SQLite 专有的 `BEGIN IMMEDIATE` 文件写锁语义由 `if dbx.DialectOf(db) != dbx.SQLite { t.Skip(...) }`
  保护，绝不把 `BEGIN IMMEDIATE` 发给 MySQL/PG（MySQL 的命名锁与 PG 的 advisory lock 由 `dbx.BeginTx` 内部处理，不在本测试重造）。
- **架构守卫零触发**：两个文件都零新增 import（`dbx`、`database/sql`、`context`、`state`、`path/filepath`、`time` 均已 import），
  所以 `pkg/memory` 包 fan-out 不变（`pkg/architecture/cache_test.go:210` 的 `"memory": {current: 8, target: 8}` 预算无需也不允许改动）、
  `TestImportsAreGroupedStdlibFirst` 不受影响、`pkg/architecture/testdata/graph.json` 不变（**绝不运行 `scripts/package-graph.sh`**）。

## Scope

**In scope**（只允许修改并提交这两个文件，合计恰好 2 个）：

- `pkg/memory/ftsindex.go` — 新增包内 `queryer` 接口；`storedFiles` 放宽为 `(ctx, q queryer, dialect dbx.Dialect, root string)`
  并在内部用 `.For(dialect)`；新增 `(*searchIndex).indexAlreadyCovers` 只读预检；`sync` 开头接预检早退并把事务内调用改为 4 参。
- `pkg/memory/ftsindex_test.go` — 新增 `TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock` 与
  `TestSyncReindexesWhenTheTermsRevisionFlips` 两个测试（零新增 import、零直接调用 `indexAlreadyCovers`）。

**Out of scope**（即使看起来相关也绝不碰；DONE 的 `done-scope` 机械拒绝任何 diff）：

- `pkg/architecture/testdata/sqlite_sql_snapshot.json` — **保持与 484 开工时 `$BASE` 字节完全相同**。
  前面 490 落地造成的快照内容属于 `$BASE` 基线本身，不要去「恢复」成 306 条，也**绝不运行** `scripts/sqlite-sql-snapshot` 或任何生成器。
- `pkg/architecture/testdata/graph.json` — 零 import 改动，快照不变；**绝不运行 `scripts/package-graph.sh`**。
- `pkg/memory/backend.go`、`pkg/memory/tokenize.go` — 调用方与分词逻辑一行不改。
- `pkg/architecture/cache_test.go`（含 `fanOutBudgets`）及 `pkg/architecture` 其它任何文件、`go.mod`、`go.sum`。
- `plans/` 下全部文件（含 `plans/README.md` 与本计划文件）——由 advisor 维护。
- 任何其它生产或测试文件；不新增任何 hook、计数器、缓存字段或配置项。

## Git workflow

- 在 dispatch 创建的隔离 worktree 中工作（主仓库 `.worktrees/` 下，或 reviewer 指定的临时执行 worktree）。不要直接在主检出 `dev` 上改。
  永不 push，永不 merge 进用户分支，永不 `git stash`，永不 `git reset`（修复自己未提交改动用文件编辑工具，不靠 reset/stash），
  永不 `--no-verify` 绕过 hooks，永不 `go clean -cache`，永不联网下载依赖（`GOPROXY=off`，绝不设 `GOSUMDB=off`）。
- 本计划只产生 **1 笔本地提交**（Step 6）：在 Step 0–5 与 D3 `done-live-db` 全部按判据通过后一次性 `git add` 2 个 in-scope 文件，
  用 `git commit -s -F` 提交。**不要**在 `s1`/`s2` 等红态或中间态先提交再 amend——`done-scope` 要求 `BASE..HEAD` 恰好 1 笔提交。
- Commit message 遵循 `scripts/check-commit-message.sh`（Conventional Commits，标题 ≤100 字符、小写开头、无句号结尾，
  恰好 1 行 `Executed-by:` footer）。
  **`Executed-by` 取值规则**：照抄你自己 UI footer 的 `Model@Effort`（含 provider 前缀的完整形式 `<provider>/<ModelName>@<effort>`）。
  本次派发预期为 `Executed-by: qoqo/Kimi-K3.2-Flash@max`；**只有当你自己 UI footer 显示的 Model@Effort 不同时**，才把 Step 6 heredoc 里
  那一行 `Executed-by:` 的值换成你 footer 的精确值（其余正文不动）；**永远不要写内部 model id `kmodel` 或 `qoqo/kmodel`**。
  `done-scope` 检查的是 `^Executed-by:` 行数 == 1、`kmodel` 计数 == 0 以及 `scripts/check-commit-message.sh` 格式通过，
  **不硬编码某个模型字符串**，所以在 heredoc 里按规则替换 footer **不需要改 `done-scope` 任何内容**。
- **MySQL/PG live 状态写进 commit body 的规则**：默认 heredoc 的 `Verification:` 只写本地必跑且已实测绿的命令，**不含任何 MySQL/PG 声明**。
  如果你在 Step 6 之前已运行 D3 `done-live-db` 并看到某引擎输出 `LIVE_DB_MYSQL=OK` 或 `LIVE_DB_PG=OK`，可以选择在 `Verification:` 下补一行
  如 `- Live MySQL (direct FOREBRAIN_TEST_DATABASE_URL): (ok)`；**对于结果为 `NOT_RUN` 的引擎，绝不写 `(ok)` 或 PASS**
  （拿不准就保持默认 heredoc 不写 server 行——默认 heredoc 永远合规，不必为了加 server 行改动模板）。
- `plans/README.md` 和本计划文件由 advisor 维护，你不更新状态行、不勾选文件里的复选框、不改动 `plans/` 下任何字节。

### Bootstrap（Drift 通过后、Step 0 之前运行一次；幂等，重跑也安全）

`third_party/silk` 是 tracked 真实目录，**绝不**对它做 symlink 或写入；`third_party/libtokenizers` 与 `third_party/pdfium` 必须是
**真实目录 + 内部平台子目录 symlink**（只链接 5 个指定平台名里 `$MAIN` 下真实存在的目录，已存在则跳过，绝不顶层软链覆盖、绝不 `ln -sfn`）；
`pkg/gateway/dist` 从主检出复制内容（`go:embed all:dist` 与 `pkg/architecture` 的 web 资源测试需要真实 `index.html`/`assets`，
`.gitkeep` 不变所以 `git status --porcelain` 为空）。本块假定当前目录就是 worktree 根目录，通过 `git rev-parse --git-common-dir` 自动推导 `$MAIN`。

```bash
# plan484: bootstrap-worktree
set -eu
MAIN="$(git rev-parse --path-format=absolute --git-common-dir)"
MAIN="${MAIN%/.git}"
test -d "$MAIN/pkg/gateway/dist" || { echo "STOP #2: main checkout pkg/gateway/dist missing: $MAIN" >&2; exit 1; }
test -d third_party/silk && test ! -L third_party/silk || { echo "STOP #2: third_party/silk missing or symlink" >&2; exit 1; }
mkdir -p third_party/libtokenizers third_party/pdfium pkg/gateway/dist
for sub in libtokenizers pdfium; do
  test -d "third_party/$sub" && test ! -L "third_party/$sub" || { echo "STOP #2: third_party/$sub must be a real dir" >&2; exit 1; }
  for p in darwin_amd64 darwin_arm64 windows_amd64 linux_amd64 linux_arm64; do
    if [ -d "$MAIN/third_party/$sub/$p" ] && [ ! -e "third_party/$sub/$p" ]; then
      ln -s "$MAIN/third_party/$sub/$p" "third_party/$sub/$p" || { echo "STOP #2: ln -s failed for $sub/$p" >&2; exit 1; }
    fi
  done
done
test -f "third_party/pdfium/$(go env GOOS)_$(go env GOARCH)/pdfium.pc" || { echo "STOP #2: pdfium.pc missing for current GOOS/GOARCH" >&2; exit 1; }
cp -R "$MAIN/pkg/gateway/dist/." pkg/gateway/dist/ || { echo "STOP #2: cp pkg/gateway/dist failed" >&2; exit 1; }
test -z "$(git status --porcelain)" || { echo "STOP #2: git status not clean after Bootstrap" >&2; git status --porcelain; exit 1; }
echo "BOOTSTRAP_OK"
```

预期：exit 0，末行精确为 `BOOTSTRAP_OK`，`git status --porcelain` 为空。重跑第二次也应 exit 0 且输出 `BOOTSTRAP_OK`。失败触发 STOP #2。

## Commands you will need

下表只做用途索引；真正执行时运行对应位置的自包含代码块（含完整环境变量与 `trap` 清理）。所有带 `-run` 正则的命令都只放在 `bash` 代码块里，不写进表格单元格。

| 用途 | 代码块位置 / 标记 | 成功判据 |
|---|---|---|
| 顶部漂移与 pre-fix 锚点 | 顶部 `# plan484: drift-check` | exit 0，末行 `DRIFT_OK`，前一行 `START_BASE=<40hex>` |
| worktree 自举（幂等） | Git workflow `# plan484: bootstrap-worktree` | exit 0，末行 `BOOTSTRAP_OK`，工作区干净 |
| 改动前基线 | Step 0 `# plan484: step0-baseline` | exit 0，末行 `STEP0_BASELINE_OK ...`（全量 memory/arch、vet、静态 db check 全绿） |
| `s1` 红态证明 | Step 1 `# plan484: step1-s1-red-verify` | exit 0，末行 `S1_RED_CONFIRMED rc=1 pass=1 fail=1 lock_red=1 rev_pass=1 bf=0 lock_secs=...` |
| `s2` 中间态 | Step 2 `# plan484: step2-s2-verify` | exit 0，末行 `S2_VERIFY_OK vet_rc=0 orphan_pass=1 orphan_fail=0 lock_still_red=1` |
| `s3` 方法定义未接线 | Step 3 `# plan484: step3-s3-verify` | exit 0，末行 `S3_VERIFY_OK vet_rc=0 defined=1 wired_calls=0 orphan_pass=1` |
| `s4` 预检接线绿态 | Step 4 `# plan484: step4-s4-verify` | exit 0，末行 `S4_VERIFY_OK rc=0 pass=2 fail=0 skip=0 lock_secs=<实测秒数>` |
| 全量 memory、vet、gofmt、`-count=3` 稳定性 | Done D1 `# plan484: done-gates-memory`（Step 5 与提交后各跑一次） | exit 0，末行 `DONE_GATES_MEMORY_OK ...` |
| 3 测试 `-race`、全量 `pkg/architecture` 与具名守卫、静态 db check | Done D2 `# plan484: done-gates-race-arch`（Step 5 与提交后各跑一次） | exit 0，末行 `DONE_GATES_RACE_ARCH_OK ...` |
| MySQL/PG 可达 live 腿（只探本地 TCP 端口） | Done D3 `# plan484: done-live-db`（Step 5 后、Step 6 前运行） | exit 0，末行 `LIVE_DB_SUMMARY mysql=<OK或NOT_RUN> pg=<OK或NOT_RUN>` |
| 唯一一笔提交 | Step 6 `# plan484: commit-one` | exit 0，末行 `COMMIT_OK <40hex>` |
| 提交区间/快照/锚点/提交尾行门禁 | Done D4 `# plan484: done-scope`（提交后运行） | exit 0，末行 `DONE_SCOPE_OK base=<START_BASE> commits=1` |

## Steps

通用规则：

- 所有 `:行号` 仅为阅读参考；所有 `EDIT` 块以 `Find` 围栏完整文本 `strings.Count == 1` 逐字匹配替换。一组内全部应用完再跑该 Step 的 Verify。
- Go 测试包严格串行：不要同时启动两条 `go test`；每个 Verify/门禁块内部已经串行执行各条 Go 命令，按块跑即可。
- 所有 `go test` 都带 `-tags fts5`（没有 `fts5` tag 时 FTS5 索引路径不编译进来）和 `-timeout` 防挂死；都使用 `GOPROXY=off`（绝不 `GOSUMDB=off`）。
- 本计划不依赖任何跨 shell 调用保留的 `/tmp` 基线文件（不用 `.fails`、不用 `/tmp/arch-before.txt`）：基线在本机就是全绿，
  所有门禁都是「直接全绿 + 相对 `$BASE` 提交区间检查」，每个临时目录与日志文件都由各自脚本里的 `trap` 自动删除。

### Step 0 — 改动前基线（必须在应用任何 `EDIT` 之前全部跑过且全绿）

确认当前在 worktree 根目录、顶部 Drift 与 Bootstrap 均已通过且 `git status --porcelain` 为空。运行下面这一块（任何子项失败触发 STOP #3）。
它会依次跑：全量 `./pkg/memory`（基线实测约 15–20s）、`go vet ./pkg/memory`、全量 `./pkg/architecture`（**当前基线就是全绿 `ok`，
不要沿用旧稿「既有 2 个 FAIL」的过期假设**）、静态 `bash scripts/test-db.sh check`（`check)` 分支只做 grep/目录名覆盖检查，
**纯静态、不调用 docker、不启容器、不跑测试**，已核对 `scripts/test-db.sh:161-188`）。

```bash
# plan484: step0-baseline
set -eu
test -z "$(git status --porcelain)" || { echo "STOP #3: worktree not clean before Step 0" >&2; git status --porcelain; exit 1; }
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
test -f "$PKG_CONFIG_PATH/pdfium.pc" || { echo "STOP #2: pdfium.pc missing; run Bootstrap first" >&2; exit 1; }
run_tmp=$(mktemp -d /private/tmp/fb-484-run.XXXXXX)
trap 'rm -rf "$run_tmp"' 0
export GOTMPDIR="$run_tmp/gotmp"
export FOREBRAIN_HOME="$run_tmp/home"
mkdir -p "$GOTMPDIR" "$FOREBRAIN_HOME"
log_mem="$run_tmp/mem.log"
log_vet="$run_tmp/vet.log"
log_arch="$run_tmp/arch.log"
log_db="$run_tmp/dbcheck.log"

t0=$(date +%s)
rc=0
go test -tags fts5 ./pkg/memory -count=1 -timeout=120s >"$log_mem" 2>&1 || rc=$?
t1=$(date +%s)
mem_ok=$(grep -cE '^ok[[:space:]]' "$log_mem" || true)
mem_fail=$(grep -cE '^--- FAIL: ' "$log_mem" || true)
mem_bf=$(grep -c 'build failed' "$log_mem" || true)
grep -E '^ok[[:space:]]' "$log_mem" || true
if [ "$rc" != "0" ] || [ "$mem_ok" != "1" ] || [ "$mem_fail" != "0" ] || [ "$mem_bf" != "0" ]; then
  tail -60 "$log_mem" >&2
  echo "STOP #3: baseline pkg/memory failed rc=$rc ok=$mem_ok fail=$mem_fail bf=$mem_bf" >&2
  exit 1
fi

rc=0
go vet -tags fts5 ./pkg/memory >"$log_vet" 2>&1 || rc=$?
if [ "$rc" != "0" ]; then
  cat "$log_vet" >&2
  echo "STOP #3: baseline go vet pkg/memory failed rc=$rc" >&2
  exit 1
fi

t2=$(date +%s)
rc=0
go test -tags fts5 ./pkg/architecture -count=1 -timeout=120s >"$log_arch" 2>&1 || rc=$?
t3=$(date +%s)
arch_ok=$(grep -cE '^ok[[:space:]]' "$log_arch" || true)
arch_fail=$(grep -cE '^--- FAIL: ' "$log_arch" || true)
arch_bf=$(grep -c 'build failed' "$log_arch" || true)
grep -E '^ok[[:space:]]' "$log_arch" || true
if [ "$rc" != "0" ] || [ "$arch_ok" != "1" ] || [ "$arch_fail" != "0" ] || [ "$arch_bf" != "0" ]; then
  tail -60 "$log_arch" >&2
  echo "STOP #3: baseline pkg/architecture failed rc=$rc ok=$arch_ok fail=$arch_fail bf=$arch_bf" >&2
  exit 1
fi

rc=0
bash scripts/test-db.sh check >"$log_db" 2>&1 || rc=$?
cat "$log_db"
if [ "$rc" != "0" ]; then
  echo "STOP #3: baseline scripts/test-db.sh check failed rc=$rc" >&2
  exit 1
fi

echo "STEP0_BASELINE_OK mem_wall=$((t1 - t0))s arch_wall=$((t3 - t2))s vet_rc=0 db_check_rc=0"
```
预期：exit 0，输出含 `ok` 包结果与 `engine arms: ... rows, every package with arms listed`，末行形如
`STEP0_BASELINE_OK mem_wall=<秒>s arch_wall=<秒>s vet_rc=0 db_check_rc=0`。

### Step 1（组 `s1`）— 先加两个只测 `sync` 与 DB 的测试（在 BASE 生产代码上看红→绿分工）

应用下面 **1 个** `group=s1` 的 EDIT 块到 `pkg/memory/ftsindex_test.go`（插在 `TestConcurrentReindexesOfOneRootLeaveNoOrphanRows`
之后、`calibrationCorpora` 注释之前）。本步**只改测试文件，不改任何生产代码**，所以测试必须只用 BASE 已有的符号
（`idx.sync`、`testSearchIndexDB`、`state.OpenStateForTest`、`state.Open`、`dbx.*`、`indexMtime`、`termsRevisionInForce`、
`TermsRevision`、`unsegmentedTermsRevision`、`unsegmentedSearching` 等）——**绝不调用 `indexAlreadyCovers`**。

相对旧稿 Step 4 的三处修正（T1/T2/T3）已经落进下面代码里：

- **T1 修正**（锁测试后半段）：原稿在改完文件后直接调 `idx.indexAlreadyCovers` 断言「认识新树/不认识旧树」；
  现在改为直接查 DB `SELECT size, mtime_unix FROM fb_memory_index_files WHERE root = ? AND path = ?`（经 `dbx.Rebind`），
  断言落库 `size` 与纳秒 `mtime_unix == indexMtime(moved.modTime)` 已更新——行为断言不依赖尚未存在的生产方法。
- **T2 修正**（revision 测试）：原稿靠直接调 `indexAlreadyCovers` 断言翻转时不被覆盖；现在移除所有直接预检调用，
  在 `unsegmentedSearching.Store(true)` 后**显式调用 `idx.sync(ctx, root, []indexedFile{a})`**，再查 DB 的 `terms_revision`
  断言它确实从 `TermsRevision` 翻到了新的 `termsRevisionInForce()`（`unsegmentedTermsRevision`）且不等于旧值，
  并断言 `fb_memory_fts` 行数与 bookkeeping `line_count` 相等且非零（重写真实发生且无孤儿行）。同时保存并在 `t.Cleanup`
  恢复 `unsegmentedSearching` 原值，开头先 `Store(false)` 固定初态，保证测试非空泛（`afterFlip != before` 先自证翻转发生）。
  因此它在 **BASE 上就绿**（BASE 的写路径本来就会按 revision 重建），接预检后仍绿（预检查出 `prev.revision` 不匹配而放行写路径）；
  它的威力在于**变异防护**：一旦有人把预检里的 `termsRevisionInForce()` 换成 `TermsRevision` 常量，它就立刻红（已实测验证）。
- **T3 修正**：删掉原稿末尾最后一次 `idx.indexAlreadyCovers(...)` 断言，改由上面 DB `terms_revision` 与 FTS 计数断言收尾。
  这样 `grep -cF 'indexAlreadyCovers' pkg/memory/ftsindex_test.go` 恒为 0，`s1` 测试在 BASE 编译零障碍。

锁测试机制（确定性同步红→绿，无泄漏 goroutine）：

- 库由 `state.OpenStateForTest(ctx, dbPath)` 打开（与 `testSearchIndexDB` 同一 helper，默认就是 `t.TempDir()` 下的 SQLite 文件），
  先 `idx.sync` 完成一次全量索引。
- 非 SQLite 方言立刻 `t.Skip("the lock this pins is SQLite's _txlock=immediate")`（`dbx.DialectOf(db) != dbx.SQLite`）。
  在 SQLite 上用 `state.Open(ctx, dbPath, nil)` 打开**同一 SQLite 文件**的第二个独立 `*sql.DB` pool（走 `sqliteDataSourceForStateFile`
  真实 DSN，含 `_txlock=immediate` 与 `_busy_timeout=5000`），用 `dbx.BeginTx` 开一个写事务 `lockTx`——由于 `_txlock=immediate`，
  `BeginTx` 返回时已持有整库写锁。BASE 上锁测试约 5s 后以 `database is locked` 失败，本身就是「锁确实被持住」的实证。
- 持锁调用放在内部闭包里执行：`func() error { defer func() { _ = lockTx.Rollback() }(); return idx.sync(ctx, root, []indexedFile{a}) }()`。
  闭包内 `defer` 在 `idx.sync` **返回之后**才执行——所以若 `sync` 正常返回，它一定是在写锁仍被持住期间完成的；
  且闭包一返回锁立即释放，绝不泄漏到后面的改文件断言。同时外层 `t.Cleanup`（rollback 在 close 前按 LIFO 执行）保证即使
  中途 `t.Fatal` 或 panic 也必然释放锁并关库（二次 `Rollback` 返回的 `sql.ErrTxDone` 被 `_ =` 忽略，是有意兜底）。
- BASE 上：`sync` 第一行就 `dbx.BeginTx` → 撞上 `lockTx` 的写锁 → 等满 `busy_timeout` 约 5s → 返回 `database is locked` →
  `t.Fatalf("sync of an unchanged tree waited for the write lock: ...")`（`busy_timeout` 本身 5s；`--- FAIL` 括号里的 `lock_secs` 是整个测试函数墙钟，
  还含两次 `state.Open`/`OpenStateForTest` 建库迁移开销，高负载机上实测约 5–9s，远低于 `-timeout=60s`）。
- 接预检后：预检在 WAL 下用只读 SELECT 看到树完全没变 → `sync` 毫秒级返回 `nil` → 测试断言耗时 `< 2s`（`elapsed >= 2*time.Second` 自守）
  → 锁释放后再改 `moved` 调 `sync` → 断言 DB size/mtime 已更新。

<!-- BEGIN EDIT id=s1-two-sync-tests path=pkg/memory/ftsindex_test.go group=s1 -->
Find:
```go
// calibrationCorpora are the stores the relevance floor is calibrated on: the
```
Replace with:
```go
// TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock pins that a sync of a
// memory tree nothing has touched does not queue behind another writer's lock
// on the state database. On SQLite every state transaction is a BEGIN IMMEDIATE
// (_txlock=immediate in pkg/state/db.go), so a sync that opens one to change no
// rows still takes the whole database's write lock — and memory searches run on
// turns, with the terminal and the gateway sharing the database.
//
// Without a read-only pre-check this test fails after busy_timeout (5s) with
// "database is locked". Once a pre-check exists, an unchanged tree must be
// answered without opening a write transaction at all, and a tree that HAS
// changed after the lock is released must still be indexed.
func TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "state.sqlite")
	db, err := state.OpenStateForTest(ctx, dbPath)
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if dbx.DialectOf(db) != dbx.SQLite {
		t.Skip("the lock this pins is SQLite's _txlock=immediate")
	}

	const root = "/root"
	idx := newSearchIndex(db)
	a := indexedFile{path: "a.md", content: padded("审批浮层说明"), size: 100, modTime: time.Unix(1, 0)}
	if err := idx.sync(ctx, root, []indexedFile{a}); err != nil {
		t.Fatalf("index the tree: %v", err)
	}

	// A second pool on the same SQLite file holding a BEGIN IMMEDIATE write
	// transaction, the way another process's write turn holds it. Registered
	// cleanups run LIFO (rollback before close); the inner closure also rolls
	// back on return so the lock is held for exactly the duration of the sync
	// call and never leaks into the assertions that follow.
	lockDB, err := state.Open(ctx, dbPath, nil)
	if err != nil {
		t.Fatalf("open second sqlite handle: %v", err)
	}
	t.Cleanup(func() { _ = lockDB.Close() })
	lockTx, err := dbx.BeginTx(ctx, lockDB, nil)
	if err != nil {
		t.Fatalf("take the write lock: %v", err)
	}
	t.Cleanup(func() { _ = lockTx.Rollback() })

	start := time.Now()
	syncErr := func() error {
		defer func() { _ = lockTx.Rollback() }()
		return idx.sync(ctx, root, []indexedFile{a})
	}()
	elapsed := time.Since(start)
	if syncErr != nil {
		t.Fatalf("sync of an unchanged tree waited for the write lock: %v", syncErr)
	}
	if elapsed >= 2*time.Second {
		t.Fatalf("sync of an unchanged tree took %v while lock was held; pre-check did not skip the write lock", elapsed)
	}

	// Once the lock is released, a changed file must still go through the write
	// path: assert the stored size and nanosecond mtime moved, without calling
	// any production pre-check helper from the test.
	moved := indexedFile{path: "a.md", content: padded("完全不同的内容"), size: 200, modTime: time.Unix(2, 0)}
	if err := idx.sync(ctx, root, []indexedFile{moved}); err != nil {
		t.Fatalf("sync of a changed tree: %v", err)
	}
	var sz, mt int64
	q := dbx.Rebind(dbx.DialectOf(db), `SELECT size, mtime_unix FROM fb_memory_index_files WHERE root = ? AND path = ?`)
	if err := db.QueryRow(q, root, moved.path).Scan(&sz, &mt); err != nil {
		t.Fatal(err)
	}
	wantMt := indexMtime(moved.modTime)
	if sz != moved.size || mt != wantMt {
		t.Fatalf("stored size/mtime (%d, %d), want (%d, %d)", sz, mt, moved.size, wantMt)
	}
}

// TestSyncReindexesWhenTheTermsRevisionFlips pins the input a pre-check cannot
// read off a file's stat: the terms revision rows were cut under. When this
// process loses its segmentation dictionaries, unsegmentedSearching flips and
// termsRevisionInForce() moves from TermsRevision to unsegmentedTermsRevision.
// A file whose bytes never changed still has to be re-indexed, because its rows
// spell terms by rules the query no longer uses. A pre-check comparing against
// the TermsRevision constant instead of termsRevisionInForce() would announce
// "nothing to do" at exactly that moment.
func TestSyncReindexesWhenTheTermsRevisionFlips(t *testing.T) {
	ctx := context.Background()
	db := testSearchIndexDB(t)
	const root = "/root"
	idx := newSearchIndex(db)
	a := indexedFile{path: "a.md", content: padded("部署流水线说明"), size: 100, modTime: time.Unix(1, 0)}

	// Start from a known flag state regardless of earlier tests and restore the
	// process-global flag afterwards so later tests are unaffected.
	prevFlag := unsegmentedSearching.Load()
	t.Cleanup(func() { unsegmentedSearching.Store(prevFlag) })
	unsegmentedSearching.Store(false)

	if err := idx.sync(ctx, root, []indexedFile{a}); err != nil {
		t.Fatalf("index the tree: %v", err)
	}
	q := dbx.Rebind(dbx.DialectOf(db), `SELECT terms_revision FROM fb_memory_index_files WHERE root = ? AND path = ?`)
	var before int64
	if err := db.QueryRow(q, root, a.path).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if before != TermsRevision || before != termsRevisionInForce() {
		t.Fatalf("initial rows record revision %d, want %d", before, termsRevisionInForce())
	}

	unsegmentedSearching.Store(true)
	afterFlip := termsRevisionInForce()
	if afterFlip == before || afterFlip != unsegmentedTermsRevision {
		t.Fatalf("terms revision in force is %d after flip, want %d (was %d)", afterFlip, unsegmentedTermsRevision, before)
	}

	// Only sync and the database are consulted here — never the pre-check helper
	// itself — so this test compiles and passes on code before the pre-check exists.
	if err := idx.sync(ctx, root, []indexedFile{a}); err != nil {
		t.Fatalf("sync under the flipped revision: %v", err)
	}
	var after int64
	if err := db.QueryRow(q, root, a.path).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != afterFlip || after == before {
		t.Fatalf("rows record revision %d after flip to %d (was %d): revision change skipped reindex", after, afterFlip, before)
	}

	// The rebuilt FTS rows and bookkeeping agree (no stale or orphaned rows left).
	var ftsCount, claimed int
	if err := db.QueryRow(dbx.Rebind(dbx.DialectOf(db), `SELECT COUNT(*) FROM fb_memory_fts WHERE root = ?`), root).Scan(&ftsCount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(dbx.Rebind(dbx.DialectOf(db), `SELECT line_count FROM fb_memory_index_files WHERE root = ? AND path = ?`), root, a.path).Scan(&claimed); err != nil {
		t.Fatal(err)
	}
	if claimed == 0 || ftsCount != claimed {
		t.Fatalf("FTS holds %d rows for root but bookkeeping claims %d lines", ftsCount, claimed)
	}
}

// calibrationCorpora are the stores the relevance floor is calibrated on: the
```
<!-- END EDIT -->

应用完 `s1` 后运行下面的红态 Verify 块。它先断言 `git status --porcelain` **恰好只有 `pkg/memory/ftsindex_test.go` 一个文件**，
再跑 `-list` 确认恰好选中 2 个测试，最后跑 `go test -v -count=1 -timeout=60s` 并机械断言精确的红绿组合。

```bash
# plan484: step1-s1-red-verify
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
test -f "$PKG_CONFIG_PATH/pdfium.pc" || { echo "STOP #2: pdfium.pc missing; run Bootstrap first" >&2; exit 1; }
run_tmp=$(mktemp -d /private/tmp/fb-484-run.XXXXXX)
trap 'rm -rf "$run_tmp"' 0
export GOTMPDIR="$run_tmp/gotmp"
export FOREBRAIN_HOME="$run_tmp/home"
mkdir -p "$GOTMPDIR" "$FOREBRAIN_HOME"
st=$(git status --porcelain)
st_lines=$(printf '%s\n' "$st" | grep -c . || true)
test "$st_lines" = "1" || { echo "STOP #4: expected exactly 1 modified file after s1, got:" >&2; printf '%s\n' "$st" >&2; exit 1; }
printf '%s\n' "$st" | grep -qF 'pkg/memory/ftsindex_test.go' || { echo "STOP #4: only ftsindex_test.go may change in s1" >&2; printf '%s\n' "$st" >&2; exit 1; }
test -z "$(git diff -- pkg/memory/ftsindex.go)" || { echo "STOP #4: production ftsindex.go must be untouched at s1" >&2; exit 1; }

SEL='^TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock$|^TestSyncReindexesWhenTheTermsRevisionFlips$'
list_log="$run_tmp/list.log"
rc=0
go test -tags fts5 ./pkg/memory -list "$SEL" >"$list_log" 2>&1 || rc=$?
listed=$(grep -c '^Test' "$list_log" || true)
if [ "$rc" != "0" ] || [ "$listed" != "2" ]; then
  cat "$list_log" >&2
  echo "STOP #5: -list count expected 2, got listed=$listed rc=$rc" >&2
  exit 1
fi

log="$run_tmp/s1.log"
t0=$(date +%s)
rc=0
go test -tags fts5 ./pkg/memory -count=1 -v -timeout=60s -run "$SEL" >"$log" 2>&1 || rc=$?
t1=$(date +%s)
pass=$(grep -cE '^--- PASS: ' "$log" || true)
fail=$(grep -cE '^--- FAIL: ' "$log" || true)
skip=$(grep -cE '^--- SKIP: ' "$log" || true)
bf=$(grep -c 'build failed' "$log" || true)
timeout_panic=$(grep -c 'test timed out' "$log" || true)
lock_fail=$(grep -cE '^--- FAIL: TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock \(' "$log" || true)
rev_pass=$(grep -cE '^--- PASS: TestSyncReindexesWhenTheTermsRevisionFlips \(' "$log" || true)
locked_msg=$(grep -c 'database is locked' "$log" || true)
lock_dur=$(awk -F'[()]' '/^--- FAIL: TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock \(/ { sub(/s$/, "", $2); print $2 }' "$log")
grep -E '^--- (PASS|FAIL): ' "$log" || true
grep 'database is locked' "$log" | head -2 || true

if [ "$rc" != "1" ] || [ "$pass" != "1" ] || [ "$fail" != "1" ] || [ "$skip" != "0" ] \
  || [ "$bf" != "0" ] || [ "$timeout_panic" != "0" ] || [ "$lock_fail" != "1" ] \
  || [ "$rev_pass" != "1" ] || [ "$locked_msg" -lt 1 ]; then
  cat "$log" >&2
  echo "STOP #5: s1 red shape mismatch rc=$rc pass=$pass fail=$fail skip=$skip bf=$bf lock_fail=$lock_fail rev_pass=$rev_pass locked_msg=$locked_msg" >&2
  exit 1
fi
test -n "$lock_dur" || { echo "STOP #5: lock FAIL duration line missing" >&2; exit 1; }
awk -v d="$lock_dur" 'BEGIN { exit !(d+0 > 0 && d+0 < 30) }' || { echo "STOP #5: lock FAIL duration out of range: $lock_dur" >&2; exit 1; }

echo "S1_RED_CONFIRMED rc=$rc pass=$pass fail=$fail lock_red=$lock_fail rev_pass=$rev_pass bf=$bf lock_secs=$lock_dur go_test_wall=$((t1 - t0))s"
```
预期：块本身 **exit 0**，末行形如 `S1_RED_CONFIRMED rc=1 pass=1 fail=1 lock_red=1 rev_pass=1 bf=0 lock_secs=<实测秒数，busy_timeout 5s 加迁移开销约 5-9s> go_test_wall=<实测秒数>`。
`rc=1` 是块内捕获到的 `go test` 退出码；脚本断言通过所以脚本 `rc` 为 0。若组合不符（尤其锁测试意外 PASS 或 revision 测试意外 FAIL），
触发 STOP #5，不要继续往下做。

### Step 2（组 `s2`）— E2a/E2b/E2c：`queryer` 接口与 `storedFiles` 四参放宽（纯重构，不接预检）

应用下面 **3 个** `group=s2` 的 EDIT 块到 `pkg/memory/ftsindex.go`（按块出现顺序 = 文件行号顺序：`sync` 内调用点 → `queryer` 与签名 → 函数体首行）。
三块一起应用完后包即可编译：`*dbx.Tx` 内嵌 `*sql.Tx` 有 `QueryContext`，天然满足 `queryer`；`tx.Dialect()` 是 `*dbx.Tx` 的真实导出方法
（`pkg/state/dbx/tx.go:92`）。`memIndexFilesSelectSQL` 的 SQL 字面量一个字符都没动，只把 `.For(tx.Dialect())` 换成 `.For(dialect)`。
`queryer` 不复用 `pkg/state` 的 `dbtx`：后者非导出（`pkg/state/db.go:388-392`）且带 `ExecContext`，预检需要的恰恰是「只能读」的约束。

<!-- BEGIN EDIT id=s2-caller-tx-dialect path=pkg/memory/ftsindex.go group=s2 -->
Find:
```go
	stored, err := storedFiles(ctx, tx, root)
```
Replace with:
```go
	stored, err := storedFiles(ctx, tx, tx.Dialect(), root)
```
<!-- END EDIT -->
<!-- BEGIN EDIT id=s2-queryer-and-signature path=pkg/memory/ftsindex.go group=s2 -->
Find:
```go
func storedFiles(ctx context.Context, tx *dbx.Tx, root string) (map[string]storedFileState, error) {
```
Replace with:
```go
// queryer is the read half shared by *sql.DB and *dbx.Tx.
type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func storedFiles(ctx context.Context, q queryer, dialect dbx.Dialect, root string) (map[string]storedFileState, error) {
```
<!-- END EDIT -->
<!-- BEGIN EDIT id=s2-queryer-body path=pkg/memory/ftsindex.go group=s2 -->
Find:
```go
	rows, err := tx.QueryContext(ctx, memIndexFilesSelectSQL.For(tx.Dialect()), root)
```
Replace with:
```go
	rows, err := q.QueryContext(ctx, memIndexFilesSelectSQL.For(dialect), root)
```
<!-- END EDIT -->

`storedFiles` 函数体从 `defer rows.Close()` 往下的部分（Scan 字段、`stored[path] = state`、`return stored, rows.Err()`）**逐字不动**。

运行 `s2` Verify 块：断言 `gofmt` 干净、`go vet -tags fts5 ./pkg/memory` 通过、`TestConcurrentReindexesOfOneRootLeaveNoOrphanRows`
恰好 1 PASS，并且锁测试此刻**仍然红**（`database is locked`）——证明单纯放宽签名并没有偷偷修好等锁问题。**此步不要求全包绿**（锁测试此时就是应该红的）。

```bash
# plan484: step2-s2-verify
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
test -f "$PKG_CONFIG_PATH/pdfium.pc" || { echo "STOP #2: pdfium.pc missing; run Bootstrap first" >&2; exit 1; }
run_tmp=$(mktemp -d /private/tmp/fb-484-run.XXXXXX)
trap 'rm -rf "$run_tmp"' 0
export GOTMPDIR="$run_tmp/gotmp"
export FOREBRAIN_HOME="$run_tmp/home"
mkdir -p "$GOTMPDIR" "$FOREBRAIN_HOME"
test -z "$(gofmt -l pkg/memory/ftsindex.go pkg/memory/ftsindex_test.go)" || { echo "STOP #6: gofmt -l not empty at s2" >&2; gofmt -l pkg/memory/ftsindex.go pkg/memory/ftsindex_test.go; exit 1; }
rc=0
go vet -tags fts5 ./pkg/memory >"$run_tmp/vet.log" 2>&1 || rc=$?
if [ "$rc" != "0" ]; then cat "$run_tmp/vet.log" >&2; echo "STOP #6: go vet failed at s2 rc=$rc" >&2; exit 1; fi

ORPHAN='^TestConcurrentReindexesOfOneRootLeaveNoOrphanRows$'
go test -tags fts5 ./pkg/memory -list "$ORPHAN" >"$run_tmp/list.log" 2>&1
listed=$(grep -c '^Test' "$run_tmp/list.log" || true)
test "$listed" = "1" || { echo "STOP #6: orphan test -list count != 1: $listed" >&2; exit 1; }

log_o="$run_tmp/orphan.log"
rc=0
go test -tags fts5 ./pkg/memory -count=1 -v -timeout=60s -run "$ORPHAN" >"$log_o" 2>&1 || rc=$?
o_pass=$(grep -cE '^--- PASS: ' "$log_o" || true)
o_fail=$(grep -cE '^--- FAIL: ' "$log_o" || true)
o_bf=$(grep -c 'build failed' "$log_o" || true)
if [ "$rc" != "0" ] || [ "$o_pass" != "1" ] || [ "$o_fail" != "0" ] || [ "$o_bf" != "0" ]; then
  cat "$log_o" >&2
  echo "STOP #6: orphan test failed at s2 rc=$rc pass=$o_pass fail=$o_fail" >&2
  exit 1
fi

LOCK_ONLY='^TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock$'
log_l="$run_tmp/lock.log"
rc=0
go test -tags fts5 ./pkg/memory -count=1 -v -timeout=60s -run "$LOCK_ONLY" >"$log_l" 2>&1 || rc=$?
l_fail=$(grep -cE '^--- FAIL: TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock \(' "$log_l" || true)
l_locked=$(grep -c 'database is locked' "$log_l" || true)
l_bf=$(grep -c 'build failed' "$log_l" || true)
if [ "$rc" != "1" ] || [ "$l_fail" != "1" ] || [ "$l_locked" -lt 1 ] || [ "$l_bf" != "0" ]; then
  cat "$log_l" >&2
  echo "STOP #6: lock test expected still red at s2, got rc=$rc fail=$l_fail locked=$l_locked" >&2
  exit 1
fi

echo "S2_VERIFY_OK vet_rc=0 orphan_pass=$o_pass orphan_fail=$o_fail lock_still_red=$l_fail"
```
预期：exit 0，末行精确为 `S2_VERIFY_OK vet_rc=0 orphan_pass=1 orphan_fail=0 lock_still_red=1`。不符触发 STOP #6。

### Step 3（组 `s3`）— E4：新增 `indexAlreadyCovers` 方法（只定义，暂不接入 `sync`）

应用下面 **1 个** `group=s3` 的 EDIT 块到 `pkg/memory/ftsindex.go`。锚点是 `sync` 的 doc 注释块第一行，替换内容是「预检完整代码 + 空行 + 原锚点」，
所以预检插在 `sync` 的 **doc 注释块之前**——不会把 `sync` 原有的 doc（含为什么必须在事务内读 bookkeeping 的论证）吞进新函数的注释里。

注意 `s3` 与 `s4` 的 `Find` 互不重叠：`s3` 只替换 `// sync brings the index for root in line with the files just read.` 这一行，
`s4` 的 `Find` 是 `sync` doc 最后两行加 `func` 签名与 `BeginTx` 行；顺序应用时各自 `strings.Count == 1`（已在干跑逐组验证）。

<!-- BEGIN EDIT id=s3-index-already-covers-method path=pkg/memory/ftsindex.go group=s3 -->
Find:
```go
// sync brings the index for root in line with the files just read.
```
Replace with:
```go
// indexAlreadyCovers reports whether the index already holds exactly these
// files, so sync has nothing to write and can skip the transaction that would
// take the database's write lock — which on SQLite is the whole database's,
// for everyone (the state DSN carries _txlock=immediate).
//
// This is a filter, not a decision, which is why it answers with a bool and not
// an error. Every answer that is not a clear yes — a read that fails, a row
// count that does not match, a file the index does not know, a stat that moved,
// a term revision that is no longer the one in force — sends sync down its
// existing path, which reads these same rows again inside the write transaction
// and is the only place a change is ever acted on. Nothing here may be the
// reason a change goes unindexed.
//
// The comparison must stay the exact negation of the one in sync's loop: a
// condition present there and missing here silently skips that class of
// change, and the symptom is a memory that was just written and cannot be
// found. In particular mtime goes through indexMtime (nanoseconds), never
// whole seconds from time.Time.Unix.
//
// Callers pass distinct paths from one tree walk, so len(stored) == len(files)
// together with every file.path known also rules out rows left by deleted files.
//
// The cost is that a sync with something to do reads the bookkeeping twice.
// The table is one row per file per root; the trade is worth it because the
// overwhelming majority of syncs have nothing to do at all.
func (s *searchIndex) indexAlreadyCovers(ctx context.Context, root string, files []indexedFile) bool {
	stored, err := storedFiles(ctx, s.db, dbx.DialectOf(s.db), root)
	if err != nil || len(stored) != len(files) {
		return false
	}
	// Read per call, never cached: it moves when this process loses its
	// segmentation dictionaries, and that move is exactly a case where every
	// row has to be rewritten.
	revision := termsRevisionInForce()
	for _, file := range files {
		prev, known := stored[file.path]
		if !known || prev.size != file.size || prev.mtime != indexMtime(file.modTime) || prev.revision != revision {
			return false
		}
	}
	return true
}

// sync brings the index for root in line with the files just read.
```
<!-- END EDIT -->

运行 `s3` Verify 块：`gofmt` 干净、`go vet` 通过、方法恰好定义 1 次且 `s.indexAlreadyCovers(` 调用次数为 **0**（尚未接线）、并发孤儿行测试 1 PASS。

```bash
# plan484: step3-s3-verify
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
test -f "$PKG_CONFIG_PATH/pdfium.pc" || { echo "STOP #2: pdfium.pc missing; run Bootstrap first" >&2; exit 1; }
run_tmp=$(mktemp -d /private/tmp/fb-484-run.XXXXXX)
trap 'rm -rf "$run_tmp"' 0
export GOTMPDIR="$run_tmp/gotmp"
export FOREBRAIN_HOME="$run_tmp/home"
mkdir -p "$GOTMPDIR" "$FOREBRAIN_HOME"
test -z "$(gofmt -l pkg/memory/ftsindex.go pkg/memory/ftsindex_test.go)" || { echo "STOP #7: gofmt -l not empty at s3" >&2; exit 1; }
rc=0
go vet -tags fts5 ./pkg/memory >"$run_tmp/vet.log" 2>&1 || rc=$?
if [ "$rc" != "0" ]; then cat "$run_tmp/vet.log" >&2; echo "STOP #7: go vet failed at s3 rc=$rc" >&2; exit 1; fi

defined=$(grep -cF 'func (s *searchIndex) indexAlreadyCovers(' pkg/memory/ftsindex.go || true)
wired=$(grep -cF 's.indexAlreadyCovers(' pkg/memory/ftsindex.go || true)
if [ "$defined" != "1" ] || [ "$wired" != "0" ]; then
  echo "STOP #7: at s3 method must exist once and have zero call sites, got defined=$defined wired=$wired" >&2
  exit 1
fi

ORPHAN='^TestConcurrentReindexesOfOneRootLeaveNoOrphanRows$'
log_o="$run_tmp/orphan.log"
rc=0
go test -tags fts5 ./pkg/memory -count=1 -v -timeout=60s -run "$ORPHAN" >"$log_o" 2>&1 || rc=$?
o_pass=$(grep -cE '^--- PASS: ' "$log_o" || true)
o_fail=$(grep -cE '^--- FAIL: ' "$log_o" || true)
if [ "$rc" != "0" ] || [ "$o_pass" != "1" ] || [ "$o_fail" != "0" ]; then
  cat "$log_o" >&2
  echo "STOP #7: orphan test failed at s3 rc=$rc pass=$o_pass fail=$o_fail" >&2
  exit 1
fi

echo "S3_VERIFY_OK vet_rc=0 defined=$defined wired_calls=$wired orphan_pass=$o_pass"
```
预期：exit 0，末行精确为 `S3_VERIFY_OK vet_rc=0 defined=1 wired_calls=0 orphan_pass=1`。不符触发 STOP #7。

### Step 4（组 `s4`）— E5：把只读预检接进 `sync` 开头（红转绿）

应用下面 **1 个** `group=s4` 的 EDIT 块到 `pkg/memory/ftsindex.go`。它在 `sync` doc 末尾补一段说明，并在函数体第一行
（`dbx.BeginTx` **之前**）插入 `if s.indexAlreadyCovers(ctx, root, files) { return nil }`。
事务内的 `storedFiles(ctx, tx, tx.Dialect(), root)` 保持在写事务里不动。

<!-- BEGIN EDIT id=s4-wire-precheck-into-sync path=pkg/memory/ftsindex.go group=s4 -->
Find:
```go
// would re-index a file over the first's rows without deleting them — rows no
// file record points at any more, returned by every later search.
func (s *searchIndex) sync(ctx context.Context, root string, files []indexedFile) error {
	tx, err := dbx.BeginTx(ctx, s.db, nil)
```
Replace with:
```go
// would re-index a file over the first's rows without deleting them — rows no
// file record points at any more, returned by every later search.
//
// A tree nothing has touched is answered without opening a transaction at all:
// the pre-check reads the same bookkeeping outside the write lock and, on a
// clear yes, sync returns before taking it. On anything else sync runs exactly
// as below, and re-reads the bookkeeping inside the transaction — the
// pre-check is a filter that saves the lock, never the authority on what to do.
func (s *searchIndex) sync(ctx context.Context, root string, files []indexedFile) error {
	if s.indexAlreadyCovers(ctx, root, files) {
		return nil
	}
	tx, err := dbx.BeginTx(ctx, s.db, nil)
```
<!-- END EDIT -->

运行 `s4` Verify 块：`-list` 计数 == 2，`-v -count=1` 下两个目标测试 `rc=0`、`pass=2`、`fail=0`、`skip=0`、`build failed=0`。
块内用 `awk` 从 `--- PASS: TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock (<dur>s)` 行提取整函数秒数 `lock_dur` 并检查非空，作为参考打印在 `lock_secs=` 字段里（**不对整测试函数墙钟设 `<2s` 门**：整函数还包含建库迁移、首次词典加载与解锁后真实写事务，共享机负载尖峰下会漂过 2s；锁窗口 `<2s` 的硬判据由测试体内包住持锁 `idx.sync` 的 `elapsed >= 2*time.Second` 断言在测试失败时把 `rc`/`fail` 变红来强制，与 D1 的 `lock_max_test_secs` 口径一致）。

```bash
# plan484: step4-s4-verify
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
test -f "$PKG_CONFIG_PATH/pdfium.pc" || { echo "STOP #2: pdfium.pc missing; run Bootstrap first" >&2; exit 1; }
run_tmp=$(mktemp -d /private/tmp/fb-484-run.XXXXXX)
trap 'rm -rf "$run_tmp"' 0
export GOTMPDIR="$run_tmp/gotmp"
export FOREBRAIN_HOME="$run_tmp/home"
mkdir -p "$GOTMPDIR" "$FOREBRAIN_HOME"
test -z "$(gofmt -l pkg/memory/ftsindex.go pkg/memory/ftsindex_test.go)" || { echo "STOP #8: gofmt -l not empty at s4" >&2; exit 1; }

SEL='^TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock$|^TestSyncReindexesWhenTheTermsRevisionFlips$'
list_log="$run_tmp/list.log"
rc=0
go test -tags fts5 ./pkg/memory -list "$SEL" >"$list_log" 2>&1 || rc=$?
listed=$(grep -c '^Test' "$list_log" || true)
if [ "$rc" != "0" ] || [ "$listed" != "2" ]; then
  cat "$list_log" >&2
  echo "STOP #8: -list count expected 2 at s4, got $listed rc=$rc" >&2
  exit 1
fi

log="$run_tmp/s4.log"
rc=0
go test -tags fts5 ./pkg/memory -count=1 -v -timeout=60s -run "$SEL" >"$log" 2>&1 || rc=$?
pass=$(grep -cE '^--- PASS: ' "$log" || true)
fail=$(grep -cE '^--- FAIL: ' "$log" || true)
skip=$(grep -cE '^--- SKIP: ' "$log" || true)
bf=$(grep -c 'build failed' "$log" || true)
lock_dur=$(awk -F'[()]' '/^--- PASS: TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock \(/ { sub(/s$/, "", $2); print $2 }' "$log")
grep -E '^--- (PASS|FAIL): ' "$log" || true

if [ "$rc" != "0" ] || [ "$pass" != "2" ] || [ "$fail" != "0" ] || [ "$skip" != "0" ] || [ "$bf" != "0" ]; then
  cat "$log" >&2
  echo "STOP #8: target tests not all green at s4 rc=$rc pass=$pass fail=$fail skip=$skip" >&2
  exit 1
fi
test -n "$lock_dur" || { echo "STOP #8: lock PASS duration line missing" >&2; exit 1; }

echo "S4_VERIFY_OK rc=$rc pass=$pass fail=$fail skip=$skip lock_secs=$lock_dur"
```
预期：exit 0，末行形如 `S4_VERIFY_OK rc=0 pass=2 fail=0 skip=0 lock_secs=<实测秒数>`。`lock_secs` 是含建库迁移的整测试函数参考时长（不设阈值）；若预检未短路写锁导致锁窗口超过 2s 或撞 `database is locked`，测试体内断言会让测试 `FAIL`（`rc != 0`/`fail != 0`），从而按 STOP #8 停下。

### Step 5 — 提交前全套门禁（运行 Done D1、D2 两个代码块）

**在 `git add` / `git commit` 之前**，按顺序完整运行下方 `## Done criteria` 里的 **D1（`# plan484: done-gates-memory`）** 和
**D2（`# plan484: done-gates-race-arch`）** 两个代码块。这两块完全自包含：不读 `BASE`、不依赖任何前一次调用留下的环境变量或 `/tmp` 文件、
不修改工作区任何受版本控制的文件（只跑 `gofmt -l`、`go vet`、`go test`、`scripts/test-db.sh check` 并用 `trap` 清理自己的 `/private/tmp` 临时目录），
所以**提交前（Step 5）与提交后（Done D1/D2）跑的是逐字相同的同一份脚本**。两处都必须 exit 0（提交后 D1/D2 还要再跑一遍，用来验证
最终提交进 git 的内容本身全绿、没有漏 stage 的文件或 hook 意外改动）。

两块覆盖的判据（全部在脚本内机械断言，不靠肉眼估）：

- D1：2 个 in-scope 文件 `gofmt -l` 为空；`go vet -tags fts5 ./pkg/memory` exit 0；全量 `go test -tags fts5 ./pkg/memory -count=1`
  `ok`、`rc=0`、`^--- FAIL:` 0、`build failed` 0；两个新测试 `-count=3 -v` 连跑 3 轮共 **6 个**顶层 PASS、0 FAIL、0 SKIP、`rc=0`（证明不抖；
  测试体每轮自断言持锁窗口 `idx.sync` 耗时 `< 2s`；输出附 `lock_max_test_secs` 整测试函数最大时长仅供参考，含两次建库迁移开销，在高负载共享机上会漂，不设阈值）。
- D2：3 个测试（两个新测试 + `TestConcurrentReindexesOfOneRootLeaveNoOrphanRows`）先 `-list` 确认计数 == 3，再 `-race -count=1 -v`
  跑出 `rc=0`、顶层 PASS == 3、FAIL == 0、SKIP == 0、`DATA RACE` == 0、`ok` == 1；全量 `./pkg/architecture` `ok` `rc=0`、0 FAIL
  （含 `TestFanOutOnlyShrinks` fan-out 预算守卫、`TestSQLiteStatementsUnchanged` 快照守卫、`TestImportsAreGroupedStdlibFirst`）；
  再单独 `-v` 跑这 3 个具名架构守卫确认各自 `--- PASS:`（合计 3 PASS、0 FAIL、0 SKIP）；最后 `bash scripts/test-db.sh check` 静态检查 `rc=0`。

预期 D1 末行 `DONE_GATES_MEMORY_OK ...`，D2 末行 `DONE_GATES_RACE_ARCH_OK ...`。任一失败触发 STOP #9（或架构守卫/快照失败 STOP #10、静态 db check 失败 STOP #3）。

### 提交前运行一次 Done D3（`done-live-db`，记录 MySQL/PG live 结果）

在 Step 5 全绿后、Step 6 提交前，运行下方 **D3（`# plan484: done-live-db`）** 代码块一次。它是只读环境探测 + 直接 URL 跑 2 个新测试：
端口不可达时打印 `NOT_RUN` 并正常 exit 0（**不阻塞计划落地**），可达时真实跑并严格校验每个测试的 PASS/SKIP 计数。
把输出的 `LIVE_DB_SUMMARY ...` 行和两行 `LIVE_DB_MYSQL=...`、`LIVE_DB_PG=...`（含 `NOT_RUN` 的 `reason=` 原文）**原样抄进你的最终报告**，
并按「Git workflow」的规则决定是否在 commit message 里加真实 server 状态行（默认不加永远合规）。该块执行前后 `git status --porcelain`
逐字不变（块内自校验），所以放在提交前或提交后跑都不会弄脏工作区。

### Step 6 — 提交（全计划仅 1 笔本地提交，只在 Step 0–5 与 D3 按判据通过后执行）

确认 Step 0–5 全部通过、D3 `done-live-db` 已跑出可记录的 `LIVE_DB_SUMMARY` 后再运行本块。默认 footer 是
`Executed-by: qoqo/Kimi-K3.2-Flash@max`；只有当你自己 UI footer 的 `Model@Effort` 与 `qoqo/Kimi-K3.2-Flash@max` 不同时，
才把 heredoc 中那一行 `Executed-by:` 的值替换成你 footer 的精确 `<provider>/<ModelName>@<effort>` 值（`scripts/check-commit-message.sh` 会校验格式），
永远不要写 `kmodel`。默认 commit body 不含任何 MySQL/PG 声明；只有当你已实测某引擎 `LIVE_DB_*=OK` 时才可按「Git workflow」规则加真实 server 行，
`NOT_RUN` 绝不写 `(ok)`。块内会先做提交前工作树检查（恰好 2 个 in-scope 修改文件、index 干净），再 `check-commit-message.sh`、
显式 `git add` 2 个文件、`git commit -s -F`（带 hooks 正常执行）并校验尾行与提交后干净状态。

```bash
# plan484: commit-one
set -eu
st=$(git status --porcelain)
st_lines=$(printf '%s\n' "$st" | grep -c . || true)
test "$st_lines" = "2" || { echo "STOP #11: expected exactly 2 modified in-scope files before commit" >&2; printf '%s\n' "$st" >&2; exit 1; }
test -z "$(git diff --cached --name-only)" || { echo "STOP #11: index already has staged files before commit" >&2; exit 1; }
want=$(printf '%s\n' pkg/memory/ftsindex.go pkg/memory/ftsindex_test.go | LC_ALL=C sort)
wt_changed=$(git diff --name-only HEAD | LC_ALL=C sort)
test "$wt_changed" = "$want" || { echo "STOP #11: pre-commit worktree diff vs HEAD is not exact 2 in-scope files" >&2; printf '%s\n' "$wt_changed" >&2; exit 1; }
msg=$(mktemp /private/tmp/fb-484-msg.XXXXXX)
trap 'rm -f "$msg"' 0
cat > "$msg" <<'EOF'
fix(memory): skip fts write lock when index is up to date

Why:
searchIndex.sync opened an immediate write transaction on every memory
search even when every file matched stored size, nanosecond mtime, and
terms revision, queueing read-only searches behind all state writers
for up to busy_timeout (5s).

What:
Add a read-only indexAlreadyCovers filter before dbx.BeginTx that mirrors
the sync skip predicate (size, indexMtime nanoseconds, termsRevisionInForce)
and row count; any mismatch or read error falls through to the unchanged
write transaction, which still re-reads storedFiles inside the tx.

Verification:
- go test -tags fts5 ./pkg/memory -count=1 (ok)
- go test -tags fts5 ./pkg/memory -race -count=1 -v -run '^TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock$|^TestSyncReindexesWhenTheTermsRevisionFlips$|^TestConcurrentReindexesOfOneRootLeaveNoOrphanRows$' (ok)
- go vet -tags fts5 ./pkg/memory (ok)
- go test -tags fts5 ./pkg/architecture -count=1 (ok)
- bash scripts/test-db.sh check (ok)

Executed-by: qoqo/Kimi-K3.2-Flash@max
EOF
scripts/check-commit-message.sh "$msg" || { echo "STOP #11: check-commit-message.sh failed" >&2; exit 1; }
git add pkg/memory/ftsindex.go pkg/memory/ftsindex_test.go
git commit -s -F "$msg" || { echo "STOP #11: git commit failed" >&2; exit 1; }
body=$(git log -1 --format=%B HEAD)
test "$(printf '%s\n' "$body" | grep -cE '^Signed-off-by: wubin1989 <328454505@qq.com>$' || true)" = "1" || { echo "STOP #11: Signed-off-by exact count != 1" >&2; exit 1; }
test "$(printf '%s\n' "$body" | grep -cF 'Signed-off-by:' || true)" = "1" || { echo "STOP #11: total Signed-off-by count != 1" >&2; exit 1; }
test "$(printf '%s\n' "$body" | grep -cE '^Executed-by:' || true)" = "1" || { echo "STOP #11: Executed-by count != 1" >&2; exit 1; }
test "$(printf '%s\n' "$body" | grep -cF 'kmodel' || true)" = "0" || { echo "STOP #11: commit contains internal model id" >&2; exit 1; }
test -z "$(git status --porcelain)" || { echo "STOP #11: git status not clean after commit" >&2; git status --porcelain; exit 1; }
git show --stat --oneline HEAD
echo "COMMIT_OK $(git rev-parse HEAD)"
```

预期：exit 0，`git show --stat --oneline HEAD` 只列出 `pkg/memory/ftsindex.go` 与 `pkg/memory/ftsindex_test.go` 两个文件，
末行 `COMMIT_OK <40位hex>`，且工作区 `git status --porcelain` 为空。失败触发 STOP #11（不要 `--no-verify`、不要拆成两笔提交）。

## Test plan

新增 2 个测试均在 `pkg/memory/ftsindex_test.go`（紧跟 `TestConcurrentReindexesOfOneRootLeaveNoOrphanRows` 之后），零新增 import、零 mock、零生产 hook：

| 测试 | 文件 | 钉住什么 | 红 → 绿与跨方言行为 |
|---|---|---|---|
| `TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock`（新） | `pkg/memory/ftsindex_test.go` | 别人持有写锁时，树未变的 `sync` 也必须立即返回 `nil`（不抢写锁）；锁释放后改过的文件仍必须被真实写入（DB `size` 与 `indexMtime` 纳秒 mtime 更新） | **BASE（及 `s2`/`s3`）红**：等满 busy_timeout 约 5s 后 `database is locked`；`s4` 后**绿**：毫秒级 PASS（`<2s`）。MySQL/PG 上 `t.Skip`（SQLite 专有 `_txlock` 锁模型，`--- SKIP:` 计 1） |
| `TestSyncReindexesWhenTheTermsRevisionFlips`（新） | `pkg/memory/ftsindex_test.go` | 文件 size/mtime 完全没变、只有在役 `termsRevisionInForce()` 翻转时，`sync` 必须把 DB 行的 `terms_revision` 重写成新 revision 且 FTS 行数与 `line_count` 一致；同时防有人把 `termsRevisionInForce()` 换成 `TermsRevision` 常量 | BASE 上就 **PASS**（1/0，非假红），`s4` 后仍 **PASS**；当预检里的 `termsRevisionInForce()` 被换成 `TermsRevision` 常量时该测试**变红**（mutation 实测）。三方言全部真实运行不 skip（MySQL/PG 上 `--- PASS:` 1、`--- SKIP:` 0） |
| `TestConcurrentReindexesOfOneRootLeaveNoOrphanRows`（既有，`:724-759`） | `pkg/memory/ftsindex_test.go` | 事务内那次 `storedFiles` 不能被预检替代，并发重索引不留孤儿 FTS 行 | 回归护栏：`s2`、`s3`、Step 5 全量、`-race` 全程 PASS |
| 既有全套 `pkg/memory` 与 3 测试 `-race` | `pkg/memory/` | 搜索召回、相关性下限、删除清理、跨方言一致性、并发无数据竞争 | 回归护栏：全量 `ok` rc=0，`-race` 3/3 PASS 且 0 `DATA RACE` |

新代码用到的 SQL 字符串完整清单（除此之外没有任何新 SQL）：

- 生产代码（`pkg/memory/ftsindex.go`）：**0 条新 SQL 字符串**。`indexAlreadyCovers` 调用 `storedFiles` 执行既有的
  `memIndexFilesSelectSQL`（SQLite/MySQL：`SELECT path, size, mtime_unix, terms_revision, first_rowid, line_count FROM fb_memory_index_files WHERE root = ?`；
  Postgres 同文但末尾为 `WHERE root = $1`）——这三条字符串在 `ftsindex.go:38-42` 原样未动，本来就在快照里。
- 测试代码（`pkg/memory/ftsindex_test.go`，全部经 `dbx.Rebind(dbx.DialectOf(db), ...)`）4 条只读 SELECT：
  1. `SELECT size, mtime_unix FROM fb_memory_index_files WHERE root = ? AND path = ?`
  2. `SELECT terms_revision FROM fb_memory_index_files WHERE root = ? AND path = ?`
  3. `SELECT COUNT(*) FROM fb_memory_fts WHERE root = ?`
  4. `SELECT line_count FROM fb_memory_index_files WHERE root = ? AND path = ?`

  **为什么 `TestSQLiteStatementsUnchanged` 仍然 PASS 且 `sqlite_sql_snapshot.json` 字节不变**：
  ① 快照扫描器 `architecture.SQLiteStatements`（`pkg/architecture/sqlite_sql.go:67-83`）**跳过所有 `_test.go` 文件**，
  且只收集直接传给 `Exec`/`Query`/`QueryRow`（含 `Context` 形式）的字符串字面量和 `dbx.SQL` 的 `SQLite:` 字段——测试里的语句本来也不进快照；
  ② 生产文件 `ftsindex.go` 没有新增任何字符串 SQL 字面量，`memIndexFilesSelectSQL` 的 `dbx.SQL` 块与 `$BASE` 逐字节相同（`done-scope` 用 `cmp -s` 机械断言）；
  ③ `done-scope` 用 `git show "$BASE:pkg/architecture/testdata/sqlite_sql_snapshot.json"` 与工作区文件 `cmp -s` 并检查 `$BASE..HEAD` 快照零 diff，
  `done-gates-race-arch` 跑全量 `pkg/architecture` 与具名 `TestSQLiteStatementsUnchanged` 双保险。

**明确不要做的事**（做了即触发 STOP #4 / STOP #9 / STOP #12）：

- 不要为了让测试能「测到预检内部」在生产代码里加计数器、hook、可注入时钟或给 `searchIndex` 加字段。锁测试已经从外部可观察行为
  （在写锁被持住期间是否返回 `nil`）钉住了预检命中，不需要内部探针。
- 不要 mock `queryer`、不要写假 SQLite driver、不要在测试里直接调用 `indexAlreadyCovers`（`done-scope` 断言测试文件里 `indexAlreadyCovers` 出现 0 次）。
- 不要删 `sync` 写事务里的 `storedFiles` 读取、不要把它挪到事务外规划 rowid，也不要把 `indexMtime` 改成 `.Unix()` 或把 `termsRevisionInForce()` 改成 `TermsRevision`。
- 不要运行 `scripts/sqlite-sql-snapshot`、`scripts/package-graph.sh`、`make ui` 或 `docker`，不要改 `graph.json` / `fanOutBudgets` / `plans/`。

## Done criteria

以下全部为 **ALL must hold**。`plans/README.md` 和本计划文件的状态由 advisor 更新，**绝不是**你的 Done 项，你也绝不能改它们。

**各块执行时点与唯一 `BASE=` 字面替换规则（只有 D4 `done-scope` 一个块需要看 `BASE`）**：

- D1（`done-gates-memory`）、D2（`done-gates-race-arch`）在 **Step 5 提交前**已经跑过一次并 exit 0；Step 6 提交完成后**再各跑一次**（post-commit 复核），都必须 exit 0 并打印各自 `*_OK` 末行。
- D3（`done-live-db`）按前面说明在 **Step 5 后、Step 6 前**运行过一次并 exit 0（提交后若想复核也可重跑，结果只取决于环境可达性，不弄脏工作区）。
  判据：块 exit 0，末行严格匹配 `LIVE_DB_SUMMARY mysql=X pg=Y` 且 `X`、`Y` 各自只能是 **`OK`** 或 **`NOT_RUN`**（出现 `FAIL` 或块非零退出 → STOP #10）。
  `NOT_RUN` 是环境不可达的正常诚实结果（本机未起 MySQL/PG 容器时就应是 `mysql=NOT_RUN pg=NOT_RUN`），**不算失败也不触发 STOP**，
  但报告给 owner 时必须写明是 environment `NOT_RUN`，**严禁**说成 MySQL/PG 已通过。无论结果如何，最终报告都要原文附上 `LIVE_DB_SUMMARY` 行和两条 `LIVE_DB_*` 状态行。
- **D4（`done-scope`）只在 Step 6 提交后运行**。全计划**只有 D4 这一个代码块含有以 `BASE=` 开头的字面默认行**
  （第 1 行是 `# plan484: done-scope`，第 2 行就是 `BASE=2be6d7c0db1226537f21f7fd8b8f8cfd22f92536`）；其它所有代码块要么不比较基线，要么用 `002ae1f2` 仅限 2 个 `ftsindex*` 文件，
  没有任何块依赖跨 shell 变量。这是刻意设计，让替换点**只有一处**。
  - Drift 块打印的 `START_BASE=<40hex>` 是你开工时的 `HEAD`。由于 484 前面排着 `478,479,480,481,482,483,490` 等串行计划，你真正的 `START_BASE` **通常不等于** `2be6d7c0...`。
  - 若你的 `START_BASE` **不等于** `2be6d7c0db1226537f21f7fd8b8f8cfd22f92536`：把 D4 第 2 行 `BASE=` 后面的 hex 换成你记下的 `START_BASE`（保留 `BASE=` 前缀），**其余行一个字符都不要改**。
  - 若恰好等于默认值：一字不改直接运行。
  - 预期 exit 0，最后一行精确为 `DONE_SCOPE_OK base=<你的START_BASE> commits=1`。
  - **再提醒一次 490 快照**：`done-scope` 的快照零 diff 与 `cmp` 都是相对 `$BASE`（你的 `START_BASE`）检查。490 在你的 `START_BASE` 里留下的快照是合法的基线；
    本计划一个字节都不能改它。相对 `002ae1f2` 的快照 diff 或固定条数检查都不在本计划里，也不该由你加上。

### Done D1 — 全量 `pkg/memory`、vet、gofmt 与 `-count=3` 稳定性（标记 `# plan484: done-gates-memory`）

```bash
# plan484: done-gates-memory
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
test -f "$PKG_CONFIG_PATH/pdfium.pc" || { echo "STOP #2: pdfium.pc missing; run Bootstrap first" >&2; exit 1; }
run_tmp=$(mktemp -d /private/tmp/fb-484-run.XXXXXX)
trap 'rm -rf "$run_tmp"' 0
export GOTMPDIR="$run_tmp/gotmp"
export FOREBRAIN_HOME="$run_tmp/home"
mkdir -p "$GOTMPDIR" "$FOREBRAIN_HOME"
fmt_out=$(gofmt -l pkg/memory/ftsindex.go pkg/memory/ftsindex_test.go)
test -z "$fmt_out" || { echo "STOP #9: gofmt -l not empty: $fmt_out" >&2; exit 1; }

rc=0
go vet -tags fts5 ./pkg/memory >"$run_tmp/vet.log" 2>&1 || rc=$?
if [ "$rc" != "0" ]; then cat "$run_tmp/vet.log" >&2; echo "STOP #9: go vet pkg/memory failed rc=$rc" >&2; exit 1; fi

t0=$(date +%s)
rc=0
go test -tags fts5 ./pkg/memory -count=1 -timeout=120s >"$run_tmp/full.log" 2>&1 || rc=$?
t1=$(date +%s)
ok_n=$(grep -cE '^ok[[:space:]]' "$run_tmp/full.log" || true)
f_n=$(grep -cE '^--- FAIL: ' "$run_tmp/full.log" || true)
bf_n=$(grep -c 'build failed' "$run_tmp/full.log" || true)
grep -E '^ok[[:space:]]' "$run_tmp/full.log" || true
if [ "$rc" != "0" ] || [ "$ok_n" != "1" ] || [ "$f_n" != "0" ] || [ "$bf_n" != "0" ]; then
  tail -80 "$run_tmp/full.log" >&2
  echo "STOP #9: full pkg/memory failed rc=$rc ok=$ok_n fail=$f_n bf=$bf_n" >&2
  exit 1
fi

SEL='^TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock$|^TestSyncReindexesWhenTheTermsRevisionFlips$'
rc=0
go test -tags fts5 ./pkg/memory -count=3 -v -timeout=90s -run "$SEL" >"$run_tmp/rep.log" 2>&1 || rc=$?
rep_pass=$(grep -cE '^--- PASS: (TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock|TestSyncReindexesWhenTheTermsRevisionFlips) \(' "$run_tmp/rep.log" || true)
rep_fail=$(grep -cE '^--- FAIL: ' "$run_tmp/rep.log" || true)
rep_skip=$(grep -cE '^--- SKIP: ' "$run_tmp/rep.log" || true)
rep_bf=$(grep -c 'build failed' "$run_tmp/rep.log" || true)
lock_max_test=$(awk -F'[()]' '/^--- PASS: TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock \(/ { sub(/s$/, "", $2); if ($2+0 > m) m = $2+0 } END { printf "%.2f", m+0 }' "$run_tmp/rep.log")
if [ "$rc" != "0" ] || [ "$rep_pass" != "6" ] || [ "$rep_fail" != "0" ] || [ "$rep_skip" != "0" ] || [ "$rep_bf" != "0" ]; then
  cat "$run_tmp/rep.log" >&2
  echo "STOP #9: -count=3 stability failed rc=$rc pass=$rep_pass fail=$rep_fail skip=$rep_skip" >&2
  exit 1
fi

echo "DONE_GATES_MEMORY_OK mem_wall=$((t1 - t0))s vet_ok=1 gofmt_clean=1 repeat_pass=$rep_pass lock_max_test_secs=$lock_max_test"
```
预期：exit 0，末行 `DONE_GATES_MEMORY_OK mem_wall=<秒>s vet_ok=1 gofmt_clean=1 repeat_pass=6 lock_max_test_secs=<实测秒数>`。`lock_max_test_secs` 只是整测试函数（含建库迁移）最大时长的参考打印、**不设 `<2s` 门**：锁窗口 `<2s` 由测试体内包住持锁期 `idx.sync` 的 `elapsed >= 2*time.Second` 断言在全部 6 轮逐轮强制检查（`s4` 的 `lock_secs` 同样只作整函数参考打印，不设阈值）。

### Done D2 — 3 测试 `-race`、全量 `pkg/architecture`、具名架构守卫与静态 db check（标记 `# plan484: done-gates-race-arch`）

```bash
# plan484: done-gates-race-arch
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
test -f "$PKG_CONFIG_PATH/pdfium.pc" || { echo "STOP #2: pdfium.pc missing; run Bootstrap first" >&2; exit 1; }
run_tmp=$(mktemp -d /private/tmp/fb-484-run.XXXXXX)
trap 'rm -rf "$run_tmp"' 0
export GOTMPDIR="$run_tmp/gotmp"
export FOREBRAIN_HOME="$run_tmp/home"
mkdir -p "$GOTMPDIR" "$FOREBRAIN_HOME"
RSEL='^TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock$|^TestSyncReindexesWhenTheTermsRevisionFlips$|^TestConcurrentReindexesOfOneRootLeaveNoOrphanRows$'
rc=0
go test -tags fts5 ./pkg/memory -list "$RSEL" >"$run_tmp/rlist.log" 2>&1 || rc=$?
rlisted=$(grep -c '^Test' "$run_tmp/rlist.log" || true)
if [ "$rc" != "0" ] || [ "$rlisted" != "3" ]; then
  cat "$run_tmp/rlist.log" >&2
  echo "STOP #9: -list for -race expected 3 tests, got $rlisted rc=$rc" >&2
  exit 1
fi

t0=$(date +%s)
rc=0
go test -tags fts5 ./pkg/memory -race -count=1 -v -timeout=150s -run "$RSEL" >"$run_tmp/race.log" 2>&1 || rc=$?
t1=$(date +%s)
r_pass=$(grep -cE '^--- PASS: ' "$run_tmp/race.log" || true)
r_fail=$(grep -cE '^--- FAIL: ' "$run_tmp/race.log" || true)
r_skip=$(grep -cE '^--- SKIP: ' "$run_tmp/race.log" || true)
r_race=$(grep -c 'DATA RACE' "$run_tmp/race.log" || true)
r_bf=$(grep -c 'build failed' "$run_tmp/race.log" || true)
r_ok=$(grep -cE '^ok[[:space:]]' "$run_tmp/race.log" || true)
if [ "$rc" != "0" ] || [ "$r_pass" != "3" ] || [ "$r_fail" != "0" ] || [ "$r_skip" != "0" ] \
  || [ "$r_race" != "0" ] || [ "$r_bf" != "0" ] || [ "$r_ok" != "1" ]; then
  tail -80 "$run_tmp/race.log" >&2
  echo "STOP #9: focused -race failed rc=$rc pass=$r_pass fail=$r_fail race=$r_race" >&2
  exit 1
fi

t2=$(date +%s)
rc=0
go test -tags fts5 ./pkg/architecture -count=1 -timeout=120s >"$run_tmp/arch.log" 2>&1 || rc=$?
t3=$(date +%s)
a_ok=$(grep -cE '^ok[[:space:]]' "$run_tmp/arch.log" || true)
a_fail=$(grep -cE '^--- FAIL: ' "$run_tmp/arch.log" || true)
a_bf=$(grep -c 'build failed' "$run_tmp/arch.log" || true)
grep -E '^ok[[:space:]]' "$run_tmp/arch.log" || true
if [ "$rc" != "0" ] || [ "$a_ok" != "1" ] || [ "$a_fail" != "0" ] || [ "$a_bf" != "0" ]; then
  tail -80 "$run_tmp/arch.log" >&2
  echo "STOP #10: full pkg/architecture failed rc=$rc ok=$a_ok fail=$a_fail bf=$a_bf" >&2
  exit 1
fi

ASEL='^TestFanOutOnlyShrinks$|^TestSQLiteStatementsUnchanged$|^TestImportsAreGroupedStdlibFirst$'
rc=0
go test -tags fts5 ./pkg/architecture -count=1 -v -timeout=60s -run "$ASEL" >"$run_tmp/aguard.log" 2>&1 || rc=$?
ag_pass=$(grep -cE '^--- PASS: ' "$run_tmp/aguard.log" || true)
ag_fail=$(grep -cE '^--- FAIL: ' "$run_tmp/aguard.log" || true)
ag_skip=$(grep -cE '^--- SKIP: ' "$run_tmp/aguard.log" || true)
if [ "$rc" != "0" ] || [ "$ag_pass" != "3" ] || [ "$ag_fail" != "0" ] || [ "$ag_skip" != "0" ]; then
  cat "$run_tmp/aguard.log" >&2
  echo "STOP #10: named architecture guards failed rc=$rc pass=$ag_pass fail=$ag_fail skip=$ag_skip" >&2
  exit 1
fi

rc=0
bash scripts/test-db.sh check >"$run_tmp/dbcheck.log" 2>&1 || rc=$?
cat "$run_tmp/dbcheck.log"
if [ "$rc" != "0" ]; then echo "STOP #3: scripts/test-db.sh check failed rc=$rc" >&2; exit 1; fi

echo "DONE_GATES_RACE_ARCH_OK race_pass=$r_pass race_fail=$r_fail data_race=$r_race race_wall=$((t1 - t0))s arch_ok=$a_ok arch_wall=$((t3 - t2))s arch_guards_pass=$ag_pass db_check_rc=0"
```
预期：exit 0，末行 `DONE_GATES_RACE_ARCH_OK race_pass=3 race_fail=0 data_race=0 race_wall=<秒>s arch_ok=1 arch_wall=<秒>s arch_guards_pass=3 db_check_rc=0`。

### Done D3 — MySQL/PG 可达 live 腿（标记 `# plan484: done-live-db`）

**为什么不用 `scripts/test-db.sh mysql` / `postgres` 跑这两个测试**：`scripts/test-db.sh:86` 给 `./pkg/memory` 配的正则是
`Search|Index|Consolidation`，且 `:78` 明写片段大小写敏感（Go `-run` regexp）。`TestSyncReindexesWhenTheTermsRevisionFlips` 里是
`Reindexes`（小写 `i`），不含大写 `Index`，也不含 `Search`/`Consolidation`；`TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock` 同样三个词都不含。
所以 test-db.sh 的 memory arm 根本不会选中这两个新测试；而改 `scripts/test-db.sh` 又超出 2 文件 scope。同时 `test-db.sh` 的容器管理会调 `docker`。
因此本块：① 只用 Python 标准库 `socket.create_connection(("127.0.0.1", port), timeout=1.5)` 分别探测 `13306`（MySQL）和 `15432`（PG），
**绝不调用 `docker` CLI、绝不调用 `test-db.sh up/all/down`、绝不访问外网**；② 端口可达时直接用 `scripts/test-db.sh:28-29` 的真实 server URL
（MySQL `mysql://root:fb@127.0.0.1:13306/fbt`，PG `postgres://postgres:fb@127.0.0.1:15432/postgres?sslmode=disable`）设置
`FOREBRAIN_TEST_DATABASE_URL` 跑定向 `-run`；③ 静态守卫 `bash scripts/test-db.sh check` 已在 Step 0 和 D2 里通过（它确认 `pkg/memory` 仍被 `engine_arms` 覆盖）。

**可达时的精确断言**（对 MySQL 与 PG 各自独立判定）：`-timeout=60s` 内 `go test` `rc=0`、
`TestSyncReindexesWhenTheTermsRevisionFlips` `--- PASS:` == 1 且 `--- SKIP:` == 0（跨方言测试**不许靠 skip 假绿**）、
`TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock` `--- SKIP:` == 1 且 `--- PASS:` == 0（锁测试按设计在非 SQLite 上 skip）、
`--- FAIL:` == 0、`build failed` == 0、`test timed out` == 0。全部满足才打印 `LIVE_DB_MYSQL=OK` / `LIVE_DB_PG=OK`；
可达但测试失败则打印 `LIVE_DB_<NAME>=FAIL ...`、**绝不打印 `=OK`**，把该引擎状态记为 `FAIL` 并让块最终 exit 1（两个引擎都会独立尝试完再汇总退出）。

```bash
# plan484: done-live-db
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
test -f "$PKG_CONFIG_PATH/pdfium.pc" || { echo "STOP #2: pdfium.pc missing; run Bootstrap first" >&2; exit 1; }
before_status=$(git status --porcelain)
run_tmp=$(mktemp -d /private/tmp/fb-484-live.XXXXXX)
trap 'rm -rf "$run_tmp"' 0
export GOTMPDIR="$run_tmp/gotmp"
export FOREBRAIN_HOME="$run_tmp/home"
mkdir -p "$GOTMPDIR" "$FOREBRAIN_HOME"

overall_rc=0
mysql_status="NOT_RUN"
pg_status="NOT_RUN"
engine_result="NOT_RUN"

run_engine() {
  name=$1
  port=$2
  url=$3
  log="$run_tmp/test-$name.log"
  probe_log="$run_tmp/probe-$name.log"
  prc=0
  python3 - "$port" >"$probe_log" 2>&1 <<'PY' || prc=$?
import socket
import sys

port = int(sys.argv[1])
try:
    sock = socket.create_connection(("127.0.0.1", port), timeout=1.5)
except OSError as exc:
    print("unreachable OSError: %r" % (exc,))
    sys.exit(1)
else:
    sock.close()
    print("reachable 127.0.0.1:%d" % port)
PY
  if [ "$prc" != "0" ]; then
    reason=$(tr '\n' ' ' < "$probe_log")
    echo "LIVE_DB_${name}=NOT_RUN reason=${reason}"
    engine_result="NOT_RUN"
    return 0
  fi
  echo "LIVE_DB_${name}_PROBE: $(cat "$probe_log")"
  lrc=0
  FOREBRAIN_TEST_DATABASE_URL="$url" go test -tags fts5 ./pkg/memory -v -count=1 -timeout=60s \
    -run '^TestSyncReindexesWhenTheTermsRevisionFlips$|^TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock$' \
    >"$log" 2>&1 || lrc=$?
  rev_pass=$(grep -cE '^--- PASS: TestSyncReindexesWhenTheTermsRevisionFlips \(' "$log" || true)
  rev_skip=$(grep -cE '^--- SKIP: TestSyncReindexesWhenTheTermsRevisionFlips ' "$log" || true)
  lock_pass=$(grep -cE '^--- PASS: TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock \(' "$log" || true)
  lock_skip=$(grep -cE '^--- SKIP: TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock ' "$log" || true)
  top_fail=$(grep -cE '^--- FAIL: ' "$log" || true)
  bf=$(grep -c 'build failed' "$log" || true)
  timeout_panic=$(grep -c 'test timed out' "$log" || true)
  grep -E '^--- (PASS|FAIL|SKIP): ' "$log" || true
  if [ "$lrc" = "0" ] && [ "$rev_pass" = "1" ] && [ "$rev_skip" = "0" ] \
    && [ "$lock_pass" = "0" ] && [ "$lock_skip" = "1" ] \
    && [ "$top_fail" = "0" ] && [ "$bf" = "0" ] && [ "$timeout_panic" = "0" ]; then
    echo "LIVE_DB_${name}=OK rev_pass=$rev_pass rev_skip=$rev_skip lock_pass=$lock_pass lock_skip=$lock_skip"
    engine_result="OK"
    return 0
  fi
  tail -40 "$log" >&2 || true
  echo "LIVE_DB_${name}=FAIL rc=$lrc rev_pass=$rev_pass rev_skip=$rev_skip lock_pass=$lock_pass lock_skip=$lock_skip top_fail=$top_fail bf=$bf" >&2
  engine_result="FAIL"
  return 1
}

if run_engine MYSQL 13306 'mysql://root:fb@127.0.0.1:13306/fbt'; then
  mysql_status="$engine_result"
else
  mysql_status="FAIL"
  overall_rc=1
fi

if run_engine PG 15432 'postgres://postgres:fb@127.0.0.1:15432/postgres?sslmode=disable'; then
  pg_status="$engine_result"
else
  pg_status="FAIL"
  overall_rc=1
fi

echo "LIVE_DB_SUMMARY mysql=$mysql_status pg=$pg_status"
after_status=$(git status --porcelain)
if [ "$after_status" != "$before_status" ]; then
  echo "STOP #11: live-db block changed worktree status" >&2
  exit 1
fi
exit "$overall_rc"
```
预期：exit 0，末行 `LIVE_DB_SUMMARY mysql=<OK|NOT_RUN> pg=<OK|NOT_RUN>`。本机无容器时两个端口 ConnectionRefused，输出两条带 `ConnectionRefusedError` 的 `NOT_RUN` 行和 `LIVE_DB_SUMMARY mysql=NOT_RUN pg=NOT_RUN`，`rc=0`。

### Done D4 — 提交区间、快照零 diff、SQL 字面量零改动、静态锚点与提交尾行门禁（标记 `# plan484: done-scope`）

运行前只做那一件事（仅当 `START_BASE` 与默认字面 `2be6d7c0db1226537f21f7fd8b8f8cfd22f92536` 不同时，改第 2 行 `BASE=` 后的 hex）。（大小写检查用显式字符集 `[!0123456789abcdef]` 而不是区间 `[0-9a-f]`，避免 UTF-8 locale 排序规则把大写 `A`–`F` 算进 `a-f` 区间——已在干跑负例中验证大写/非 hex 都在第一关干净拒绝。）
本块自包含：检查 `BASE` 是 40 位小写 hex 且是 `HEAD` 祖先、`BASE..HEAD` 恰好 1 笔提交、`git diff --name-only "$BASE" HEAD` 排序后恰好是
2 个 in-scope 文件、`git status --porcelain`（含未跟踪文件）完全为空、快照/`graph.json`/`backend.go`/`tokenize.go`/`plans/` 对 `$BASE` 零 diff、
快照与 `$BASE` 快照字节 `cmp` 相等、`memIndexFilesSelectSQL` 三方言 SQL 块与 `$BASE` 逐字节相等、生产 diff 无新增 SQL 关键字行与 import 改动、
预检函数体与 `sync` 顺序静态锚点全部精确命中、提交尾行（`check-commit-message.sh` + 精确 `Signed-off-by` + `Executed-by` + 无内部模型 id）全部合规。

```bash
# plan484: done-scope
BASE=2be6d7c0db1226537f21f7fd8b8f8cfd22f92536
set -eu
case "$BASE" in ""|*[!0123456789abcdef]*) echo "STOP #11: BASE must be lowercase 40 hex" >&2; exit 1 ;; esac
test "${#BASE}" = "40" || { echo "STOP #11: BASE length != 40" >&2; exit 1; }
git merge-base --is-ancestor "$BASE" HEAD || { echo "STOP #11: BASE is not an ancestor of HEAD" >&2; exit 1; }
test -z "$(git status --porcelain)" || { echo "STOP #11: worktree dirty (tracked or untracked)" >&2; git status --porcelain; exit 1; }
commits=$(git rev-list --count "$BASE..HEAD")
test "$commits" = "1" || { echo "STOP #11: git rev-list --count BASE..HEAD expected 1, got $commits" >&2; exit 1; }

want=$(printf '%s\n' pkg/memory/ftsindex.go pkg/memory/ftsindex_test.go | LC_ALL=C sort)
changed=$(git diff --name-only "$BASE" HEAD | LC_ALL=C sort)
test "$changed" = "$want" || { echo "STOP #11: committed diff files != exact 2 in-scope files:" >&2; printf '%s\n' "$changed" >&2; exit 1; }

for c in $(git rev-list "$BASE..HEAD"); do
  m=$(mktemp /private/tmp/fb-484-vmsg.XXXXXX)
  git log -1 --format=%B "$c" > "$m"
  scripts/check-commit-message.sh "$m" || { rm -f "$m"; echo "STOP #11: check-commit-message.sh failed for $c" >&2; exit 1; }
  rm -f "$m"
  b=$(git log -1 --format=%B "$c")
  test "$(printf '%s\n' "$b" | grep -cE '^Signed-off-by: wubin1989 <328454505@qq.com>$' || true)" = "1" || { echo "STOP #11: commit $c Signed-off-by exact count != 1" >&2; exit 1; }
  test "$(printf '%s\n' "$b" | grep -cF 'Signed-off-by:' || true)" = "1" || { echo "STOP #11: total Signed-off-by != 1" >&2; exit 1; }
  test "$(printf '%s\n' "$b" | grep -cE '^Executed-by:' || true)" = "1" || { echo "STOP #11: commit $c Executed-by count != 1" >&2; exit 1; }
  test "$(printf '%s\n' "$b" | grep -cF 'kmodel' || true)" = "0" || { echo "STOP #11: commit $c contains internal model id kmodel" >&2; exit 1; }
done

protected_diff=$(git diff "$BASE" HEAD -- pkg/architecture/testdata/sqlite_sql_snapshot.json pkg/architecture/testdata/graph.json pkg/memory/backend.go pkg/memory/tokenize.go plans)
test -z "$protected_diff" || { echo "STOP #10: snapshot/graph/backend/tokenize/plans changed vs BASE" >&2; exit 1; }

run_tmp=$(mktemp -d /private/tmp/fb-484-scope.XXXXXX)
trap 'rm -rf "$run_tmp"' 0
git show "$BASE:pkg/architecture/testdata/sqlite_sql_snapshot.json" > "$run_tmp/snap.base"
cp pkg/architecture/testdata/sqlite_sql_snapshot.json "$run_tmp/snap.head"
cmp -s "$run_tmp/snap.base" "$run_tmp/snap.head" || { echo "STOP #10: snapshot not byte-identical to BASE snapshot" >&2; exit 1; }

git show "$BASE:pkg/memory/ftsindex.go" | awk '/memIndexFilesSelectSQL = dbx[.]SQL/{p=1} p{print} p && /^[[:space:]]*}$/{exit}' > "$run_tmp/sql.arm.base"
awk '/memIndexFilesSelectSQL = dbx[.]SQL/{p=1} p{print} p && /^[[:space:]]*}$/{exit}' pkg/memory/ftsindex.go > "$run_tmp/sql.arm.head"
test -s "$run_tmp/sql.arm.base" || { echo "STOP #10: memIndexFilesSelectSQL base block empty" >&2; exit 1; }
cmp -s "$run_tmp/sql.arm.base" "$run_tmp/sql.arm.head" || { echo "STOP #10: memIndexFilesSelectSQL SQL literals/arms changed" >&2; exit 1; }
if git diff "$BASE" HEAD -- pkg/memory/ftsindex.go | grep -E '^\+.*(SELECT |INSERT |UPDATE |DELETE )'; then
  echo "STOP #10: new SQL keyword line added to production ftsindex.go" >&2; exit 1
fi
if git diff "$BASE" HEAD -- pkg/memory/ftsindex.go pkg/memory/ftsindex_test.go | grep -E '^[+-][[:space:]]*"'; then
  echo "STOP #11: import lines changed in ftsindex files" >&2; exit 1
fi

F=pkg/memory/ftsindex.go
T=pkg/memory/ftsindex_test.go
test "$(grep -cF 'type queryer interface {' "$F" || true)" = "1" || { echo "STOP #11: queryer interface count != 1" >&2; exit 1; }
test "$(grep -cF 'QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)' "$F" || true)" = "1" || { echo "STOP #11: queryer method signature != 1" >&2; exit 1; }
test "$(grep -cF 'func storedFiles(ctx context.Context, q queryer, dialect dbx.Dialect, root string) (map[string]storedFileState, error) {' "$F" || true)" = "1" || { echo "STOP #11: 4-arg storedFiles signature != 1" >&2; exit 1; }
test "$(grep -cF 'q.QueryContext(ctx, memIndexFilesSelectSQL.For(dialect), root)' "$F" || true)" = "1" || { echo "STOP #11: .For(dialect) in storedFiles != 1" >&2; exit 1; }
test "$(grep -cF 'stored, err := storedFiles(ctx, tx, tx.Dialect(), root)' "$F" || true)" = "1" || { echo "STOP #11: tx storedFiles call != 1" >&2; exit 1; }
test "$(grep -cF 'stored, err := storedFiles(ctx, s.db, dbx.DialectOf(s.db), root)' "$F" || true)" = "1" || { echo "STOP #11: s.db storedFiles call != 1" >&2; exit 1; }
test "$(grep -cF 'storedFiles(ctx, tx, root)' "$F" || true)" = "0" || { echo "STOP #11: old 3-arg storedFiles call still present" >&2; exit 1; }
test "$(grep -cF 'func (s *searchIndex) indexAlreadyCovers(ctx context.Context, root string, files []indexedFile) bool {' "$F" || true)" = "1" || { echo "STOP #11: indexAlreadyCovers signature != 1" >&2; exit 1; }
test "$(grep -cF 'indexAlreadyCovers(' "$F" || true)" = "2" || { echo "STOP #11: indexAlreadyCovers( def+call != 2" >&2; exit 1; }
test "$(grep -cF 's.indexAlreadyCovers(' "$F" || true)" = "1" || { echo "STOP #11: s.indexAlreadyCovers( call != 1" >&2; exit 1; }
test "$(grep -cF 'TermsRevision' "$F" || true)" = "0" || { echo "STOP #11: production uses TermsRevision constant" >&2; exit 1; }
test "$(grep -cF 'prev.mtime == indexMtime(file.modTime)' "$F" || true)" = "1" || { echo "STOP #11: sync loop skip predicate changed" >&2; exit 1; }

sed -n '/^func (s \*searchIndex) indexAlreadyCovers(/,/^}/p' "$F" > "$run_tmp/precheck.body"
test -s "$run_tmp/precheck.body" || { echo "STOP #11: precheck body extraction empty" >&2; exit 1; }
test "$(grep -cF 'prev.size != file.size' "$run_tmp/precheck.body" || true)" = "1" || { echo "STOP #11: precheck size predicate != 1" >&2; exit 1; }
test "$(grep -cF 'prev.mtime != indexMtime(file.modTime)' "$run_tmp/precheck.body" || true)" = "1" || { echo "STOP #11: precheck indexMtime predicate != 1" >&2; exit 1; }
test "$(grep -cF 'prev.revision != revision' "$run_tmp/precheck.body" || true)" = "1" || { echo "STOP #11: precheck revision predicate != 1" >&2; exit 1; }
test "$(grep -cF 'revision := termsRevisionInForce()' "$run_tmp/precheck.body" || true)" = "1" || { echo "STOP #11: precheck termsRevisionInForce != 1" >&2; exit 1; }
test "$(grep -cF 'TermsRevision' "$run_tmp/precheck.body" || true)" = "0" || { echo "STOP #11: precheck body contains TermsRevision constant" >&2; exit 1; }

sed -n '/^func (s \*searchIndex) sync(/,/^}/p' "$F" > "$run_tmp/sync.body"
awk '
index($0, "s.indexAlreadyCovers(ctx, root, files)") > 0 && pre == 0 { pre = NR }
index($0, "tx, err := dbx.BeginTx(ctx, s.db, nil)") > 0 && beg == 0 { beg = NR }
index($0, "stored, err := storedFiles(ctx, tx, tx.Dialect(), root)") > 0 && sf == 0 { sf = NR }
END { exit !(pre > 0 && beg > pre && sf > beg) }
' "$run_tmp/sync.body" || { echo "STOP #11: in sync order must be precheck < BeginTx < in-tx storedFiles" >&2; exit 1; }

test "$(grep -cF 'func TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock(t *testing.T) {' "$T" || true)" = "1" || { echo "STOP #11: lock test func count != 1" >&2; exit 1; }
test "$(grep -cF 'func TestSyncReindexesWhenTheTermsRevisionFlips(t *testing.T) {' "$T" || true)" = "1" || { echo "STOP #11: revision test func count != 1" >&2; exit 1; }
test "$(grep -cF 'indexAlreadyCovers' "$T" || true)" = "0" || { echo "STOP #11: tests must not reference indexAlreadyCovers" >&2; exit 1; }
test "$(grep -cF 'indexMtime(' "$T" || true)" = "1" || { echo "STOP #11: test indexMtime ns anchor != 1" >&2; exit 1; }
sed -n '/^func TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock(/,/^}/p' "$T" > "$run_tmp/locktest.body"
test "$(grep -cF 'dbx.DialectOf(db) != dbx.SQLite' "$run_tmp/locktest.body" || true)" = "1" || { echo "STOP #11: lock test SQLite dialect gate != 1" >&2; exit 1; }

echo "DONE_SCOPE_OK base=$BASE commits=$commits"
```
预期：exit 0，最后一行精确为 `DONE_SCOPE_OK base=<你的START_BASE> commits=1`。任何失败触发对应的 STOP #10 或 STOP #11（失败信息里已写明触发的 STOP 编号）。

逐项勾选清单（ALL must hold，供 reviewer 冷核对；全部由上面各块机械断言）：

- [ ] 顶部 Drift 输出 `START_BASE=<40hex>` 与 `DRIFT_OK`（exit 0），只对 2 个 `ftsindex*` 文件核对 `002ae1f2` 零 diff，未拿 `002ae1f2` 或固定条数误杀 490 的快照。
- [ ] Bootstrap 运行 exit 0 输出 `BOOTSTRAP_OK`，`third_party/silk` 未被动，重跑幂等，`git status --porcelain` 为空。
- [ ] Step 0 在任何 `EDIT` 前全绿并输出 `STEP0_BASELINE_OK`（全量 `pkg/memory` `ok`、全量 `pkg/architecture` `ok`、`go vet` rc=0、静态 `bash scripts/test-db.sh check` rc=0）。
- [ ] `s1`（只加 2 个测试到 `ftsindex_test.go`，生产零改动，测试不引用 `indexAlreadyCovers`）红态块 exit 0 并打印
      `S1_RED_CONFIRMED rc=1 pass=1 fail=1 lock_red=1 rev_pass=1 bf=0 ...`（锁测试等满 5s busy_timeout 后以 `database is locked` 失败，revision 测试在 BASE 就 PASS）。
- [ ] `s2`（`queryer` + 4 参 `storedFiles` + `tx.Dialect()` 调用点）后 `S2_VERIFY_OK vet_rc=0 orphan_pass=1 orphan_fail=0 lock_still_red=1`。
- [ ] `s3`（只加 `indexAlreadyCovers` 方法，未接入 `sync`）后 `S3_VERIFY_OK vet_rc=0 defined=1 wired_calls=0 orphan_pass=1`。
- [ ] `s4`（`sync` 第一行预检早退）后 `S4_VERIFY_OK rc=0 pass=2 fail=0 skip=0 lock_secs=<实测秒数>`（`lock_secs` 为整函数参考时长不设阈值；锁窗口 `<2s` 由测试体内 `elapsed` 断言强制）。
- [ ] Step 5 提交前 D1/D2 两块均 exit 0（`DONE_GATES_MEMORY_OK` 含 `repeat_pass=6`；`DONE_GATES_RACE_ARCH_OK` 含 `race_pass=3 race_fail=0 data_race=0 arch_ok=1 arch_guards_pass=3 db_check_rc=0`）。
- [ ] 提交前 D3 `done-live-db` exit 0，末行 `LIVE_DB_SUMMARY mysql=<OK或NOT_RUN> pg=<OK或NOT_RUN>`；最终报告原样附上 `LIVE_DB_SUMMARY` 与 `LIVE_DB_MYSQL`/`LIVE_DB_PG` 状态行，
      `NOT_RUN` 如实报告为环境未运行、没有在任何地方（含 commit message）把 `NOT_RUN` 写成 `(ok)`/PASS。
- [ ] Step 6 只产生 **1 笔**本地提交，输出 `COMMIT_OK <40hex>`；`Signed-off-by: wubin1989 <328454505@qq.com>` 恰 1 行、总 `Signed-off-by:` 恰 1 行、`Executed-by:` 恰 1 行（取 UI footer 展示名）、内部模型 id 计数 0。
- [ ] 提交后重跑 D1、D2 均 exit 0；D4 `done-scope` 的 `BASE=` 已按规则核对/替换为开工 `START_BASE`，输出 `DONE_SCOPE_OK base=<START_BASE> commits=1`。
- [ ] `pkg/architecture/testdata/sqlite_sql_snapshot.json` 与 `graph.json`、`pkg/memory/backend.go`、`pkg/memory/tokenize.go`、`plans/`（含 `plans/README.md`）相对 `$BASE` 零 diff；
      从未运行快照生成器或 `scripts/package-graph.sh`；最终 `git status --porcelain` 完全为空。

## STOP conditions

出现以下任一情况，**立即停止并报告**（写明触发的 `STOP #k` 编号、执行到哪一组/哪一块、相关命令的完整尾部输出与 `git status` / `git log` 状态），
不要自行发挥、不要放宽判据、不要修改测试或本计划的期望来凑过：

1. **顶部 Drift 不通过或开工前树不干净 / 预检已存在**：`pkg/memory/ftsindex.go` 或 `ftsindex_test.go` 相对 `002ae1f22d7a488e944b4d78c701adefac55974b`
   的 `git diff` 非空（前序串行计划改了它们）、`git status --porcelain` 非空、任一 pre-fix 内容锚计数不等于预期（含 `indexMtime` 返回 `UnixNano()` 的锚），
   或 `indexAlreadyCovers` / `queryer` / 4 参 `func storedFiles(ctx context.Context, q ` / 两个新测试函数已经在 `pkg/memory` 中出现（别人已做过这件事）。
   不要改用 `10a49b81` 或对快照相对 `002ae1f2` 零 diff 硬闯——快照相对 `002ae1f2` 有 diff 是 490 正常落地，**不是** Drift 失败。
2. **Bootstrap 失败、自举后工作区变脏或工具链缺失**：`third_party/silk` 缺失或是 symlink、`third_party/libtokenizers`/`pdfium` 不是真实目录、
   `pdfium.pc` 不存在、`pkg/gateway/dist` 拷贝失败，或 Bootstrap 后 `git status --porcelain` 非空；以及任何 Go 块开头检查 `pdfium.pc` 缺失。
   禁止把 `libtokenizers`/`pdfium` 做成顶层 symlink，禁止改动 `third_party/silk`，禁止联网下载依赖。
3. **Step 0 基线不绿或静态 `test-db.sh check` 失败**：改动前全量 `./pkg/memory` 非 `ok`/`rc != 0`/有 `--- FAIL:` 或 `build failed`，
   全量 `./pkg/architecture` 非 `ok`/`rc != 0`，`go vet -tags fts5 ./pkg/memory` 非 0；或 Step 0 / Done D2 里 `bash scripts/test-db.sh check` 非 0
   （注意只允许 `check` 子命令——纯静态；`up`/`all`/`down` 一律禁止）。基线本身已坏时不能继续做红绿归因，停下附原始日志。
4. **EDIT `Find` 不唯一或文件改动越界**：任一 `BEGIN EDIT` 块的 `Find` 在目标文件中匹配次数不是恰好 1 次（`strings.Count != 1`），
   或发现必须改动 2 个 in-scope 文件之外的文件才能让编译/测试通过；或 `s1` 应用后 `git status --porcelain` 不是**恰好 1 行**且就是
   `pkg/memory/ftsindex_test.go`（例如生产 `ftsindex.go` 被提前改了）。禁止模糊匹配、禁止按行号跳行替换。`s2` 三块未全部应用完时的临时编译错不算失败（STOP #6 只管三块全应用后的 Verify）。
5. **Step 1（`s1`）BASE 红态组合不符**：`-list` 计数不是 2；或内层 `go test` `rc != 1`、顶层 `pass != 1` / `fail != 1` / `skip != 0` / `bf != 0`、
   出现 `test timed out`；或失败测试不是 `TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock`、输出缺 `database is locked`；
   或 `TestSyncReindexesWhenTheTermsRevisionFlips` 在 BASE 上没 PASS；或锁测试在 BASE 竟然直接 PASS（未等锁就成功）。
   特别是最后一种说明 `_txlock=immediate` 或 busy_timeout 前提已变，STOP 汇报实测锁行为，不要硬写代码凑绿。
6. **Step 2（`s2`）中间态校验失败**：`s2` 三块全部应用后 `gofmt -l` 非空、`go vet` 非 0、`TestConcurrentReindexesOfOneRootLeaveNoOrphanRows`
   未 `rc=0` 且 1 PASS 0 FAIL，或锁测试在 `s2` 阶段意外变绿（E2a–E2c 纯签名放宽不该改变等锁行为）。此步锁测试仍红是**预期**，不要此时去改生产逻辑让它变绿。
7. **Step 3（`s3`）未接线阶段校验失败**：`gofmt`/`go vet` 不净，`indexAlreadyCovers` 定义数 != 1，或 `s.indexAlreadyCovers(` 调用数此时已不为 0
   （提前接线了，违背红→绿分组顺序），或 `TestConcurrentReindexesOfOneRootLeaveNoOrphanRows` 失败。
8. **Step 4（`s4`）接线后绿态失败**：`gofmt` 非空、`-list` 计数 != 2、两目标测试未 `rc=0` 且 `pass=2 fail=0 skip=0 bf=0`（含锁 PASS 时长行缺失 `lock_dur` 为空）。`lock_secs` 是含建库迁移的整函数参考时长、不作阈值判据；若预检未短路写锁（例如 `indexMtime` 被写成 `.Unix()` 导致预检恒 false，或持锁窗口超 2s），测试体内会以 `database is locked` 或 `took ... while lock was held`/`elapsed` 断言失败使 `rc != 0`/`fail != 0`。
9. **全量 `pkg/memory`、`-count=3` 稳定性、`-race` 或 gofmt/vet 门禁失败**：全量 `./pkg/memory` 非 `ok`/`rc != 0`（尤其任何既有搜索召回、删除清理、
   `terms_revision` 重建测试或 `TestConcurrentReindexesOfOneRootLeaveNoOrphanRows` 变红——那意味着预检漏索引或替代了事务内读取）、
   `-count=3` 非 `rc=0` 或不是 6 PASS/0 FAIL/0 SKIP、`-race` 非 0/不是 3 PASS/`DATA RACE` 非 0、`go vet` 非 0、`gofmt` 非空。
   停下附完整日志/race 报告，严禁随手加锁、改测试期望或 `git stash` 掩盖。
10. **SQL 快照、SQL 字面量、包图或架构守卫被破坏，或可达 live DB 上测试真实失败**：全量 `pkg/architecture` 非 `ok` 或具名守卫
    `TestFanOutOnlyShrinks` / `TestSQLiteStatementsUnchanged` / `TestImportsAreGroupedStdlibFirst` 未 3 PASS；
    `sqlite_sql_snapshot.json`（相对 `$BASE`）、`graph.json`、`backend.go`、`tokenize.go` 出现 diff；`memIndexFilesSelectSQL` 三方言块与 `$BASE` 不逐字节相等；
    生产 `ftsindex.go` diff 出现新增 `SELECT `/`INSERT `/`UPDATE `/`DELETE ` 行；或有人运行了快照生成器/`package-graph.sh`。
    另外 D3 `done-live-db` 在端口可达时测试失败（`LIVE_DB_MYSQL=FAIL` 或 `LIVE_DB_PG=FAIL`、summary 含 `FAIL` 或块 exit 非 0）也触发本条。
    **`NOT_RUN` 不触发本条**：本机未起 MySQL/PG 时 `LIVE_DB_SUMMARY mysql=NOT_RUN pg=NOT_RUN` 配合 exit 0 是完全合规的。
11. **提交内容、trailer、`BASE` 或 `done-scope` 范围门禁失败**：工作区在 `commit-one` 前不是恰好 2 个 in-scope 修改文件或 index 已有预 stage 文件；
    `scripts/check-commit-message.sh` 非 0；`Signed-off-by: wubin1989 <328454505@qq.com>` 不是恰 1 行、总 `Signed-off-by:` 不是恰 1 行、`Executed-by:` 不是恰 1 行或含内部模型 id `kmodel`；
    任何原因导致提交后工作区 `git status --porcelain` 非空（含未跟踪文件）；`done-scope` 中 `BASE` 不是 40 位小写 hex、不是 `HEAD` 祖先、
    `git rev-list --count "$BASE..HEAD"` != 1、已提交改动文件列表 != 精确 2 个 in-scope 文件、import 行被改动、静态锚点计数或预检/事务内顺序断言失败；
    或任何块（如 `done-live-db`）执行前后工作区状态发生变化。禁止 `--no-verify`、禁止 push/merge；正常执行只做一笔干净提交，不要先提交红态再反复 amend。
12. **试图做契约外的设计改动或绕过门禁手段**：想让 `indexAlreadyCovers` 返回 `(bool, error)` 并把预检错误直接返回给 `sync` 调用方（会让一次只读抖动打断搜索）；
    想给 `searchIndex` 加缓存字段/计数器/hook、缓存 `termsRevisionInForce()` 常量跨调用复用、把 mtime 改成秒比较；
    想删掉或外挪事务内 `storedFiles`；想在 MySQL/PG 上不加 `t.Skip` 跑 `BEGIN IMMEDIATE` 或在测试里直接调 `indexAlreadyCovers`；
    想跑 `scripts/sqlite-sql-snapshot` / `scripts/package-graph.sh` / `make ui` / `test-db.sh up|all|down` / 用 `docker` CLI 探活；
    想 `go clean -cache` / `git stash` / `git reset` / 联网拉依赖 / 改 `fanOutBudgets` / 改 `plans/README.md` 或本计划文件。以上全部超出契约，一律停下报告。

## Maintenance notes

- **以后谁动 `sync` 循环的跳过条件，必须同步动 `indexAlreadyCovers` 里的否定条件**：两处判据是「跳过条件 ↔ 德摩根否定」的关系
  （size、`indexMtime` 纳秒、`termsRevisionInForce()` 以及删除检测用的行数/键集前提）。代码注释已写明这条约束；
  `TestSyncReindexesWhenTheTermsRevisionFlips` 钉 revision 项，`TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock` 后半段 DB size/mtime 断言
  钉「改过的文件不能被短路」，但若未来给跳过条件加**新维度**（例如文件权限或新统计列），记得同时给预检加否定项并补对应行为测试。
- **`len(stored) != len(files)` 排除已删除文件的前提**是传入 `files` 的路径互不相同（生产唯一调用方 `Backend.indexSignals` 的 `files` 来自 `filepath.WalkDir` 单次遍历，
  `backend.go:555–607`，标准库 `WalkDir` 不跟随符号链接且每个目录项只回调一次，`backend.go:568–573` 显式跳过 symlink、`b.Root` 目录在 append 前 return，每个路径恰好回调一次；当前全部测试调用方传的也是单文件或互异路径/遍历结果）。
  **不要误以为重复 path 总会让 `len(files)` 偏大而安全**：若 `stored = {a.md, b.md}` 而传入 `files = [A, A]`（`A` 为 `a.md`），`len(stored) == len(files) == 2` 且每个 `file.path` 都 `known`，
  预检会返回 `true` 直接早退，把陈旧行 `b.md` 漏删（而写路径里的 `present` map 键集只有 `{A}`，原本会删掉 `b.md`）。反过来，只有在 **`files` 路径互异** 的前提下，
  `len(stored) == len(files)` 加全 `known` 才精确等价于键集相等。若未来新增内部调用方给 `sync` 传可能含重复 path 的切片，必须先在调用方按 `path` 去重（或届时在预检中加 `seen` 判重集合并同步改本注释）。
- **事务内那次 `storedFiles` 永远不能删**：预检只负责「没变化就不拿锁」；只要进了写事务，所有 rowid 区间规划与删除判断都必须基于
  写锁内刚读到的 `stored`（`TestConcurrentReindexesOfOneRootLeaveNoOrphanRows` 与 `-race` 是这道防线的回归网）。
- **与 README 既有 deferral 的关系**：本计划消除的是「不变树也抢写锁」。全量重索引（`TermsRevision` 常量本身升级、跨进程词典首次失效等
  确实需要重写大量行的情况）仍然会拿写锁并耗时——那属于已登记的「memory FTS 重建整库持写锁」deferral（分批提交 + 持久化 next-rowid 计数器），
  本计划落地后不应被误标为那个 deferral 已完成。
- **Reviewer 冷读建议重点核三处**：① 上面 Approach 表格里 `sync` 第 4、5 步「预检 true ⇒ 两个写循环各执行 0 次写」与第 7、8 步「无内存字段写入、
  调用方 `signals` 在 `sync` 返回 `nil` 后照常执行」的证明链；② `TestSyncReindexesWhenTheTermsRevisionFlips` 的非空泛性（BASE 绿不是白给：
  先自证 `afterFlip != before`，再查 DB `terms_revision` 真变且 FTS 行数一致；作者已用 `TermsRevision` 常量替换 `termsRevisionInForce()` 的变异实测它变红）；
  ③ 锁测试的内层闭包 `defer Rollback` 与外层 `t.Cleanup` LIFO 是否保证锁只在 `idx.sync` 执行期间持有且任何失败路径都不泄漏。

## Review notes

- **Refresh cold-read round 1（2026-12-30，fresh `plan` reviewer）**：`REVISE`，2 条 finding（P484-1 HIGH、P484-2 LOW）；评审时 `EXEC_DIGEST` 首尾均为 `7f0ebe4a7aaaffabfcb87bcca8f100a592b1b2bd556b7e8e2d349c574d3eb875`，`dev` 首尾 `72ee4016`。评审在一次性 clone（内部 linked worktree）完整回放 6 个 EDIT 与 12 个 bash：Drift、Bootstrap×2、Step 0（全量 `pkg/memory`/`pkg/architecture`/`test-db.sh check` 全绿）、`s1` 红（`S1_RED_CONFIRMED ... lock_secs=6.09`，锁测试 `database is locked`、revision BASE PASS）、`s2`（`S2_VERIFY_OK ... lock_still_red=1`）、`s3`（`S3_VERIFY_OK`）、提交前后 D1/D2 全绿（单次 `done-gates-memory` 19–20s 内层、`done-gates-race-arch` 13–20s `-race` 内层，均远低于 170s）、单提交 `COMMIT_OK`、10 个 `done-scope` 负例（含 `LC_ALL=en_US.UTF-8` 大写 `A` 与隔离 `kmodel` 均 `rc=1` 非 128）与未替换 `2be6d7c0` 默认 `BASE` 拒绝、`done-live-db` 关端口 `NOT_RUN` ×3 与双 dummy listener `FAIL`（4.5s、无 `=OK`、端口恢复拒连）全过。跨方言核对确认 `fb_memory_fts` 在 MySQL/PG 为普通表且有 `root`/`line_no` 列、每行非空 terms 写 1 行使 `COUNT(*)==line_count` 在三方言成立、revision 测试 `PASS=1 SKIP=0` 与锁测试 `SKIP=1 PASS=0` 的期望与 `t.Skip` 位置一致；`indexAlreadyCovers` 德摩根否定、`termsRevisionInForce()` 动态读、`storedFiles` 4 参在 `*sql.DB`/`*dbx.Tx` 均满足、快照零改动机制均核实无误。变异 (a) 旁路预检（锁红）、(b) 常量 `TermsRevision`（revision 红且 `done-scope` `TermsRevision` 静态锚也拦）、(c) `.Unix()` 秒 mtime（`database is locked` 锁红）均抓住；另如实记录 (d1) 单独去掉 `prev.size` 比较行为测试抓不到但 `done-scope` 静态谓词计数锚拦下、(d2) mtime `>` 变异被全量 `pkg/memory` 2 测试和 `done-scope` 拦下。
- **Advisor vet & 修复（round 1 后，两条均亲核成立并采纳评审最小修法）**：
  - **P484-1（HIGH，`s4` 对整测试函数 `<2.0s` 墙钟硬门在高负载误杀正确代码）**：评审在同一未改代码连跑 3 次 `step4-s4-verify` 实测第 1 次 `lock_secs=2.25` 触发 `STOP #8: lock test still slow ...`（尽管测试体内锁窗口 `<2s` 断言通过），第 2、3 次 `0.74`/`0.93` 通过；探针分解证明非锁阶段（建库迁移 + 首次词典加载 + 解锁后写）约占 639ms 且会随负载波动，与 D1 只打印 `lock_max_test_secs` 不设阈直接矛盾。修复：删除 `step4-s4-verify` 的 `awk ... d+0 < 2.0` 硬断言行，保留 `test -n "$lock_dur"` 与原样 `echo "S4_VERIFY_OK rc=$rc pass=$pass fail=$fail skip=$skip lock_secs=$lock_dur"`（字段与字符串完全不变，`lock_secs` 成为纯参考打印，与 D1 `lock_max_test_secs` 同口径；锁窗口 `<2s` 硬门继续由测试体内 `elapsed` 断言通过 `rc`/`fail` 强制）。同步修改 Commands 表第 625 行、Step 4 块前/后说明（1209–1210/1257）、D1 说明（1457）、Done checklist（1754）与 STOP #8（1789–1790，去掉「PASS 耗时 >= 2.0s」与「不要放宽到 5s」，写明预检未短路时由测试体失败 `rc!=0`/`fail!=0` 拦截）。
  - **P484-2（LOW，Maintenance 对重复 path 的错误安全推断）**：评审探针证实 `stored={a.md,b.md}` 与 `files=[A,A]` 时 `len` 相等且全 `known`，预检误返 `true` 漏删 `b.md`（生产 `WalkDir` 路径互异前提本身成立，行为无 bug）。只改 Maintenance 两行说明：明确 `files` 路径互异前提及其生产依据，删去「重复 path 必使 `len` 偏大返回 false」的错误保证并写出上述反例，要求未来可能传重复路径的新调用方先按 `path` 去重（或届时加 `seen` 判重）。**未改任何生产或测试代码、未改任何 EDIT 块**。
- **机械核验（advisor）**：6 个 EDIT 在 `2be6d7c0`/`72ee4016` blob 顺序 `count(Find)==1` 不变通过；12 个 bash 全部 `/bin/sh -n` 通过；`S4_VERIFY_OK` 期望字符串在块、Commands 表、Step 4 预期与 Done checklist 四处一致（`lock_secs=<实测秒数>` 或 `$lock_dur`）；全文无残留对 `lock_secs` 的 `<2` 阈值要求；STOP 编号 1..12 连续且 `refs == defs`。修订后 `EXEC_DIGEST = 7fd396e61fe67518251dc5be25f04a7a42e10d4e29155933e6f94fe1f6d929ed`（追加本节 `Review notes` 后复算不变）。
- **Round 1 聚焦闭环（2026-12-30，原审者 `subagent_continue`）：`APPROVE`，`P484-1 CLOSED`、`P484-2 CLOSED`，无本次修订引起的直接回归**。评审用密码学回插验证：在修订后 `parse_plan` 结果里仅把删掉的那一整行 `awk` 原样插回 `test -n "$lock_dur"...` 后，重算 `EXEC_DIGEST` 精确回到旧值 `7f0ebe4a7aaaffabfcb87bcca8f100a592b1b2bd556b7e8e2d349c574d3eb875`——严格证明 6 个 EDIT 与其余 11 个 bash 块逐字节未变、`step4-s4-verify` 仅删该行。首尾 `EXEC_DIGEST` 均 `7fd396e61fe67518251dc5be25f04a7a42e10d4e29155933e6f94fe1f6d929ed`。原样连跑 3 次修改后 `step4-s4-verify` 全部 `rc=0` 且打印 `S4_VERIFY_OK rc=0 pass=2 fail=0 skip=0 lock_secs=...`（实测 `lock_secs` 分别为 `0.79`、`2.52`、`1.49`——其中真实 `2.52s > 2.0` 直接证明不再误杀）；抽块尾原样行配 `2.25s` 合成 PASS 日志也 `rc=0` 通过、缺括号使 `lock_dur` 为空时 `rc=1` 报 `STOP #8: lock PASS duration line missing`。反向把预检 mtime 改为 `file.modTime.Unix()` 后原样跑块 `rc=1`、无 `S4_VERIFY_OK`、报 `STOP #8: target tests not all green at s4 rc=1 pass=1 fail=1 skip=0`（锁测试 `database is locked` 6.63s，revision PASS）。全文 grep 确认 `7f4b3487`/`偏大 → 预检保守返回 false`/`lock_secs=<小于2>`/`lock_secs < 2.0` 均为 0，`refs == defs`（1..12）；所有临时 clone/内层 worktree 已清理，主仓 `worktree list` 与 `status` 未变。

**Cold-read convergence 汇总**：独立完整冷读 1 轮（round 1 `REVISE`，P484-1 HIGH / P484-2 LOW）→ advisor vet 并就地最小修复 → 原审者聚焦闭环 1 次 `APPROVE`（闭环不计新完整轮）。最终结论：**APPROVE（可执行）**，验证时 `EXEC_DIGEST = 7fd396e61fe67518251dc5be25f04a7a42e10d4e29155933e6f94fe1f6d929ed`。
## Implementation Status

- **Verdict**: **APPROVE（已合并 `dev`，未 push）**。独立冷读 1 个完整轮（round 1 `REVISE`：P484-1 HIGH `step4-s4-verify` 对整测试函数墙钟 `<2.0s` 硬门在共享机高负载下误杀正确实现、P484-2 LOW Maintenance 对「重复 path 必使 `len` 偏大返回 false」的错误安全推断）→ advisor vet 就地最小修复（删 `awk` `<2.0` 硬门保留 `S4_VERIFY_OK` 字段原样、`<2s` 锁窗口硬门继续由 Go 测试体内 `elapsed` 断言把守；Maintenance 明确 `files` 路径互异依赖生产单次 `WalkDir`、写出 `stored={a.md,b.md}` 配 `files=[A,A]` 反例并要求未来可能传重复路径的调用方先去重或加 `seen`，不改生产/测试代码与 EDIT 块）→ 原审者聚焦闭环 `APPROVE`（P484-1/P484-2 CLOSED，逆向插回哈希精确还原旧 `7f0ebe4a…`，无直接回归）。批准执行时 `EXEC_DIGEST = 7fd396e61fe67518251dc5be25f04a7a42e10d4e29155933e6f94fe1f6d929ed`（首尾一致）。源码执行 **0 修订轮、0 次脚本重跑**（首轮 6 `edit_file` + 全部验证一次通过，advisor 复核 `APPROVE` 后 `--ff-only` 合入）。
- **Worktree / branch**: `.worktrees/exec-484-memindex` / `exec-484-memindex`（复核完成后已 `git worktree remove --force` / `git branch -d` / `git worktree prune` 删除；`git worktree list` 只剩主检出；未 push）。执行模型 `zhipuai/glm-5.3-flash`（`high`），提交 footer `Executed-by: zhipuai/glm-5.3-flash@high`。
- **BASE / commit**: `START_BASE = 1b9c9d9972ab5ee0a1ed0e4295c2b252060e2db8`（含 490；快照在 `START_BASE` 已为 308 条），唯一一笔提交 **`9450961322ea52b25eb9aaaf60d2e9b674d03c24`**（`fix(memory): skip fts write lock when index is up to date`），精确 2 文件 `numstat`：`60 3 pkg/memory/ftsindex.go`、`142 0 pkg/memory/ftsindex_test.go`（+202/−3）。提交后 `git status --porcelain` 完全为空；`sqlite_sql_snapshot.json`（相对 `START_BASE` 而非 `002ae1f2` 比，字节不变）、`graph.json`、`backend.go`、`tokenize.go`、`plans/` 相对 `START_BASE` 提交 diff 全为 0 字节，两 `ftsindex*` 文件 import 行零改动。trailer：`Signed-off-by` 精确 1/总 1、`Executed-by: zhipuai/glm-5.3-flash@high` 1、`kmodel` 0；`scripts/check-commit-message.sh` 通过。
- **执行与脚本替换**：6 个 `EDIT` 全部用 `edit_file` 按组序 `s1`(1，`ftsindex_test.go`) → `s2`(3，`ftsindex.go`，三块全应用完再跑 Verify，中途 gopls 暂时编译错属预期未跑测试) → `s3`(1) → `s4`(1) 应用，每次事前经只读 `parse_plan` 断言 `Find` `count==1`，零 `write_file`、零 Python 改源码。12 个 `# plan484:` bash 由 advisor 预提取并 sha256 锁定（执行器未改脚本）：10 个逐字等于计划块，2 个仅含许可字面替换（`done-scope` 1 行 `BASE=` 换字面 `START_BASE`；`commit-one` heredoc `Executed-by:` 1 行换 `zhipuai/glm-5.3-flash@high`）。严格按计划 lines 12–19 顺序：Drift（Bootstrap 前，`START_BASE=1b9c9d99…`、`DRIFT_OK`）→ Bootstrap（`BOOTSTRAP_OK`）→ Step 0（`STEP0_BASELINE_OK mem_wall=15s arch_wall=3s vet_rc=0 db_check_rc=0`）→ `s1` 行为红（`S1_RED_CONFIRMED rc=1 pass=1 fail=1 lock_red=1 rev_pass=1 bf=0 lock_secs=5.60 go_test_wall=7s`：锁测试 5.60s 报 `database is locked`、revision 测试 BASE 独立 PASS，事前仅 `ftsindex_test.go` 改脏）→ `s2`（`S2_VERIFY_OK vet_rc=0 orphan_pass=1 orphan_fail=0 lock_still_red=1`）→ `s3`（`S3_VERIFY_OK vet_rc=0 defined=1 wired_calls=0 orphan_pass=1`）→ `s4`（`S4_VERIFY_OK rc=0 pass=2 fail=0 skip=0 lock_secs=0.51`，`lock_secs` 纯参考打印）→ 提交前 D1（`DONE_GATES_MEMORY_OK mem_wall=12s vet_ok=1 gofmt_clean=1 repeat_pass=6 lock_max_test_secs=0.48`）→ 提交前 D2（`DONE_GATES_RACE_ARCH_OK race_pass=3 race_fail=0 data_race=0 race_wall=11s arch_ok=1 arch_wall=4s arch_guards_pass=3 db_check_rc=0`）→ 提交前跑一次 D3 → `commit-one`（`COMMIT_OK 94509613…`）→ 提交后按序重跑 D1（`mem_wall=14s ... lock_max_test_secs=0.47`）、D2（`race_wall=8s arch_ok=1 ...`）、D4（**D3 提交后未重跑**；末行精确 `DONE_SCOPE_OK base=1b9c9d9972ab5ee0a1ed0e4295c2b252060e2db8 commits=1`）。14 组 `out_tag` `.out`/`.rc` 全在盘且 `.rc` 全 `0`，无多余 tag。
- **advisor 独立复核（全部亲自做）**：
  1. `EXEC_DIGEST` 复算匹配、分支/1 提交/精确 2 文件 scope/porcelain 空/暂存空/`check-commit-message.sh`/trailer 计数独立通过；5 个保护路径相对 `START_BASE` diff 全 0 字节。
  2. 从 `START_BASE` git blob 在一次性 `/private/tmp` 目录纯回放全部 **6 个 `EDIT` 机器块**（`count(Find)==1`），所得 2 文件与提交 `94509613` 的 2 个 blob **逐字节相等**（`REPLAY_BYTES_MATCH_OK machine_blocks=6 files=2`）；通读 `ftsindex.go` 与 `ftsindex_test.go` 完整 diff（预检条件与 sync 跳过判据精确德摩根否定、事务内 `storedFiles(ctx, tx, tx.Dialect(), root)` 重读保留、测试不引用 `indexAlreadyCovers`）。
  3. 核对 12 个脚本 sha256 与 advisor `manifest.json` 全等未被改动；核对 14 组磁盘 `.out`/`.rc` 全齐、全 `rc=0`、marker 齐，`done-live-db` 零 `=OK`；advisor 独立 Python TCP 探测确认 `127.0.0.1:13306` 与 `15432` 均 `ConnectionRefusedError`。
  4. advisor 用 `parse_plan`/`bash_with` **从计划重新提取** D1、D2、D4（仅 D4 换字面 `BASE` 为 `START_BASE`，不复制执行器脚本）在提交后 worktree 串行重跑（顺带在提交后再验证一次只读 D3），每块后断言 `git status --porcelain` 为空：D1 `rc=0`（`ok ... pkg/memory 16.369s`，`DONE_GATES_MEMORY_OK mem_wall=19s vet_ok=1 gofmt_clean=1 repeat_pass=6 lock_max_test_secs=0.59`）、D2 `rc=0`（`ok ... pkg/architecture 2.891s`，`DONE_GATES_RACE_ARCH_OK race_pass=3 race_fail=0 data_race=0 race_wall=17s arch_ok=1 arch_wall=4s arch_guards_pass=3 db_check_rc=0`）、D3 `rc=0`（双 `NOT_RUN` 汇总）、D4 `rc=0`（`DONE_SCOPE_OK base=1b9c9d9972ab5ee0a1ed0e4295c2b252060e2db8 commits=1`），全部工作树干净（`ADV_ALL_484_DONE_OK`）。
  5. 复核后已清理全部执行器与 advisor 的 `/private/tmp/fb484-exec-*`、`fb484-scripts/`、`adv484-done/` 临时文件。
- **Merge close-out 与合并后 smoke**：主检出 `dev` 在 `1b9c9d99` 确认非 `plans/` 工作区干净、暂存为空后 `git merge --ff-only exec-484-memindex` 快进到 `9450961322ea52b25eb9aaaf60d2e9b674d03c24`，同批删 worktree/分支/`git worktree prune`（`git worktree list` 仅主检出、分支不存在、非 `plans/` porcelain 与暂存均为 0）。合并后主检出串行亲跑 smoke（`GOPROXY=off`、私有 `GOTMPDIR`/`FOREBRAIN_HOME` 带 trap 清理）：全量 `go test -tags fts5 ./pkg/memory -count=1` 全绿（`ok ... pkg/memory`，两次顺序跑分别 14.996s / 28.490s 均 `ok`）与 `go test -tags fts5 ./pkg/architecture -count=1`（`ok ... 5.710s`）均 `rc=0`（`MAIN_SMOKE_484_OK`）。`plans/` 未提交未 stage，从未 push。
- **MySQL / PostgreSQL live 腿状态（诚实披露）**：**`NOT RUN (environment)`** —— `127.0.0.1:13306` 与 `15432` 端口关闭（advisor 独立 TCP 探测亦 `ConnectionRefusedError`），规则禁止启动 Docker。提交前 `done-live-db` 与 advisor 提交后复验均 `rc=0` 并原样打印：
  `LIVE_DB_MYSQL=NOT_RUN reason=unreachable OSError:ConnectionRefusedError(61, 'Connection refused')`（advisor 直跑格式为 `OSError: ConnectionRefusedError(61, 'Connection refused')`，均为 socket 不可达原因行）、`LIVE_DB_PG=NOT_RUN reason=unreachable ...`、`LIVE_DB_SUMMARY mysql=NOT_RUN pg=NOT_RUN`，零 `=OK`。手动复跑：先 `bash scripts/test-db.sh up` 起库，再分别设 `FOREBRAIN_TEST_DATABASE_URL='mysql://root:fb@127.0.0.1:13306/fbt'` 与 `'postgres://postgres:fb@127.0.0.1:15432/postgres?sslmode=disable'` 直接跑 `done-live-db` 块内定向命令（MySQL/PG 期望：revision 测试 `--- PASS:` 1 / `SKIP` 0；SQLite `_txlock=immediate` 锁测试按方言门 `--- SKIP:` 1 / `PASS` 0，绝不向非 SQLite 发 `BEGIN IMMEDIATE`）。
- **Maintenance 披露与边界（随代码交付）**：
  1. **预检是过滤器而非权威、锁内重读保留**：预检为 true 等价于把「空操作 sync」线性化在只读快照 T0；进入写路径后真正决定写什么的依据仍是写锁内 `storedFiles(ctx, tx, tx.Dialect(), root)` 重读（防并发孤儿 `rowid` 行的承重读，由 `TestConcurrentReindexesOfOneRootLeaveNoOrphanRows` + `-race` 把守），绝不可删或外挪。代价是「有活要干」的 sync 多读一次 bookkeeping（每文件每 root 一行的小表），换来绝大多数无变化 sync 完全不抢写锁。
  2. **键集相等依赖 `WalkDir` 路径互异前提**：`len(stored) == len(files)` 加每个 `file.path` 均 `known` 等价于键集相等，前提是 `files` 路径互不相同（生产唯一调用方 `backend.go` 单次 `filepath.WalkDir` 每路径回调一次且跳过 symlink 保证）。若未来新内部调用方可能传重复路径，必须先按 `path` 去重（或届时在预检加 `seen` 判重）——反例：`stored={a.md,b.md}`、`files=[A,A]` 会假 `true` 漏删 `b.md`（预检保守方向：`len(files)` 偏大只会多走写路径，但重复路径恰好凑平 `len` 时必须靠互异前提排除）。`present` map 在原写循环中本身幂等。
  3. **动态 revision 与纳秒 mtime 同步**：预检每次调用现读 `termsRevisionInForce()`（词典失败翻转 `unsegmentedSearching` 时 revision 变为 `unsegmentedTermsRevision`，绝不缓存也绝不用常量 `TermsRevision`），mtime 用 `indexMtime` 纳秒（绝不退化成 `time.Time.Unix()` 秒），且必须是 `sync` 循环跳过条件的精确否定；未来给跳过条件加新维度必须同步加预检否定并配行为测试（`TestSyncReindexesWhenTheTermsRevisionFlips` 已变异钉住动态 revision，锁测试钉住 mtime 纳秒与预检接线）。
  4. **调用方 `indexSignals` 不受影响**：`Backend.indexSignals` 在 `sync` 返回 `nil` 之后照常执行 `b.index.signals(...)`；预检早退与空写事务提交同样返回 `nil`，`sync` 本身不写任何 struct 字段或原子标志（`unsegmentedSearching.Store` 只发生在查询/切词路径而非 `sync`）。
  5. **跨方言写路径与 SQLite 专属锁测试边界**：`memIndexFilesSelectSQL` 三方言 SQL 字面量逐字未动（快照 0 diff），测试内 4 条 `SELECT` 经 `dbx.Rebind` 适配 PG `$N` 且无 SQLite 专有语法；写事务仍走 `dbx.BeginTx`（SQLite `BEGIN IMMEDIATE`、MySQL `GET_LOCK`、PG `pg_advisory_xact_lock`）。锁测试在非 SQLite 方言 `t.Skip`（`dbx.DialectOf(db) != dbx.SQLite`）且位于 `dbx.BeginTx` 持锁前，绝不向 MySQL/PG 发 `BEGIN IMMEDIATE`；revision 测试跨方言真实执行禁止 skip 假绿。
