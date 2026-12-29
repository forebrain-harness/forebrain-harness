# Plan 633: 修复 FTS 同大小同秒陈旧索引与旧词伪命中复核（F18）

- **Generated and delivered by**: qkey/deepseek-flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (round 1 REVISE → 修订 → focused 闭环评审 APPROVE；CR633-01..03 全部 CLOSED)

> **Executor instructions**: 逐步执行本计划，每个 Step 末尾的 **Verify** 必须实跑并逐条确认输出与「Expected on success」一致（含 PASS 计数与 `no tests to run` 为 0）；任何 STOP 条件（见 `## STOP conditions`）一出现立即停止并在报告里附上原始输出，不得自行发挥或扩大范围。只许修改 `## Scope` 里列出的 4 个文件。不要修改 `plans/README.md`，不要修改本计划文件（状态由 reviewer 维护）。每个补丁块都是机器可回放的：`Find` 段必须原文命中且唯一，请用回放工具或手工逐字照抄，不要手改空白与对齐（gofmt 结果已写入块内）。本计划**不改任何 SQL 字面量**，因此不需要再生 `pkg/architecture/testdata/sqlite_sql_snapshot.json`。

> **Drift check (run first)**:
> 1. 在 worktree 根执行 `git status --porcelain -- pkg/memory/ftsindex.go pkg/memory/ftsindex_test.go pkg/memory/backend.go pkg/memory/backend_test.go`，预期无输出（干净）或只有本计划自己的未提交改动。
> 2. 逐段对照 `## Current state` 的摘录（都在基线树 `/private/tmp/memory-plans-gen/base/for-633` 上实读）。允许行号移动与前置计划带来的非目标段变化；**内容**不符（`sync` 的比较行、`replaceFileRows` 的 upsert 参数行、`searchFile` 的函数体、`MatchRanges` 的函数体、`wholeTerm`/`foldedTextIndexed`、测试 helper 签名）→ 触发 `STOP 1`。
> 3. 本计划 `Depends on` 的 `plans/630-memories-read-line-aligned-truncation.md` 已 APPROVE 并合入基线树：`pkg/memory/truncate.go` 的 `cutReadLines`、`pkg/memory/recall.go` 的 `readSnapshotLines`、`pkg/memory/backend_test.go` 末尾的 `TestReadReportsTheOmittedLineRange`（本计划 Step 1 的第三个块正是接在它的结尾之后）都属**预期**存在；这些契约符号缺失 → `STOP 2`。
> 4. 主检出的 `dev`（`7d193fea`）上没有 630 的补丁；从它切出的干净 worktree **不含** `TestReadReportsTheOmittedLineRange` 与 `OmittedFromLine` 字段，属**预期**（本计划在派发的 worktree 里执行，那里应有 630）。若你手上的 worktree 确实没有它 → `STOP 2`，不要自行把 append 锚点改挂到别的测试上。
> 5. `pkg/memory/ftsindex.go` 里 `memIndexFilesSelectSQL`/`memIndexFileUpsertSQL` 的字面量与 `## Current state` 的摘录不同（列名列数变了）→ `STOP 3`（那意味着本计划不能只改 Go 侧精度）。

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW（两处都只改检索层内部判据：mtime 比较/落库精度改为纳秒、`searchFile` 对 index signal 的 live 复核。不改 SQL 字面量、不改 schema/迁移、不改 `Search`/`SearchResponse`/`SearchMatch` 公开形状与 bm25 打分；最坏情况是升级后每个文件多做一次重建）
- **Depends on**: `plans/630-memories-read-line-aligned-truncation.md`（Wave 5 计划；630 已 APPROVE，其最终 11 块已在基线树里。630 只动 `truncate.go`/`recall.go` 与 `backend.go` 的 `read` 侧，与本计划的 `searchFile`/`ftsindex.go` 互不相交）
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树含 605/609/611/618/627/630 前置补丁）

## Owner decisions

审计发现 F18（两个缺陷都必须修，不许只修其一）。本计划把契约逐字定死，执行器不留二选一：

1. **mtime 精度提到纳秒，列与 SQL 字面量逐字不动（定死）**。
   - `pkg/memory/ftsindex.go` 新增私有 helper `func indexMtime(modTime time.Time) int64 { return modTime.UnixNano() }`；`sync` 的比较与 `replaceFileRows` 的 upsert 参数都用它——**唯一公式，两处调用**。
   - 纳秒值写进**既有** `mtime_unix` 列。三方言 schema 该列都是 64 位有符号整数（`pkg/state/schema.sql:613` `mtime_unix INTEGER NOT NULL`；`schema_mysql.sql:522` 与 `schema_postgres.sql:558` 均为 `BIGINT`），装得下 1970–2262 年的 UnixNano，**不需要**任何 schema/迁移改动。
   - `memIndexFilesSelectSQL`、`memIndexFileUpsertSQL`、`memFTSSearchSQL` 等 `dbx.SQL` 字面量**一个字节都不改**（列名列数不变）；`pkg/architecture/testdata/sqlite_sql_snapshot.json` 不在 In scope，本计划也**不需要**再生它。
   - **迁移行为（定死）**：升级前写下的行在 `mtime_unix` 里存的是整秒（`Unix()`），整秒与任何文件的 `UnixNano()` 都不相等（数学上唯一例外是 `Unix()==0 && UnixNano()==0`，即 mtime 恰好是 1970-01-01T00:00:00Z，实际不存在且相等时本来就无需重建），因此**升级后首次搜索会对每个文件触发一次重建**并把纳秒值写回；不需要迁移脚本，也不需要用户操作。
2. **live 复核的边界语义（定死）**：`searchFile` 收到的 index signal 只是**候选**，不是证据。
   - 新增私有 helper `func scanTerm(prepared, term string, visit func(begin, end int) bool)`，把 `MatchRanges` 内核里「在折叠文本中找整词」的那段循环**抽出来共用**（`MatchRanges` 改为调用它，公开行为与返回值逐字不变）。`foldedTextIndexed` 折叠、`wholeTerm` 判整词——**同一套语义，不许另写第二套匹配**。
   - 新增 `func termOccursIn(prepared, term string) bool`（`scanTerm` 命中即停）与 `func carriedTerms(prepared string, terms []string) []string`（保留 `terms` 里真正发生在该行的 term，**顺序不变、不去重**）。
   - `searchFile` 对每条有 signal 的行取 `prepared, _, _ := foldedTextIndexed(lines[index])`（**每行只折叠一次**），对每个 query 位置用 `shared := carriedTerms(prepared, signal.terms[position])` 取代原先的 `signal.terms[position]`：
     - `len(shared) == 0` → 该 query 不进 `MatchedQueries`、它的 term 不进 `MatchedTerms`；
     - 一条行里所有 query 的 `shared` 都为空 → **该行不产出 match**（不是产出一条没有 term 的空命中）；
     - 通过复核的 term 照旧 `dedupeStrings` 去重；`score` 仍是 index 给的 bm25（打分/排序/floor 语义不变）。
   - 复核按**当前 live 行文本**进行（`lines[index]`，即本次搜索刚从磁盘读到、即将随 `Content` 返回给读者的那一行），与索引是否已同步无关——`sync` 修好后它仍保留，作为陈旧/并发窗口的防线。
3. **三方言 SQL 是否动（逐字定死：不动）**。`dbx.SQL` 的三个臂全部原样保留，`pkg/architecture/testdata/sqlite_sql_snapshot.json` 不改；若执行时发现「不改 SQL 就过不了」→ `STOP 3`。
4. **公开契约不变**：`Backend.Search`、`SearchRequest`、`SearchResponse`、`SearchMatch` 的字段与 JSON tag 一律不动；`MatchedTerms` 的语义被收紧为「一定发生在 `Content` 里的整词」（这正是它注释里早已写明的语义）。

## Why this matters

`memories_search` 的记忆文件索引用「文件大小 + mtime」判断文件是否变了，而 mtime 只记到**秒**。同一秒内被改成**同样字节数**的文件（改一个词、改一个数字、替换一行等长文本——编辑器、脚本、模型写文件都会这样）会被索引当作没变：搜索仍按旧内容回答，旧词把这一行召回、新词召回不到它。更糟的是，索引说这行含旧词、而搜索返回的 `Content` 是磁盘上的新行，`matched_terms` 里就带着一个读者在文本里根本找不到的词（`MatchRanges` 一个区间都标不出，`pkg/cardview/render.go:1070` 的高亮因此落空）：模型被告知「这行命中了 X」，于是引用它、读它，而那一行里没有 X。修后：同秒等长重写会被当成变化而重建；任何命中都只声称它真正在返回的那一行里存在的整词，找不到的整词最多让该行少一次召回（诚实），绝不会造出一个不存在的命中。

## Root cause and evidence

两个缺陷串在同一条检索链上（行号均为基线树 `/private/tmp/memory-plans-gen/base/for-633` 实读；基线树 = `w1-src` + 605 + 609 + 611 + 618 + 627 + 630）。

### 缺陷一：`mtime_unix` 只记到秒，同秒等长重写被当作未变

1. `pkg/memory/backend.go:605`（`func (b Backend) search` 的 `WalkDir` 回调末尾）：
   `files = append(files, indexedFile{path: rel, content: string(data), size: info.Size(), modTime: info.ModTime()})` —— 同一趟读到的字节与 stat 一起交给索引。
2. `backend.go:611`：`signals, err := b.indexSignals(files, queries)`；`backend.go:1154` `func (b Backend) indexSignals` 先 `b.index.sync(ctx, b.Root, files)`（`backend.go:1156`）再 `b.index.signals(...)`（`:1159`）。
3. `pkg/memory/ftsindex.go:172`（`func (s *searchIndex) sync`）：
   `if known && prev.size == file.size && prev.mtime == file.modTime.Unix() && prev.revision == termsRevisionInForce() { continue }` —— 拿库里存的 `mtime_unix` 去比 `file.modTime` 的 **`Unix()`（整秒）**。
4. `ftsindex.go:266-267`（`func replaceFileRows`）：`tx.ExecContext(ctx, memIndexFileUpsertSQL.For(tx.Dialect()), root, file.path, file.size, file.modTime.Unix(), termsRevisionInForce(), firstRowid, lineCount)` —— 落库的也是 **`Unix()`（整秒）**。
5. 后果：文件在同一秒内被改写成**同样大小**的不同内容时，`prev.size == file.size` 成立、`prev.mtime == file.modTime.Unix()` 也成立、`terms_revision` 未变 → `continue`，**该文件的行不重建**，index 仍描述旧内容。
6. 症状：旧词仍能召回该行（并走缺陷二变成伪命中），新词搜不到它。

### 缺陷二：`searchFile` 直接信任 index signal 报告的 term

1. `ftsindex.go:279` `func (s *searchIndex) signals` 返回 `path → 行号 → lineSignal{terms: map[query位置][]string, score}`；`signal.terms` 是「查询的 term」与「索引行 `terms` 列里存的 term」的交集（`ftsindex.go:308-315`）。
2. `backend.go:623`：`for _, match := range searchFile(file.path, file.content, queries, signals[file.path])` —— `file.content` 是**本次刚从磁盘读到的 live 内容**，`signals[file.path]` 却来自索引的行记录。
3. `backend.go:938-955`（`func searchFile`，基线文本）：
   ```go
   		signal := signals[index+1]
   		if signal == nil {
   			continue
   		}
   		var matched []string
   		var terms []string
   		for position, query := range queries {
   			shared := signal.terms[position]
   			if len(shared) == 0 {
   				continue
   			}
   			matched = append(matched, query)
   			terms = append(terms, shared...)
   		}
   ```
   `signal.terms[position]` 被直接写进 `MatchedQueries`/`MatchedTerms`（`backend.go:961-966`），**全程没有看一眼 `lines[index]`**。
4. 症状：`SearchMatch.MatchedTerms` 里出现一个 `Content` 里不存在的 term。高亮路径 `pkg/cardview/render.go:1070` 拿 `match.MatchedTerms` 去标 `emphasizeMatches`，而 `MatchRanges`（`backend.go:1201`）在这个内容上给出**零区间**；模型拿到一条「命中」却没有可引用的词，读者在返回文本里也找不到它。
5. 触发面不止缺陷一：`sync` 与 `signals` 是两次独立的读（`backend.go:1156` 与 `:1159`，中间没有锁住文件的改写），文件在两次读之间被改写也会得到「索引说的行 ≠ 磁盘上的行」；所以即便缺陷一修好，这条复核仍必须保留。

### 复现（基线树实跑；探针在 `/private/tmp/for-633-a` 隔离树，跑完已删除）

探针做两件事：(a) 走真实 `Backend.Search`：`indexedBackend` 铺 `MEMORY.md = padded("stale alpha token\n")` + filler，先 `os.Chtimes` 钉到 `time.Unix(1_700_000_000, 100_000_000)`，搜 `stale`（索引落库）；再 `os.WriteFile` 写成 `padded("fresh omega token\n")`（**字节数与前者完全相同**）并 `os.Chtimes` 钉到 `time.Unix(1_700_000_000, 900_000_000)`（**同一秒**、纳秒不同）；随后分别搜 `stale` 与 `fresh`，并读索引行。(b) 直接调用 `searchFile` 喂一份可控 signal，看 `MatchedTerms` 与实际加亮区间数。基线代码输出原文：

```
=== RUN   TestProbeF18StaleIndexPseudoHit
    probe_f18_test.go:18: PROBE before rewrite: matches=1 terms=[stale] score=-6.586104
    probe_f18_test.go:32: PROBE after rewrite: size=5343 modUnix=1700000000 modUnixNano=1700000000900000000
    probe_f18_test.go:36: PROBE query=stale: line=1 terms=[stale] ranges=0 hasOldWord=false contentHead="fresh omega token"
    probe_f18_test.go:40: PROBE query=stale: total matches=1
    probe_f18_test.go:43: PROBE query=fresh: total matches=0
    probe_f18_test.go:49: PROBE index row: mtime_unix=1700000000 size=5343
=== RUN   TestProbeF18GhostSignal
    probe_f18_test.go:59: PROBE ghost: terms=[stale carried] queries=[stale carried] ranges=1
    probe_f18_test.go:63: PROBE ghost-only: matches=1
    probe_f18_test.go:65: PROBE ghost-only: terms=[stale] queries=[stale] ranges=0
--- PASS: TestProbeF18StaleIndexPseudoHit (0.42s)
--- PASS: TestProbeF18GhostSignal (0.00s)
```

读法（每一行都对应上面因果链的一环）：

- `modUnix=1700000000 modUnixNano=1700000000900000000`：**文件系统记录了纳秒**，同秒的两次写入 mtime 确实不同 → 排除「本机文件系统 mtime 粒度只有 1 秒」这一竞争解释；截断发生在我们代码里（`Unix()`）。
- `size=5343` 两次相同、`mtime_unix=1700000000`（整秒）：索引行是**这一趟 sync 写的**，而且比较后选择跳过 → 排除「索引根本没同步 / 事务没提交」。
- `query=stale: line=1 terms=[stale] ranges=0 hasOldWord=false contentHead="fresh omega token"`：**伪命中**——`MatchedTerms` 说 `stale`，`Content` 首行是 `fresh omega token`，`MatchRanges` 标不到任何区间。
- `query=fresh: total matches=0`：**陈旧索引**——磁盘上明明是新词，搜索召回不到。
- `ghost: terms=[stale carried] queries=[stale carried] ranges=1`：只靠 signal 时，一行里根本不存在的 `stale` 也被算进 `MatchedTerms`/`MatchedQueries`（`ranges=1` 只有 `carried` 标得出）；`ghost-only: matches=1 terms=[stale] ranges=0` 更极端：整条命中只声称一个标不出来的词 → 排除「伪命中只由缺陷一造成」这一解释，复核缺失本身就是缺陷。

### 同类路径排查（本计划范围外的同步确认）

- 全仓写/读 `mtime_unix` 的地方只有 `pkg/memory/ftsindex.go`：`grep -c 'mtime_unix' pkg/memory/ftsindex.go` = 9 行，**全部在 `dbx.SQL` 字面量里**（3 方言 SELECT 3 行 + 3 方言 upsert 各 2 行、共 6 行）；Go 侧的取值只有 `sync:172`（比较）与 `replaceFileRows:267`（落库参数）两处（它们写的是 `modTime.Unix()`，不含 `mtime_unix` 字样），改这两处即覆盖全部。
- `mtime` 字段只有 `indexedFile.modTime`（`ftsindex.go:127`）与 `storedFileState.mtime`（`:199`）。
- `signal.terms` 全仓只有 3 行：`ftsindex.go:312`/`:316`（写入与判空）与 `backend.go:949`（唯一的消费者，正是本计划要复核的点）。
- `searchFile` 在本计划之前只有一个调用点：`backend.go:623`（`grep -rn 'searchFile(' pkg --include=*.go` = 2 行 = 该调用 + `backend.go:938` 的定义）；本计划新增的 `TestSearchMatchClaimsOnlyTermsTheLineCarries` 是第二个调用点。
- 公开 helper `MatchRanges` 的调用方（`pkg/cardview/render.go`、TUI/web 高亮、`pkg/memory` 测试）只读它的返回值；把它内核抽成 `scanTerm` 不改变它的语义与返回（`## Steps` Step 3 的 `TestMatchRangesLocateTheTermsThatRecalledAMemory` / `TestMatchRangesKeepsADottedWordWhole` 回归钉住）。

## Current state

`pkg/memory/ftsindex.go`：FTS5 记忆检索索引（行表 `fb_memory_fts` 的建/删/查与每文件 `mtime_unix`/`terms_revision` 记账）。基线树实读摘录（`func` 签名锚点，行号仅作参考）：

`pkg/memory/ftsindex.go:38-42`（三方言 SELECT，**字面量不改**）：

```go
	memIndexFilesSelectSQL = dbx.SQL{
		SQLite:   `SELECT path, size, mtime_unix, terms_revision, first_rowid, line_count FROM fb_memory_index_files WHERE root = ?`,
		MySQL:    `SELECT path, size, mtime_unix, terms_revision, first_rowid, line_count FROM fb_memory_index_files WHERE root = ?`,
		Postgres: `SELECT path, size, mtime_unix, terms_revision, first_rowid, line_count FROM fb_memory_index_files WHERE root = $1`,
	}
```

`pkg/memory/ftsindex.go:66-73`（三方言 upsert，**字面量不改**；本计划只改它绑定的第 4 个参数）：

```go
	memIndexFileUpsertSQL = dbx.SQL{
		SQLite: `INSERT INTO fb_memory_index_files(root, path, size, mtime_unix, terms_revision, first_rowid, line_count) VALUES(?,?,?,?,?,?,?)
		 ON CONFLICT(root, path) DO UPDATE SET size = excluded.size, mtime_unix = excluded.mtime_unix, terms_revision = excluded.terms_revision, first_rowid = excluded.first_rowid, line_count = excluded.line_count`,
		MySQL: `INSERT INTO fb_memory_index_files(root, path, size, mtime_unix, terms_revision, first_rowid, line_count) VALUES(?,?,?,?,?,?,?)
		 ON DUPLICATE KEY UPDATE size = VALUES(size), mtime_unix = VALUES(mtime_unix), terms_revision = VALUES(terms_revision), first_rowid = VALUES(first_rowid), line_count = VALUES(line_count)`,
		Postgres: `INSERT INTO fb_memory_index_files(root, path, size, mtime_unix, terms_revision, first_rowid, line_count) VALUES($1,$2,$3,$4,$5,$6,$7)
		 ON CONFLICT(root, path) DO UPDATE SET size = excluded.size, mtime_unix = excluded.mtime_unix, terms_revision = excluded.terms_revision, first_rowid = excluded.first_rowid, line_count = excluded.line_count`,
	}
```

`pkg/memory/ftsindex.go:121-139`（`indexedFile`、`lineSignal`、`fileSignals`；Step 2 的块 4 在 `fileSignals` 之后插入 `indexMtime`）：

```go
// indexedFile is one file as the search walk read it: the bytes that were
// matched against, plus the stat the index uses to notice the next change.
type indexedFile struct {
	path    string
	content string
	size    int64
	modTime time.Time
}

// lineSignal is what the index knows about one line of one file: which of the
// call's queries share a term with it, which terms those were, and how relevant
// bm25 judged the line. terms is keyed by the query's position in the request.
type lineSignal struct {
	terms map[int][]string
	score float64
}

// fileSignals maps a 1-indexed line number to what the index knows about it.
type fileSignals map[int]*lineSignal
```

`pkg/memory/ftsindex.go:158-188`（`func (s *searchIndex) sync`，Step 2 的块 5 改第 172 行）：

```go
func (s *searchIndex) sync(ctx context.Context, root string, files []indexedFile) error {
	tx, err := dbx.BeginTx(ctx, s.db, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stored, err := storedFiles(ctx, tx, root)
	if err != nil {
		return err
	}
	present := make(map[string]struct{}, len(files))
	for _, file := range files {
		present[file.path] = struct{}{}
		prev, known := stored[file.path]
		if known && prev.size == file.size && prev.mtime == file.modTime.Unix() && prev.revision == termsRevisionInForce() {
			continue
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
	return tx.Commit()
}
```

`pkg/memory/ftsindex.go:255-269`（`func replaceFileRows` 尾段，Step 2 的块 6 改第 267 行）：

```go
	var lineCount int64
	for index, line := range textLines(file.content) {
		terms := searchTerms(line)
		if len(terms) == 0 {
			continue
		}
		if _, err := insert.ExecContext(ctx, firstRowid+lineCount, strings.Join(terms, " "), root, file.path, index+1); err != nil {
			return err
		}
		lineCount++
	}
	_, err = tx.ExecContext(ctx, memIndexFileUpsertSQL.For(tx.Dialect()),
		root, file.path, file.size, file.modTime.Unix(), termsRevisionInForce(), firstRowid, lineCount)
	return err
}
```

`pkg/memory/ftsindex.go:297-324`（`func (s *searchIndex) signals` 的扫描段：`signal.terms` 是查询 term 与索引行 term 的交集，本计划不动它）：

```go
	for rows.Next() {
		var path, terms string
		var line int
		var score float64
		if err := rows.Scan(&path, &line, &terms, &score); err != nil {
			return nil, err
		}
		present := map[string]struct{}{}
		for _, term := range strings.Fields(terms) {
			present[term] = struct{}{}
		}
		signal := &lineSignal{terms: map[int][]string{}, score: score}
		for index, wanted := range queryTerms {
			for _, term := range wanted {
				if _, hit := present[term]; hit {
					signal.terms[index] = append(signal.terms[index], term)
				}
			}
		}
		if len(signal.terms) == 0 {
			continue
		}
		if signals[path] == nil {
			signals[path] = fileSignals{}
		}
		signals[path][line] = signal
	}
	return signals, rows.Err()
```

`pkg/memory/backend.go`：记忆后端（walk/read/search/list 与线上的词匹配工具）。基线树实读摘录：

`pkg/memory/backend.go:598-629`（`func (b Backend) search` 的 walk 与 signal 消费段）：

```go
		info, infoErr := entry.Info()
		if infoErr != nil {
			if errors.Is(infoErr, fs.ErrNotExist) {
				return nil
			}
			return infoErr
		}
		files = append(files, indexedFile{path: rel, content: string(data), size: info.Size(), modTime: info.ModTime()})
		return nil
	})
	if err != nil {
		return SearchResponse{}, fmt.Errorf("I/O error while reading memories: %w", err)
	}
	signals, err := b.indexSignals(files, queries)
	if err != nil {
		return SearchResponse{}, err
	}
	// Each engine scores on its own scale, so each engine has its own floor;
	// the row sets they keep are the same (plan 212 §2.4).
	floor := minIndexRelevance(dbx.DialectOf(b.index.db))
	matches := make([]SearchMatch, 0)
	for _, file := range files {
		if !withinScope(file.path, scope) {
			continue
		}
		for _, match := range searchFile(file.path, file.content, queries, signals[file.path]) {
```

`pkg/memory/backend.go:935-969`（`func searchFile`，**缺陷二**的现场；Step 3 的块 8 在它的文档注释之前插入 `carriedTerms`，块 9 改文档注释末段与函数体）：

```go
// Every match records the terms that actually occur in it, which is what a
// surface highlights, and the relevance the index gave the line, which is what
// orders the results and decides what is too weak to return.
func searchFile(path, content string, queries []string, signals fileSignals) []SearchMatch {
	lines := textLines(content)
	var matches []SearchMatch
	for index := range lines {
		signal := signals[index+1]
		if signal == nil {
			continue
		}
		var matched []string
		var terms []string
		for position, query := range queries {
			shared := signal.terms[position]
			if len(shared) == 0 {
				continue
			}
			matched = append(matched, query)
			terms = append(terms, shared...)
		}
		if len(matched) == 0 {
			continue
		}
		contentStart := max(0, index-searchContextLines)
		contentEnd := min(len(lines), index+searchContextLines+1)
		matches = append(matches, SearchMatch{Path: path, MatchLineNumber: index + 1,
			ContentStartLineNumber: contentStart + 1,
			Content:                strings.Join(lines[contentStart:contentEnd], "\n"),
			MatchedQueries:         matched,
			MatchedTerms:           dedupeStrings(terms),
			score:                  signal.score})
	}
	return matches
}
```

`pkg/memory/backend.go:1201-1233`（`func MatchRanges`，Step 3 的块 7 把它的内层循环抽成 `scanTerm` 并新增 `termOccursIn`）：

```go
func MatchRanges(text string, terms []string) [][2]int {
	if text == "" || len(terms) == 0 {
		return nil
	}
	prepared, starts, ends := foldedTextIndexed(text)
	if prepared == "" {
		return nil
	}
	var ranges [][2]int
	for _, term := range terms {
		needle := strings.ToLower(strings.TrimSpace(term))
		if needle == "" {
			continue
		}
		for offset := 0; offset < len(prepared); {
			index := strings.Index(prepared[offset:], needle)
			if index < 0 {
				break
			}
			begin := offset + index
			end := begin + len(needle)
			if !wholeTerm(prepared, begin, end) {
				// Not this occurrence, but a later one may still stand on its
				// own, and it can begin before this one ends.
				offset = begin + 1
				continue
			}
			ranges = append(ranges, [2]int{starts[begin], ends[end-1]})
			offset = end
		}
	}
	return mergeRanges(ranges)
}
```

`pkg/memory/backend.go:1242-1254` 与 `:1259-1273`（`wholeTerm` 与 `foldedTextIndexed`，复核直接复用、不修改）：

```go
func wholeTerm(text string, begin, end int) bool {
	if wordRuneAt(text, begin) {
		if _, size := utf8.DecodeLastRuneInString(text[:begin]); size > 0 && wordRuneAt(text, begin-size) {
			return false
		}
	}
	if _, size := utf8.DecodeLastRuneInString(text[begin:end]); wordRuneAt(text, end-size) {
		if end < len(text) && wordRuneAt(text, end) {
			return false
		}
	}
	return true
}
```

```go
func foldedTextIndexed(value string) (string, []int, []int) {
	var prepared strings.Builder
	prepared.Grow(len(value))
	starts := make([]int, 0, len(value))
	ends := make([]int, 0, len(value))
	for index, char := range value {
		before := prepared.Len()
		prepared.WriteRune(unicode.ToLower(char))
		for written := prepared.Len() - before; written > 0; written-- {
			starts = append(starts, index)
			ends = append(ends, index+utf8.RuneLen(char))
		}
	}
	return prepared.String(), starts, ends
}
```

词切分语义（`pkg/memory/tokenize.go`，只读复用，不改）：

- `func searchTerms(text string) []string`（`tokenize.go:82`）：按 `splitWordRuns` 先把「拉丁字母/数字 + `_`/`-`/中间的 `.`」的整词取出（`chatibs_claw_client`、`read-only`、`8.4.5` 各是一个 term），余下交 `segmentRun` 按语言切词；全部小写去重。
- `func wordRuneAt(text string, index int) bool`（`tokenize.go:440`）：拉丁字母/数字与连接符（`_`、`-`、两侧都是词的 `.`）是 word rune；**汉字/假名/谚文不是 word rune**，所以 `wholeTerm` 对中日韩词不设边界约束（`MatchRanges` 的文档注释也这么写）。

schema（只读核对，不改）：`pkg/state/schema.sql:613` `mtime_unix INTEGER NOT NULL`；`pkg/state/schema_mysql.sql:522` 与 `pkg/state/schema_postgres.sql:558` 均 `mtime_unix BIGINT NOT NULL`，三边都是 64 位有符号整数。

测试 helper（`pkg/memory/ftsindex_test.go`，实读签名与行为；新测试直接用这些既有 fixture）：

- `const filler = "部署 流水线 构建 缓存 产物 校验 回滚 发布 灰度 观测\n" + ...`（3 行中文填充词，与任何测试查询不共享 term）。
- `func padded(body string) string`：`body + strings.Repeat(filler, 25)` —— 给语料垫底，让一个稀有词在 BM25 下有区分度。
- `func testSearchIndexDB(t *testing.T) *sql.DB`：`state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))`，`t.Cleanup` 里关库。
- `func indexedBackendWithDB(t *testing.T, files map[string]string) (Backend, *sql.DB)`、`func indexedBackend(t *testing.T, files map[string]string) Backend`、`func indexPathBackend(t *testing.T, db *sql.DB, files map[string]string) Backend`：在 `t.TempDir()/memories` 下写 `files`（自动补 `rollout_summaries/filler.md = strings.Repeat(filler, 30)`），返回 `New(root).WithSearchIndex(db)`。**注意**：它写文件用 `os.WriteFile`，不控制 mtime——新测试自己 `os.Chtimes`。
- `func searchAll(t *testing.T, b Backend, queries ...string) SearchResponse`：`b.Search(SearchRequest{Queries: queries, TopK: MaxSearchResults})`，出错 `t.Fatalf("search %v: %v", ...)`。
- `TestMain` 会覆盖 `FOREBRAIN_HOME` 并在可执行文件旁安装分词词典（`InstallDictionary`）；测试因此**真走中文分词**，不依赖外部 home。
- 参照模式：`TestSearchRebuildsRowsFromAnOlderTermsRevision`（`ftsindex_test.go:478`，改库里的行 → 断言重建）、`TestSearchIndexNeverAnswersForContentNoLongerOnDisk`（`:193`，改文件 → 断言召回变化，注释里明确写了「Size differs, so the change is visible whatever the filesystem's mtime granularity happens to be」——正是本计划要补的缺口）、`TestReindexingOneFileDropsOnlyItsOwnRows`（`:556`）。
- `pkg/memory/backend_test.go` 的 import 块目前有 `encoding/json`、`errors`、`fmt`、`os`、`path/filepath`、`sort`、`strings`、`testing`、`pkg/testkit`，**没有** `time`（Step 1 的块 2 加它）；`ftsindex_test.go` 已有 `time`（第 14 行）。
- 尾部锚点：`ftsindex_test.go` 的 `TestSearchRebuildsRowsFromAnOlderTermsRevision` 以 `t.Fatalf("stale rows were not rebuilt: %+v", response.Matches)` 收尾；`backend_test.go` 的末尾是 630 新增的 `TestReadReportsTheOmittedLineRange`，最后两行是 `t.Fatalf("line-window read = %#v", window)` 与 `}`。
- 既有 `MatchRanges` 断言：`TestMatchRangesLocateTheTermsThatRecalledAMemory`（`backend_test.go:430`，10 个子例）与 `TestMatchRangesKeepsADottedWordWhole`（`ftsindex_test.go:425`）——Step 3 抽 `scanTerm` 必须让它们原样通过。
- 项目约定：Go 侧 `gofmt` 干净是硬要求；Conventional Commits + `git commit -s`（DCO）+ footer `Executed-by: <UI footer 模型显示名>@<effort>`（须过 `scripts/check-commit-message.sh`）；注释用英文（沿用文件风格）；文案不用中点 `·`；命令里不写死主检出的绝对路径；测试与生产代码同包 `package memory`（可直接调 `searchFile`/`fileSignals` 等私有符号）；新增文件名最多 2 个下划线（本计划不新建文件，不受影响）。

## Commands you will need

设 `WT` 为派发方给你的 worktree 根（或你自己的隔离树根），`MAIN_CHECKOUT` 为主检出路径（派发方告知；命令里不要写死主检出的绝对路径）。

```bash
# worktree 准备（只在缺件时做一次）：Go 侧 go:embed 要 pkg/gateway/dist，third_party 取回件是软链（只补 libtokenizers 与 pdfium，别对 third_party/* 整体循环）
cd "$WT"
cp -R "$MAIN_CHECKOUT/pkg/gateway/dist/." pkg/gateway/dist/    # 覆盖 .gitkeep，补齐真实构建产物（缺它 ./pkg/architecture 的 TestWebBuildLoadsNoExternalAsset 会红）
for n in libtokenizers pdfium; do [ -e "third_party/$n" ] || ln -sfn "$MAIN_CHECKOUT/third_party/$n" "third_party/$n"; done
```

```bash
# Go 测试的公共环境前缀（每开一个新 shell 都要先跑一遍）
cd "$WT"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export FOREBRAIN_HOME="$(mktemp -d)"
```

| Purpose | Command | Expected on success |
| --- | --- | --- |
| 基线漂移检查 | `git status --porcelain -- pkg/memory/ftsindex.go pkg/memory/ftsindex_test.go pkg/memory/backend.go pkg/memory/backend_test.go` | 只列出本计划的 4 个文件（或空） |
| 锚点存在性 | 见下方「Step 0 锚点」代码块 | 每项计数与 Step 0 给的期望值一致 |
| 红态焦点（Step 1 后，`--upto-block 3`） | 用下方『全部 3 条新测试』那一行的正则，输出重定向到 `/tmp/f633.log` | `exit=1`；`grep -c '^--- PASS:' /tmp/f633.log` = `0`；`grep -c '^--- FAIL:' /tmp/f633.log` = `3`；`grep -c 'no tests to run' /tmp/f633.log` = `0`；含 Step 1 列出的三条断言原文 |
| Step 2 焦点（ftsindex 两条） | 用下方『ftsindex 两条新测试』那一行的正则 | `exit=0`；`--- PASS:` = `2`；`--- FAIL:` = `0`；`no tests to run` = `0` |
| Step 2 后三条一起（预期 2 绿 1 红） | 用下方『全部 3 条新测试』那一行的正则 | `exit=1`；`--- PASS:` = `2`；`--- FAIL:` = `1`（`TestSearchMatchClaimsOnlyTermsTheLineCarries`）；`no tests to run` = `0` |
| 绿态焦点（Step 3 后，Done criteria 用） | 用下方『全部 3 条新测试』那一行的正则 | `exit=0`；`--- PASS:` = `3`；`--- FAIL:` = `0`；`no tests to run` = `0` |
| 检索/索引既有测试回归 | 用下方『既有检索与索引测试』那一行的正则 | `exit=0`；`--- PASS:` = `12`；`--- FAIL:` = `0`；`no tests to run` = `0` |
| 整包回归 | `go test -tags fts5 ./pkg/memory -count=1` | `ok  github.com/forebrain-harness/forebrain-harness/pkg/memory`（实跑约 7–10s） |
| 消费方回归 | `go test -tags fts5 ./pkg/cardview ./pkg/tool -count=1` | 两个包都 `ok`（`MatchedTerms` 的消费方；实跑 `cardview` 约 0.3–0.6s、`tool` 约 33–36s） |
| 架构门禁（含 SQL 快照） | `go test -tags fts5 ./pkg/architecture -count=1` | `ok`（`TestSQLiteStatementsUnchanged`、`TestFileNamesHaveAtMostTwoUnderscores`、fan-out 预算全绿；实跑约 3s） |
| 格式化 | `gofmt -l pkg/memory/ftsindex.go pkg/memory/ftsindex_test.go pkg/memory/backend.go pkg/memory/backend_test.go` | 无输出（exit 0） |
| 静态检查 | `go vet -tags fts5 ./pkg/memory` | 无输出，exit 0 |

`-run` 正则统一放这里（**表格里不写带 `|` 的正则**）：

```
# 全部 3 条新测试（红态、绿态、Done criteria 用）
'^TestSearchRebuildsAFileRewrittenToTheSameSizeInTheSameSecond$|^TestSearchRebuildsARowStoredWithSecondPrecision$|^TestSearchMatchClaimsOnlyTermsTheLineCarries$'
# ftsindex 两条新测试（Step 2 焦点用）
'^TestSearchRebuildsAFileRewrittenToTheSameSizeInTheSameSecond$|^TestSearchRebuildsARowStoredWithSecondPrecision$'
# 既有检索与索引测试（回归用，12 条）
'^TestSearchIndexNeverAnswersForContentNoLongerOnDisk$|^TestSearchRebuildsRowsFromAnOlderTermsRevision$|^TestReindexingOneFileDropsOnlyItsOwnRows$|^TestConcurrentReindexesOfOneRootLeaveNoOrphanRows$|^TestMatchRangesLocateTheTermsThatRecalledAMemory$|^TestMatchRangesKeepsADottedWordWhole$|^TestSearchKeepsAnIdentifierWhole$|^TestSearchKeepsAHyphenatedWordWhole$|^TestSearchDoesNotAnswerAWordWithACompoundThatContainsIt$|^TestSearchKeepsADottedWordWhole$|^TestSearchRecallsAChineseMemoryThroughASharedWord$|^TestSearchDropsIndexRecallBelowTheRelevanceFloor$'
```

跑焦点测试的标准姿势（把 `<上面某一行的正则>` 换成实际正则）：

```bash
go test -tags fts5 ./pkg/memory -run '<上面某一行的正则>' -count=1 -v > /tmp/f633.log 2>&1
echo "exit=$?"
grep -c '^--- PASS:' /tmp/f633.log
grep -c '^--- FAIL:' /tmp/f633.log
grep -c 'no tests to run' /tmp/f633.log
```

（本计划**不需要**再生 `sqlite_sql_snapshot.json`、**不需要**前端/VS Code 依赖：不改 SQL 字面量、不改 `.ts`/`.vue`。`./pkg/gateway` 未列入回归：它依赖 `pkg/gateway/dist`，而本计划不改 gateway；若你想顺带跑它，先按上面 worktree 准备命令补 `dist`。禁止 `git stash`。）

## Scope

**In scope**（只许修改这些文件，4 个，不得增删）：

- `pkg/memory/ftsindex.go`
- `pkg/memory/ftsindex_test.go`
- `pkg/memory/backend.go`
- `pkg/memory/backend_test.go`

**Out of scope**（不要碰）：

- `plans/README.md` 与本计划文件 `plans/633-memory-fts-mtime-nanos-verify.md`（由 reviewer 维护）。
- `pkg/architecture/testdata/sqlite_sql_snapshot.json` 与 `pkg/architecture` 下任何文件（本计划不动 SQL 字面量，快照不需要再生；若你觉得必须改它 → `STOP 3`）。
- `pkg/state/schema.sql`、`schema_mysql.sql`、`schema_postgres.sql` 与任何迁移/`pkg/state` 文件（`mtime_unix` 已是 64 位整数，不改表结构）。
- `pkg/memory/tokenize.go`（`searchTerms`/`wordRuneAt`/`termsRevisionInForce` 只读复用，不改）。
- `pkg/memory/ftsindex.go` 里的 `dbx.SQL` 字面量（列名列数逐字不动；`memFTSSearchSQL` 的多行 SQL 同样不动）。
- `pkg/memory/truncate.go`、`pkg/memory/recall.go`、`pkg/memory/citation_backfill.go`、`pkg/tool/session_tools_test.go`（630 与 632 的地盘）；`pkg/memory/files.go`、`scope.go`、`store.go`、`pipeline.go` 等其它包内文件。
- `pkg/cardview`、`pkg/tool`、`pkg/tui`、`pkg/gateway`、`pkg/run`、`frontend`、`editors/vscode`（只作为回归对象，不改）。
- 公开契约：`Backend.Search`/`SearchRequest`/`SearchResponse`/`SearchMatch` 的字段与 JSON tag、`MatchRanges`/`MinIndexRelevance`/`TermsRevision` 的签名与语义、`minIndexRelevance` 的 floor 数值。
- 兄弟计划：630（`pkg/memory/truncate.go`/`recall.go`/`pkg/tool/session_tools_test.go`）、631（`recall-source-label-declared-range`：`pkg/tui`/前端）、632（`citation-backfill-gate-and-cas`：`pkg/memory/citation_backfill.go`/`recall.go`）、606（`turn-memory-reads-global-path`）与 609（`memory-backend-contracts-and-naming`，`backend.go` 的另一批契约）——本计划只碰 `backend.go` 的 `searchFile`/`MatchRanges`/`wholeTerm` 邻域与 `ftsindex.go` 的两处 mtime 取值。

## Git workflow

- 在派发方提供的 worktree（形如 `.worktrees/633-memory-fts-mtime-nanos-verify`）内工作，**不要自己创建 worktree**。
- 按逻辑单元提交，Conventional Commits：先 `test(memory): pin same-second index staleness and live term recheck`（Step 1 的红态测试可单独提交或与修复合并，由你按 worktree 状态决定），再 `fix(memory): keep index mtime in nanoseconds and recheck reported terms`。
- 提交一律 `git commit -s`（DCO），并带 footer `Executed-by: qkey/deepseek-flash@max`（必须能过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。
- **永不 push、永不 merge 到用户分支**；不要 `git stash`、不要 `git checkout --` 别人的改动。若派发简报要求留工作区不提交，按简报执行。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

在 worktree 根跑（期望值均已在基线树 `/private/tmp/memory-plans-gen/base/for-633` 实跑核对）：

```bash
cd "$WT"
git status --porcelain -- pkg/memory/ftsindex.go pkg/memory/ftsindex_test.go pkg/memory/backend.go pkg/memory/backend_test.go
grep -c 'func (s \*searchIndex) sync(' pkg/memory/ftsindex.go
grep -c 'prev.mtime == file.modTime.Unix()' pkg/memory/ftsindex.go
grep -c 'file.modTime.Unix()' pkg/memory/ftsindex.go
grep -c 'func replaceFileRows(' pkg/memory/ftsindex.go
grep -c 'func indexMtime(' pkg/memory/ftsindex.go
grep -c 'func searchFile(' pkg/memory/backend.go
grep -c '// searchFile finds the matches in one file.' pkg/memory/backend.go
grep -c 'func MatchRanges(text string, terms \[\]string) \[\]\[2\]int {' pkg/memory/backend.go
grep -c 'func foldedTextIndexed(' pkg/memory/backend.go
grep -c 'func wholeTerm(' pkg/memory/backend.go
grep -c 'shared := signal.terms\[position\]' pkg/memory/backend.go
grep -c 'func scanTerm(\|func termOccursIn(\|func carriedTerms(' pkg/memory/backend.go
grep -rn 'searchFile(' pkg --include=*.go | wc -l
grep -rn 'signal\.terms' pkg --include=*.go | wc -l
grep -c 'mtime_unix' pkg/memory/ftsindex.go
grep -rn 'indexMtime\|scanTerm\|termOccursIn\|carriedTerms' pkg --include=*.go | wc -l
grep -c 'func TestSearchRebuildsRowsFromAnOlderTermsRevision' pkg/memory/ftsindex_test.go
grep -c 'stale rows were not rebuilt' pkg/memory/ftsindex_test.go
grep -c 'func TestSearchRebuildsAFileRewrittenToTheSameSizeInTheSameSecond' pkg/memory/ftsindex_test.go
grep -c 'func TestSearchRebuildsARowStoredWithSecondPrecision' pkg/memory/ftsindex_test.go
grep -c '^	"time"$' pkg/memory/ftsindex_test.go
grep -c 'func TestMatchRangesLocateTheTermsThatRecalledAMemory' pkg/memory/backend_test.go
grep -c 'line-window read = %#v' pkg/memory/backend_test.go
grep -c 'func TestSearchMatchClaimsOnlyTermsTheLineCarries' pkg/memory/backend_test.go
grep -c '"time"' pkg/memory/backend_test.go
grep -c 'func TestSearch' pkg/memory/ftsindex_test.go
grep -c 'func Test' pkg/memory/backend_test.go
```

期望：

- `git status --porcelain -- <4 文件>`：空（或只有本计划自己的改动）。
- `func (s *searchIndex) sync(` = `1`；`prev.mtime == file.modTime.Unix()` = `1`；`file.modTime.Unix()` = `2`（`sync` 比较行 + `replaceFileRows` upsert 行，正好是要改的两处）；`func replaceFileRows(` = `1`；`func indexMtime(` = `0`（新 helper 尚不存在）。
- `func searchFile(` = `1`；`// searchFile finds the matches in one file.` = `1`；`func MatchRanges(text string, terms []string) [][2]int {` = `1`；`func foldedTextIndexed(` = `1`；`func wholeTerm(` = `1`；`shared := signal.terms[position]` = `1`（缺陷二那行）；`func scanTerm(|func termOccursIn(|func carriedTerms(` = `0`（三个新 helper 尚不存在）。
- `grep -rn 'searchFile(' pkg --include=*.go | wc -l` = `2`（`backend.go:623` 调用 + `:938` 定义）；`grep -rn 'signal\.terms' pkg --include=*.go | wc -l` = `3`（`ftsindex.go:312`、`:316`、`backend.go:949`）。
- `grep -c 'mtime_unix' pkg/memory/ftsindex.go` = `9`（**全部在 `dbx.SQL` 字面量里**；Go 侧两处取值写的是 `modTime.Unix()`，不含这个字样。改完后应仍是 9——`## Done criteria` 用它钉「SQL 字面量没动」）。
- `grep -rn 'indexMtime|scanTerm|termOccursIn|carriedTerms' pkg --include=*.go | wc -l` = `0`（四个新符号都不存在）。
- `func TestSearchRebuildsRowsFromAnOlderTermsRevision` = `1`；`stale rows were not rebuilt` = `1`（块 1 的 append 锚点唯一）；`func TestSearchRebuildsAFileRewrittenToTheSameSizeInTheSameSecond` = `0`；`func TestSearchRebuildsARowStoredWithSecondPrecision` = `0`；ftsindex_test.go 里 `^	"time"$` = `1`（已 import）。
- `func TestMatchRangesLocateTheTermsThatRecalledAMemory` = `1`；`line-window read = %#v` = `1`（块 3 的 append 锚点唯一，属于 630 的 `TestReadReportsTheOmittedLineRange`）；`func TestSearchMatchClaimsOnlyTermsTheLineCarries` = `0`；`"time"` in backend_test.go = `0`（还没 import）；`func TestSearch` in ftsindex_test.go = `14`；`func Test` in backend_test.go = `27`。
- 再逐段对照 `## Current state` 的摘录（`memIndexFilesSelectSQL`/`memIndexFileUpsertSQL`、`indexedFile`/`lineSignal`/`fileSignals`、`sync`、`replaceFileRows` 尾段、`signals` 扫描段、`search` 的 walk 与 signal 消费段、`searchFile`、`MatchRanges`、`wholeTerm`、`foldedTextIndexed`）。**内容**不符 → `STOP 1`；`mtime_unix` 的列名或列数与摘录不符 → `STOP 3`。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

三条新测试只使用**现有** API（`indexedBackend`/`searchAll`/`os.Chtimes`/`searchFile`/`MatchRanges`/`dbx.Rebind`），所以修复前是「编译通过 + 断言失败」，不是 build failed。本步结束后累计补丁块数 = **3**（`K_red = 3`；用 `python3 /tmp/memory-plans-gen/replay.py --plan <本计划绝对路径> --tree <干净副本> --upto-block 3` 回放到这里应为红）。

块 1：在 `pkg/memory/ftsindex_test.go` 的 `TestSearchRebuildsRowsFromAnOlderTermsRevision` 结尾之后追加两条回归测试（同秒等长重写必须重建；旧秒值行必须一次性重建把纳秒写回）。

<!-- EDIT pkg/memory/ftsindex_test.go -->
Find:
```go
	response := searchAll(t, b, "chatibs_claw_client")
	if len(response.Matches) != 1 || response.Matches[0].MatchLineNumber != 1 {
		t.Fatalf("stale rows were not rebuilt: %+v", response.Matches)
	}
}
```
Replace:
```go
	response := searchAll(t, b, "chatibs_claw_client")
	if len(response.Matches) != 1 || response.Matches[0].MatchLineNumber != 1 {
		t.Fatalf("stale rows were not rebuilt: %+v", response.Matches)
	}
}

// A file rewritten to the same length inside the same second keeps its size
// and its second, and only the finer clock tells the two versions apart.
//
// Measured in seconds, the index took the file for unchanged and went on
// answering for the version that was gone: the line came back under the word
// it no longer said, and the word it now says recalled nothing. Both mtimes
// are pinned, so the rewrite lands inside one second on every run instead of
// depending on how fast the test runs.
func TestSearchRebuildsAFileRewrittenToTheSameSizeInTheSameSecond(t *testing.T) {
	b := indexedBackend(t, map[string]string{"MEMORY.md": padded("stale alpha token\n")})
	path := filepath.Join(b.Root, "MEMORY.md")
	before := time.Unix(1_700_000_000, 100_000_000)
	if err := os.Chtimes(path, before, before); err != nil {
		t.Fatal(err)
	}
	if got := len(searchAll(t, b, "stale").Matches); got != 1 {
		t.Fatalf("matches=%d, want the line before the rewrite", got)
	}
	if err := os.WriteFile(path, []byte(padded("fresh omega token\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	after := time.Unix(1_700_000_000, 900_000_000)
	if err := os.Chtimes(path, after, after); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.ModTime().Unix() != before.Unix() {
		t.Fatalf("the fixture left the second: modTime=%v, want the second of %v", info.ModTime(), before)
	}
	response := searchAll(t, b, "fresh")
	if len(response.Matches) != 1 {
		t.Fatalf("matches=%d, want the rewritten line recalled by the word it now says", len(response.Matches))
	}
	match := response.Matches[0]
	if match.MatchLineNumber != 1 || len(match.MatchedTerms) != 1 || match.MatchedTerms[0] != "fresh" {
		t.Fatalf("match = %+v, want line 1 recalled by fresh", match)
	}
	if got := len(searchAll(t, b, "stale").Matches); got != 0 {
		t.Fatalf("matches=%d, want the word the line no longer says to recall nothing", got)
	}
}

// A row written before the index kept nanoseconds carries the file's whole
// second in mtime_unix. Whole seconds equal no file's nanoseconds, so the next
// search re-indexes that file once and records the value it now compares by —
// the store migrates itself, with no schema change and no migration step.
func TestSearchRebuildsARowStoredWithSecondPrecision(t *testing.T) {
	db := testSearchIndexDB(t)
	root := filepath.Join(t.TempDir(), "memories")
	if err := os.MkdirAll(filepath.Join(root, "rollout_summaries"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "rollout_summaries", "paths.md")
	if err := os.WriteFile(path, []byte(padded("cwd: /srv/chatibs_claw_client\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	modTime := time.Unix(1_700_000_000, 500_000_000)
	if err := os.Chtimes(path, modTime, modTime); err != nil {
		t.Fatal(err)
	}
	b := New(root).WithSearchIndex(db)
	searchAll(t, b, "chatibs_claw_client")

	// Put the row back the way an older version left it: the whole second.
	if _, err := db.Exec(dbx.Rebind(dbx.DialectOf(db),
		`UPDATE fb_memory_index_files SET mtime_unix = ? WHERE path = 'rollout_summaries/paths.md'`), modTime.Unix()); err != nil {
		t.Fatal(err)
	}
	searchAll(t, b, "chatibs_claw_client")
	var stored int64
	if err := db.QueryRow(`SELECT mtime_unix FROM fb_memory_index_files WHERE path = 'rollout_summaries/paths.md'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != modTime.UnixNano() {
		t.Fatalf("mtime_unix = %d, want the nanoseconds %d: a row carrying whole seconds was not rebuilt", stored, modTime.UnixNano())
	}
}
```

块 2：给 `pkg/memory/backend_test.go` 的 import 块加 `"time"`（`os.Chtimes` 要用；gofmt 分组：它属于 stdlib 块，排在 `"testing"` 之后）。

<!-- EDIT pkg/memory/backend_test.go -->
Find:
```go
	"sort"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/testkit"
```
Replace:
```go
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/testkit"
```

块 3：在 `pkg/memory/backend_test.go` 末尾（630 的 `TestReadReportsTheOmittedLineRange` 之后）追加 live 复核回归测试：可控 signal 的伪命中 + 真实索引的同秒等长重写路径。

<!-- EDIT pkg/memory/backend_test.go -->
Find:
```go
	if !window.Truncated || window.Content != "realfileline_1\nrealfileline_2\n" || window.OmittedFromLine != 0 {
		t.Fatalf("line-window read = %#v", window)
	}
}
```
Replace:
```go
	if !window.Truncated || window.Content != "realfileline_1\nrealfileline_2\n" || window.OmittedFromLine != 0 {
		t.Fatalf("line-window read = %#v", window)
	}
}

// A match may only report the terms the line it returns really carries.
//
// The index recalls a line; the line is what the reader is shown, and a
// surface marks MatchedTerms in it. When the index describes a version of the
// file that is no longer on disk, the term it reports is not in the text at
// all: the line comes back as an answer to a word nobody can find in it.
func TestSearchMatchClaimsOnlyTermsTheLineCarries(t *testing.T) {
	// A signal is a claim about a line: it reports two terms, and the live
	// line carries one of them.
	live := "the carried word stands alone\n"
	signals := fileSignals{
		1: &lineSignal{terms: map[int][]string{0: {"stale"}, 1: {"carried"}}, score: -3},
	}
	matches := searchFile("rollout_summaries/note.md", live, []string{"stale", "carried"}, signals)
	if len(matches) != 1 {
		t.Fatalf("matches=%d, want the one line that carries a term: %+v", len(matches), matches)
	}
	match := matches[0]
	if got := match.MatchedTerms; len(got) != 1 || got[0] != "carried" {
		t.Fatalf("matched terms = %q, want only the word the line carries", got)
	}
	if got := match.MatchedQueries; len(got) != 1 || got[0] != "carried" {
		t.Fatalf("matched queries = %q, want only the query the line answers", got)
	}
	ghost := fileSignals{1: &lineSignal{terms: map[int][]string{0: {"stale"}}, score: -3}}
	if got := searchFile("rollout_summaries/note.md", live, []string{"stale"}, ghost); len(got) != 0 {
		t.Fatalf("matches=%+v, want none: the line carries no term the signal reports", got)
	}
	// The term has to be a whole word of the line, not a piece of one: a line
	// that writes read_file does not answer a request for read, and a match
	// claiming it would name a word no surface can mark there.
	compound := "read_file only\n"
	substring := fileSignals{1: &lineSignal{terms: map[int][]string{0: {"read"}}, score: -3}}
	if got := searchFile("rollout_summaries/note.md", compound, []string{"read"}, substring); len(got) != 0 {
		t.Fatalf("matches=%+v, want none: read is a piece of read_file, not a word of the line", got)
	}

	// The same defect through the real index: a file rewritten to the same
	// length inside the same second leaves rows for the version it used to be.
	b := indexedBackend(t, map[string]string{"MEMORY.md": padded("stale alpha token\n")})
	path := filepath.Join(b.Root, "MEMORY.md")
	before := time.Unix(1_700_000_000, 100_000_000)
	if err := os.Chtimes(path, before, before); err != nil {
		t.Fatal(err)
	}
	if got := len(searchAll(t, b, "stale").Matches); got != 1 {
		t.Fatalf("matches=%d, want the line before the rewrite", got)
	}
	if err := os.WriteFile(path, []byte(padded("fresh omega token\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	after := time.Unix(1_700_000_000, 900_000_000)
	if err := os.Chtimes(path, after, after); err != nil {
		t.Fatal(err)
	}
	for _, match := range searchAll(t, b, "stale").Matches {
		if len(MatchRanges(match.Content, match.MatchedTerms)) == 0 {
			t.Fatalf("match at line %d claims terms %q the text it returns does not carry: %q",
				match.MatchLineNumber, match.MatchedTerms, match.Content)
		}
	}
}
```

**Verify**（预期**失败**；`K_red = 3`）。先确认本步结束后累计补丁块数 = 3，再跑上面『全部 3 条新测试』的正则：

```bash
go test -tags fts5 ./pkg/memory -run '^TestSearchRebuildsAFileRewrittenToTheSameSizeInTheSameSecond$|^TestSearchRebuildsARowStoredWithSecondPrecision$|^TestSearchMatchClaimsOnlyTermsTheLineCarries$' -count=1 -v > /tmp/f633-red.log 2>&1
echo "exit=$?"; grep -c '^--- PASS:' /tmp/f633-red.log; grep -c '^--- FAIL:' /tmp/f633-red.log; grep -c 'no tests to run' /tmp/f633-red.log
```

预期输出：`exit=1`、`--- PASS:` = `0`、`--- FAIL:` = `3`、`no tests to run` = `0`，并含三条断言原文（以下为基线树上作者实跑 `--upto-block 3` 的原文，行号以你的树为准）：

```
=== RUN   TestSearchMatchClaimsOnlyTermsTheLineCarries
    backend_test.go:1044: matched terms = ["stale" "carried"], want only the word the line carries
--- FAIL: TestSearchMatchClaimsOnlyTermsTheLineCarries (0.00s)
=== RUN   TestSearchRebuildsAFileRewrittenToTheSameSizeInTheSameSecond
    ftsindex_test.go:538: matches=0, want the rewritten line recalled by the word it now says
--- FAIL: TestSearchRebuildsAFileRewrittenToTheSameSizeInTheSameSecond (0.45s)
=== RUN   TestSearchRebuildsARowStoredWithSecondPrecision
    ftsindex_test.go:581: mtime_unix = 1700000000, want the nanoseconds 1700000000500000000: a row carrying whole seconds was not rebuilt
--- FAIL: TestSearchRebuildsARowStoredWithSecondPrecision (0.01s)
```

若出现 `build failed`、`[no tests to run]` 或 `--- FAIL:` 不是 3，按 `STOP 7` 停止并附原始输出（不要为了让测试变绿去改测试断言）。

说明：本步的红态证明的是**三条测试函数都红**。`TestSearchMatchClaimsOnlyTermsTheLineCarries` 里「整词不是子串」那段断言（`read_file only` + signal `read` 必须 0 条 match）与前两条断言在同一个测试函数内、排在它们之后，红态时函数在前面那条断言（`matched terms = ...`）就已经 `t.Fatalf` 停下，所以红态计数不会因它增加 1；它的失效由 mutation 反证钉住（把复核降级成 `strings.Contains` → 该断言变红，见 `## 评审记录`），不是靠红态计数证明。

### Step 2: 把索引的 mtime 精度提到纳秒（`pkg/memory/ftsindex.go`，3 个块）

块 4：在 `fileSignals` 类型之后、`sync` 的文档注释之前插入 `indexMtime`（唯一的时间公式 + 迁移说明）。

<!-- EDIT pkg/memory/ftsindex.go -->
Find:
```go
// fileSignals maps a 1-indexed line number to what the index knows about it.
type fileSignals map[int]*lineSignal
```
Replace:
```go
// fileSignals maps a 1-indexed line number to what the index knows about it.
type fileSignals map[int]*lineSignal

// indexMtime is the modification time the index records for a file and
// compares on the next sync: the time in nanoseconds, not in seconds.
//
// A second is not enough to notice a rewrite. A file rewritten to the same
// length inside the same second keeps both the size the index recorded and
// the second, and the index went on answering for the version that was gone.
// The column has always held a whole integer, so the nanoseconds go there
// unchanged; a row an older version wrote carries the second instead, which no
// file's nanoseconds can equal, so that file is re-indexed once on the next
// search and the store migrates itself.
func indexMtime(modTime time.Time) int64 {
	return modTime.UnixNano()
}
```

块 5：`sync` 的比较改用 `indexMtime`。

<!-- EDIT pkg/memory/ftsindex.go -->
Find:
```go
		if known && prev.size == file.size && prev.mtime == file.modTime.Unix() && prev.revision == termsRevisionInForce() {
```
Replace:
```go
		if known && prev.size == file.size && prev.mtime == indexMtime(file.modTime) && prev.revision == termsRevisionInForce() {
```

块 6：`replaceFileRows` 落库的值改用 `indexMtime`（绑定参数，SQL 字面量不动）。

<!-- EDIT pkg/memory/ftsindex.go -->
Find:
```go
	_, err = tx.ExecContext(ctx, memIndexFileUpsertSQL.For(tx.Dialect()),
		root, file.path, file.size, file.modTime.Unix(), termsRevisionInForce(), firstRowid, lineCount)
```
Replace:
```go
	_, err = tx.ExecContext(ctx, memIndexFileUpsertSQL.For(tx.Dialect()),
		root, file.path, file.size, indexMtime(file.modTime), termsRevisionInForce(), firstRowid, lineCount)
```

**Verify**（本步结束后累计块数 = **6**）。先跑 ftsindex 两条新测试（预期全绿），再跑三条一起（预期 2 绿 1 红——`searchFile` 还没加复核）：

```bash
go test -tags fts5 ./pkg/memory -run '^TestSearchRebuildsAFileRewrittenToTheSameSizeInTheSameSecond$|^TestSearchRebuildsARowStoredWithSecondPrecision$' -count=1 -v > /tmp/f633-s2a.log 2>&1
echo "exit=$?"; grep -c '^--- PASS:' /tmp/f633-s2a.log; grep -c '^--- FAIL:' /tmp/f633-s2a.log; grep -c 'no tests to run' /tmp/f633-s2a.log
go test -tags fts5 ./pkg/memory -run '^TestSearchRebuildsAFileRewrittenToTheSameSizeInTheSameSecond$|^TestSearchRebuildsARowStoredWithSecondPrecision$|^TestSearchMatchClaimsOnlyTermsTheLineCarries$' -count=1 -v > /tmp/f633-s2b.log 2>&1
echo "exit=$?"; grep -c '^--- PASS:' /tmp/f633-s2b.log; grep -c '^--- FAIL:' /tmp/f633-s2b.log; grep -c 'no tests to run' /tmp/f633-s2b.log
```

预期：第一条 `exit=0`、`--- PASS:` = `2`、`--- FAIL:` = `0`、`no tests to run` = `0`；第二条 `exit=1`、`--- PASS:` = `2`、`--- FAIL:` = `1`（`TestSearchMatchClaimsOnlyTermsTheLineCarries`，断言仍是 `matched terms = ["stale" "carried"], want only the word the line carries`）、`no tests to run` = `0`。

### Step 3: `searchFile` 按 live 行复核 index 报告的 term（`pkg/memory/backend.go`，3 个块）

块 7：把 `MatchRanges` 的内层整词扫描抽成 `scanTerm`，并新增 `termOccursIn`（同一套折叠与边界规则，`MatchRanges` 的行为与返回不变）。

<!-- EDIT pkg/memory/backend.go -->
Find:
```go
func MatchRanges(text string, terms []string) [][2]int {
	if text == "" || len(terms) == 0 {
		return nil
	}
	prepared, starts, ends := foldedTextIndexed(text)
	if prepared == "" {
		return nil
	}
	var ranges [][2]int
	for _, term := range terms {
		needle := strings.ToLower(strings.TrimSpace(term))
		if needle == "" {
			continue
		}
		for offset := 0; offset < len(prepared); {
			index := strings.Index(prepared[offset:], needle)
			if index < 0 {
				break
			}
			begin := offset + index
			end := begin + len(needle)
			if !wholeTerm(prepared, begin, end) {
				// Not this occurrence, but a later one may still stand on its
				// own, and it can begin before this one ends.
				offset = begin + 1
				continue
			}
			ranges = append(ranges, [2]int{starts[begin], ends[end-1]})
			offset = end
		}
	}
	return mergeRanges(ranges)
}
```
Replace:
```go
func MatchRanges(text string, terms []string) [][2]int {
	if text == "" || len(terms) == 0 {
		return nil
	}
	prepared, starts, ends := foldedTextIndexed(text)
	if prepared == "" {
		return nil
	}
	var ranges [][2]int
	for _, term := range terms {
		scanTerm(prepared, term, func(begin, end int) bool {
			ranges = append(ranges, [2]int{starts[begin], ends[end-1]})
			return true
		})
	}
	return mergeRanges(ranges)
}

// scanTerm visits every occurrence of term in folded text that stands as a
// whole word — the boundary wholeTerm draws — and stops when visit returns
// false.
//
// It is the one place a term is looked for in text, so a word is claimed for
// a line exactly when a surface would mark it there: highlighting a match and
// deciding whether the line still carries what the index reports about it are
// the same scan.
func scanTerm(prepared, term string, visit func(begin, end int) bool) {
	needle := strings.ToLower(strings.TrimSpace(term))
	if prepared == "" || needle == "" {
		return
	}
	for offset := 0; offset < len(prepared); {
		index := strings.Index(prepared[offset:], needle)
		if index < 0 {
			return
		}
		begin := offset + index
		end := begin + len(needle)
		if !wholeTerm(prepared, begin, end) {
			// Not this occurrence, but a later one may still stand on its
			// own, and it can begin before this one ends.
			offset = begin + 1
			continue
		}
		if !visit(begin, end) {
			return
		}
		offset = end
	}
}

// termOccursIn reports whether folded text carries term as a whole word.
func termOccursIn(prepared, term string) bool {
	found := false
	scanTerm(prepared, term, func(int, int) bool {
		found = true
		return false
	})
	return found
}
```

块 8：在 `searchFile` 的文档注释之前插入 `carriedTerms`（本行只保留通过 live 复核的 term）。

<!-- EDIT pkg/memory/backend.go -->
Find:
```go
// searchFile finds the matches in one file.
```
Replace:
```go
// carriedTerms keeps the terms of a line's index signal that the line really
// carries, folded and boundary-checked by the rules the index cuts by and a
// surface marks highlights with.
//
// A signal is the index's claim about a line, and the index may describe a
// version of the file that is no longer on disk — a rewrite inside one second,
// or one the sync has not reached yet. The line itself is the evidence: a
// match may only report the words that occur in the text it returns.
func carriedTerms(prepared string, terms []string) []string {
	var carried []string
	for _, term := range terms {
		if termOccursIn(prepared, term) {
			carried = append(carried, term)
		}
	}
	return carried
}

// searchFile finds the matches in one file.
```

块 9：`searchFile` 改用 `carriedTerms` 复核（每行只折叠一次），并把这次收紧写进它的文档注释。

<!-- EDIT pkg/memory/backend.go -->
Find:
```go
// Every match records the terms that actually occur in it, which is what a
// surface highlights, and the relevance the index gave the line, which is what
// orders the results and decides what is too weak to return.
func searchFile(path, content string, queries []string, signals fileSignals) []SearchMatch {
	lines := textLines(content)
	var matches []SearchMatch
	for index := range lines {
		signal := signals[index+1]
		if signal == nil {
			continue
		}
		var matched []string
		var terms []string
		for position, query := range queries {
			shared := signal.terms[position]
			if len(shared) == 0 {
				continue
			}
			matched = append(matched, query)
			terms = append(terms, shared...)
		}
```
Replace:
```go
// Every match records the terms that actually occur in it, which is what a
// surface highlights, and the relevance the index gave the line, which is what
// orders the results and decides what is too weak to return. A term the index
// reports is a candidate only: it is recorded when the line coming back still
// carries it, so an index that lags the file can never hand a surface a word
// the reader cannot find in the text.
func searchFile(path, content string, queries []string, signals fileSignals) []SearchMatch {
	lines := textLines(content)
	var matches []SearchMatch
	for index := range lines {
		signal := signals[index+1]
		if signal == nil {
			continue
		}
		var matched []string
		var terms []string
		prepared, _, _ := foldedTextIndexed(lines[index])
		for position, query := range queries {
			shared := carriedTerms(prepared, signal.terms[position])
			if len(shared) == 0 {
				continue
			}
			matched = append(matched, query)
			terms = append(terms, shared...)
		}
```

**Verify**（本步结束后累计块数 = **9** = 全部补丁块；`K_red` 仍是 `3`）。按顺序实跑并逐条核对：

```bash
gofmt -l pkg/memory/ftsindex.go pkg/memory/ftsindex_test.go pkg/memory/backend.go pkg/memory/backend_test.go
go vet -tags fts5 ./pkg/memory
go test -tags fts5 ./pkg/memory -run '^TestSearchRebuildsAFileRewrittenToTheSameSizeInTheSameSecond$|^TestSearchRebuildsARowStoredWithSecondPrecision$|^TestSearchMatchClaimsOnlyTermsTheLineCarries$' -count=1 -v > /tmp/f633-green.log 2>&1
echo "exit=$?"; grep -c '^--- PASS:' /tmp/f633-green.log; grep -c '^--- FAIL:' /tmp/f633-green.log; grep -c 'no tests to run' /tmp/f633-green.log
go test -tags fts5 ./pkg/memory -run '^TestSearchIndexNeverAnswersForContentNoLongerOnDisk$|^TestSearchRebuildsRowsFromAnOlderTermsRevision$|^TestReindexingOneFileDropsOnlyItsOwnRows$|^TestConcurrentReindexesOfOneRootLeaveNoOrphanRows$|^TestMatchRangesLocateTheTermsThatRecalledAMemory$|^TestMatchRangesKeepsADottedWordWhole$|^TestSearchKeepsAnIdentifierWhole$|^TestSearchKeepsAHyphenatedWordWhole$|^TestSearchDoesNotAnswerAWordWithACompoundThatContainsIt$|^TestSearchKeepsADottedWordWhole$|^TestSearchRecallsAChineseMemoryThroughASharedWord$|^TestSearchDropsIndexRecallBelowTheRelevanceFloor$' -count=1 -v > /tmp/f633-regr.log 2>&1
echo "exit=$?"; grep -c '^--- PASS:' /tmp/f633-regr.log; grep -c '^--- FAIL:' /tmp/f633-regr.log; grep -c 'no tests to run' /tmp/f633-regr.log
go test -tags fts5 ./pkg/memory -count=1
go test -tags fts5 ./pkg/cardview ./pkg/tool -count=1
go test -tags fts5 ./pkg/architecture -count=1
```

预期：`gofmt -l` 无输出；`go vet` 无输出 exit 0；焦点 `exit=0`、`--- PASS:` = `3`、`--- FAIL:` = `0`、`no tests to run` = `0`（`TestSearchRebuildsAFileRewrittenToTheSameSizeInTheSameSecond`、`TestSearchRebuildsARowStoredWithSecondPrecision`、`TestSearchMatchClaimsOnlyTermsTheLineCarries`）；既有一组 `exit=0`、`--- PASS:` = `12`、`--- FAIL:` = `0`、`no tests to run` = `0`；整包 `ok  github.com/forebrain-harness/forebrain-harness/pkg/memory`；`./pkg/cardview` 与 `./pkg/tool` 都 `ok`；`./pkg/architecture` `ok`（`TestSQLiteStatementsUnchanged` 绿 = SQL 字面量确实没动）。

## Test plan

三条新测试（都在本计划 In scope 的测试文件里，均为 `package memory` 内部测试，`-run` 用上面的精确正则锚定）：

1. `TestSearchRebuildsAFileRewrittenToTheSameSizeInTheSameSecond`（`pkg/memory/ftsindex_test.go`）——**缺陷一的行为回归**。
   - 正常路径：`indexedBackend` 铺 `MEMORY.md = padded("stale alpha token\n")` + filler；`os.Chtimes` 钉到 `time.Unix(1_700_000_000, 100_000_000)`；搜 `stale` 命中 1 条（同时把索引写进库）。
   - 缺陷触发：`os.WriteFile` 改成 `padded("fresh omega token\n")`（字节数与前者**完全相同**：首行都是 17 字节），`os.Chtimes` 钉到 `time.Unix(1_700_000_000, 900_000_000)`（**同一秒**、纳秒不同）。中间插一条 `info.ModTime().Unix() != before.Unix()` 的夹具断言：mtime 的秒必须相等，否则这条测试根本没构造出缺陷（这是对夹具的自检，不是对缺陷的放宽）。
   - 断言：搜 `fresh` 必须命中 1 条、`MatchLineNumber == 1`、`MatchedTerms == ["fresh"]`；搜 `stale` 必须 0 条。修复前第一条断言即失败（`matches=0, ...`）。
   - 确定性：不依赖 `time.Sleep`，两次 `os.Chtimes` 把时间钉死；文件系统粒度再粗也只会让 `Unix()` 相等（正是缺陷条件），不会让测试偶发通过或偶发失败（极粗粒度下若纳秒被截掉，`ModTime().Unix()` 仍等于 1_700_000_000，且修复后比较的是 `UnixNano()`：若某文件系统真的丢纳秒，这条测试会报「fresh 没召回」——那是真实的环境不满足，按 `STOP 7` 上报；夹具自身那句 `the fixture left the second` 报出时按 `STOP 8` 上报。本机与 CI 的 APFS/ext4/NTFS 都保留纳秒，作者在此环境已实跑通过）。
2. `TestSearchRebuildsARowStoredWithSecondPrecision`（`pkg/memory/ftsindex_test.go`）——**迁移行为回归**。
   - 正常路径：`testSearchIndexDB` + 手写 `rollout_summaries/paths.md = padded("cwd: /srv/chatibs_claw_client\n")`，`os.Chtimes` 钉到 `time.Unix(1_700_000_000, 500_000_000)`；`New(root).WithSearchIndex(db)`；先搜一次（索引写纳秒）。
   - 缺陷触发：用 SQL 把该行 `mtime_unix` 改回 `modTime.Unix()`（模拟升级前落下的整秒行）。
   - 断言：再搜一次之后，`SELECT mtime_unix ...` 必须等于 `modTime.UnixNano()`（= 1700000000500000000）。修复前该行被当作未变（整秒等于整秒）→ 仍是 1700000000 → 失败。参照模式：同文件的 `TestSearchRebuildsRowsFromAnOlderTermsRevision`（同样是用 SQL 把库改回旧版本的样子，再断言重建）。
   - 边界：这条测试同时钉住「旧行不会被误判为当前」，也就是「旧库一次性重建」这条迁移契约。
3. `TestSearchMatchClaimsOnlyTermsTheLineCarries`（`pkg/memory/backend_test.go`）——**缺陷二的直接回归 + 端到端防线**。
   - 可控 signal 路径：`live = "the carried word stands alone\n"`，构造 `fileSignals{1: &lineSignal{terms: map[int][]string{0: {"stale"}, 1: {"carried"}}, score: -3}}`，查 `["stale", "carried"]`。断言：恰好 1 条 match；`MatchedTerms == ["carried"]`；`MatchedQueries == ["carried"]`（查询 `stale` 没有任何通过复核的 term，不许进 `MatchedQueries`）。再喂只有 `stale` 的 ghost signal，断言 0 条 match（不是一条 `MatchedTerms` 为空/标不出来的命中）。
   - **整词复核契约（CR633-01，写成契约句，不许退化成子串匹配）**：同一个测试函数里，live 行 `"read_file only\n"`、`fileSignals{1: &lineSignal{terms: map[int][]string{0: {"read"}}, score: -3}}`、查 `["read"]` 必须得到 **0 条 match**。理由是 `## Owner decisions` 2 的契约：复核必须走 `foldedTextIndexed` + `wholeTerm`（即共用 `scanTerm`）的**整词**语义；`read` 只是 `read_file` 的一个片段，`MatchRanges("read_file only", ["read"])` 给出 0 区间，把它算成命中就又把一个标不出来的词报进 `matched_terms`（F18 伪命中原样复现）。因此把 `termOccursIn`/`carriedTerms` 简化成 `strings.Contains(prepared, strings.ToLower(strings.TrimSpace(term)))` 是**违规**：它会在这条断言上立刻变红（见 `## 评审记录` 的 mutation 反证），而不是保持绿。
   - 失败路径边界：live 行是空串/不含任何 reported term 的情况由第二个断言覆盖；`MatchedTerms` 的整词边界（`read` 不匹配 `read_file`）由既有 `TestMatchRangesLocateTheTermsThatRecalledAMemory` 与 `TestSearchKeepsAHyphenatedWordWhole` 钉住，本计划不重复造表。
   - 真实索引路径：同 `indexedBackend` + `os.Chtimes` 的等长同秒重写：对搜 `stale` 返回的每条 match 断言 `len(MatchRanges(match.Content, match.MatchedTerms)) != 0`（报告的整词一定在返回文本里标得出来）。这条断言接在两条修复之后仍然绿：缺陷一修好后搜 `stale` 返回 0 条 match（循环体不执行），缺陷二修好后即使索引落后也不再有伪命中；它是两层防线之间的契约（「索引落后」且「复核缺失」同时存在时它才会报 `match at line %d claims terms %q the text it returns does not carry`），不是缺陷一的重复断言。
   - 参照模式：同文件 `TestSearchAlwaysReturnsAWindowAroundTheMatch` / `TestSearchUsesTextLineSemanticsForCRLF`（用 `indexedBackend` + `searchAll`），以及 `backend.go` 的 `searchFile` 直调（`package memory` 内部，无需导出）。

回归包与预期：`./pkg/memory` 整包 `ok`（实跑约 7–10s）；`./pkg/cardview`、`./pkg/tool` 都 `ok`（`MatchedTerms` 的两个消费方）；`./pkg/architecture` `ok`（含 `TestSQLiteStatementsUnchanged`：SQL 字面量未动）。

## Done criteria

- [ ] `git status --porcelain -- pkg/memory/ftsindex.go pkg/memory/ftsindex_test.go pkg/memory/backend.go pkg/memory/backend_test.go` 恰好只列出这 4 个文件（或被派发方要求留工作区不提交时，`git diff --name-only` 限定这 4 个路径列出改动）。
- [ ] `git diff --name-only -- pkg/architecture pkg/state pkg/memory/tokenize.go pkg/memory/truncate.go pkg/memory/recall.go pkg/memory/citation_backfill.go pkg/tool pkg/cardview` 为空（没有越界碰 Out of scope）。
- [ ] `git diff --exit-code -- pkg/architecture/testdata/sqlite_sql_snapshot.json` 退出码 0（快照未被改写）。
- [ ] `grep -c 'mtime_unix' pkg/memory/ftsindex.go` = `9`（与 Step 0 一致：`dbx.SQL` 字面量一个字都没动）。
- [ ] `grep -c 'func indexMtime(' pkg/memory/ftsindex.go` = `1`；`grep -c 'indexMtime(' pkg/memory/ftsindex.go` = `3`；`grep -c 'modTime.Unix()' pkg/memory/ftsindex.go` = `0`；`grep -c 'modTime.UnixNano()' pkg/memory/ftsindex.go` = `1`。
- [ ] `grep -c 'func scanTerm(' pkg/memory/backend.go` = `1`；`grep -c 'func termOccursIn(' pkg/memory/backend.go` = `1`；`grep -c 'func carriedTerms(' pkg/memory/backend.go` = `1`；`grep -c 'scanTerm(' pkg/memory/backend.go` = `3`；`grep -c 'carriedTerms(' pkg/memory/backend.go` = `2`；`grep -c 'shared := signal.terms' pkg/memory/backend.go` = `0`。
- [ ] `grep -c 'func TestSearchRebuildsAFileRewrittenToTheSameSizeInTheSameSecond' pkg/memory/ftsindex_test.go` = `1`；`grep -c 'func TestSearchRebuildsARowStoredWithSecondPrecision' pkg/memory/ftsindex_test.go` = `1`；`grep -c 'func TestSearchMatchClaimsOnlyTermsTheLineCarries' pkg/memory/backend_test.go` = `1`。
- [ ] 焦点测试（上面『全部 3 条新测试』正则）：`exit=0`，`grep -c '^--- PASS:'` = `3`，`grep -c '^--- FAIL:'` = `0`，`grep -c 'no tests to run'` = `0`。
- [ ] 回归测试（上面『既有检索与索引测试』正则）：`exit=0`，`grep -c '^--- PASS:'` = `12`，`grep -c '^--- FAIL:'` = `0`，`grep -c 'no tests to run'` = `0`。
- [ ] `go test -tags fts5 ./pkg/memory -count=1` 输出末行 `ok  github.com/forebrain-harness/forebrain-harness/pkg/memory`。
- [ ] `go test -tags fts5 ./pkg/cardview ./pkg/tool -count=1` 两个包都 `ok`。
- [ ] `go test -tags fts5 ./pkg/architecture -count=1` 输出 `ok  github.com/forebrain-harness/forebrain-harness/pkg/architecture`。
- [ ] `gofmt -l pkg/memory/ftsindex.go pkg/memory/ftsindex_test.go pkg/memory/backend.go pkg/memory/backend_test.go` 无输出。
- [ ] `go vet -tags fts5 ./pkg/memory` 无输出且 exit 0。
- [ ] 提交信息带 `-s` 与 `Executed-by: qkey/deepseek-flash@max` footer，且过 `scripts/check-commit-message.sh`；**未 push**。

## STOP conditions

1. Step 0 的任一锚点/摘录与 `## Current state` 不符（**内容**不符，不是行号移动）：`sync` 的比较行、`replaceFileRows` 的 upsert 参数行、`searchFile` 函数体、`MatchRanges` 函数体、`wholeTerm`/`foldedTextIndexed`、`indexedBackend`/`padded`/`searchAll` 等 helper 签名、`## Current state` 引用的 `gofmt` 结构（空行/缩进）对不上。
2. `Depends on` 计划 630 的契约符号缺失：`pkg/memory/truncate.go` 的 `cutReadLines`、`pkg/memory/recall.go` 的 `readSnapshotLines`、`pkg/memory/backend_test.go` 末尾的 `TestReadReportsTheOmittedLineRange`（含 `line-window read = %#v`）任一不存在 → 说明 630 未合入，Step 1 的块 3 无处落，停下上报（不要换锚点硬塞）。
3. `pkg/memory/ftsindex.go` 的 `mtime_unix` 列名/列数/方言字面量与 `## Current state` 不同，或实现本计划必须改 SQL 字面量/`sqlite_sql_snapshot.json`/`pkg/state` schema 或加迁移，或 `pkg/architecture` 的分层/fan-out/SQL 快照门禁要求超出本计划契约（`## Owner decisions` 1 与 3 已定死「三方言 SQL 逐字不动、无 schema 变更」）→ 停下并汇报需要扩 scope，不要越界改 `pkg/architecture` 或快照。
4. 三个新 helper（`indexMtime`/`scanTerm`/`termOccursIn`/`carriedTerms`）在实现时发现必须改 Out of scope 文件（例如 `tokenize.go` 的切词语义、`pkg/cardview`、`pkg/state`）才能成立 → 停下上报，不擅自扩大 Scope。
5. 同一 Verify 命令在同样输入下失败两次（修过一次后第二次仍失败）→ 停止并附两次完整输出（含 `grep -c '^--- PASS:'`/`^--- FAIL:`/`no tests to run` 的计数与失败断言原文）。
6. 回归失败点落在本计划未改动的文件上（`./pkg/cardview`、`./pkg/tool`、`./pkg/architecture` 或其它包里的 peer 测试）→ 原样上报，不修、不回退、不绕过。
7. Step 1 的预期红态不成立（`exit=0`，或 `--- FAIL:` 不是 3，或出现 `build failed`/`no tests to run`）→ 停下附 `/tmp/f633-red.log` 原文，不要改测试断言去凑绿。
8. `os.Stat` 显示两次 mtime 的**秒**不相等（Step 1 的夹具自检 `the fixture left the second` 报出）→ 停下检查 `os.Chtimes` 是否被平台/外部改动干扰，不要改成 sleep 或放宽断言。

## Maintenance notes

- **数据语义变化（升级行为，必须写进交付说明）**：`fb_memory_index_files.mtime_unix` 的值域从「整秒」变为「UnixNano」（列名与类型不变，三方言都是 64 位整数）。升级后第一次搜索会把每个文件判为「变了」并各重建一次（一次性成本，与本计划之前每次修改 terms_revision 的效果同量级），此后恢复正常增量。不需要迁移脚本，不需要用户操作，回退也不需要清库。
- **安全边界 / 健壮性**：
  - `UnixNano` 在 1678–2262 之外的 mtime 上按 Go 文档是未定义值；写入与比较用的是**同一个公式同一个值**（同一个文件的 `ModTime()` 每次算出一致的结果），所以不会每轮抖动重建；极端情况下不同 mtime 可能在回绕后相撞，后果只是漏一次重建（等同旧缺陷），不会写坏数据。不为这类不可达状态加 clamp（符合仓库「禁止为不可达状态写防御代码」的约定）。
  - mtime 恰好为 1970-01-01T00:00:00Z 时 `Unix()==UnixNano()==0`，旧的整秒行不会触发那一次重建——相等时本来就无需重建，无害。
  - live 复核永远不发起数据库调用、不开文件、不持锁；它只看这次搜索已经读进内存的 `file.content`（`searchFile` 的行数组）。因此没有新的等待、超时、取消面，`sync` 的事务边界与并发语义（`TestConcurrentReindexesOfOneRootLeaveNoOrphanRows` 钉住的「在写事务内规划」）未触碰。
- **延迟 / 资源（CR633-03：如实表述成本口径）**：每条**有 signal 的**行多一次 `foldedTextIndexed`（一次 rune 遍历 + 两个临时 `[]int`），每个报告的 term 多一次 `scanTerm`（`strings.Index` 循环 + `wholeTerm`）。**候选行数不是「已经筛过的几十行」**：`memFTSSearchSQL` 三方言都**没有 `LIMIT`**，`signals` 会把全部 MATCH 命中行收下来，而 relevance floor 的过滤在 `searchFile` **之后**（`backend.go:623-627`：先 `searchFile(...)` 产出 match，再 `if match.score > floor { continue }` 丢弃）。因此这次复核的成本与 **FTS 命中行数**成正比，不是与最终返回条数成正比。
  - 实测量级（评审第 1 轮在被打补丁的树上用 2000 候选行、每行约 74 字节、单 term 的基准测得）：修订后 `searchFile` 1,541,471 ns/op、4,421,850 B/op、14,014 allocs/op，修订前 354,940 ns/op、1,797,573 B/op、6,014 allocs/op —— 约 **+0.6 µs / +1.3 KB / +4 allocs 每候选行**；20000 候选行约 0.39 s 跑完（可接受）。
  - 典型规模：一次 `Backend.Search` 的 root 作用域通常几十到几百行命中（< 1 ms）；病态输入（极常见词的查询在数万行上命中）按上面的每行单价线性增长，20000 行 0.39 s 仍可接受。
  - **不加 SQL `LIMIT`**（不在本计划 Scope：改 SQL 字面量会牵动三方言与 `sqlite_sql_snapshot.json`，且会改变召回与排名语义）；把 floor 前移到 SQL 也不可能（score 由引擎算、floor 是过滤不是截断）。如果将来需要把成本压回返回条数量级，那是另一个计划（SQL 侧截断或索引侧预过滤），本计划不做。
  - 没有新增 SQL 语句、没有新增 goroutine、没有新增 I/O、没有新增等待面。为保持一致，`foldedTextIndexed` 拿到的 `starts`/`ends` 在复核路径上被丢弃（每行一次小分配）——这是为「只留一套折叠实现」付的代价，作者刻意不另写 `strings.ToLower(line)` 的第二套折叠（`strings.ToLower` 与 `foldedTextIndexed` 在个别 rune 上的行为不同，会让「复核通过」与「高亮得到」不再等价）。
- **语义收紧（用户可见的诚实性变化）**：`memories_search` 的 `matched_terms` 现在是「一定能在 `content` 里标出的整词」（`## Owner decisions` 2）。后果：当索引落后于磁盘时，那一行可能少一次命中（旧词不再把它召回），而不是产出一条指着不存在单词的命中；`MatchedQueries` 也只保留真正通过复核的查询。`score`/排序/floor 未改，因此其余命中的顺序不变。
- **跨平台**：路径与文本处理未新增平台相关代码；`textLines` 对 CRLF 的 `\r` 处理未变（`TestSearchUsesTextLineSemanticsForCRLF` 回归）。`os.Chtimes` 在 macOS/Linux/Windows 都保留纳秒，测试不依赖任何平台特定行为。
- **与兄弟计划的边界**：630（`truncate.go`/`recall.go`）、632（`citation_backfill.go`/`recall.go`）、631（TUI/前端）不碰本计划的两个判定点；606/609 对 `backend.go` 的其它区域若与 `searchFile`/`MatchRanges` 有重叠，合并时只需按 `## Current state` 的摘录重新对齐锚点（内容变了则 `STOP 1`）。本计划不改 `pkg/memory/tokenize.go`，所以「term 怎么切」的语义与任何并行计划无关。
- **刻意延后**：不把索引判据从「size + mtime」升级为内容哈希（一次搜索要读全部文件已是现状，但哈希会改变索引行为与成本模型，超出 F18 的范围）；不给 `fb_memory_index_files` 加 `mtime_unix_nanos` 新列（那要改 schema + 三方言 SQL + 快照 + 迁移，违背「最小充分改动」）；不改 `signals` 里 `terms` 的交集构造（它只负责召回，判定已收在 `searchFile`）。
- **回滚**：`git revert` 单个修复提交即可；没有 schema、快照、迁移或落库结构的残留——旧代码读到纳秒值只会认为「变了」并重建一次（把整秒写回），两个方向都自洽。回滚后 F18 两个缺陷都会复现。
- **`./pkg/run` 未列入本计划回归**：本计划只改检索层内部判据，`pkg/run` 里对 `memories_search` 的断言（若有）不在本计划验证范围；如果你决定跑它，判据必须是「与**未打补丁**的基线树上的 `--- FAIL` 测试名集合逐条一致」（不要写死测试名，也不要修基线里已有的失败），不一致按 `STOP 6` 上报。
- **reviewer 必查点**：(a) 块 7 是否让 `MatchRanges` 对每个 term 的扫描语义与基线完全一致（`needle == ""` 早退、`!wholeTerm` 时 `offset = begin + 1`、命中后 `offset = end`）；(b) `carriedTerms` 是否保持 sign 里的 term 顺序且不去重（去重仍交给 `dedupeStrings`）；(c) `searchFile` 是否只在每行折叠一次；(d) `mtime_unix` 的 SQL 字面量与快照是否逐字未动；(e) 三条新测试是否都在修复前变红（`K_red = 3`），且没有一条是靠夹具默认值通过的；(f) 块 3 是否带着「整词不是子串」断言（`read_file only` + signal `read` → 0 条 match），且复核实现是否真的走 `wholeTerm` 而不是 `strings.Contains`（降级即在该断言上变红，见 `## 评审记录` 第 3 组 mutation）。

## 评审记录

### 起草 dry-run 自验（作者实跑）

（下列临时树路径均为**历史记录**，作者起草结束时已删除，勿当现存目录使用。）

- **基线树**：`/private/tmp/memory-plans-gen/base/for-633`（= w1-src + 605 + 609 + 611 + 618 + 627 + 630；`mtime_unix` 列 3 方言均为 64 位整数，SQL 快照 299 语句）。
- **验证树**：`python3 /tmp/memory-plans-gen/mktree.py <树> --from-tree /private/tmp/memory-plans-gen/base/for-633 --go`。实际用过四棵：`/tmp/for-633-a`（探针 + mutation 反证 + 一次整包回归）、`/tmp/for-633-r`（`--upto-block 3` 红态）、`/tmp/for-633-s2`（`--upto-block 6` 分步红绿）、`/tmp/for-633-g`（全量回放绿态 + 全部回归与 grep 计数）；四棵都已删除。
- **回放命令**：`python3 /tmp/memory-plans-gen/replay.py --plan /Users/doudou/workspace/unionj-cloud/forebrain-harness/plans/633-memory-fts-mtime-nanos-verify.md --tree <副本> --list-blocks`（**实跑列出 9 个块**：块 1-2-3 测试、块 4-5-6 `ftsindex.go`、块 7-8-9 `backend.go`）；全量回放输出 `OK 633-memory-fts-mtime-nanos-verify.md: edits=9 new_files=0 files=pkg/memory/backend.go,pkg/memory/backend_test.go,pkg/memory/ftsindex.go,pkg/memory/ftsindex_test.go`（9 个块全部应用，没有新建文件块）。
- **探针（修复前，见 `## Root cause and evidence`）**：`/private/tmp/for-633-a` 上实跑两个探针，输出原文已抄进 `## Root cause and evidence`（`query=stale ... ranges=0 hasOldWord=false`、`query=fresh: total matches=0`、`mtime_unix=1700000000`、`ghost: terms=[stale carried] ... ranges=1`）。
- **红态验证（`--upto-block 3` 后）**：`exit=1`，`--- PASS:` = `0`，`--- FAIL:` = `3`，`no tests to run` = `0`；失败测试名与断言原文见 `## Steps` Step 1 的 Verify 段（`TestSearchMatchClaimsOnlyTermsTheLineCarries` → `matched terms = ["stale" "carried"], want only the word the line carries`；`TestSearchRebuildsAFileRewrittenToTheSameSizeInTheSameSecond` → `matches=0, want the rewritten line recalled by the word it now says`；`TestSearchRebuildsARowStoredWithSecondPrecision` → `mtime_unix = 1700000000, want the nanoseconds 1700000000500000000: a row carrying whole seconds was not rebuilt`）。
- **分步红绿（`--upto-block`）**：`--upto-block 6` → ftsindex 两条新测试 `exit=0`、`--- PASS:` = `2`、`--- FAIL:` = `0`、`no tests to run` = `0`；同树上三条一起跑 `exit=1`、`--- PASS:` = `2`、`--- FAIL:` = `1`（`TestSearchMatchClaimsOnlyTermsTheLineCarries`，断言同上），证明缺陷二不靠缺陷一掩盖。
- **绿态验证（全量回放后）**：焦点命令 `exit=0`，`--- PASS:` = `3`，`--- FAIL:` = `0`，`no tests to run` = `0`（`TestSearchRebuildsAFileRewrittenToTheSameSizeInTheSameSecond`、`TestSearchRebuildsARowStoredWithSecondPrecision`、`TestSearchMatchClaimsOnlyTermsTheLineCarries`）；既有一组（12 条）`exit=0`、`--- PASS:` = `12`、`--- FAIL:` = `0`、`no tests to run` = `0`；`gofmt -l` 4 个文件无输出；`go vet -tags fts5 ./pkg/memory` 无输出 exit 0；整包 `go test -tags fts5 ./pkg/memory -count=1` 在回放树 `/private/tmp/for-633-g` 上 `ok ... 9.744s`（另一次在 `/private/tmp/for-633-a` 上 `7.335s`）；`./pkg/cardview` `ok 0.563s`（-a 上 `0.348s`）；`./pkg/tool` `ok 35.752s`（-a 上 `32.979s`）；`./pkg/architecture` `ok 3.351s`（-a 上 `2.663s`；`TestSQLiteStatementsUnchanged` 绿，且回放树的 `pkg/architecture/testdata/sqlite_sql_snapshot.json` 与基线树 `diff -q` 报 `SAME`）。`## Done criteria` 的 grep 计数均在回放树 `/private/tmp/for-633-g` 上实跑核对过：`mtime_unix` = `9`、`func indexMtime(` = `1`、`indexMtime(` = `3`、`modTime.Unix()` = `0`、`modTime.UnixNano()` = `1`、`func scanTerm(` = `1`、`scanTerm(` = `3`、`func termOccursIn(` = `1`、`func carriedTerms(` = `1`、`carriedTerms(` = `2`、`shared := signal.terms` = `0`、三条新测试 `func Test...` 各 = `1`。
- **反证（mutation，在 `/private/tmp/for-633-a` 副本上改完即恢复）**：
  1. 把 `indexMtime` 的函数体改回 `return modTime.Unix()`（整秒）→ ftsindex 两条新测试双双变红：`TestSearchRebuildsAFileRewrittenToTheSameSizeInTheSameSecond` 报 `ftsindex_test.go:538: matches=0, want the rewritten line recalled by the word it now says`，`TestSearchRebuildsARowStoredWithSecondPrecision` 报 `ftsindex_test.go:581: mtime_unix = 1700000000, want the nanoseconds 1700000000500000000: a row carrying whole seconds was not rebuilt`；`TestSearchMatchClaimsOnlyTermsTheLineCarries` 仍绿（`--- PASS:` = `1`、`--- FAIL:` = `2`）——它是缺陷二的护栏，不会被缺陷一掩盖或误报。恢复后三绿。
  2. 把 `searchFile` 里的 `shared := carriedTerms(prepared, signal.terms[position])` 改回 `shared := signal.terms[position]` **并删掉 `prepared, _, _ := foldedTextIndexed(lines[index])` 那行**（只改调用点会让 `prepared` 未使用、整包编译失败：`pkg/memory/backend.go:969:3: declared and not used: prepared`，作者实跑遇到的正是这个）→ `TestSearchMatchClaimsOnlyTermsTheLineCarries` 变红：`backend_test.go:1044: matched terms = ["stale" "carried"], want only the word the line carries`（`--- PASS:` = `2`、`--- FAIL:` = `1`）；ftsindex 两条仍绿（复核不是它们的前提）。恢复后三绿。
- **测试片段三问自检**：① helper 签名全部实读（`indexedBackend`/`testSearchIndexDB`/`padded`/`searchAll`/`filler`/`dbx.Rebind`/`dbx.DialectOf`、`searchFile`/`fileSignals`/`lineSignal`/`MatchRanges`，见 `## Current state`）；② 触发前置真实——缺陷一测试走完整的 `Backend.Search`（walk → sync → signals → searchFile），用 `os.Chtimes` 把 mtime 钉在同一秒；缺陷二测试既直接调 `searchFile`（可控 signal）也走真实索引；③ 断言不被 fixture 默认值顶掉——`indexedBackend` 自己写 `MEMORY.md`（未 seeded 的那个文件）+ 自动补 `rollout_summaries/filler.md`，测试自己 `os.Chtimes`/`os.WriteFile`、自己设 `score: -3`（绕开 floor 干扰，直击复核）与 `MaxSearchResults`（`searchAll` 固定 `TopK: MaxSearchResults`），`TestMain` 安装分词词典使中文切词真实生效。
- **未跑的检查及原因**：`./...` 全仓全量（耗时与磁盘预算；与本改动相邻的 `./pkg/memory`、`./pkg/cardview`、`./pkg/tool`、`./pkg/architecture` 已实跑）；`./pkg/gateway`、`./pkg/run`（依赖 `pkg/gateway/dist` 与分钟级运行；本计划不改它们，若执行器要跑按 `## Maintenance notes` 的基线集合对照判据）；前端 `pnpm test`/`pnpm typecheck` 与 VS Code webview（本计划不改任何 `.ts`/`.vue`）；Windows/真实模型会话（`os.Chtimes` 与纳秒语义由本机实跑与平台通用性覆盖，未在 Windows 真机跑）；MySQL/PostgreSQL 真库（`mtime_unix` 为 `BIGINT`，本计划不改 SQL，`TestRelevanceFloorKeepsTheSameRowsOnEveryDialect` 在本机按 `no FOREBRAIN_TEST_DATABASE_URL` 跳过，属既有行为）。

### 修订记录（第 1 轮评审后）

**CR633-01（MAJOR，整词复核语义无测试钉住）——已修（块 3 + Test plan item 3 + Step 1 Verify 说明）**

- 块 3 的 `TestSearchMatchClaimsOnlyTermsTheLineCarries`（`pkg/memory/backend_test.go`，仍与既有断言**同一测试函数**）在可控 signal 段追加一条断言：live 行 `"read_file only\n"`、`fileSignals{1: &lineSignal{terms: map[int][]string{0: {"read"}}, score: -3}}`、查 `["read"]` → 必须 `len(got) == 0`（`read` 只是 `read_file` 的片段，不构成整词命中；`MatchRanges("read_file only", ["read"])` 本就是 0 区间）。
- `## Test plan` item 3 增加「整词复核契约（CR633-01，写成契约句，不许退化成子串匹配）」一条，逐字写明把 `termOccursIn`/`carriedTerms` 简化成 `strings.Contains` 是违规、并在该断言上立刻变红。
- Step 1 Verify 增加说明：该断言排在同函数前两条断言之后，红态时函数已 `t.Fatalf` 停下，所以 `FAIL` 数仍是 3、`K_red` 仍是 3（契约失效由 mutation 反证钉住，不靠红态计数）。
- 实跑（本轮新建两棵树，跑完已删）：
  - 块数：`replay.py --list-blocks` 仍 **9** 块（1-2-3 测试、4-5-6 `ftsindex.go`、7-8-9 `backend.go`；块 3 只是 `Replace` 文本变长，块号与目标文件不变）；全量回放输出 `OK 633-memory-fts-mtime-nanos-verify.md: edits=9 new_files=0 files=pkg/memory/backend.go,pkg/memory/backend_test.go,pkg/memory/ftsindex.go,pkg/memory/ftsindex_test.go`。`K_red = 3`、`K_total = 9` 不变。
  - 红态（`--upto-block 3`，树 `/tmp/for-633-v1`，已删）：`exit=1`、`--- PASS:` = `0`、`--- FAIL:` = `3`、`no tests to run` = `0`、`build failed` 计数 `0`；三条断言行号与文字与修订前**逐字一致**（`backend_test.go:1044: matched terms = ["stale" "carried"], want only the word the line carries`、`ftsindex_test.go:538: matches=0, want the rewritten line recalled by the word it now says`、`ftsindex_test.go:581: mtime_unix = 1700000000, want the nanoseconds 1700000000500000000: a row carrying whole seconds was not rebuilt`）。**新旧值：全部不变**（3 FAIL / 0 PASS）。
  - 绿态（全量回放树 `/tmp/for-633-v2`，已删）：焦点 `exit=0`、`--- PASS:` = `3`、`--- FAIL:` = `0`、`no tests to run` = `0`（`TestSearchMatchClaimsOnlyTermsTheLineCarries` 0.45s、`TestSearchRebuildsAFileRewrittenToTheSameSizeInTheSameSecond` 0.01s、`TestSearchRebuildsARowStoredWithSecondPrecision` 0.01s）；既有 12 条回归 `exit=0`、`--- PASS:` = `12`、`--- FAIL:` = `0`、`no tests to run` = `0`；整包 `go test -tags fts5 ./pkg/memory -count=1` = `ok ... 7.319s`；`gofmt -l` 4 个文件无输出；`go vet -tags fts5 ./pkg/memory` 无输出 exit 0。**新旧值：焦点 PASS 仍 3（测试函数数没变，新增的是同函数内的一条断言）。**
  - **新增 mutation（第 3 组）**：在 `/tmp/for-633-v2` 上把 `carriedTerms` 的判据 `if termOccursIn(prepared, term) {` 降级为 `if strings.Contains(prepared, strings.ToLower(strings.TrimSpace(term))) {` → `go vet` 仍 exit 0（降级版能编译），焦点 `exit=1`、`--- PASS:` = `2`、`--- FAIL:` = `1`，唯一失败测试 `TestSearchMatchClaimsOnlyTermsTheLineCarries`，断言原文：`backend_test.go:1059: matches=[{Path:rollout_summaries/note.md MatchLineNumber:1 ContentStartLineNumber:1 Content:read_file only MatchedQueries:[read] MatchedTerms:[read] score:-3}], want none: read is a piece of read_file, not a word of the line`；同一 mutation 下**整包** `./pkg/memory` 也 `FAIL`（全包唯一失败测试就是它，`7.319s`）——即评审第 1 轮观察到的「降级后整包仍 `ok`」在此修订后不再成立。恢复 `backend.go` 后焦点回到 3 PASS（复跑确认 `--- PASS:` = `3`、`--- FAIL:` = `0`）。
  - 原第 1/2 组 mutation 结论不受影响（块 4-9 与对应断言未改，且本轮在 v3 树上用 `diff -q` 参比确认生产侧符号计数与第 0 轮一致）。

**CR633-02（MINOR，STOP 号挂错）——已修（Step 1 Verify + Test plan item 1 + 全文复核）**

- Step 1 Verify：「若出现 `build failed`、`[no tests to run]` 或 `--- FAIL:` 不是 3，按 `STOP 5`」→ 改为 `STOP 7`（`## STOP conditions` 第 7 条正是「Step 1 的预期红态不成立」）。
- Test plan item 1（确定性段）：「按 STOP 5 上报」→ 拆成两个准确指向：环境丢纳秒导致「fresh 没召回」按 `STOP 7`（红态不成立）、夹具自身 `the fixture left the second` 按 `STOP 8`。
- 全文 STOP 引用复核（`grep -n 'STOP [0-9]'`，逐条对照 `## STOP conditions` 的 1..8）：现存引用为 `STOP 1`（drift 摘录不符）、`STOP 2`（630 契约符号缺失）、`STOP 3`（SQL/schema/快照越界）、`STOP 6`（回归落到 peer 文件）、`STOP 7`（红态不成立）、`STOP 8`（夹具秒自检），**无错引**；`STOP 4`（必须改 Out of scope 文件）与 `STOP 5`（同一 Verify 同样输入失败两次）在正文没有引用点，属条目自带的场景，不构成悬挂引用（check_plan 的 dangling-STOP 检查为 0 errors）。

**CR633-03（MINOR，非功能文案前提不实）——已修（`## Maintenance notes` 的「延迟 / 资源」段整体重写）**

- 删掉「候选行数是 FTS5/bm25 已经筛过的几十行量级」这一非事实前提；改为如实表述：`memFTSSearchSQL` 三方言**都没有 `LIMIT`**，`signals` 收下全部 MATCH 命中行，relevance floor 的过滤在 `searchFile` **之后**（`backend.go:623-627`：先 `searchFile(...)` 再 `if match.score > floor { continue }`），因此复核成本与 **FTS 命中行数**成正比，与最终返回条数无关。
- 写入评审实测数字：2000 候选行、每行约 74 字节、单 term → 修订后 `searchFile` 1,541,471 ns/op、4,421,850 B/op、14,014 allocs/op，修订前 354,940 ns/op、1,797,573 B/op、6,014 allocs/op，约 **+0.6 µs / +1.3 KB / +4 allocs 每候选行**；20000 候选行约 0.39 s 可跑。
- 补上规模口径与边界决策：root 作用域通常几十到几百行命中（< 1 ms），病态输入（极常见词命中数万行）按每行单价线性增长但 20000 行 0.39 s 仍可接受；**不加 SQL `LIMIT`**（会动三方言字面量与 `sqlite_sql_snapshot.json`、改变召回与排名语义，越 Scope），如需把成本压回返回条数量级另立计划。
- 作者自行核对：`memFTSSearchSQL` 的 SQLite/MySQL/Postgres 三个臂均无 `LIMIT`；`backend.go:623-627` 的顺序确实是 `searchFile(...)` 先、`match.score > floor` 过滤后。

**本轮未变、无需重述的项目**：`## Scope`（仍 4 文件，块只落在其中，Out of scope 逐条不变）、`## Git workflow`、`## Owner decisions` 1-4 的契约文字、块 1/2/4-9 的 `Find`/`Replace`、`## Current state`、`## Commands you will need`、`## Done criteria` 的全部条目与 grep 计数（本轮在 `/tmp/for-633-v3` 回放树上逐条复跑：`mtime_unix` = `9`、`func indexMtime(` = `1`/`indexMtime(` = `3`、`modTime.Unix()` = `0`、`modTime.UnixNano()` = `1`、`func scanTerm(` = `1`/`scanTerm(` = `3`、`func termOccursIn(` = `1`、`func carriedTerms(` = `1`/`carriedTerms(` = `2`、`shared := signal.terms` = `0`、三条 `func Test...` 各 = `1`、`sqlite_sql_snapshot.json` 与基线 `diff -q` = SAME）；头部 `Review rounds` 改 `1`、`Last review conclusion` 改 `REVISE (revised, awaiting reviewer closure)`。

修订已完成，等待 reviewer 第 2 轮复核与结论（如需扩 scope 或改契约，由 reviewer/主控裁决）。

### 第 1 轮修订 focused 闭环（同一评审员，qkey/deepseek-flash@max）

评审结论：**APPROVE**，无新缺陷，CR633-01..03 全部 CLOSED（评审亲自在 /tmp 新建 `/tmp/r633c` 复跑，跑完已删）：

- **CR633-01 CLOSED**：块 3 的 `TestSearchMatchClaimsOnlyTermsTheLineCarries` 现含整词断言（`compound := "read_file only\n"` + `fileSignals{1: &lineSignal{terms: map[int][]string{0: {"read"}}, score: -3}}` + `searchFile(..., []string{"read"}, ...)` 必须 `len(got)==0`，失败文案 `matches=%+v, want none: read is a piece of read_file, not a word of the line`）；评审亲自把 `carriedTerms` 判据降级为 `strings.Contains(prepared, strings.ToLower(strings.TrimSpace(term)))` → 焦点 `pass=2 fail=1`（唯一失败 `backend_test.go:1059` 上述文案）且整包 `./pkg/memory` 也 `FAIL`（唯一失败即它，7.491s），恢复后焦点 `pass=3 fail=0` —— 新断言真承重，第 1 轮「整包仍 ok」的缺口已消失。
- **CR633-02 CLOSED**：全文 STOP 引用实跑只剩 {1,2,3,6,7,8} 且与 `## STOP conditions` 1..8 逐条对上（`796` 的 `STOP 7` 正是「Step 1 预期红态不成立」；`1082` 的 `STOP 7`/`STOP 8` 对应环境丢纳秒 / 夹具秒自检）；`1181-1183` 的 `STOP 5` 只在变更说明里。
- **CR633-03 CLOSED**：Maintenance「延迟 / 资源」已重写为如实表述（三方言 SQL 无 `LIMIT`、`signals` 收下全部 MATCH 命中行、floor 在 `searchFile` 之后 `backend.go:623-627`；评审第 1 轮实测数字与「不加 SQL LIMIT」边界均已写入），评审复核源码事实一致，不实前提已删。

评审复跑：9 块、`K_red = 3`、目标 ⊆ 4 个 In scope 文件；红态 `--upto-block 3` exit=1 / `--- PASS:` 0 / `--- FAIL:` 3 / `no tests to run` 0（断言行号 `backend_test.go:1044`、`ftsindex_test.go:538`、`ftsindex_test.go:581` 未变）；全量绿焦点 3 PASS / 0 FAIL、既有 12 条 PASS、`./pkg/memory` ok(7.723s)、`./pkg/architecture` ok(4.234s，含 `TestSQLiteStatementsUnchanged`)、`./pkg/cardview` ok(0.314s)；`gofmt -l` 4 文件空、`go vet` exit 0；SQL 快照 `diff -q` SAME；Done grep 计数在绿树复核一致；`ftsindex.go`/`backend.go` 无新增导出符号。未跑：`./pkg/tool` 本轮未重跑（唯一变更是加一条测试断言，第 1 轮在同实现上 `ok 35.222s`）、`./pkg/gateway`/`./pkg/run`/全仓 `./...`/前端、MySQL/PostgreSQL 真库与 Windows 真机。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。3 条新测试 3 PASS、既有检索/索引回归 12 PASS、`pkg/memory` `ok 9.380s`、`pkg/cardview` `ok 0.307s`、`pkg/tool` `ok 34.332s`、`pkg/architecture` `ok 3.069s`；grep 门全中（`mtime_unix` 9（SQL 字面量未动）、`func indexMtime(` 1 / `indexMtime(` 3、旧 `modTime.Unix()` 0 且 `UnixNano()` 1、`scanTerm` / `termOccursIn` / `carriedTerms` 定义各 1 且调用 3/2、`shared := signal.terms` 0、三个新测试各 1）。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-633-fts-mtime-nanos`，提交 `2a20fc08`（`test(memory): pin same-second index staleness and live term recheck`）+ `a78c19af`（`fix(memory): keep index mtime in nanoseconds and recheck reported terms`）。
- **收口**：ff-only 落 dev `a78c19af`（未 push）；worktree/分支已删。
