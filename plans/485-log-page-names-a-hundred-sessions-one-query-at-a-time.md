# Plan 485: 日志页给每行找会话标题，一行一次查询——一页最多 100 次往返

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you
> maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch pkg/state/session_store.go
> pkg/state/session_store_test.go pkg/gateway/list_page.go pkg/gateway/list_page_test.go`
> 成功后，跑 `git diff --stat 10a49b81 -- <这四个文件>` 与
> `git status --porcelain -- <这四个文件>`。再确认内容锚
> （**行号漂移不算，内容不一致才算 STOP**）：
>
> ```bash
> grep -c 'func (s \*Server) logSessionTitles(ctx context.Context, ids \[\]string) map\[string\]string {' pkg/gateway/list_page.go   # 期望 1
> grep -c 'title, err := s.Sessions.SessionTitle(ctx, id)' pkg/gateway/list_page.go                            # 期望 1
> grep -c 'titles := s.logSessionTitles(ctx, sessions)' pkg/gateway/list_page.go                                # 期望 1
> grep -c 'titles := s.logSessionTitles(r.Context(), ids)' pkg/gateway/list_page.go                             # 期望 1
> grep -c 'func (s \*SessionStore) SessionTitle(ctx context.Context, id string) (string, error) {' pkg/state/session_store.go   # 期望 1
> grep -c 'const sessionLastActiveChunk = 400' pkg/state/session_store.go                                      # 期望 1
> grep -rnw 'SessionTitles' pkg/state/ pkg/gateway/list_page.go                                                # 期望：**空**
> ```
>
> 最后一条是本计划成立的前提：批量方法还不存在。**`-w` 不能省**——
> `logSessionTitles` 里含有 `SessionTitles` 这个子串，不加 `-w` 会在
> `pkg/gateway/list_page.go` 上命中 4 行（`:344`/`:416`/`:432`/`:436`），
> 让一个干净的树看起来像是已经有人做过了。加了 `-w` 之后实测为空
> （`pkg/gateway/agents_api_test.go` 里那个同名**测试函数**不在上面两条路径里，
> 不影响判据）。若加了 `-w` 仍然有命中，说明 `pkg/state/` 下已经有
> `SessionTitles`，STOP 并汇报。

## Status

- **Priority**: P2（不丢数据、不出错答案。它是一个**有上界**的 N+1：
  N ≤ 100。真正的代价在状态库是 MySQL / PostgreSQL 的时候——那是 100 次
  网络往返，不是一次）
- **Effort**: S（一个约 55 行的 store 方法，照抄同文件里已有的
  `LastActiveByIDs`；gateway 侧是把一个循环换成一次调用）
- **Risk**: LOW（新增方法，不改任何既有方法的语义。gateway 侧只改一个
  私有函数的函数体，签名和两个调用点都不动）
- **Depends on**: 无。与 plan 476–484 全部不同文件（477 与本计划同在 `pkg/state` 但改不同文件，
  各自的 done 判据只核自己的文件）。
- **Category**: performance / N+1（gateway + state）
- **Planned at**: commit `10a49b81`（dev），2026-12-10，源码零改动。下文行号均指该提交。

## Why this matters

`GET /api/logs` 一页最多 100 行，每行都要补一个会话标题，而补标题的实现是
「一个 id 一条 SQL」，串行发出。在 SQLite 上这只是 100 次进程内的主键查找，
量级是毫秒；在这个仓库同样支持的 MySQL / PostgreSQL 上，那是 **100 次网络
往返**——这才是本计划真正的动机。仓库里已经有一个结构上逐字可抄的批量方法
（`LastActiveByIDs`），所以这是一个 S 级的改动。下面两段是逐行核实过的现状。

## Current state

### 一次 `GET /api/logs` 最多发 100 条 `SELECT`

`pkg/gateway/list_page.go:405-430` 渲染一页日志记录，给每行补上项目名和
会话标题：

```go
	sessions := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.Session != "" {
			sessions = append(sessions, row.Session)
		}
	}
	titles := s.logSessionTitles(ctx, sessions)          // :416
```

而 `logSessionTitles`（:432-457）是**一个 id 一次查询**：

```go
// logSessionTitles names the conversations it was given, one lookup per distinct
// id. A server with no session store, and a conversation the store does not
// know, both leave the title empty: a log record outlives the session it
// belonged to, and that is not an error.
func (s *Server) logSessionTitles(ctx context.Context, ids []string) map[string]string {
	titles := make(map[string]string, len(ids))
	if s.Sessions == nil {
		return titles
	}
	for _, id := range ids {
		if id == "" {
			continue
		}
		if _, seen := titles[id]; seen {
			continue
		}
		// The same store call the conversation page makes when it names one
		// session (handleChatSession).
		title, err := s.Sessions.SessionTitle(ctx, id)   // :450  ← 每个 id 一条 SQL
		if err != nil {
			continue
		}
		titles[id] = title
	}
	return titles
}
```

`SessionTitle`（`pkg/state/session_store.go:1456-1476`）是一条按主键取一行的
`SELECT title FROM fb_sessions WHERE id=? AND agent_id=?`（`sessionTitleSelectSQL`，
:121-125）。

**上界**：`readListQuery` 把 `page_size` 夹在 `listMaxPageSize = 100`
（`list_page.go:57`、`:81`），日志页的默认是 `logListDefaultPageSize = 50`
（:158、:222）。所以一页最多 100 行、最多 100 个不同会话 id、最多
**100 条串行 SQL**。

在 SQLite 上这只是 100 次进程内的索引查找，量级是毫秒；**在 MySQL /
PostgreSQL 上是 100 次网络往返**，而这个仓库三种方言都支持
（`sessionTitleSelectSQL` 就有三个 arm）。这是本计划真正的动机。

第二个调用点 `handleLogExchange`（:339-344）走的是同一个函数，
id 数是「1 + 同时在飞的调用数」，注释自己写着「a handful of distinct
sessions, looked up once each」。改了 `logSessionTitles`，这一处自动受益。

### 仓库里已经有一模一样的批量方法可以照抄

`pkg/state/session_store.go:1186-1244` 的 `LastActiveByIDs` 就是「按 id 列表
批量查 `fb_sessions`」，而且把该注意的都注意到了：

```go
// sessionLastActiveChunk caps one query's IN list. SQLite's default bound
// parameter limit is 999; staying well under it keeps one caller's id list
// working regardless of how the install tuned the driver.
const sessionLastActiveChunk = 400

// The query is by exact id in bounded chunks — never a scan of the session
// table — so a pool asking about the conversations it holds costs work
// proportional to what it holds, not to how many sessions exist.
func (s *SessionStore) LastActiveByIDs(ctx context.Context, ids []string) (map[string]int64, error) {
	…
		placeholders := dbx.Placeholders(d, 1, len(chunk))                 // :1217
		args = append(args, s.AgentID())                                   // :1222
		rows, err := s.db.QueryContext(ctx,
			`SELECT id, updated_at FROM fb_sessions WHERE id IN (`+placeholders+`) AND agent_id=`+dbx.Placeholder(d, len(chunk)+1), args...)
	…
}
```

本计划就是它的孪生兄弟，只是 `SELECT id, title`，并把 `SessionTitle` 的
「title == id 视为没有标题」这条语义一并搬过来。

## Approach

1. **`pkg/state`**：新增 `SessionTitles(ctx, ids []string) (map[string]string, error)`，
   逐字照 `LastActiveByIDs` 的结构写（分块常量、`dbx.Placeholders` /
   `dbx.Placeholder` 的方言处理、agent 边界、`rows.Close()` 的三处写法），
   再叠上 `SessionTitle` 的两条语义：trim 后为空、或 title 等于 id 的，
   当作没有标题。**`SessionTitle` 一个字不改**——改完之后它还有 10 个单条
   调用点：`gateway/slash_handlers.go:91`、`gateway/agents_api.go:161`、
   `gateway/api_extra.go:1821`、`gateway/api_extra.go:7102`、`turn/executor.go:1118`，
   以及 `pkg/tui` 的五处（`chat_session.go:747`、`chat_session.go:1939`、`chat_slash.go:110`、
   `chat_surface.go:467`、`tty_session.go:424`）。其中 `api_extra.go:7102`（`handleHeartbeats`）与
   `agents_api.go:161`（`handleAgentRoster`）其实是**每行一次**的同形 N+1，本计划**故意不动**：
   它们出错会 500，而日志页的 `logSessionTitles` 是吞错的，批量化会改 HTTP 状态码，超出本 finding 范围。
2. **`pkg/gateway`**：把 `logSessionTitles` 的循环换成一次
   `s.Sessions.SessionTitles(ctx, ids)`。签名不变，两个调用点不变。

### 三个必须照做的语义决定

**（a）去重放在 store 里，不放在 gateway。**
现在的 gateway 用 `if _, seen := titles[id]; seen` 顺手去了重（:445-447）。
换成批量之后这个去重就没了，而**日志页的 50 行里往往只有两三个不同会话**——
不去重就是把重复 id 塞进 IN 列表，白占绑定参数。`LastActiveByIDs` 不需要
去重（它的调用方给的本来就是不同 id），`SessionTitles` 需要。

**（b）「没有标题」= 键不存在，不是空字符串。**
`SessionTitle` 对 `sql.ErrNoRows` 返回 `""`（:1466-1468），对 `title == id`
也返回 `""`（:1472-1474）。批量版把这两种都**不放进 map**，与
`LastActiveByIDs` 的「ids with no row are absent from the map」一致。
两个调用点都只是 `titles[id]` 取值，取不到就是 `""`，而 `logRow.SessionTitle`
带 `json:"session_title,omitempty"`（:181）——**JSON 输出逐字节不变**。

**（c）store 出错仍然吞掉，页面不 500。**
现在每个 id 的错误被 `continue` 吞掉（:451-453）。批量之后只有一次调用，
错误要么吞要么传。选择**吞**，理由要写进注释：标题是只读日志页上的装饰，
状态库抖一下不该把整页变成 500。这不是新引入的沉默——它是既有行为的等价
保留。（注意这与 `logRows` 对 `logProjectsByKey` 错误的处理不一致：项目名
出错会 500，:406-409。那个不一致是既有的，本计划**不去统一它**——统一意味着
改变 HTTP 状态码，超出 finding 范围。）

## Files to change

| 文件 | 改动 |
|---|---|
| `pkg/state/session_store.go` | 新增 `sessionTitlesChunk` 常量 + `SessionTitles` 方法（放在 `SessionTitle` 之后，:1476 与 :1478 之间） |
| `pkg/state/session_store_test.go` | 新增 2 个测试（放在 `TestLastActiveByIDs` 之后，:1358 之后） |
| `pkg/gateway/list_page.go` | 重写 `logSessionTitles` 的函数体与 doc（:432-457） |
| `pkg/gateway/list_page_test.go` | 新增 1 个测试（放在 `TestLogsListsRecordsWithNames` 之后） |

**不改**：`SessionTitle`、`sessionTitleSelectSQL`、`logRows`、
`handleLogExchange`、`listMaxPageSize`、任何 schema、任何 SQL 常量表
（新查询按 `LastActiveByIDs` 的做法内联拼占位符，因为它的一部分是运行时才知道长度的）。

**不新增文件、不新增 import**：`session_store.go` 已有 `strings` 与 `dbx`；
`list_page.go` 已有 `context`；两个测试文件的 import 也都够用
（`session_store_test.go` 用了 `context`/`fmt`/`testing`，
`list_page_test.go` 用了 `context`/`encoding/json`/`net/http`/`testing`/`time`/`telemetry`/`require`）。
所以 `scripts/package-graph.sh` 与 `graph.json` **不需要**重跑，
`pkg/architecture` 的层门禁不受影响。

## Verification

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins                                   # 期望：空
CGO_ENABLED=1 go vet -tags fts5 ./pkg/state/... ./pkg/gateway/...      # 期望：静默
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state -count=1     # 期望：ok
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1   # 期望：ok
CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort | diff /tmp/arch-before.txt -   # 期望：无输出（名单不变；基线上是 TestImportsAreGroupedStdlibFirst 与 TestSQLiteStatementsUnchanged 两条）
# 改动前先存基线：FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort > /tmp/arch-before.txt
```

`pkg/architecture` 的判据是**「FAIL 名单与改动前逐行相同」**，不是「全绿」——基线 `10a49b81` 上
它有两条既有 FAIL（`TestImportsAreGroupedStdlibFirst`、`TestSQLiteStatementsUnchanged`）。

## Steps

### Step 1 — 在 `pkg/state` 加 `SessionTitles`

在 `pkg/state/session_store.go` 的 `SessionTitle`（:1456-1476）**之后**、
`SetParentSessionID`（:1478）**之前**插入：

```go
// sessionTitlesChunk caps one query's IN list, for the reason
// sessionLastActiveChunk gives: SQLite's default bound parameter limit is 999,
// and staying well under it keeps one caller's id list working regardless of how
// the install tuned the driver.
const sessionTitlesChunk = 400

// SessionTitles is SessionTitle for a list: the same agent boundary, the same
// reading of a session that was never named (it stores its id as its title,
// which is not a name), and the same answer for an id with no row.
//
// What differs is the shape of the answer, and it differs the way
// LastActiveByIDs's does: a session with no title is absent from the map rather
// than present with an empty one. Callers index the map, so both read as no
// title, and one JSON field with omitempty on it cannot tell them apart.
//
// The query is by exact id in bounded chunks — never a scan of the session
// table — so naming a page of log records costs one round trip per chunk
// instead of one per record. On SQLite that is a hundred indexed lookups
// becoming one; on a server engine it is a hundred network round trips becoming
// one, which is the case this exists for.
//
// Ids are deduplicated here rather than left to the caller: a page of records
// mentions a handful of conversations many times each, and a repeated id in the
// IN list is a bound parameter spent on nothing.
func (s *SessionStore) SessionTitles(ctx context.Context, ids []string) (map[string]string, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	cleaned := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id = strings.TrimSpace(id); id == "" {
			continue
		}
		if _, repeat := seen[id]; repeat {
			continue
		}
		seen[id] = struct{}{}
		cleaned = append(cleaned, id)
	}
	out := make(map[string]string, len(cleaned))
	d := dbx.DialectOf(s.db)
	for start := 0; start < len(cleaned); start += sessionTitlesChunk {
		end := start + sessionTitlesChunk
		if end > len(cleaned) {
			end = len(cleaned)
		}
		chunk := cleaned[start:end]
		placeholders := dbx.Placeholders(d, 1, len(chunk))
		args := make([]any, 0, len(chunk)+1)
		for _, id := range chunk {
			args = append(args, id)
		}
		args = append(args, s.AgentID())
		rows, err := s.db.QueryContext(ctx,
			`SELECT id, title FROM fb_sessions WHERE id IN (`+placeholders+`) AND agent_id=`+dbx.Placeholder(d, len(chunk)+1), args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, title string
			if err := rows.Scan(&id, &title); err != nil {
				_ = rows.Close()
				return nil, err
			}
			// The two ways SessionTitle answers "": a row that stores the id as
			// its title, and one whose title is only whitespace.
			if title = strings.TrimSpace(title); title == "" || title == id {
				continue
			}
			out[id] = title
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return out, nil
}
```

> `rows.Close()` 写三遍（Scan 失败、`rows.Err()`、正常结束）不是笔误，是
> 照抄 `LastActiveByIDs` :1232、:1238、:1241 的写法。仓库里没有用
> `defer rows.Close()` 配合循环分块的先例——`defer` 会把所有分块的 rows
> 都攒到函数返回才关，占着连接。**照抄，不要"改进"。**

**Verify**：

```bash
gofmt -l pkg/state/session_store.go                  # 期望：空
CGO_ENABLED=1 go build -tags fts5 ./pkg/state && echo BUILD_OK
CGO_ENABLED=1 go vet -tags fts5 ./pkg/state
```

期望 `BUILD_OK` 且 vet 静默。此时 `SessionTitles` 还没有调用方，
`go vet` 不报未使用的导出方法。

### Step 2 — 在 `pkg/state` 写测试

在 `pkg/state/session_store_test.go` 的 `TestLastActiveByIDs`
（:1302-1358）**之后**插入。`openStateDB(t)` 是同包既有夹具
（定义在 `action_service_test.go`；plan 477 也改那个文件，别按行号找），
`context` / `fmt` / `testing` 都已 import。

```go
// TestSessionTitles pins the batch read the log page names its rows with: exact
// ids in (never a table scan), rows for this agent's sessions only, and the two
// ways a session reads as unnamed — no row, and a row storing its own id as its
// title — both absent from the map rather than present with an empty title.
func TestSessionTitles(t *testing.T) {
	db := openStateDB(t)
	ours := NewSessionStore(db, "owner")
	theirs := NewSessionStore(db, "other")
	ctx := context.Background()
	if err := ours.Ensure(ctx, "named", "第一个名字"); err != nil {
		t.Fatal(err)
	}
	if err := ours.Ensure(ctx, "unnamed", "unnamed"); err != nil {
		t.Fatal(err)
	}
	if err := ours.Ensure(ctx, "blank", "\t"); err != nil {
		t.Fatal(err)
	}
	if err := theirs.Ensure(ctx, "foreign", "别人的名字"); err != nil {
		t.Fatal(err)
	}

	got, err := ours.SessionTitles(ctx, []string{
		"named", "named", "unnamed", "blank", "foreign", "never-created", "  ", "",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"named": "第一个名字"}
	if len(got) != len(want) || got["named"] != want["named"] {
		t.Fatalf("SessionTitles = %v, want exactly %v", got, want)
	}
	for _, absent := range []string{"unnamed", "blank", "foreign", "never-created"} {
		if _, ok := got[absent]; ok {
			t.Fatalf("%q must be absent from the map, got %q", absent, got[absent])
		}
	}

	// The chunk boundary is part of the contract, for the reason
	// TestLastActiveByIDs gives: one caller's id list works past the query's
	// IN-list cap without error or loss.
	many := make([]string, 0, sessionTitlesChunk+50)
	for i := 0; i < sessionTitlesChunk+50; i++ {
		many = append(many, fmt.Sprintf("bulk-%d", i))
	}
	if err := ours.SetTitle(ctx, "named", "跨块之后还在"); err != nil {
		t.Fatal(err)
	}
	many = append(many, "named")
	got, err = ours.SessionTitles(ctx, many)
	if err != nil {
		t.Fatalf("chunked query: %v", err)
	}
	if len(got) != 1 || got["named"] != "跨块之后还在" {
		t.Fatalf("chunked query lost rows across the cap: %v", got)
	}

	if got, err := ours.SessionTitles(ctx, nil); err != nil || len(got) != 0 {
		t.Fatalf("empty input = %v, %v; want an empty map and no error", got, err)
	}
}

// TestSessionTitlesAgreesWithSessionTitle is the only thing that can silently
// break here: two methods answering the same question, drifting apart. Every id
// the batch read is given must come back with exactly what the single read says,
// where "absent from the map" and `""` are the same answer.
func TestSessionTitlesAgreesWithSessionTitle(t *testing.T) {
	db := openStateDB(t)
	ours := NewSessionStore(db, "owner")
	theirs := NewSessionStore(db, "other")
	ctx := context.Background()
	if err := ours.Ensure(ctx, "named", "第一个名字"); err != nil {
		t.Fatal(err)
	}
	if err := ours.Ensure(ctx, "unnamed", "unnamed"); err != nil {
		t.Fatal(err)
	}
	if err := ours.Ensure(ctx, "padded", "  前后有空格  "); err != nil {
		t.Fatal(err)
	}
	if err := theirs.Ensure(ctx, "foreign", "别人的名字"); err != nil {
		t.Fatal(err)
	}

	ids := []string{"named", "unnamed", "padded", "foreign", "never-created"}
	batch, err := ours.SessionTitles(ctx, ids)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		single, err := ours.SessionTitle(ctx, id)
		if err != nil {
			t.Fatalf("SessionTitle(%q): %v", id, err)
		}
		if batch[id] != single {
			t.Fatalf("SessionTitles[%q] = %q but SessionTitle = %q", id, batch[id], single)
		}
	}
}
```

> `"padded"` 那一行钉的是 `SessionTitle` :1472 的 `strings.TrimSpace(title)`：
> 两边都必须返回 trim 之后的 `"前后有空格"`。批量版若忘了 trim，这个测试会红。
>
> **写入侧的三条事实，免得执行时被绕进去**：①`Ensure`（:955-963 → `ensureSession`
> :1076-1082）把 title 经 `dbx.ValidText` **原样**存下，不 trim、不做 id 回退；
> ②但 `fb_sessions.title` 在三个方言上都带 `CHECK (TRIM(title) <> '')`
> （`schema.sql:75`、`schema_mysql.sql:95`、`schema_postgres.sql:110`），而 SQL 的单参
> `TRIM` **只剥 0x20**——所以 `"   "`（三个空格）根本入不了库，`Ensure` 会直接报错；
> 要造「trim 后为空」的标题必须用 SQL 不剥、Go `strings.TrimSpace` 剥的空白，测试里用 `"\t"`；
> ③`SetTitle`（:1433-1451）会先 trim，**trim 完为空就把 title 设成 id**
> （:1441-1444）——这正是「从未被命名的会话把 id 存成标题」那个约定的写侧。
> 两条路径殊途同归：`SessionTitle` 与 `SessionTitles` 都把「trim 后为空」和
> 「等于 id」读成没有标题。测试用 `Ensure` 是为了直接控制入库的字节。

**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state -count=1 \
  -run 'TestSessionTitles|TestLastActiveByIDs' -v 2>&1 | tail -20
```

期望三个测试（含既有的 `TestLastActiveByIDs`）全 PASS。
**这两个新测试在 Step 1 之后就是绿的**——本计划是性能改动，没有行为上的
红→绿（见 Test plan 一节的诚实记账）。

### Step 3 — 把 gateway 的循环换成一次调用

`pkg/gateway/list_page.go:432-457`，整个 `logSessionTitles` 替换成：

```go
// logSessionTitles names the conversations it was given, in one batched read
// per chunk of ids. A server with no session store, and a conversation the
// store does not know, both leave the title empty: a log record outlives the
// session it belonged to, and that is not an error.
//
// A store that fails leaves every title empty too, and that is a choice rather
// than an oversight — it is what the per-id loop this replaced did, one
// swallowed error at a time. The title is decoration on a read-only page; a
// state database hiccup must not turn the log into a 500. (The project name
// beside it is not decoration and does fail the request; that inconsistency is
// older than this function and is not this function's to settle.)
//
// The answer may be nil, which indexes exactly like an empty map and is what a
// store with no database returns. Both callers only read it.
func (s *Server) logSessionTitles(ctx context.Context, ids []string) map[string]string {
	if s.Sessions == nil {
		return nil
	}
	titles, err := s.Sessions.SessionTitles(ctx, ids)
	if err != nil {
		return nil
	}
	return titles
}
```

**在改之前**，先确认两个调用点确实只读这个 map：

```bash
grep -n -A6 'logSessionTitles(' pkg/gateway/list_page.go
```

期望看到**三处**匹配：`:344` 与 `:416` 两个调用点，以及 `:436` 的函数定义本身
（`grep` 不区分调用与定义，定义那条忽略即可）。要看的是两个调用点后面 6 行里
对返回值的用法——`:345`/`:348` 的 `titles[exchange.Scope.Session]`、
`titles[call.Session]`，和 `:422` 的 `titles[row.Session]`：**三处都是索引读取，
没有任何写入、`len()` 或 `range`**。`-A6` 不是 `-A3`：`:416` 到 `:422` 隔了
六行，窗口开小了会看不到 `titles[row.Session]`，让人以为判据不成立。
若出现别的用法，STOP（见 STOP 条件 4）。

**Verify**：

```bash
gofmt -l pkg/gateway/list_page.go                    # 期望：空
CGO_ENABLED=1 go vet -tags fts5 ./pkg/gateway
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 -run 'TestLogs|TestLogExchange|TestLogBlob' 2>&1 | tail -20
```

期望 vet 静默、既有日志页测试全 PASS（`TestLogsListsRecordsWithNames` 断言了
`session_title`，它必须继续通过——那就是「JSON 输出没变」的证据）。

### Step 4 — 给 gateway 加一个多会话的页面测试

既有测试只造了一个会话（`newLogFixture` :128-131），所以它证明不了「一页里
多个不同会话都被正确命名」；它**已经**钉住了「store 里没有这一行 ⇒ 空标题」
（`list_page_test.go:240-247` 的 `cli-gone`），所以下面新用例的价值是**多会话**与
**未命名（title == id）**两条腿。在 `pkg/gateway/list_page_test.go` 的
`TestLogsListsRecordsWithNames` **之后**插入：

```go
// TestLogsNamesEveryDistinctSessionOnThePage pins that a page mentioning several
// conversations names each of them, and that the two ways a conversation reads
// as unnamed — one that was never titled, and one the store has no row for —
// both come back with no session_title rather than with the id or an error.
// The titles arrive in one batched read now; this is the page-level proof that
// the batch answers what the per-id loop did.
func TestLogsNamesEveryDistinctSessionOnThePage(t *testing.T) {
	fixture := newLogFixture(t)
	at := fixture.at
	ctx := context.Background()
	// Ensure stores the title it is given, so passing the id back is how a
	// session ends up unnamed: SessionTitle reads a title equal to the id as
	// none.
	require.NoError(t, fixture.server.Sessions.Ensure(ctx, "cli-0002", "cli-0002"))
	require.NoError(t, fixture.server.Sessions.Ensure(ctx, "cli-0003", "第三个会话"))
	fixture.writeRecords(t,
		telemetry.Record{Time: at, Level: "INFO", Kind: "log", Msg: "fixture", Project: fixture.project.ProjectKey, Session: fixture.session},
		telemetry.Record{Time: at.Add(time.Second), Level: "INFO", Kind: "log", Msg: "named", Session: "cli-0003"},
		telemetry.Record{Time: at.Add(2*time.Second), Level: "INFO", Kind: "log", Msg: "unnamed", Session: "cli-0002"},
		telemetry.Record{Time: at.Add(3*time.Second), Level: "INFO", Kind: "log", Msg: "gone", Session: "cli-9999"},
	)

	recorder := fixture.get(t, "/api/logs", fixture.server.handleLogs)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var body struct {
		Records []struct {
			Msg          string `json:"msg"`
			SessionTitle string `json:"session_title"`
		} `json:"records"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	require.Len(t, body.Records, 4)

	// Keyed by message, not by position: the page serves newest first, and
	// pinning an order here would pin telemetry's sort instead of the naming.
	titles := map[string]string{}
	for _, row := range body.Records {
		titles[row.Msg] = row.SessionTitle
	}
	require.Equal(t, map[string]string{
		"fixture": "Gemini 工具循环 400 排查",
		"named":   "第三个会话",
		"unnamed": "",
		"gone":    "",
	}, titles)
}
```

**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 \
  -run 'TestLogsNamesEveryDistinctSessionOnThePage' -v 2>&1 | tail -20
```

期望 PASS。

### Step 5 — 全套验证

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins
CGO_ENABLED=1 go vet -tags fts5 ./...
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state ./pkg/gateway -count=1
CGO_ENABLED=1 go build -tags fts5 ./...
CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort | diff /tmp/arch-before.txt -   # 期望：无输出
git status --porcelain -- pkg/
```

期望：`gofmt` 空；`go vet` 静默；两个包全 `ok`；`go build ./...` 成功；
`pkg/architecture` 的 FAIL 名单与 `/tmp/arch-before.txt` 逐行相同（基线上是两条既有 FAIL，
判据是「名单不变」而不是「全绿」）；`git status --porcelain -- pkg/` 只列出「Files to change」表里
那四个文件。

> 只跑 `./pkg/state` 与 `./pkg/gateway`：本计划新增一个方法、改一个私有函数体，
> `SessionTitle` 与 `LastActiveByIDs` 一个字都没动，所以它们的既有调用方
> （`pkg/turn` 与 `pkg/tui`；`pkg/process` 里其实没有 `SessionTitle` 调用点）不可能受影响——
> `go build ./...` 已经覆盖了编译层面的连带风险，跑它们的测试只是白花十几分钟。
> **但方言门必须跑**：`pkg/state` 的改动按 `FOREBRAIN.md` 要过
> `scripts/test-db.sh up && scripts/test-db.sh all`（MySQL 8 + PostgreSQL 14）——
> 新查询在 PostgreSQL 上用 `$N` 占位符，SQLite 跑不出编号错误。本机没有 Docker 时停下报告，不要当作通过。
> `-- pkg/` 这个限定同样是必须的：此时仓库里还有 `plans/` 下的改动。

### Step 6 — 更新索引

把 `plans/README.md` 里本计划那一行的状态从 `TODO` 改成 `DONE`，并在
`## 最新审核信息` 里记一句实测（一页 50 行、几个不同会话时，
`/api/logs` 的 SQL 条数从 N 降到 1）。若是 reviewer 派你来的，跳过这一步。

## Test plan

| 测试 | 文件 | 钉住什么 | 红→绿 |
|---|---|---|---|
| `TestSessionTitles` | `pkg/state/session_store_test.go` | agent 边界、两种「没有标题」、去重、分块跨界、空输入 | 否 |
| `TestSessionTitlesAgreesWithSessionTitle` | `pkg/state/session_store_test.go` | 批量版与单条版**答案逐字一致**（含 trim） | 否 |
| `TestLogsNamesEveryDistinctSessionOnThePage` | `pkg/gateway/list_page_test.go` | 一页里多个不同会话各自被正确命名；未知 id 与未命名会话都渲染成没有 `session_title` | 否 |
| `TestLogsListsRecordsWithNames`（既有，:175+） | `pkg/gateway/list_page_test.go` | `session_title` 的 JSON 形状没变 | 回归护栏 |
| `TestLastActiveByIDs`（既有，:1302） | `pkg/state/session_store_test.go` | 被照抄的那个方法没被顺手改动 | 回归护栏 |

### 诚实记账：本计划没有红→绿的测试

这是**性能**改动，不是行为改动——改完之后 `/api/logs` 的响应体必须
**逐字节相同**。所以：

- 没有任何测试会在改动前失败。「批量」这件事本身没法从外部观察，除非往生产
  代码里塞计数器或可注入的 store 接口。
- **不要**为了造出红→绿而做以下任何一件事：
  - 注册一个假的 SQL driver 去数查询条数（plan 477 已经裁定过这条）；
  - 把 `s.Sessions` 从 `*state.SessionStore` 改成接口，只为在测试里塞一个
    会计数的实现——那是给生产代码加测试脚手架；
  - 写一个断言墙钟时间的测试（100 次 SQLite 主键查找是毫秒级，任何阈值都
    会变成 flaky）。
- 真正的风险是**两个方法漂移**（有人改了 `SessionTitle` 的语义却忘了
  `SessionTitles`），`TestSessionTitlesAgreesWithSessionTitle` 就是为此存在的。
  它今天绿，将来某次改动会让它红——那是它的价值，不需要它现在红。

## Done criteria

```bash
# 1. 批量方法存在，并且带分块常量
grep -n 'func (s \*SessionStore) SessionTitles(ctx context.Context, ids \[\]string) (map\[string\]string, error)' pkg/state/session_store.go
grep -c 'const sessionTitlesChunk = 400' pkg/state/session_store.go                      # 期望 1

# 2. 单条方法一个字没动
git diff 10a49b81 -- pkg/state/session_store.go | grep -c '^-.*SessionTitle(ctx context.Context, id string)'   # 期望 0

# 3. gateway 里再也没有那个循环
grep -c 's.Sessions.SessionTitle(ctx, id)' pkg/gateway/list_page.go                      # 期望 0
grep -c 's.Sessions.SessionTitles(ctx, ids)' pkg/gateway/list_page.go                    # 期望 1
grep -c 'func (s \*Server) logSessionTitles(ctx context.Context, ids \[\]string) map\[string\]string {' pkg/gateway/list_page.go   # 期望 1（签名未变）

# 4. 两个调用点未变
grep -c 'titles := s.logSessionTitles(r.Context(), ids)' pkg/gateway/list_page.go        # 期望 1
grep -c 'titles := s.logSessionTitles(ctx, sessions)' pkg/gateway/list_page.go           # 期望 1

# 5. 没有新增文件、没有新增 import
git status --porcelain -- pkg/    # 只应有那四个既有文件
git diff 10a49b81 -- pkg/gateway/list_page.go pkg/state/session_store.go | grep -c '^+import\|^+\t"'   # 期望 0

# 6. 三个新测试都在
grep -c 'func TestSessionTitles(\|func TestSessionTitlesAgreesWithSessionTitle(' pkg/state/session_store_test.go   # 期望 2
grep -c 'func TestLogsNamesEveryDistinctSessionOnThePage(' pkg/gateway/list_page_test.go                 # 期望 1
# （`grep -c` 带两个文件时打印的是 `文件:计数` 两行，不是合计。）

# 7. 全套绿
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state ./pkg/gateway -count=1
```

## STOP conditions

1. **`SessionTitle` 的语义与 `LastActiveByIDs` 的结构不能同时照抄**——例如
   发现 `fb_sessions` 上 `(id, agent_id)` 不是唯一的，于是一个 id 会返回多行。
   若 `SELECT id, title` 可能给同一个 id 返回两行，STOP 并汇报（`SessionTitle`
   用的是 `QueryRowContext`，它只取第一行，批量版的 map 会取最后一行——
   那就是一个真实的行为差异，不能靠猜）。
2. **既有测试 `TestLogsListsRecordsWithNames` 在 Step 3 之后变红。**
   它断言了 `session_title`，红了说明 JSON 输出变了，本计划的前提（纯性能
   改动）不成立。
3. **`dbx.Placeholders(d, 1, len(chunk))` 与 `dbx.Placeholder(d, len(chunk)+1)`
   的编号在 PostgreSQL 上对不上。** `LastActiveByIDs` :1217-1224 已经证明这套
   编号是对的，照抄即可；若你发现需要改编号，说明你没在照抄，STOP。
4. **`logSessionTitles` 的返回值有第三个调用点，或某个调用点写这个 map /
   对它 `range`。** Step 3 的 grep 就是查这个的。返回 nil 只对「索引读取」
   安全。
5. **`SessionTitles` 需要返回「哪些 id 没查到」才能满足某个调用点。**
   不需要，两个调用点都只是索引取值。若真需要，STOP。
6. **有人要求顺手把 `logProjectsByKey`（:463-484）也批量化。** 那是另一件事
   （它走的是 `ListProjectsPage` 的分页扫描，不是 N+1），不在本计划范围内。
   STOP 并汇报，不要一起做。
7. **`pkg/architecture` 出现新的 FAIL 名**（与 `/tmp/arch-before.txt` diff 非空）。
8. **`pkg/gateway` 需要新增一个文件才能放下这个改动。** 它已经在架构测试的
   生产文件上限上（`list_page.go:148` 的注释）。本计划只改既有文件；若你发现
   非新建文件不可，STOP。

## Maintenance

- **`SessionTitles` 与 `SessionTitle` 是一对孪生，语义必须同步。**
  `TestSessionTitlesAgreesWithSessionTitle` 是唯一会自动发现漂移的东西，
  review 时对它的失败要认真对待，不要「顺手改测试」。特别是
  `title == id 视为没有标题` 这条（:1472-1474）——它是「一个从未被命名的
  会话把 id 存成了标题」这个存储约定的读侧体现，改了存储约定就得同时改两处。
- **`SessionTitles` 与 `LastActiveByIDs` 是结构上的孪生。** 若将来给
  `fb_sessions` 的批量读加第三个方法，应该考虑抽一个共用的分块遍历helper；
  两个还不值得抽，三个就值得了。抽的时候注意 `rows.Close()` 的三处写法
  （见 Step 1 的旁注）不能变成 `defer`。
- **`sessionTitlesChunk = 400` 的上界来自 SQLite 的 999 个绑定参数。**
  若将来把状态库的 SQLite 驱动换成显式设置了 `SQLITE_MAX_VARIABLE_NUMBER`
  的构建，这两个常量要一起复核。
- **去重在 store 里，不在 gateway 里。** 若将来给 `logSessionTitles` 加第三个
  调用点，不要在外面再去一次重——那是白写的代码，而且会让「为什么这里去重、
  那里不去」变成谜。
- **`page_size` 的上界（`listMaxPageSize = 100`）是这个 finding 的量级来源。**
  若将来把它放大到几千，`SessionTitles` 的分块会自动跟上（400 一块），
  但 `logProjectsByKey` 的 `logProjectScanMax = 5000` 与 telemetry 侧的
  一页解码量需要重新评估。
- **`plans/README.md` 的「运行期性能发现」清单**（2026-10-14 那节）里还有
  同类的条目没有立计划，例如「先 `ListAllMessages(ctx, sid, 0)` 再截断」那条
  （用 `grep -n 'ListAllMessages(ctx, sid, 0)' pkg/gateway/api_extra.go` 定位；
  旧文档里的 `:1650-1651` 行号已经漂了）。本计划做完之后，那条是下一个
  最像的候选——但它是**无界**读，量级和风险都比这里高，不要顺手一起做。
