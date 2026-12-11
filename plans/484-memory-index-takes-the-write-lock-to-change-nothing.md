# Plan 484: 记忆索引为了「什么都不改」而去拿整库写锁——每次 memories_search 都排一次队

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you
> maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch pkg/memory/ftsindex.go
> pkg/memory/ftsindex_test.go pkg/memory/backend.go pkg/memory/tokenize.go`
> 成功后，跑 `git diff --stat 10a49b81 -- <这四个文件>` 与
> `git status --porcelain -- <这四个文件>`。再确认内容锚
> （**行号漂移不算，内容不一致才算 STOP**）：
>
> ```bash
> grep -c 'tx, err := dbx.BeginTx(ctx, s.db, nil)' pkg/memory/ftsindex.go                        # 期望 1
> grep -c 'stored, err := storedFiles(ctx, tx, root)' pkg/memory/ftsindex.go                     # 期望 1
> grep -c 'func storedFiles(ctx context.Context, tx \*dbx.Tx, root string)' pkg/memory/ftsindex.go  # 期望 1
> grep -c 'prev.revision == termsRevisionInForce()' pkg/memory/ftsindex.go                       # 期望 1
> grep -c 'if err := b.index.sync(ctx, b.Root, files); err != nil {' pkg/memory/backend.go       # 期望 1
> grep -c 'func termsRevisionInForce() int64 {' pkg/memory/tokenize.go                           # 期望 1
> grep -rn 'indexAlreadyCovers\|func storedFiles(ctx context.Context, q ' pkg/memory/            # 期望：**空**
> ```
>
> 最后一条是本计划成立的前提：预检还不存在。若它不再为空，说明已经有人做过
> 这件事，STOP 并汇报。

## Status

- **Priority**: P2（不丢数据、不出错答案，但它把一个**只读**操作变成了
  **抢全局写锁**的操作，而且发生在每个回合都可能走的热路径上）
- **Effort**: M（生产代码约 35 行；真正的工作量在把「预检永远不能成为
  漏索引的理由」这件事在代码注释和测试里钉死）
- **Risk**: MED（改的是索引一致性路径。风险不在新增的只读查询，而在于
  **预检的判据必须与 `sync` 循环体里的跳过判据逐字一致**——少一个条件，
  就会有一类变更被静默跳过，症状是「记忆搜不到刚写的东西」，极难追）
- **Depends on**: 无。与 plan 476–483 全部不同文件。
- **Category**: performance / 锁争用（memory）
- **Planned at**: commit `10a49b81`（dev），2026-12-10，源码零改动。下文行号均指该提交。

## Why this matters

`memories_search` 是模型每个回合都能用的工具。它每次都要先刷新索引，而刷新
索引的入口**无条件**打开一个写事务——即使记忆树一个字节都没变。在这个仓库里
「打开写事务」等于「抢下整个状态库的写锁」，于是一个本质上是只读的搜索会和
所有写方（落 transcript、写 run 状态、写 output_records）互相排队，终端与
gateway 还共享同一个库。下面三段是逐行核实过的现状。

## Current state

### 状态库的每个事务都是 `BEGIN IMMEDIATE`

`pkg/state/db.go:420` 的 SQLite DSN 是：

```go
		RawQuery: fmt.Sprintf("mode=rwc&_busy_timeout=%d&_journal_mode=WAL&_synchronous=NORMAL&_foreign_keys=1&_txlock=immediate", stateBusyTimeoutMs),
```

`_txlock=immediate` 的含义写在它上面 :414-416 的注释里：**每个**写事务在
`BEGIN` 的那一刻就取下整库写锁。`stateBusyTimeoutMs` 是 5000（`dbx/tx.go:11`
的注释也写明「It matches SQLite's `_busy_timeout=5000` in the state DSN」）。
`pkg/state/dbx.BeginTx` 在 SQLite 分支上就是普通的 `db.BeginTx`（`tx.go:53-66`），
所以走它开出来的事务一律是 immediate 的。

后果：**只要有一个连接持有写锁，所有其他写方最多等 5 秒然后拿到
`SQLITE_BUSY`**。读方在 WAL 下不受影响。

### `sync` 无论有没有东西要改，都开一个这样的事务

`pkg/memory/ftsindex.go:158-188`：

```go
func (s *searchIndex) sync(ctx context.Context, root string, files []indexedFile) error {
	tx, err := dbx.BeginTx(ctx, s.db, nil)          // :159  ← 无条件取写锁
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stored, err := storedFiles(ctx, tx, root)        // :164  ← 在写事务里读
	if err != nil {
		return err
	}
	present := make(map[string]struct{}, len(files))
	for _, file := range files {
		present[file.path] = struct{}{}
		prev, known := stored[file.path]
		if known && prev.size == file.size && prev.mtime == file.modTime.Unix() && prev.revision == termsRevisionInForce() {
			continue                             // :173  ← 绝大多数文件走这里
		}
		if err := replaceFileRows(ctx, tx, root, file, prev); err != nil {
			return err
		}
	}
	for path, prev := range stored {
		if _, kept := present[path]; kept {
			continue
		}
		if err := deleteFileRows(ctx, tx, root, path, prev); err != nil {
			return err
		}
	}
	return tx.Commit()                              // :187
}
```

记忆树在两次搜索之间**通常一个字都没变**：文件还是那些文件，size 没动，
mtime 没动，`termsRevisionInForce()` 也没变。于是 :172-173 的条件对每个文件
都成立，两个循环一行都不写，`sync` 做的全部事情就是：**取写锁 → 读一次
bookkeeping 表 → 提交一个空事务 → 放锁**。

### 这件事每回合都在发生

`pkg/memory/backend.go:978-988`：

```go
func (b Backend) indexSignals(files []indexedFile, queries []string) (map[string]fileSignals, error) {
	ctx := context.Background()
	if err := b.index.sync(ctx, b.Root, files); err != nil {
		return nil, fmt.Errorf("memory search index sync failed: %w", err)
	}
	signals, err := b.index.signals(ctx, b.Root, queries)
	…
}
```

它由 `Backend.Search`（:558）调用，而 `memories_search` 是模型每个回合都能
用的工具。也就是说：

- 一次记忆搜索 = 一次全局写锁的抢占，**即使索引已经是最新的**；
- 终端和 gateway 共享同一个状态库（`sync` 的 doc :153-157 明说
  「the terminal and the gateway share the index」），所以两边会互相排队；
- 排在它后面的是**所有**写方：落 transcript、写 run 状态、写 output_records。
  它们等满 5 秒后拿到的是 `SQLITE_BUSY` 错误，不是「稍后重试」。

这不是「索引重建慢」——那是 `plans/README.md` 里「memory FTS 重建整库持写锁」那条
（基线在 `:2894`，行号会漂，按标题找）已经登记、本期不立计划的
另一件事（`TermsRevision` 变更时全库重索引，分批提交需要先落一个持久化的
next-rowid 计数器，M 级设计改动）。**本计划要修的是：明明一行都不用改，
却仍然把写锁拿了一遍。** 这个修法和那个 deferral 完全正交，也不需要
rowid 计数器。

## Approach

在 `sync` 开头加一个**纯只读的预检**：把 bookkeeping 表读出来（普通
`QueryContext`，不进事务，WAL 下与写方并存），用**与 :172-173 逐字相同的判据**
问一句「索引是不是已经正好覆盖这批文件」。是 → 直接 `return nil`，一个事务
都不开。否 → 走现有的写路径，一行不改。

### 三条设计约束（都必须照做）

**1. 预检是过滤器，不是决定者。**
任何不是「明确的是」的答案都必须掉回写路径：读失败、行数不等、有个文件
索引不认识、stat 动了、revision 变了。**预检自己的错误绝不能让搜索失败，
也绝不能让一次变更被跳过。** 因此它的返回类型是 `bool`，不是
`(bool, error)`——没有「预检失败」这种需要上报的状态，只有「不确定，去写」。

**2. `sync` 事务内的 `storedFiles` 读取必须原样保留。**
:153-157 的注释解释了为什么它非读不可：两个并发搜索若都从事务外的旧快照
规划 rowid 区间，第二个会在第一个的新行上面重索引而不删旧行，留下没有任何
文件记录指向的孤儿行。`ftsindex_test.go:601-636`
（`TestConcurrentReindexesOfOneRootLeaveNoOrphanRows`）就是钉这个的。
预检**不能**替代它，只能在它前面多加一次读。

**3. revision 必须调 `termsRevisionInForce()`，不能用 `TermsRevision` 常量。**
`pkg/memory/tokenize.go:60-65`：

```go
func termsRevisionInForce() int64 {
	if unsegmentedSearching.Load() {
		return unsegmentedTermsRevision
	}
	return TermsRevision
}
```

它是**动态**的：进程一旦因为没有词典而降级搜索（`tokenize.go:310` 的
`unsegmentedSearching.Store(true)`），在役 revision 就从 4 跳到 1_000_004。
预检若拿常量去比，就正好在「必须重索引」的那一刻宣布「无需重索引」。
同理，预检**必须**在每次调用时重新读一次这个值，不能缓存。

### 代价（诚实记账）

有东西要改的时候，bookkeeping 表被读两次（预检一次、事务内一次）。
这个表每个 root 一行一个文件，几百行的量级，一次 SELECT。换来的是
**没东西要改的时候完全不碰写锁**——那是绝大多数情况。这个交换是划算的，
但要在代码注释里写清楚，别让人以为是疏漏。

## Files to change

| 文件 | 改动 |
|---|---|
| `pkg/memory/ftsindex.go` | 新增 `queryer` 接口 + `indexAlreadyCovers` 方法；`storedFiles` 的第二个参数从 `*dbx.Tx` 放宽成 `queryer` 并加一个 `dbx.Dialect` 参数；`sync` 开头加预检；`sync` 内的调用点补上 `tx.Dialect()` |
| `pkg/memory/ftsindex_test.go` | 新增 2 个测试：不变树不排队等写锁；revision 翻转时预检必须放行 |

**不改**：`pkg/memory/backend.go`、`pkg/memory/tokenize.go`、`replaceFileRows`、
`deleteFileRows`、`signals`、任何 SQL 语句、任何 schema。

## Verification

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins                                   # 期望：空
CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory/...                       # 期望：静默
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -count=1   # 期望：ok
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -count=1 -run 'TestSync|TestConcurrent|TestSearch|TestReindex' -v 2>&1 | tail -30
CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort | diff /tmp/arch-before.txt -   # 期望：无输出（名单不变；基线上是 TestImportsAreGroupedStdlibFirst 与 TestSQLiteStatementsUnchanged 两条）
# 改动前先存基线：FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort > /tmp/arch-before.txt
```

`pkg/memory` 的测试有 `TestMain`（`ftsindex_test.go:26-49`）会把 `FOREBRAIN_HOME`
指向临时目录并安装分词词典，所以 `FOREBRAIN_HOME` 那一段是给别的包用的；
`pkg/memory` 自己带上也无害。**必须带 `-tags fts5`**，否则 FTS5 索引路径
根本不编译进来。

本计划不新增 import、不改任何包的依赖关系，所以 `scripts/package-graph.sh`
与 `graph.json` **不需要**重跑。

## Steps

### Step 1 — 加 `queryer` 接口，放宽 `storedFiles`

在 `pkg/memory/ftsindex.go` 的 `storedFileState` 定义（:197-208）之后、
`storedFiles`（:210）之前插入：

```go
// queryer is the read half shared by *sql.DB and *dbx.Tx. The index reads its
// own bookkeeping both ways: standalone, to find out whether there is anything
// to write at all, and inside the write transaction, to plan rowid ranges no
// other writer can take in between (pkg/state keeps the same idea as its
// unexported dbtx).
type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}
```

然后把 `storedFiles` 的签名和第一行改成：

```go
func storedFiles(ctx context.Context, q queryer, dialect dbx.Dialect, root string) (map[string]storedFileState, error) {
	rows, err := q.QueryContext(ctx, memIndexFilesSelectSQL.For(dialect), root)
```

函数体其余部分（:212-225）**逐字不变**。

> 不要复用 `pkg/state` 的 `dbtx`：它是**非导出**的（`db.go:346-350`），
> `pkg/memory` 看不见它，而且它还带着 `ExecContext`——预检需要的恰恰是
> 「只能读、写不了」这个约束。

**Verify**：此时 `sync` 里的调用点还没改，编译必须失败，而且**只**因为参数
不匹配而失败：

```bash
CGO_ENABLED=1 go build -tags fts5 ./pkg/memory 2>&1 | head
```

期望看到类似 `cannot use tx (variable of type *dbx.Tx) as queryer value in argument to storedFiles`
或 `not enough arguments in call to storedFiles`。看到别的错误 → STOP（STOP 9）。

### Step 2 — 补上 `sync` 里的调用点

`pkg/memory/ftsindex.go:164`：

```go
	stored, err := storedFiles(ctx, tx, tx.Dialect(), root)
```

`tx.Dialect()` 已由 `dbx.Tx` 导出（`pkg/state/dbx/tx.go:92-97`），
并且 `*dbx.Tx` 满足 `queryer`（它内嵌 `*sql.Tx`，有 `QueryContext`）。

**Verify**：

```bash
CGO_ENABLED=1 go build -tags fts5 ./pkg/memory && echo BUILD_OK
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -count=1
```

期望 `BUILD_OK` + `ok`。这一步是**纯重构**，行为一个字都没变，全套测试必须
原样通过。若有任何测试红了 → STOP，说明放宽签名动了别的东西。

### Step 3 — 加 `indexAlreadyCovers`

在 `sync` 的 **doc 注释块之前**（即 `:141` 之前）插入——不要插在 `:158`（`func` 那一行）之前：
那样会把 `sync` 的 doc 注释并进新函数的注释块，`sync` 自己就没有文档了，而 `:153-157` 那段
「为什么必须在写事务里读」的论证是本计划设计约束 2 的依据，不能丢。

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
// The comparison must stay word for word the one in sync's loop: a condition
// present there and missing here silently skips that class of change, and the
// symptom is a memory that was just written and cannot be found.
//
// The cost is that a sync with something to do reads the bookkeeping twice. The
// table is one row per file per root; the trade is worth it because the
// overwhelming majority of syncs have nothing to do at all.
func (s *searchIndex) indexAlreadyCovers(ctx context.Context, root string, files []indexedFile) bool {
	stored, err := storedFiles(ctx, s.db, dbx.DialectOf(s.db), root)
	if err != nil {
		return false
	}
	// A row the walk did not find is a file that is gone, and dropping it is a
	// write. Comparing counts catches that without a second pass.
	if len(stored) != len(files) {
		return false
	}
	// Read per call, never cached: it moves when this process loses its
	// segmentation dictionaries, and that move is exactly a case where every
	// row has to be rewritten.
	revision := termsRevisionInForce()
	for _, file := range files {
		prev, known := stored[file.path]
		if !known || prev.size != file.size || prev.mtime != file.modTime.Unix() || prev.revision != revision {
			return false
		}
	}
	return true
}
```

注意 `dbx.DialectOf` 已经是这个包的既有用法（`backend.go:564` 的
`minIndexRelevance(dbx.DialectOf(b.index.db))`），不需要新 import。

**Verify**：

```bash
gofmt -l pkg/memory/ftsindex.go                     # 期望：空
CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory        # 期望：静默
```

此时 `indexAlreadyCovers` 还没有调用方。`go vet` 不报未使用的方法，所以这一步
应该干净通过。**先不要接到 `sync` 上**——下一步要写的是能看见红→绿的测试。

### Step 4 — 写测试（先让它红）

在 `pkg/memory/ftsindex_test.go` 的
`TestConcurrentReindexesOfOneRootLeaveNoOrphanRows`（:601-636）**之后**插入。
该文件已有的 import（`context`、`database/sql`、`fmt`、`io/fs`、`os`、
`path/filepath`、`reflect`、`sort`、`strings`、`testing`、`time`、`home`、
`state`、`dbx`）够用，**不需要新增 import**。

```go
// TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock pins that a search over a
// memory tree nothing has touched does not queue behind the state database's
// writer. Every transaction on that database is a BEGIN IMMEDIATE
// (pkg/state/db.go), so a sync that opens one to change no rows still holds
// every other writer off for its whole length — and a memory search runs on
// turns, with the terminal and the gateway sharing the database.
//
// Without the read-only pre-check this test does not hang: it fails after
// busy_timeout (5s) with SQLITE_BUSY, which is the same failure a real writer
// queued behind a search would see.
func TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock(t *testing.T) {
	ctx := context.Background()
	db := testSearchIndexDB(t)
	if dbx.DialectOf(db) != dbx.SQLite {
		t.Skip("the lock this pins is SQLite's _txlock=immediate")
	}
	const root = "/root"
	idx := newSearchIndex(db)
	a := indexedFile{path: "a.md", content: padded("审批浮层说明"), size: 100, modTime: time.Unix(1, 0)}
	if err := idx.sync(ctx, root, []indexedFile{a}); err != nil {
		t.Fatalf("index the tree: %v", err)
	}

	// A writer that never commits, holding the lock the way a long migration or
	// another process's turn does.
	held, err := dbx.BeginTx(ctx, db, nil)
	if err != nil {
		t.Fatalf("take the write lock: %v", err)
	}
	defer func() { _ = held.Rollback() }()

	// WAL lets readers run beside this writer, so an unchanged tree is answered
	// from the read alone. Anything that opens a transaction here waits out
	// busy_timeout and comes back busy.
	if err := idx.sync(ctx, root, []indexedFile{a}); err != nil {
		t.Fatalf("sync of an unchanged tree waited for the write lock: %v", err)
	}

	// And the pre-check is a filter, not a shortcut: once this writer lets go, a
	// tree that HAS moved still gets indexed. Asserted through the bookkeeping
	// the write path owns, not through a search — the point is that the rows
	// moved, not what bm25 makes of them.
	if err := held.Rollback(); err != nil {
		t.Fatalf("release the write lock: %v", err)
	}
	moved := indexedFile{path: "a.md", content: padded("完全不同的内容"), size: 200, modTime: time.Unix(2, 0)}
	if err := idx.sync(ctx, root, []indexedFile{moved}); err != nil {
		t.Fatalf("sync of a changed tree: %v", err)
	}
	if !idx.indexAlreadyCovers(ctx, root, []indexedFile{moved}) {
		t.Fatal("the changed tree was not indexed: the pre-check does not recognise what was just written, so sync short-circuited the write path")
	}
	if idx.indexAlreadyCovers(ctx, root, []indexedFile{a}) {
		t.Fatal("the index still describes the old version of a.md after it was rewritten")
	}
}

// TestSyncReindexesWhenTheTermsRevisionFlips pins the one input the pre-check
// cannot read off a file: the revision the rows were cut under. It moves when
// this process loses its segmentation dictionaries, and a file whose bytes never
// changed still has to be rewritten, because its rows spell terms by rules the
// query no longer uses. A pre-check comparing against the TermsRevision constant
// would announce "nothing to do" at exactly that moment.
func TestSyncReindexesWhenTheTermsRevisionFlips(t *testing.T) {
	ctx := context.Background()
	db := testSearchIndexDB(t)
	const root = "/root"
	idx := newSearchIndex(db)
	a := indexedFile{path: "a.md", content: padded("部署流水线说明"), size: 100, modTime: time.Unix(1, 0)}
	if err := idx.sync(ctx, root, []indexedFile{a}); err != nil {
		t.Fatalf("index the tree: %v", err)
	}

	unsegmentedSearching.Store(true)
	t.Cleanup(func() { unsegmentedSearching.Store(false) })

	if idx.indexAlreadyCovers(ctx, root, []indexedFile{a}) {
		t.Fatal("the pre-check called an unchanged file covered while the terms revision moved under it")
	}
	if err := idx.sync(ctx, root, []indexedFile{a}); err != nil {
		t.Fatalf("sync under the flipped revision: %v", err)
	}
	var revision int64
	if err := db.QueryRow(dbx.Rebind(dbx.DialectOf(db),
		`SELECT terms_revision FROM fb_memory_index_files WHERE root = ? AND path = ?`),
		root, a.path).Scan(&revision); err != nil {
		t.Fatal(err)
	}
	if revision != unsegmentedTermsRevision {
		t.Fatalf("rows still record revision %d after the flip to %d", revision, unsegmentedTermsRevision)
	}
	if !idx.indexAlreadyCovers(ctx, root, []indexedFile{a}) {
		t.Fatal("after the rewrite the pre-check still does not recognise the tree as covered")
	}
}
```

> `unsegmentedSearching` 与 `unsegmentedTermsRevision` 都是包内标识符
> （`tokenize.go:302`、`:50`），测试在 `package memory` 里，可以直接用。
> `dictionary_test.go:575` 已有 `unsegmentedSearching.Store(false)` 的先例。
> `dbx.Rebind` 的用法照抄同文件 :630。

**Verify（必须看到红）**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -count=1 \
  -run 'TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock|TestSyncReindexesWhenTheTermsRevisionFlips' -v 2>&1 | tail -20
```

期望（本步的判据是**第一个测试红、第二个测试绿**）：

- `TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock` **FAIL**，信息是
  `sync of an unchanged tree waited for the write lock: ... database is locked`，
  并且这一步**耗掉约 5 秒**（busy_timeout 走完才报错）。
- `TestSyncReindexesWhenTheTermsRevisionFlips` **PASS**。它此时还没接到 `sync`
  上，但它直接测的是 `indexAlreadyCovers` 本身，而 Step 3 写的预检已经调的是
  `termsRevisionInForce()`（不是常量），所以它现在就该是绿的。它的价值在
  Step 5 之后：防止有人把 `termsRevisionInForce()` 换成 `TermsRevision` 常量。

> `held.Rollback()` 被调了两次（显式一次 + `defer` 一次），第二次返回
> `sql.ErrTxDone` 被 `_ =` 吞掉。这是有意的，**不要"修"它**——`defer` 是
> 前半段断言失败时的兜底。

若第一个测试竟然通过了 → STOP（见 STOP 条件 1）：说明锁的行为和这里描述的
不一样，本计划的前提不成立，汇报而不是继续。

### Step 5 — 把预检接到 `sync` 上

`pkg/memory/ftsindex.go`，在 `sync` 的函数体第一行（:159 的
`tx, err := dbx.BeginTx(...)` **之前**）插入：

```go
	if s.indexAlreadyCovers(ctx, root, files) {
		return nil
	}
```

同时在 `sync` 的 doc 注释（:141-157，Step 3 之后它仍然紧贴在 `func (s *searchIndex) sync` 上面）末尾追加一段：

```go
//
// A tree nothing has touched is answered without opening a transaction at all:
// indexAlreadyCovers reads the same bookkeeping outside the write lock and, on
// a clear yes, sync returns before taking it. On anything else sync runs
// exactly as below, and re-reads the bookkeeping inside the transaction — the
// pre-check is a filter that saves the lock, never the authority on what to do.
```

**Verify（必须看到绿）**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -count=1 \
  -run 'TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock|TestSyncReindexesWhenTheTermsRevisionFlips|TestConcurrentReindexesOfOneRootLeaveNoOrphanRows' -v 2>&1 | tail -20
```

期望三个全 PASS，且第一个测试**不再耗 5 秒**（毫秒级：预检在只读连接上就答完了，
改过的那次同步也已经在显式 `held.Rollback()` 之后，不再排队）。整条 `-run`
应当在 1–2 秒内跑完；若它仍然耗掉 5 秒，说明预检没有生效，STOP（STOP 10）。

### Step 6 — 全套验证

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins
CGO_ENABLED=1 go vet -tags fts5 ./...
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -count=1
CGO_ENABLED=1 go build -tags fts5 ./...                                    # 本计划只动 pkg/memory 的包内标识符，这一条证明没有别处引用它们
CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort | diff /tmp/arch-before.txt -   # 期望：无输出
git status --porcelain -- pkg/
```

期望：`gofmt` 空；`go vet` 静默；`pkg/memory` 全 `ok`；`go build ./...` 成功
（`storedFiles` / `queryer` / `indexAlreadyCovers` 都是包内标识符，包外不该有
任何引用）；`pkg/architecture` 的 FAIL 名单与 `/tmp/arch-before.txt` 逐行相同
（**判据是「无新增 FAIL」**，不是「全绿」）；`git status --porcelain -- pkg/` 只列出
`pkg/memory/ftsindex.go` 与 `pkg/memory/ftsindex_test.go` 两个文件。

> `-- pkg/` 这个限定是必须的：此时仓库里还有 `plans/` 下的改动（本计划文件与
> 索引），不限定就会把它们一起列出来，让人误以为动了不该动的源码。

### Step 7 — 更新索引

把 `plans/README.md` 里本计划那一行的状态从 `TODO` 改成 `DONE`，并在
`## 最新审核信息` 里本计划的条目后面记一句实测结果（预检命中率、
`pkg/memory` 测试耗时变化）。若是 reviewer 派你来的，跳过这一步。

## Test plan

| 测试 | 文件 | 钉住什么 | 红→绿 |
|---|---|---|---|
| `TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock` | `pkg/memory/ftsindex_test.go` | 不变的树在别人持有写锁时也能被 `sync` 接受；变了的树仍然必须等锁（即预检没有把写路径一起短路掉） | **是**：Step 4 红（5 秒 + `database is locked`），Step 5 绿 |
| `TestSyncReindexesWhenTheTermsRevisionFlips` | `pkg/memory/ftsindex_test.go` | 文件一个字节没动、只有在役 revision 翻了的时候，预检必须放行、行必须以新 revision 重写 | 否（Step 4 就绿）；它是防止有人把 `termsRevisionInForce()` 换成 `TermsRevision` 常量的护栏 |
| `TestConcurrentReindexesOfOneRootLeaveNoOrphanRows`（既有，:601-636） | `pkg/memory/ftsindex_test.go` | 事务内那次 `storedFiles` 读取不能被预检替代 | 回归护栏，必须继续 PASS |
| 既有全套 `pkg/memory` 测试 | — | 搜索召回、相关性下限、跨方言一致性 | 回归护栏，必须继续 PASS |

**不要**做的事：

- 不要为了「测预检被命中」而在生产代码里加计数器、hook 或可注入的时钟。
  第一个测试已经从**外部可观察的行为**（等不等锁）钉住了它，这就够了。
- 不要 mock `queryer`。真的状态库就在手边，`testSearchIndexDB(t)`
  （:72-80）已经是标准夹具。
- 不要把 `t.Skip` 之外的方言分支写进测试。MySQL / PostgreSQL 的锁语义不同
  （`dbx/tx.go` 的 advisory lock / named lock），本计划钉的是 SQLite 的
  `_txlock=immediate`；三平台规则（owner 2026-12-08）禁止新增平台分支，
  一个 `t.Skip` 不是平台分支。

## Done criteria

```bash
# 1. 预检存在，并且是 bool 返回（没有 error 可以让搜索失败）
grep -n 'func (s \*searchIndex) indexAlreadyCovers(ctx context.Context, root string, files \[\]indexedFile) bool' pkg/memory/ftsindex.go

# 2. sync 的第一件事是预检
grep -n -A2 'func (s \*searchIndex) sync(ctx context.Context, root string, files \[\]indexedFile) error {' pkg/memory/ftsindex.go

# 3. 事务内的 storedFiles 读取还在（不能被预检替代）
grep -c 'stored, err := storedFiles(ctx, tx, tx.Dialect(), root)' pkg/memory/ftsindex.go   # 期望 1

# 4. 预检调的是函数不是常量
grep -c 'revision := termsRevisionInForce()' pkg/memory/ftsindex.go                        # 期望 1
grep -n 'TermsRevision' pkg/memory/ftsindex.go                                             # 期望：**空**

# 5. storedFiles 已经放宽
grep -c 'func storedFiles(ctx context.Context, q queryer, dialect dbx.Dialect, root string)' pkg/memory/ftsindex.go   # 期望 1

# 6. 没有新增 import、没有动别的文件
git diff --stat 10a49b81 -- pkg/memory/ftsindex.go
git diff 10a49b81 -- pkg/memory/ftsindex.go pkg/memory/ftsindex_test.go | grep -c '^+import\|^\+	"'   # 期望 0
git status --porcelain -- pkg/    # 只应有 ftsindex.go 与 ftsindex_test.go

# 7. 两个新测试都在
grep -c 'func TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock\|func TestSyncReindexesWhenTheTermsRevisionFlips' pkg/memory/ftsindex_test.go   # 期望 2

# 8. 全套绿
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -count=1
```

## STOP conditions

1. **Step 4 的第一个测试竟然通过了**（未接预检就已经不等锁）。这说明
   `dbx.BeginTx` 或 busy_timeout 的行为与本计划的前提不符，整个 finding
   不成立。STOP，汇报实测到的锁行为。
2. **Step 2 之后有任何既有测试变红。** 那一步是纯签名放宽，不该改变行为。
3. **Step 5 之后 `TestConcurrentReindexesOfOneRootLeaveNoOrphanRows` 变红。**
   说明预检把事务内那次读取也短路掉了——这是本计划最严重的失败模式
   （孤儿行会让每次搜索都返回没有文件指向的记忆）。回退 Step 5，汇报。
4. **`indexAlreadyCovers` 需要返回 `error` 才能让某个测试通过。** 不要改签名。
   预检的错误必须掉回写路径，不能上报；如果做不到，说明设计有洞，STOP。
5. **`dbx.DialectOf(s.db)` 在某个方言上返回了 `dbx.SQLite` 以外的值，而
   `memIndexFilesSelectSQL` 在那个方言上没有对应语句。** 三个方言都有
   （:38-42），所以这不该发生；若发生，STOP。
6. **`storedFiles` 放宽后 `replaceFileRows` / `deleteFileRows` 也需要跟着改。**
   它们要写，必须继续拿 `*dbx.Tx`。若发现非改不可，说明本计划的切分不对，STOP。
7. **有人（或某个测试）依赖 `sync` 每次调用都提交一个事务**——例如靠它来
   推进 WAL checkpoint。若在调查中发现这种依赖，STOP 并汇报，不要绕过。
8. **`pkg/architecture` 出现新的 FAIL 名**（与 `/tmp/arch-before.txt` diff 非空）。
9. **Step 1 的编译失败不是「参数不匹配」**（看到别的错误）。
10. **Step 5 之后那条 `-run` 仍然耗掉约 5 秒**——预检没有生效。

## Maintenance

- **`sync` 循环体的跳过判据（:172-173）与 `indexAlreadyCovers` 的判据是一对
  孪生。** 任何一侧新增一个条件（比如将来给 bookkeeping 加一列
  `content_hash`，或让 mtime 比较带上纳秒），**必须同时改另一侧**，否则
  会出现「预检说不用改、写路径本来会改」的静默漏索引。两处的注释都写了这句
  话；review 时把它当硬约束看。
- **`termsRevisionInForce()` 是动态的。** 若将来把「无词典降级」改成别的形式
  （比如按 root 分别降级、或者把 revision 存进 bookkeeping 的另一列），
  预检的 `revision` 局部变量必须跟着变成同样的粒度。
- **`files` 是整个 root、且路径互不相同，每次都是**（`sync` 的 doc :150-151；路径互异由
  `backend.go:552` 的一次 `filepath.WalkDir` 保证）。两个条件缺一不可，这是
  `len(stored) != len(files)` 能当作「有文件被删了」的判据的前提。若将来改成
  增量传入（只传变更的文件），这个长度比较立刻变成**永远不等**，预检永远
  不命中——不会出错，但会静默失去全部收益；若允许重复路径，计数会骗人
  （`files=[a,a]`、`stored={a,b}` 时长度相等却漏了删除）。那时要改成「先建 `present` 集合，
  再比 `len(stored) != len(present)`，并对传入路径做子集判断 + 单独处理删除」。
- **这个 deferral 还在**：`plans/README.md` 里「memory FTS 重建整库持写锁」那条记录的
  「全库重索引时长 / 分批提交需要持久化 next-rowid 计数器」没有被本计划解决，也没有被它妨碍。
  若将来做那件事，`replaceFileRows` 的 rowid 区间预留（`ftsindex.go:242-245`
  的注释）会改成从一个持久化计数器取号，那时事务内的 `storedFiles` 读取
  是否还必要需要重新论证——**预检不受影响**，它只读不写。
- **不要在别处复制这个模式之前先确认锁语义。** 这里能省掉事务，是因为
  「什么都不改」这件事可以只用一次 SELECT 判定。任何需要在事务里读的
  一致性判断都不适用。
