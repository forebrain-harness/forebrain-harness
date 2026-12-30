# Plan 485: 日志页会话标题改为按批查询，消除一页最多 100 次串行 SQL 往返

> **Executor instructions（执行纪律，先读）**
>
> - 本计划由零上下文执行者按顺序执行：先跑顶部 **Drift**（在任何文件改动之前），再跑 Git workflow 里的 **Bootstrap**，再按 **Step 0 → Step 1 → Step 2 → Step 3 → Step 4 → Step 5（三个预提交门禁 → 唯一一次提交）→ Done（依次 `done-gates-1`、`done-gates-2`、`done-gates-3`、`done-live-db`、`done-scope`）** 执行。所有 bash 块都在你自己的 git worktree 根目录下用 **POSIX `/bin/sh`** 运行，**逐块串行**（绝不并发跑两套测试套件）。
> - 代码修改全部写成 `<!-- BEGIN EDIT id=... path=... group=... -->` 块：用你自己的文件编辑工具（如 `edit_file`）应用，**不需要也不使用 Python 来改文件**。每个块先确认 `Find` 围栏内文本在目标文件中 `strings.Count == 1`，再做一次精确替换为 `Replace with:` 围栏内文本；`Find:` / `Replace with:` 标签和围栏行本身不是替换内容。**严格按组应用**：Step 1 只应用 `group="s1"`，验证通过后再做 `s2`、`s3`、`s4`；组内按文档出现顺序应用。若 `Find` 计数不是 1，触发 STOP #4，不要手改 `Find` 去凑。
> - 每个 bash 块都自包含环境变量（`PKG_CONFIG_PATH` 指向本 worktree 的 pdfium 目录、`CGO_ENABLED=1`、`GOPROXY=off`、全新的 `/private/tmp` 下 `FOREBRAIN_HOME` 与 `GOTMPDIR`）并用 `trap` 清理，**不依赖跨块环境变量，也不读写跨块状态文件**（`/tmp` 基线名单文件、`/tmp/arch-before.txt` 之类一律不用）。门禁全部是直接全绿判据。
> - **唯一一处 `BASE` 默认字面量**：只在 Done 的 `done-scope` 代码块第 2 行（40 位小写十六进制 `72ee4016884b2bf79e0e4f43104d917aac544477`）。顶部 Drift 会打印一行 `START_BASE` 行（等号后面是 `<40位小写hex>`）；如果你开工时的 `START_BASE` 与这个默认值不同，**只把 `done-scope` 第 2 行的 40 位 hex 值替换成你记录的 `START_BASE`**（单行 `edit_file`，其余行一字不动）。`done-scope` 内所有提交范围、diff、祖先和函数体比较都对 `$BASE`（即 `START_BASE`）做，绝不拿 `002ae1f2` 或固定快照条数当基线。
> - **提交 trailer 规则**：Step 5 提交块 heredoc 里默认写 `Executed-by: qoqo/Kimi-K3.2-Flash@max`。如果你的 UI footer 显示的 `Model@Effort` 与 `qoqo/Kimi-K3.2-Flash@max` 不同，**只把提交块 heredoc 里那一行 `Executed-by:` 的值换成你的 UI footer 原样值**；`done-scope` 只核 `^Executed-by:` 总行数为 1、`kmodel` 出现次数为 0、并跑 `scripts/check-commit-message.sh` 校验 footer 格式，**footer 替换不需要改 `done-scope` 的任何字符**。任何情况下都不要写内部 model id `kmodel` 或 `qoqo/kmodel`。`Signed-off-by` 由 `git commit -s` 自动添加一次，**不要**在 heredoc 里手写 `Signed-off-by`。
> - **范围与索引纪律**：只允许修改并提交 4 个既有 `.go` 文件（见 Scope）。`plans/` 整个目录（含 `plans/README.md` 和本计划文件的状态行）由 advisor 维护，**你不要更新索引、不要 stage、不要 commit `plans/` 下任何文件**。全程只做 Step 5 末尾的**一次普通提交**（不用 `--no-verify`，不 `--amend`，不 `rebase`，不 push，不合并回别的分支）。若任何步骤触发下方 **STOP conditions**，停止并如实报告编号、命令与输出，不要即兴绕过门禁。

> **Drift check（最先执行，改动任何文件之前）**：下面代码块核对四个范围 `.go` 文件相对 `002ae1f2`（`002ae1f22d7a488e944b4d78c701adefac55974b`）的工作区与提交 diff 均为空、工作区状态干净，`72ee4016` 与 `002ae1f2` 都是 `HEAD` 祖先，旧 `logSessionTitles` 逐 id 循环锚点仍在、4 个新测试名与 `sessionTitlesChunk` 标识符尚不存在、`grep -rnw 'SessionTitles'` 在 `pkg/state/` 与 `pkg/gateway/list_page.go` 无命中（保留 `-w`：`logSessionTitles` 前面是字母 `g`，不是独立单词；`pkg/gateway/agents_api_test.go` 里的测试名不在搜索路径内）。通过后打印 `START_BASE` 值行（等号后为 `<40位hex>`）和最后一行 `DRIFT_OK`；失败触发 STOP #1。

```bash
# plan485: drift
set -eu
WORK="$(mktemp -d /private/tmp/fb485-drift.XXXXXX)"
trap 'rm -rf "$WORK"' EXIT

git ls-files --error-unmatch pkg/state/session_store.go pkg/state/session_store_test.go pkg/gateway/list_page.go pkg/gateway/list_page_test.go > "$WORK/tracked.txt" || { echo "FAIL scope files not tracked" >&2; exit 1; }

git diff 002ae1f2 -- pkg/state/session_store.go pkg/state/session_store_test.go pkg/gateway/list_page.go pkg/gateway/list_page_test.go > "$WORK/diff_wt.txt" || { echo "FAIL git diff 002ae1f2 worktree" >&2; exit 1; }
test ! -s "$WORK/diff_wt.txt" || { echo "FAIL four go files differ from 002ae1f2 in worktree" >&2; exit 1; }
git diff 002ae1f2 HEAD -- pkg/state/session_store.go pkg/state/session_store_test.go pkg/gateway/list_page.go pkg/gateway/list_page_test.go > "$WORK/diff_head.txt" || { echo "FAIL git diff 002ae1f2 HEAD" >&2; exit 1; }
test ! -s "$WORK/diff_head.txt" || { echo "FAIL four go files differ between 002ae1f2 and HEAD" >&2; exit 1; }
git status --porcelain -- pkg/state/session_store.go pkg/state/session_store_test.go pkg/gateway/list_page.go pkg/gateway/list_page_test.go > "$WORK/status_scope.txt" || { echo "FAIL git status scope" >&2; exit 1; }
test ! -s "$WORK/status_scope.txt" || { echo "FAIL four go files dirty in worktree/index" >&2; cat "$WORK/status_scope.txt" >&2; exit 1; }

git merge-base --is-ancestor 72ee4016884b2bf79e0e4f43104d917aac544477 HEAD || { echo "FAIL 72ee4016 is not ancestor of HEAD" >&2; exit 1; }
git merge-base --is-ancestor 002ae1f22d7a488e944b4d78c701adefac55974b HEAD || { echo "FAIL 002ae1f2 is not ancestor of HEAD" >&2; exit 1; }

c1=$(grep -cF 'func (s *SessionStore) SessionTitle(ctx context.Context, id string) (string, error) {' pkg/state/session_store.go || true)
test "$c1" = "1" || { echo "FAIL SessionTitle signature count=$c1" >&2; exit 1; }
c2=$(grep -cF 'func (s *Server) logSessionTitles(ctx context.Context, ids []string) map[string]string {' pkg/gateway/list_page.go || true)
test "$c2" = "1" || { echo "FAIL logSessionTitles signature count=$c2" >&2; exit 1; }
c3=$(grep -cF 'title, err := s.Sessions.SessionTitle(ctx, id)' pkg/gateway/list_page.go || true)
test "$c3" = "1" || { echo "FAIL per-id SessionTitle loop anchor count=$c3" >&2; exit 1; }
c4=$(grep -cF 'titles := s.logSessionTitles(ctx, sessions)' pkg/gateway/list_page.go || true)
test "$c4" = "1" || { echo "FAIL logRows call anchor count=$c4" >&2; exit 1; }
c5=$(grep -cF 'titles := s.logSessionTitles(r.Context(), ids)' pkg/gateway/list_page.go || true)
test "$c5" = "1" || { echo "FAIL handleLogExchange call anchor count=$c5" >&2; exit 1; }
c6=$(grep -cF 'const sessionLastActiveChunk = 400' pkg/state/session_store.go || true)
test "$c6" = "1" || { echo "FAIL sessionLastActiveChunk anchor count=$c6" >&2; exit 1; }
c7=$(grep -c 'SessionTitle(' pkg/state/session_store.go || true)
test "$c7" -ge 1 || { echo "FAIL SessionTitle( absent from session_store.go" >&2; exit 1; }

n1=$(grep -c '^func TestSessionTitles' pkg/state/session_store_test.go || true)
n2=$(grep -c '^func TestLogsNamesEveryDistinctSessionOnThePage' pkg/gateway/list_page_test.go || true)
n3=$(grep -c '^func TestLogsTitlesAreNilWhenSessionStoreFails' pkg/gateway/list_page_test.go || true)
test "$n1" = "0" && test "$n2" = "0" && test "$n3" = "0" || { echo "FAIL new test names already exist: $n1 $n2 $n3" >&2; exit 1; }

set +e
grep -rn 'sessionTitlesChunk' pkg/state/ > "$WORK/collide.txt" 2>&1
grc=$?
set -e
test "$grc" = "1" && test ! -s "$WORK/collide.txt" || { echo "FAIL sessionTitlesChunk pre-existing or grep error rc=$grc" >&2; cat "$WORK/collide.txt" >&2; exit 1; }

set +e
grep -rnw 'SessionTitles' pkg/state/ pkg/gateway/list_page.go > "$WORK/w.txt" 2>&1
wrc=$?
set -e
test "$wrc" = "1" && test ! -s "$WORK/w.txt" || { echo "FAIL word SessionTitles already present or grep error rc=$wrc (keep -w: logSessionTitles is not a -w match)" >&2; cat "$WORK/w.txt" >&2; exit 1; }

START_SHA=$(git rev-parse HEAD)
case "$START_SHA" in *[!0123456789abcdef]* | "") echo "FAIL START_SHA not lowercase hex: $START_SHA" >&2; exit 1 ;; esac
test "${#START_SHA}" = "40" || { echo "FAIL START_SHA length != 40" >&2; exit 1; }
printf '%s=%s\n' START_BASE "$START_SHA"
echo DRIFT_OK
```

## Status

- **Priority**: P2（结果正确性不丢；代价是有上界的 N+1：`GET /api/logs` 一页最多 100 行，最坏 100 次串行 SQL 往返。SQLite 上是进程内主键查找，MySQL / PostgreSQL 上每次查找是一次网络往返，代价最实）
- **Effort**: S（store 侧照同文件 `LastActiveByIDs` 的既有分块模式新增一个约 80 行的 `SessionTitles`；gateway 侧把一个私有函数体换成一次批量调用；新增 2 个 store 测试与 2 个 gateway 测试）
- **Risk**: LOW（不改 `SessionTitle` 函数体、不改 `sessionTitleSelectSQL`、不改 schema/SQL 快照；gateway 只改一个私有函数体，签名和两个调用点不动，正常与出错路径的页面 JSON 均不变）
- **Depends on**: 无文件级阻塞依赖；串行批次按 advisor 顺序执行（`573, 476, 478, 479, 480, 481, 482, 483, 490, 484` 与本计划 4 个范围文件均不相交：490 改 `pkg/migrate` 与 `sqlite_sql_snapshot.json`，484 改 `ftsindex*`，479 改 `supervisor*`/`subagent*`/`run_control*` 等，573 为 gateway web 安全加固且不碰本计划 4 文件）。490 先于 485 改动 SQL 快照，因此本计划**绝不**拿 `002ae1f2` 或固定条数（如 306）比较快照，只与 `START_BASE`（`$BASE` / 提交前 `HEAD`）比或看 `pkg/architecture` 全绿。
- **Category**: performance / N+1（state + gateway）
- **Planned at**: commit `72ee4016884b2bf79e0e4f43104d917aac544477`（dev HEAD，已包含 476 与 478），2026-12-30；内容核对基线 `002ae1f2` 与起点 `72ee4016` 在这 4 个文件上 diff 实测为空。下文行号均指 `72ee4016`，行号漂移本身不算 STOP，**内容锚不一致才算 STOP**。

## Why this matters

`GET /api/logs` 一页默认 50 行、上限 `listMaxPageSize = 100`（`pkg/gateway/list_page.go:57,158,222`），每行补一个会话标题时，`logSessionTitles` 对每个不同 id 各发一条 `SessionTitle` 主键查询。一页有 `D` 个非空不同会话 id 时，串行发出 `D` 条 `SELECT`（`D <= 100`，上限最多 100 次网络往返）。仓库已有逐字同构的批量范式 `LastActiveByIDs`（`pkg/state/session_store.go:1212-1266`）证明三方言 `IN (...)` 占位符拼接与 400 分块写法正确。本计划把标题查询改成每 400 个唯一 id 一条批量 `SELECT`，页面标题查询往返数从 `D` 降为 `ceil(D/400)`（页面上 `1 <= D <= 100` 时即从最多 100 次降为 1 次，`D = 0` 时为 0 次），同时保持页面 JSON 输出不变。另一处 `handleLogExchange`（`list_page.go:344`）调用同一私有函数，也自动受益（它的 id 数是 `1 + len(exchange.Concurrent)`，超过 400 时按 400 自动分块为 `ceil(D/400)` 次查询）。

## Current state

以下事实均在 `72ee4016` 实读源码核实。

### 1. `logSessionTitles` 当前逐 id 查询，只有两个调用点且都只索引读 map

`pkg/gateway/list_page.go:432-457`（函数签名与 4 行 doc 注释合计 26 行）：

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
		title, err := s.Sessions.SessionTitle(ctx, id)
		if err != nil {
			continue
		}
		titles[id] = title
	}
	return titles
}
```

全仓库 `list_page.go` 内 `logSessionTitles(` 共 3 行（1 处定义 + 2 处调用）：
- `handleLogExchange`（`:344` `titles := s.logSessionTitles(r.Context(), ids)`）：后续只在 `:345` 读 `titles[exchange.Scope.Session]`、`:348` 读 `titles[call.Session]`。
- `logRows`（`:416` `titles := s.logSessionTitles(ctx, sessions)`）：后续只在 `:422` 读 `titles[row.Session]`（`logRows` 开头 `:411-414` 已跳过空 `row.Session`）。
- 三处消费全是 **map 索引读取**，没有任何写入、`range` 或依赖非 nil 的操作。Go 语言规范保证**读取 nil map 返回键类型零值（`string` 即 `""`）且不 panic**，`len(nil map)` 也是 0。因此 `logSessionTitles` 在 `s.Sessions == nil` 或 store 出错时返回 nil map 对两个调用点完全安全，最终 JSON `session_title` 仍为空。

`logSessionTitles` 原本**不写任何日志**（store 出错只是 `continue` 静默跳过）；原稿 Step 3 的目标实现同样不写日志。`pkg/gateway/list_page.go` 没有 import `log/slog`；`pkg/architecture/cache_test.go:2132` 的 `engineLogPackages` 为 `["run", "turn", "assembly", "llm", "tool"]`（不含 `gateway`，但保持不新增 import 本就不依赖这一点）。所以目标代码**不新增 `slog` 日志、不新增 import**，并在 doc 注释里写明错误被吞且不留半页部分结果的理由。注意这与 `logRows` 对 `logProjectsByKey` 出错返回 500（`:406-409`）的不一致是既有设计：项目名出错仍 500，本计划**不改** `logProjectsByKey`、也不统一 HTTP 状态码。

### 2. `SessionTitle` 的精确语义与 `LastActiveByIDs` 的分块范式

`SessionTitle`（`pkg/state/session_store.go:1469-1489`，`72ee4016` 原文）：

```go
func (s *SessionStore) SessionTitle(ctx context.Context, id string) (string, error) {
	if s == nil || s.db == nil {
		return "", nil
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return "", nil
	}
	var title string
	err := s.db.QueryRowContext(ctx, sessionTitleSelectSQL.For(dbx.DialectOf(s.db)), id, s.AgentID()).Scan(&title)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if title = strings.TrimSpace(title); title == id {
		return "", nil
	}
	return title, nil
}
```

关键事实：
- `sessionTitleSelectSQL`（`session_store.go:121-125`）是 `dbx.SQL` 三方言语句（SQLite/MySQL `SELECT title FROM fb_sessions WHERE id=? AND agent_id=?`，Postgres `$1/$2`）。`fb_sessions.id` 在三方言都是单列 `PRIMARY KEY`（`schema.sql:71`、`schema_mysql.sql:93`、`schema_postgres.sql:88`），另有 `UNIQUE (id, agent_id)`，不会给一个 id 返回两行不同 title；批量 `SELECT id, title` 每个命中行只对应一个 map 键，不存在「`QueryRow` 取第一行、map 留最后一行」分歧。
- `SessionTitle` 对**入参 id 先 `strings.TrimSpace`**（空则返回 `"", nil`）；对 `sql.ErrNoRows` 返回 `"", nil`；查到行后 `title = strings.TrimSpace(title)`，`title == id` 时返回 `""`，其余情况返回已 trim 的 `title`（若 trim 后为空串，自然 `return title` 也是 `""`）。
- 批量版 `SessionTitles` 逐字沿用 Step 1 的目标代码：入参同样 `strings.TrimSpace` 并跳过空串、再做 `seen` map 去重；SQL 行内同样 `strings.TrimSpace(title)`，把 `title == "" || title == id` 的行留空（不进 map），其余写入 `out[id] = title`。于是对任意 id，`SessionTitle` 返回 `""` 时批量 map 要么无此键、要么（不会）有空值——map 索引 `batch[id]` 恒等于 `""`；非空时 `batch[id]` 与 `SessionTitle` 返回的已 trim 字符串逐字相等。**一致性靠同一组 trim/判等表达式构造保证，不靠巧合**，并由 `TestSessionTitlesAgreesWithSessionTitle` 逐 id 断言 `batch[id] == single` 钉死。
- 「无标题」在 map 形状上表示为**键不存在**而非 `key: ""`（与 `LastActiveByIDs` 注释一致）：调用方 `titles[id]` 与 `len`/索引语义对两种读法一致，`logRow.SessionTitle` 带 `json:"session_title,omitempty"`（`list_page.go:181`），空字符串字段在 JSON 中被省略，既有 `TestLogsListsRecordsWithNames` 断言解码后的 `SessionTitle` 为空（`:245` `require.Empty`），不依赖键是否存在，JSON 输出不变。
- `s.AgentID()`（`session_store.go:851-858`）内部加 `s.agentMu.RLock()`（与 `BindPrimaryAgent` 写锁配对）；**必须调 `s.AgentID()`，不要直接读 `s.agentID` 字段**（直读会在并发绑定时 data race）。
- `dbx` 精确签名（`pkg/state/dbx/dbx.go`）：`func Placeholder(d Dialect, n int) string`（`:69`，Postgres 返回 `$n`，SQLite/MySQL 返回 `?`）与 `func Placeholders(d Dialect, start, n int) string`（`:78`，从第 `start` 个参数起生成 `n` 个逗号分隔占位符，`n <= 0` 返回 `""`）。目标代码用 `d := dbx.DialectOf(s.db)`、`dbx.Placeholders(d, 1, len(chunk))` 和 `dbx.Placeholder(d, len(chunk)+1)`，`args` 先按 `chunk` 顺序 append id、最后 append `s.AgentID()`——与 `LastActiveByIDs`（`session_store.go:1230-1237`）参数顺序与编号逐字一致，Postgres 编号 `$1..$len(chunk)` 加 `$len(chunk)+1` 严丝合缝。
- 分块常量 `const sessionTitlesChunk = 400` 放在 `SessionTitle` 与 `SetParentSessionID` 之间的新增块内，**全文件恰好 1 处**；400 远低于 SQLite 默认绑定参数上限 999（再加 1 个 `agent_id` 参数共 401 个绑定参数），也在 MySQL/PostgreSQL 参数上限之内。分块循环内 `rows.Close()` 写三处（Scan 失败、`rows.Err()`、正常结束），不用 `defer`（避免把多块 `rows` 攒到函数返回才关闭、占住连接）——这是 `LastActiveByIDs` 的既有写法。
- 空输入行为（非 nil store）：`cleaned` 为空时 `for start := 0; start < len(cleaned); ...` 零次迭代、**不发任何 SQL**，返回 `make(map[string]string, ...)` 创建的**非 nil 空 map 与 nil error**；`s == nil || s.db == nil` 提前返回 `nil, nil`。测试对 `nil`、`[]string{}`、纯空白 id 输入钉住非 nil 空 map，对 `nil` store 钉住 `nil` map 且无 error。

### 3. `SessionTitle` 的其他调用方不动

`72ee4016` 全 `pkg/` 非测试 `.SessionTitle(` 调用共 11 处：1 处在 `list_page.go:450`（本次替换掉），其余 **10 处全部不动**——`pkg/gateway` 4 处（`agents_api.go:161`、`api_extra_sessions.go:420`、`api_extra_settings.go:1073`、`slash_handlers.go:90`），`pkg/tui` 5 处（`chat_session.go:1145`、`chat_session.go:2638`、`chat_slash.go:110`、`chat_surface.go:671`、`tty_session.go:424`），`pkg/turn` 1 处接口调用（`pkg/turn/executor.go:1199`）。（`pkg/tui/notify.go:2080`、`pkg/turn/model.go:435` 是接口签名声明，不是调用。）`SessionTitle` 函数体必须**逐字节不变**（`done-scope` 用 `awk` 从 `^func (s *SessionStore) SessionTitle(` 提取到第一个列 0 的 `}`，与 `git show "$BASE:pkg/state/session_store.go"` 的同段提取做 `diff`，要求非空、各含 1 个列 0 `}` 且 diff 为空）。

### 4. 测试夹具、`Ensure`/`SetTitle` 签名与 SQL CHECK 约束（`\t` 可入库已核实）

- `Ensure` 签名是 `func (s *SessionStore) Ensure(ctx context.Context, id string, title string) error`（`session_store.go:968`）——**第 2 参是 `id`，第 3 参才是 `title`**。它只对 `id` 做 `strings.TrimSpace`；title 经 `dbx.ValidText(title)` **原样写入、不 trim、不回退成 id**。`dbx.ValidText`（`pkg/state/dbx/text.go:37-41`）只替换非法 UTF-8 字节与 NUL 为 U+FFFD，**原样保留 tab、换行与空格**（源码注释明确写了 tabs 保留）。
- `SetTitle` 签名是 `func (s *SessionStore) SetTitle(ctx context.Context, id string, title string) error`（`session_store.go:1446-1464`）：先 `TrimSpace` title 并 `dbx.ValidText`，trim 后为空则把 title 设成 `id`，先调 `s.Ensure(ctx, id, title)`（不存在时会创建行！）再 `UPDATE` 该 agent 的 title。本计划测试中 `"named"` 先用 `ours.Ensure(ctx, "named", "第一个名字")` 显式建行、后面再 `SetTitle` 改名，语义不依赖「不存在行的 `SetTitle` 行为」假设。
- **`"\t"` title 的 DDL CHECK 核查结论：允许入库，不是不可达状态，保留进测试。** 三方言建表 DDL：
  - `pkg/state/schema.sql:75`：`title TEXT NOT NULL CHECK (TRIM(title) <> '')`
  - `pkg/state/schema_mysql.sql:95`：`title TEXT NOT NULL CHECK (TRIM(title) <> '')`
  - `pkg/state/schema_postgres.sql:90`（`title TEXT NOT NULL`）+ `:110`（表级 `CHECK (TRIM(title) <> '')`）
  三引擎 SQL 单参数 `TRIM` 默认只剥 `0x20` 空格（不剥 tab），所以 `"\t"` 在 SQL `TRIM` 下仍是 `"\t"`，`TRIM(title) <> ''` 成立；而 Go `strings.TrimSpace("\t")` 为 `""`。这正是「入库合法、但 Go 读侧视为空白」的真实可达状态（纯空格 `"   "` 才会被 SQL `CHECK` 拒绝，本计划绝不插入纯空格标题）。测试里对 `"blank"` 断言的是**与 `SessionTitle` 一致的不变量**（`batch["blank"] == single` 且 `batch` 中 `"blank"` 键不存在），不靠硬编码 `\t` 的 SQL 行为；同时对 `"padded"`（`"  前后有空格  "`）断言 trim 后值为 `"前后有空格"`。
- **测试 DB helper 与方言门挂钩**：
  - `openStateDB(t)` 定义在 `pkg/state/action_service_test.go:1344-1352`，内部调 `OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))`。
  - `OpenStateForTest`（`pkg/state/db.go:288-299`）读环境变量 `FOREBRAIN_TEST_DATABASE_URL`：未设置时开 SQLite；设置时按路径 hash 在服务器上重建独立 `fbt_<hash>` scratch 库并通过 `OpenFromConfig` 打开对应引擎。因此两个新 store 测试**真实走服务器引擎**（当该环境变量传入时），不静默退回 SQLite。测试夹具写入只用 `Ensure`/`SetTitle` store 方法，查询只用 `SessionTitles`/`SessionTitle`（内部走 `dbx` 方言占位符），无 SQLite 专有 SQL、无 `t.Skip`。
  - gateway `newLogFixtureAt`（`pkg/gateway/list_page_test.go:109-118`）也调 `state.OpenStateForTest`（`:113`）开库；但本计划 `done-live-db` 只承诺并执行 `./pkg/state` 的两个 `TestSessionTitles...` 服务器腿（2 个测试精确 PASS），**不虚报** gateway 测试在 MySQL/PG 上跑过。gateway 新测试在 SQLite 全量 `./pkg/gateway` 门禁里跑绿。
  - `scripts/test-db.sh` 的 `engine_arms`（`:80-93`）：`./pkg/state/` 正则片段为 `Dialect|Schema|Open|Reap|SearchBackslash|StoreRepairs|Repair|Parts|Output|Events|Artifact|Project|LLMModel|EnvVar`，`./pkg/gateway` 为 `ControlPlane|RunControl|Channels|LLMModelsAPI|SubscriptionsAPI|EnvVarsAPI`——**两个正则都不匹配 `TestSessionTitles` 或新 `TestLogs...` 测试**！所以不能靠 `test-db.sh` 的 state/gateway arm 覆盖新测试；`done-live-db` 用直接 URL 环境变量跑 `go test`（URL 取自 `scripts/test-db.sh:28-29`：`mysql://root:fb@127.0.0.1:13306/fbt` 与 `postgres://postgres:fb@127.0.0.1:15432/postgres?sslmode=disable`），且**绝不修改 `scripts/test-db.sh`**。

### 5. SQL 快照扫描器为什么对本改动不新增收集项（不隐藏 SQL）

实读 `pkg/architecture/sqlite_sql.go:19-28,67-123` 与 `scripts/sqlite-sql-snapshot/main.go`：
- `sqliteStatementScan` 跳过 `pkg/state/dbx` 目录和 `*_test.go`；只收集两类 AST：
  1. `dbx.SQL{...}` 复合字面量里 `SQLite:` 字段为 `*ast.BasicLit` 字符串字面量的文本（`:90-97`）；
  2. 传给 `Exec`/`ExecContext`/`Prepare`/`PrepareContext`/`Query`/`QueryContext`/`QueryRow`/`QueryRowContext` 的参数列表中**第一个类型为 `*ast.BasicLit` 且 `Kind == token.STRING` 的直接字符串字面量参数**（`:98-114`）。
- 既不是直接字面量、也不在任何 `dbx.SQL` 里的查询调用（循环遍历完 `x.Args` 没找到 `*ast.BasicLit` 字符串）只追加到 `dynamic` 列表（`:115-117`）。`dynamic` 在 `TestSQLiteStatementsUnchanged`（`pkg/architecture/sqlite_sql_test.go:28-36`）里**只做 `t.Logf` 记录，没有条数断言**（全仓库对 `DynamicSQLSites` 的调用只有 `sqlite_sql.go` 定义与 `sqlite_sql_test.go` 日志打印这两处）。
- 本计划 `SessionTitles` 的 `QueryContext` SQL 参数是按 `LastActiveByIDs`（`session_store.go:1235-1236`）**完全相同的运行时拼接写法**：反引号片段 `` `SELECT id, title FROM fb_sessions WHERE id IN (` `` + 变量 `placeholders` + 反引号片段 `` `) AND agent_id=` `` + 函数调用 `dbx.Placeholder(...)`。这在 AST 里是 `*ast.BinaryExpr`（`+` 连接），传给 `QueryContext` 的参数列表里没有任何 `*ast.BasicLit` 字符串参数，因此：
  - 不产生新的快照收集字符串，`TestSQLiteStatementsUnchanged` 保持绿、`sqlite_sql_snapshot.json` **零 diff**；
  - `pkg/architecture/dialect_coverage.go` 的 `RawSQLStatements`（`:112-160`）同样只收 `*ast.BasicLit` 字符串参数，所以 `TestStatementsHaveDialectArms` 也不会把运行时拼接的 `IN (...)` 当作未翻译裸 SQL（与 `LastActiveByIDs` 现状完全一致——其前缀 `'SELECT id, updated_at FROM fb_sessions WHERE id IN ('` 在 `72ee4016` 快照 JSON 中出现 0 次，快照实测共 306 条、`SessionTitle` 的 `SQLite:` 字面量在快照中出现 1 次）。
  - 这是**照抄同文件 `LastActiveByIDs` 既有代码模式与方言占位符 API**，不是用 `fmt.Sprintf` 或变量藏字面量去骗扫描器；SQL 全文直接摆在源码反引号片段里供人工审查。若执行时 `TestSQLiteStatementsUnchanged` 或快照 diff 意外变红，**不要重新生成快照、不要改写 SQL 形态绕过检查**，直接 STOP #4 汇报 advisor。

### 6. 既有测试现状（`72ee4016` 源码与 Step 0 实跑核对）

- `pkg/state` 已有 `TestLastActiveByIDs`（`session_store_test.go:1302-1358`），其结尾 4 行是 `s2` 的插入锚点；不存在任何以 `TestSessionTitles` 开头的测试函数，也不存在 `sessionTitlesChunk` 标识符（`grep` 预检 0 命中）。
- `pkg/gateway` 全包匹配 `^TestLogs` 的既有测试**恰好 4 个**（均在 `pkg/gateway/list_page_test.go`）：`TestLogsListsRecordsWithNames`（`:175`）、`TestLogsProjectFilterTakesTheProjectID`（`:250`）、`TestLogsRejectsBadParameters`（`:279`）、`TestLogsRejectsNonGet`（`:294`）；4 个测试内均无 `t.Run` 子测试、无 `t.Skip`（Step 0 实跑确认基线 `list=4 pass=4 run=4 fail=0 skip=0`）。
- `s4` 新增 2 个以 `TestLogs` 开头的测试后，`^TestLogs` 匹配数与顶层 PASS 数变为 **`6`**（`4 + 2`）。
- `72ee4016` 上 `pkg/architecture` **基线就是全绿 `ok`**（不是旧计划草稿声称的两条既有 FAIL；Step 0 实跑 `pkg/state`、严格 clean-only `pkg/gateway`、`pkg/architecture` 三包全绿才允许开始改代码）。

## Commands you will need

下表只列无筛选全量命令；所有带测试名正则的命令都放在后面对应的 fenced bash 代码块里，不写进表格单元格。

| 用途 | 命令（均需块内导出的 cgo/pdfium/临时 home 环境） | 成功预期 |
|---|---|---|
| vet | `go vet -tags fts5 ./pkg/state ./pkg/gateway` | 退出码 0，输出为空 |
| store 全量测试 | `go test -tags fts5 ./pkg/state -count=1` | 退出码 0，`ok` 1 行，`FAIL`/`build failed` 0 |
| gateway 全量测试 | `go test -tags fts5 ./pkg/gateway -count=1` | 退出码 0，`ok` 1 行，`FAIL`/`DATA RACE`/`build failed` 0 |
| 架构门禁全量 | `go test -tags fts5 ./pkg/architecture -count=1` | 退出码 0，`ok` 1 行，`FAIL`/`build failed` 0 |
| 提交信息校验 | `scripts/check-commit-message.sh <消息文件路径>`（或 `bash scripts/check-commit-message.sh <路径>`） | 退出码 0 |

## Scope

**In scope（只允许修改、stage、commit 这 4 个既有文件，与 Drift 4 路径、`done-scope` 的 `want` 排序列表完全一致）**：
- `pkg/state/session_store.go`（新增 `sessionTitlesChunk = 400` 常量与 `SessionTitles` 方法，放在 `SessionTitle` 之后、`SetParentSessionID` 之前；`SessionTitle` 与 `sessionTitleSelectSQL` 不动）
- `pkg/state/session_store_test.go`（在 `TestLastActiveByIDs` 之后新增 `TestSessionTitles`、`TestSessionTitlesAgreesWithSessionTitle` 2 个函数）
- `pkg/gateway/list_page.go`（整体替换 `logSessionTitles` 的 doc 与函数体，签名不变）
- `pkg/gateway/list_page_test.go`（在 `TestLogsListsRecordsWithNames` 之后新增 `TestLogsNamesEveryDistinctSessionOnThePage`、`TestLogsTitlesAreNilWhenSessionStoreFails` 2 个函数）

**Out of scope（即使看起来顺手也绝不碰）**：
- `pkg/architecture/testdata/sqlite_sql_snapshot.json` 与 `pkg/architecture/testdata/graph.json`（均须相对 `START_BASE` 零 diff；不跑 `package-graph.sh`、不跑 `sqlite-sql-snapshot`）。
- `plans/` 下所有文件（包括 `plans/README.md` 与本计划文件；不更新状态、不提交）。
- `SessionTitle`、`sessionTitleSelectSQL`、`LastActiveByIDs`、`SetTitle`、`Ensure`、`logProjectsByKey`、`logProjectKey`、`logRows`（除它内部调 `logSessionTitles` 的既有代码行不动）、`handleLogExchange`、`handleLogs`、`listMaxPageSize`、任何 schema/迁移 SQL、`scripts/test-db.sh`。
- 其他 10 处 `SessionTitle` 调用点（尤其 `agents_api.go` roster 与 `api_extra_settings.go` 心跳列表的同形 N+1：它们对 store 错误返回 500，改成吞错会改变 HTTP 状态码，明确留给后续独立 finding）。
- 不新建任何 `.go` 文件，不新增任何 import（4 个文件现有 import 已足够：`session_store.go` 有 `strings` 与 `pkg/state/dbx`；`session_store_test.go` 有 `context`、`fmt`、`testing`；`list_page.go` 有 `context`；`list_page_test.go` 有 `context`、`encoding/json`、`net/http`、`path/filepath`、`testing`、`time`、`pkg/state`、`pkg/telemetry`、`require`），因此 `TestFanOutOnlyShrinks` 与 `TestImportsAreGroupedStdlibFirst` 不受影响。
- 不注册假 SQL driver 数查询、不把 `s.Sessions` 从 `*state.SessionStore` 改成接口、不写墙钟性能断言、不用 `fmt.Sprintf`/变量拆字去隐藏 SQL 绕扫描器、不启动 Docker、不拉镜像、不访问外网、不 `go clean -cache`。

超出上述 In scope 的要求（顺手批量化 `logProjectsByKey` 或其他 `SessionTitle` N+1、改 HTTP 错误状态码、加文件/加 import、改快照或 `plans/`、用假 driver/接口脚手架/墙钟断言伪造验证）一律触发 STOP #11，停下来汇报而不是扩范围。

## Git workflow

- 在派发给你的 worktree（分支从开工 `HEAD` 切出）内执行；不 push、不开 PR、不合并进用户分支。
- **只做一次提交**，放在 Step 5 三个预提交门禁全绿之后（`step5-commit` 块），Conventional Commits 标题 `perf(state): batch session title lookups for log pages`（type `perf` 在 `scripts/check-commit-message.sh` 允许列表 `feat|fix|perf|refactor|test|docs|build|ci|chore|revert` 内，scope `state` 合法，标题全小写开头、无结尾句点、长度 <100）。正文含 `Why:` / `What:` / `Verification:`，对 live DB 只写「结果以 `done-live-db` 输出 token 为准，未跑不谎称 OK」的真实措辞，不虚报 MySQL/PG 通过。`git commit -s -F "$msg"` 自动加唯一 `Signed-off-by: wubin1989 <328454505@qq.com>`（仓库 `user.name`/`user.email` 已配置为该身份）。
- **`plans/README.md` 和本计划状态由 advisor 维护**：即使通用模板默认让 executor 更新 README，本计划显式覆盖该默认——**你不要改任何 `plans/` 文件**，`done-scope` 会断言 `plans/` 相对 `START_BASE` 零 diff。

### Bootstrap（Drift 通过后、Step 0 基线之前执行；幂等，重复执行结果相同）

作用：从主 worktree（通过 `git rev-parse --path-format=absolute --git-common-dir` 去掉末尾 `/.git` 得到真实 `$MAIN`）把 cgo 编译所需的 `third_party/libtokenizers` 与 `third_party/pdfium` **存在的平台子目录**用符号链接接进来（只处理 `darwin_amd64 darwin_arm64 windows_amd64 linux_amd64 linux_arm64` 这五个平台名，且源目录存在 `[ -d ... ]`、目标尚不存在 `[ ! -e ... ]` 且非悬空链接 `[ ! -L ... ]` 才 `ln -s`；不链接 `$MAIN` 里其他杂项文件或指向自身的链接），在 `$MAIN` 下建成真实目录 `third_party/libtokenizers`、`third_party/pdfium`，**`third_party/silk` 完全不动**（`test -d` 验证存在），并把 `$MAIN/pkg/gateway/dist/.` 复制进 `pkg/gateway/dist/`（gitignored，只覆盖忽略文件，`.gitkeep` 不动）。块末断言 `git status --porcelain` 完全为空并打印 `BOOTSTRAP_OK`；失败触发 STOP #2。

```bash
# plan485: bootstrap
set -eu
MAIN=$(git rev-parse --path-format=absolute --git-common-dir)
case "$MAIN" in
  */.git) MAIN=${MAIN%/.git} ;;
  *) echo "FAIL unexpected git common dir: $MAIN" >&2; exit 1 ;;
esac
test -d "$MAIN/third_party/libtokenizers" || { echo "FAIL main libtokenizers dir missing: $MAIN" >&2; exit 1; }
test -d "$MAIN/third_party/pdfium" || { echo "FAIL main pdfium dir missing: $MAIN" >&2; exit 1; }
test -d "$MAIN/pkg/gateway/dist" || { echo "FAIL main pkg/gateway/dist missing" >&2; exit 1; }

mkdir -p third_party/libtokenizers third_party/pdfium
for sub in libtokenizers pdfium; do
  for p in darwin_amd64 darwin_arm64 windows_amd64 linux_amd64 linux_arm64; do
    if [ -d "$MAIN/third_party/$sub/$p" ] && [ ! -e "third_party/$sub/$p" ] && [ ! -L "third_party/$sub/$p" ]; then
      ln -s "$MAIN/third_party/$sub/$p" "third_party/$sub/$p"
    fi
  done
done
test -d third_party/silk || { echo "FAIL third_party/silk missing" >&2; exit 1; }
mkdir -p pkg/gateway/dist
cp -R "$MAIN/pkg/gateway/dist/." pkg/gateway/dist/
test -z "$(git status --porcelain)" || { echo "FAIL git status non-empty after bootstrap" >&2; git status --porcelain >&2; exit 1; }
echo BOOTSTRAP_OK
```

## Approach（语义与分组契约）

代码分四组应用、每组验证一次后再进下一组，任何中间点都能编译且既有测试保持绿：

- **`s1`（store 方法先行，保证后续测试引用它时才能编译）**：在 `SessionTitle` 后插入原稿 Step 1 的 `SessionTitles` 实现（含上方紧邻的 `const sessionTitlesChunk = 400`）。核心语义：
   - store 内对输入 id `strings.TrimSpace`、跳过空串、`seen` map 去重后得到 `cleaned`（去重放 store，因为一页日志常反复提到同几个会话，重复 id 塞进 `IN` 白白浪费绑定参数；`LastActiveByIDs` 不去重是因为它调用方给的本就唯一，`SessionTitles` 必须自己去重）。map 本身以 session id 为键，跨块/跨位置重复输入不会产生重复键或错误值。
   - 每块最多 `sessionTitlesChunk = 400` 个唯一 id，`SELECT id, title FROM fb_sessions WHERE id IN (<placeholders>) AND agent_id=<placeholder>`，绑定参数顺序与占位符序号一一对应（Postgres `$1..$N` 与 `$N+1`）。
   - 扫描行后 `strings.TrimSpace(title)`，`title == "" || title == id` 跳过（不进 map），否则 `out[id] = title`；`QueryContext`/`Scan`/`rows.Err()` 出错时关闭 `rows` 并返回 `nil, err`（把错误留给调用方决策，store 层不吞错）。
   - `SessionTitle` 一个字节不动（`done-scope` 逐字节 diff 证明）。
- **`s2`（2 个 store 测试）**：`TestSessionTitles`（agent 隔离、三种「无标题」：缺行 / `title == id` / Go `TrimSpace` 后为空的 `"\t"`、重复与空白入参、跨 400 分块边界两块各有真实命名行 + 跨输入边界重复 id、空输入非 nil 空 map、nil store 行为）与 `TestSessionTitlesAgreesWithSessionTitle`（6 个覆盖各分支的 id 逐一对拍 `SessionTitle` 与 `SessionTitles` map 索引值，并断言恰好只有 `named` 与 trim 后的 `padded` 两个键存在）。
- **`s3`（替换 `logSessionTitles`）**：整个旧函数（含 4 行旧 doc）替换为一次 `s.Sessions.SessionTitles(ctx, ids)` 调用：
   - `s.Sessions == nil` → 返回 `nil`；`SessionTitles` 返回 error → 返回 `nil`（**不返回半页部分 map**——原 per-id 循环在 store 中途出错时返回非 nil 的部分 map，那些失败 id 在旧 map 里缺键索引也是 `""`，而成功的 id 有值；改成整次 nil 是更严格的「本次全空」契约，因为标题是只读装饰、状态库抖动不应让页面时有时无半套标题，且对调用方索引读取和 JSON 输出完全等价）；正常则返回 `titles`（若 store 返回 nil map 也原样返回 nil）。
   - 两个调用点与函数签名不变；不改 HTTP 状态码语义；不加 `slog`、不加 import。
- **`s4`（2 个 gateway 测试）**：`TestLogsNamesEveryDistinctSessionOnThePage`（一页 5 条记录覆盖 4 个不同会话：fixture 自带已命名会话 `"Gemini 工具循环 400 排查"`、新命名会话 `"cli-0003"` 被两条不同消息引用以证明同页重复 session id 各自映射正确、`title == id` 的未命名 `"cli-0002"` 为空标题、store 无此行的 `"cli-9999"` 为空标题；走真实 `fixture.get(t, "/api/logs", fixture.server.handleLogs)` 与 JSON 反序列化断言）与 `TestLogsTitlesAreNilWhenSessionStoreFails`（给 `fixture.server.Sessions` 单独挂一个**已关闭的独立 DB** 的 `SessionStore`——绝不用关闭 fixture 共享 DB 的粗暴做法，否则 `logProjectsByKey` 会因 `Projects` 共用同一 DB 而失败把页面变成 500！本测试保持 `Projects` 健康，直接断言 `logSessionTitles` 返回 `titles == nil`（`require.Nil`），再写一条日志走 `handleLogs` 断言 HTTP 200、记录正常返回、`SessionTitle` 为空且不 panic）。

## Test plan

| 测试 | 文件 | 钉住什么 | 类型 / 红绿归类 |
|---|---|---|---|
| `TestSessionTitles` | `pkg/state/session_store_test.go` | agent 边界；三种「无标题」（缺行、`title==id`、Go trim 后为空的 `"\t"`）键不存在；重复输入 id 与空白输入 id 输出正确；452 个去重后 id 跨 400/52 两块（`"named"` 在第 1 块、`"tail-named"` 在第 2 块）不丢不重置；nil/空/纯空白输入返回非 nil 空 map；nil store 返回 nil map 无错 | 新契约特征测试，在 `s1` 实现之后跑绿（无预提交假红） |
| `TestSessionTitlesAgreesWithSessionTitle` | `pkg/state/session_store_test.go` | 6 个 id 上 `batch[id] == SessionTitle(id)` 逐字相等（含 `"\t"`、前后空格 `"padded"`、`title==id`、跨 agent、缺行），且 map 恰好只有 2 个非空标题键 | 漂移护栏（特征测试，今天绿、将来漂移时变红） |
| `TestLogsNamesEveryDistinctSessionOnThePage` | `pkg/gateway/list_page_test.go` | 一页 4 个不同会话（含同一会话出现在 2 行）各自拿到正确 `session_title`；未命名与未知会话无 `session_title` 文本（解码为空）；走真实 `handleLogs` JSON | 页面级特征测试（输出设计为不变，改动前后都应绿） |
| `TestLogsTitlesAreNilWhenSessionStoreFails` | `pkg/gateway/list_page_test.go` | `Sessions` store 查询报错时 `logSessionTitles` 返回 **nil map**（`require.Nil` 非空即红）；`handleLogs` 仍返回 200、记录不丢、`session_title` 为空、不 panic | helper 层错误返回契约测试（Go 层 `nil` 返回值相对旧非 nil 空/部分 map 是刻意收窄的契约；HTTP JSON 层不变） |
| `TestLastActiveByIDs`、`TestLogsListsRecordsWithNames` 及全量三包测试（既有） | 两个测试文件 | 照抄参照的 `LastActiveByIDs` 未动；`session_title` 既有 JSON 形状与页面分页/过滤行为未变；全量无回归 | 回归护栏（全绿） |

### 诚实记账：没有伪造的 pre-fix 行为红，批量靠什么钉住

本计划本质是**查询次数优化（N+1 → 批量 IN）+ 私有 helper 错误返回 map 形状的刻意收窄**，正常页面 HTTP/JSON 输出在改动前后完全一致。**本计划不跑、也不声称任何「改动前必红」的批量行为测试**，更禁止用以下造假手段制造红→绿：
- 注册假 SQL driver 统计查询条数；
- 把 `Server.Sessions` 的具体类型 `*state.SessionStore` 改成接口只为注入计数假实现（给生产代码塞测试脚手架）；
- 写断言墙钟耗时或毫秒阈值的测试（负载机器上必 flaky）。

真正钉住「批量化确实发生且没有悄悄退回逐 id 查询」的是四层互相独立的证据：
- **函数体结构锚（`s3` Verify 与 `done-scope` 双重强制）**：用 `awk` 只截取 `logSessionTitles` 函数体（`^func ... logSessionTitles(` 到该函数列 0 `}`，断言恰含 1 个列 0 `}` 非空块），断言其中点号限定方法调用 `.SessionTitles(` 恰 1 次（且 `s.Sessions.SessionTitles(` 恰 1 次；不用裸 `SessionTitles(` 是因为它也会匹配函数签名行自身名字 `logSessionTitles(` 的后缀，导致干净的实现被误数为 2）、`SessionTitle(` 恰 **0** 次；全 `list_page.go` 的 `s.Sessions.SessionTitle(` 为 **0**；两个既有调用点字符串各 1 次。若有人把循环换回去（哪怕页面行为测试照样全绿），这个静态锚立刻变红。
- **分块与跨块行为测试**：`sessionTitlesChunk = 400` 字面量全文件恰 1 次；`TestSessionTitles` 的去重后 id 数为 452（`400 + 52`），第一块有真实存在的命名行 `"named"`、第二块末尾有真实存在的 `"tail-named"`，任何「只跑第一块」「每块重置 `out`」「丢掉尾块」的实现都会让 map 内容断言失败（`TestSessionTitles` 红）。注意原稿测试把所有假 bulk id 放前面、唯一真实行放最后会导致第一块零真实行，已修正为两块都有真实行；测试不需要真的向库里插入 450 行假会话（只有 2 个真实 DB 行，运行毫秒级），`IN` 参数数量与分块边界完全由去重后的 452 个 id 真实触发。输入去重本身对 map 结果的影响由重复 id 测试验证一致性，去重节省绑定参数这点由代码结构审查与 `SessionTitles` 源码确认，不虚构查询计数器去「证明」。
- **语义等价护栏**：`TestSessionTitlesAgreesWithSessionTitle` 逐 id 对拍 `SessionTitle`；`done-scope` 用 `awk` + `diff` 断言 `SessionTitle` 函数体与 `START_BASE` 逐字节一致（提取段非空且恰含 1 个列 0 `}`）。
- **无墙钟断言**：测试代码和门禁脚本都不写性能耗时阈值断言；测试运行耗时只作为执行事实记录报告。
## Steps

执行顺序总览（每个 `bash` 块都在 worktree 根目录以 POSIX `/bin/sh` 串行执行，等上一个退出码为 0 且看到要求的 marker 再跑下一个；任何块非零退出或缺 marker 都不要继续）：

- **Step 0**：在任何源码修改前跑 `step0-state` → `step0-gateway` → `step0-arch` 三个自包含基线块，打印各自 `*_OK` marker（`step0-gateway` 另打印 `STEP0_LOGS_BASELINE list=4 pass=4 run=4 fail=0 skip=0`）。
- **Step 1–4**：依次应用 `s1`、`s2`、`s3`、`s4` 四组 `EDIT` 块，每组应用完立即跑对应 Verify bash 块，通过后再应用下一组。**不要把四组代码一次性全改完再跑测试。**
- **Step 5**：依次跑 `step5-gate-state` → `step5-gate-gateway` → `step5-gate-arch`（三包全量测试严格串行，gateway 要求 clean-only `ok`、**没有「失败后单独重跑通过就算过」的 fallback**），全部通过后执行一次 `step5-commit`（看到 `COMMIT_OK`）。提交之后不再改任何文件、不再提交。
- **Done**：依次跑 `done-gates-1` → `done-gates-2` → `done-gates-3` → `done-live-db` → `done-scope`（都在提交后的 HEAD 上自包含运行）。如果你的 `START_BASE` 与 `done-scope` 第 2 行默认字面量不同，在运行 `done-scope` 前先按 Executor instructions 的单行替换规则改那一行 hex。

### Step 0 — 改动前全量基线（只跑测试，不改任何文件）

以下三块在任何 `EDIT` 应用之前运行。预期在 `72ee4016`（以及这 4 个文件零 diff 的后续串行 `START_BASE`）上全部干净通过：

- `step0-state`：全量 `go test -tags fts5 ./pkg/state -count=1`，`rc=0`、`^ok` 1 行、`--- FAIL` 0、`build failed` 0，末行打印 `STEP0_STATE_OK`。
- `step0-gateway`：先全量 `go test -tags fts5 ./pkg/gateway -count=1` 要求**严格 clean-only**（`rc=0`、`^ok` 1、`^--- FAIL:`/缩进 FAIL 合计 0、`DATA RACE` 0、`build failed` 0）；再对 `^TestLogs` 分别跑 `-list` 与 `-v`：断言 `-list` 恰好 4 个测试，`-v` 顶层 `RUN=4`、`PASS=4`、`FAIL=0`、`SKIP=0`、`rc=0`、`ok=1`，打印 `STEP0_LOGS_BASELINE list=4 pass=4 run=4 fail=0 skip=0` 与末行 `STEP0_GATEWAY_OK`。**若全量 `pkg/gateway` 在基线碰到已知的 TempDir 负载 flake，本块直接非零退出——按 STOP #3 停止并向 advisor 报告基线 flake 原文，绝不加「单独重跑该测试通过即放行」的 fallback 去掩盖脏基线。**
- `step0-arch`：全量 `go test -tags fts5 ./pkg/architecture -count=1` 要求 `rc=0`、`ok` 1 行、`FAIL`/`build failed` 0（同时证明改前 `TestSQLiteStatementsUnchanged` 快照门禁是绿的；块内只动态打印 `snapshot_entries_at_start=<当前条数>` 供报告参考，**不断言固定条数**），末行打印 `STEP0_ARCH_OK`。

**Step 0 块 1（`step0-state`）**：

```bash
# plan485: step0-state
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
WORK="$(mktemp -d /private/tmp/fb485-run.XXXXXX)"
export FOREBRAIN_HOME="$WORK/home"
export GOTMPDIR="$WORK/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
trap 'rm -rf "$WORK"' EXIT

set +e
go test -tags fts5 ./pkg/state -count=1 > "$WORK/state.log" 2>&1
rc=$?
set -e
ok_n=$(grep -cE '^ok[[:space:]]' "$WORK/state.log" || true)
fail_n=$(grep -cE '^[[:space:]]*--- FAIL:' "$WORK/state.log" || true)
bf_n=$(grep -c 'build failed' "$WORK/state.log" || true)
if [ "$rc" -ne 0 ] || [ "$ok_n" != "1" ] || [ "$fail_n" != "0" ] || [ "$bf_n" != "0" ]; then
  tail -n 60 "$WORK/state.log" >&2
  echo "FAIL baseline pkg/state rc=$rc ok=$ok_n fail=$fail_n bf=$bf_n" >&2
  exit 1
fi
grep -E '^ok[[:space:]]' "$WORK/state.log"
echo STEP0_STATE_OK
```

**Step 0 块 2（`step0-gateway`）**：

```bash
# plan485: step0-gateway
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
WORK="$(mktemp -d /private/tmp/fb485-run.XXXXXX)"
export FOREBRAIN_HOME="$WORK/home"
export GOTMPDIR="$WORK/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
trap 'rm -rf "$WORK"' EXIT

set +e
go test -tags fts5 ./pkg/gateway -count=1 > "$WORK/gw.log" 2>&1
rc=$?
set -e
ok_n=$(grep -cE '^ok[[:space:]]' "$WORK/gw.log" || true)
fail_n=$(grep -cE '^[[:space:]]*--- FAIL:' "$WORK/gw.log" || true)
bf_n=$(grep -c 'build failed' "$WORK/gw.log" || true)
race_n=$(grep -c 'DATA RACE' "$WORK/gw.log" || true)
if [ "$rc" -ne 0 ] || [ "$ok_n" != "1" ] || [ "$fail_n" != "0" ] || [ "$bf_n" != "0" ] || [ "$race_n" != "0" ]; then
  tail -n 80 "$WORK/gw.log" >&2
  echo "FAIL baseline pkg/gateway strict clean-only rc=$rc ok=$ok_n fail=$fail_n bf=$bf_n race=$race_n" >&2
  exit 1
fi

set +e
go test -tags fts5 ./pkg/gateway -count=1 -list '^TestLogs' > "$WORK/list.log" 2>&1
lrc=$?
set -e
test "$lrc" -eq 0 || { tail -n 40 "$WORK/list.log" >&2; echo "FAIL go test -list ^TestLogs rc=$lrc" >&2; exit 1; }
list_n=$(grep -cE '^Test' "$WORK/list.log" || true)

set +e
go test -tags fts5 ./pkg/gateway -count=1 -v -run '^TestLogs' > "$WORK/logs.log" 2>&1
trc=$?
set -e
top_pass=$(grep -cE '^--- PASS: ' "$WORK/logs.log" || true)
top_run=$(grep -cE '^=== RUN   [^/]+$' "$WORK/logs.log" || true)
t_fail=$(grep -cE '^[[:space:]]*--- FAIL:' "$WORK/logs.log" || true)
t_skip=$(grep -cE '^[[:space:]]*--- SKIP:' "$WORK/logs.log" || true)
t_bf=$(grep -c 'build failed' "$WORK/logs.log" || true)
t_ok=$(grep -cE '^ok[[:space:]]' "$WORK/logs.log" || true)
if [ "$trc" -ne 0 ] || [ "$list_n" != "4" ] || [ "$top_pass" != "4" ] || [ "$top_run" != "4" ] || [ "$t_fail" != "0" ] || [ "$t_skip" != "0" ] || [ "$t_bf" != "0" ] || [ "$t_ok" != "1" ]; then
  tail -n 60 "$WORK/logs.log" >&2
  echo "FAIL baseline ^TestLogs lrc=$lrc list=$list_n trc=$trc pass=$top_pass run=$top_run fail=$t_fail skip=$t_skip bf=$t_bf ok=$t_ok (measured expectation 4/4/0)" >&2
  exit 1
fi
grep -E '^ok[[:space:]]' "$WORK/gw.log"
echo "STEP0_LOGS_BASELINE list=$list_n pass=$top_pass run=$top_run fail=$t_fail skip=$t_skip"
echo STEP0_GATEWAY_OK
```

**Step 0 块 3（`step0-arch`）**：

```bash
# plan485: step0-arch
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
WORK="$(mktemp -d /private/tmp/fb485-run.XXXXXX)"
export FOREBRAIN_HOME="$WORK/home"
export GOTMPDIR="$WORK/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
trap 'rm -rf "$WORK"' EXIT

set +e
go test -tags fts5 ./pkg/architecture -count=1 > "$WORK/arch.log" 2>&1
rc=$?
set -e
ok_n=$(grep -cE '^ok[[:space:]]' "$WORK/arch.log" || true)
fail_n=$(grep -cE '^[[:space:]]*--- FAIL:' "$WORK/arch.log" || true)
bf_n=$(grep -c 'build failed' "$WORK/arch.log" || true)
if [ "$rc" -ne 0 ] || [ "$ok_n" != "1" ] || [ "$fail_n" != "0" ] || [ "$bf_n" != "0" ]; then
  tail -n 60 "$WORK/arch.log" >&2
  echo "FAIL baseline pkg/architecture rc=$rc ok=$ok_n fail=$fail_n bf=$bf_n" >&2
  exit 1
fi
python3 -c 'import json; print("snapshot_entries_at_start=" + str(len(json.load(open("pkg/architecture/testdata/sqlite_sql_snapshot.json")))))'
grep -E '^ok[[:space:]]' "$WORK/arch.log"
echo STEP0_ARCH_OK
```

### Step 1 — `s1`：在 `pkg/state` 新增 `SessionTitles`（方法先行，本组不加测试）

应用下面 `group="s1"` 的唯一一个 `EDIT` 块：在 `pkg/state/session_store.go` 的 `SessionTitle` 函数结束 `}` 之后、`SetParentSessionID` 之前插入常量 `sessionTitlesChunk = 400`（与 doc 注释一起）和 `SessionTitles` 方法。代码取自原稿 Step 1 并经当前源码接口逐行核对（`dbx.DialectOf`、`s.AgentID()`、`dbx.Placeholders(d, 1, len(chunk))`、`dbx.Placeholder(d, len(chunk)+1)`、`strings.TrimSpace` 均已核实签名与参数顺序）。`SessionTitle` 函数体与 `sessionTitleSelectSQL` 完全不动。

Verify（`s1-verify` 块，全部通过才算 Step 1 完成；失败触发 STOP #4）：
- `gofmt -l pkg/state/session_store.go` 输出为空；`go vet -tags fts5 ./pkg/state` 退出码 0。
- 既有 `^TestLastActiveByIDs$` 测试 `-v` 运行：`rc=0`、该测试 `^--- PASS: TestLastActiveByIDs (` 恰 1 次、`FAIL`/`SKIP`/`build failed` 全 0、`^ok` 1 行。
- `./pkg/architecture` 定向 `-v` 运行 `TestSQLiteStatementsUnchanged` 与 `TestStatementsHaveDialectArms`：恰好 2 个顶层测试选中、2 个 RUN、2 个 PASS，两个指定测试各 `^--- PASS: <名> (` 1 次，`FAIL`/`SKIP`/`build failed` 全 0、`rc=0`。
- 快照未变（提交前带标签的工作区核对：Step 5 唯一提交尚未发生，此时 `HEAD` 仍是 `START_BASE`）：`git diff --exit-code HEAD -- pkg/architecture/testdata/sqlite_sql_snapshot.json` 退出码 0 且输出为空。若快照意外变化，**绝不重新生成快照**，按 STOP #4 停止汇报。
- `git status --porcelain` 排序后恰好只有一行 ` M pkg/state/session_store.go`（证明 `s1` 只改了这一个文件、快照与 `plans/` 都没碰）。末行 marker `S1_VERIFY_OK`。

<!-- BEGIN EDIT id=s1-session-titles path=pkg/state/session_store.go group=s1 -->
Find:
```go
	return title, nil
}

func (s *SessionStore) SetParentSessionID(ctx context.Context, id string, parentSessionID string) error {
```
Replace with:
```go
	return title, nil
}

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

func (s *SessionStore) SetParentSessionID(ctx context.Context, id string, parentSessionID string) error {
```
<!-- END EDIT -->

**Verify 代码块**：

```bash
# plan485: s1-verify
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
WORK="$(mktemp -d /private/tmp/fb485-run.XXXXXX)"
export FOREBRAIN_HOME="$WORK/home"
export GOTMPDIR="$WORK/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
trap 'rm -rf "$WORK"' EXIT

gofmt -l pkg/state/session_store.go > "$WORK/fmt.txt"
test ! -s "$WORK/fmt.txt" || { echo "FAIL gofmt session_store.go:" >&2; cat "$WORK/fmt.txt" >&2; exit 1; }

set +e
go vet -tags fts5 ./pkg/state
vrc=$?
set -e
test "$vrc" -eq 0 || { echo "FAIL go vet pkg/state rc=$vrc" >&2; exit 1; }

set +e
go test -tags fts5 ./pkg/state -count=1 -v -run '^TestLastActiveByIDs$' > "$WORK/st.log" 2>&1
rc=$?
set -e
st_pass=$(grep -cE '^--- PASS: TestLastActiveByIDs [(]' "$WORK/st.log" || true)
st_fail=$(grep -cE '^[[:space:]]*--- FAIL:' "$WORK/st.log" || true)
st_skip=$(grep -cE '^[[:space:]]*--- SKIP:' "$WORK/st.log" || true)
st_bf=$(grep -c 'build failed' "$WORK/st.log" || true)
st_ok=$(grep -cE '^ok[[:space:]]' "$WORK/st.log" || true)
test "$rc" = "0" && test "$st_pass" = "1" && test "$st_fail" = "0" && test "$st_skip" = "0" && test "$st_bf" = "0" && test "$st_ok" = "1" || { tail -n 50 "$WORK/st.log" >&2; echo "FAIL s1 focused store tests rc=$rc pass=$st_pass fail=$st_fail skip=$st_skip bf=$st_bf ok=$st_ok" >&2; exit 1; }

set +e
go test -tags fts5 ./pkg/architecture -count=1 -v -run '^TestSQLiteStatementsUnchanged$|^TestStatementsHaveDialectArms$' > "$WORK/arch.log" 2>&1
arc=$?
set -e
a_pass=$(grep -cE '^--- PASS: ' "$WORK/arch.log" || true)
a_run=$(grep -cE '^=== RUN   [^/]+$' "$WORK/arch.log" || true)
a_sql=$(grep -cE '^--- PASS: TestSQLiteStatementsUnchanged [(]' "$WORK/arch.log" || true)
a_dial=$(grep -cE '^--- PASS: TestStatementsHaveDialectArms [(]' "$WORK/arch.log" || true)
a_fail=$(grep -cE '^[[:space:]]*--- FAIL:' "$WORK/arch.log" || true)
a_skip=$(grep -cE '^[[:space:]]*--- SKIP:' "$WORK/arch.log" || true)
a_bf=$(grep -c 'build failed' "$WORK/arch.log" || true)
a_ok=$(grep -cE '^ok[[:space:]]' "$WORK/arch.log" || true)
test "$arc" = "0" && test "$a_pass" = "2" && test "$a_run" = "2" && test "$a_sql" = "1" && test "$a_dial" = "1" && test "$a_fail" = "0" && test "$a_skip" = "0" && test "$a_bf" = "0" && test "$a_ok" = "1" || { tail -n 60 "$WORK/arch.log" >&2; echo "FAIL s1 architecture SQL guards arc=$arc pass=$a_pass run=$a_run sql=$a_sql dial=$a_dial fail=$a_fail skip=$a_skip bf=$a_bf ok=$a_ok" >&2; exit 1; }

# Pre-commit labelled worktree snapshot check: before Step 5's single commit,
# HEAD is still START_BASE, so this is snapshot worktree diff vs START_BASE.
git diff --exit-code HEAD -- pkg/architecture/testdata/sqlite_sql_snapshot.json > "$WORK/snap.diff" || { echo "FAIL snapshot changed vs pre-commit HEAD (never regen or hide SQL)" >&2; cat "$WORK/snap.diff" >&2; exit 1; }
git status --porcelain > "$WORK/status.raw" || { echo "FAIL git status" >&2; exit 1; }
LC_ALL=C sort "$WORK/status.raw" > "$WORK/status.got"
printf '%s\n' ' M pkg/state/session_store.go' > "$WORK/status.want"
diff -u "$WORK/status.want" "$WORK/status.got" || { echo "FAIL s1 dirty file set != session_store.go only" >&2; exit 1; }

echo S1_VERIFY_OK
```

### Step 2 — `s2`：在 `pkg/state` 新增 2 个 `SessionTitles` 测试

应用下面 `group="s2"` 的唯一一个 `EDIT` 块：在 `session_store_test.go` 的 `TestLastActiveByIDs` 结尾之后插入 `TestSessionTitles` 与 `TestSessionTitlesAgreesWithSessionTitle`（两个函数名都以 `TestSessionTitles` 开头，`^TestSessionTitles` 恰好选中这 2 个测试；包内既有测试没有任何名字以 `TestSessionTitles` 开头）。

Verify（`s2-verify` 块；全部通过才算完成，失败触发 STOP #5）：
- `gofmt -l` 两个 state 文件输出为空；`go vet -tags fts5 ./pkg/state` 退出码 0。
- `go test -tags fts5 ./pkg/state -count=1 -list '^TestSessionTitles'` 退出码 0 且输出里 `^Test` 行数 `list_n = 2`（精确实测整数值，不是「大于 0」）。
- `go test -tags fts5 ./pkg/state -count=1 -v -run '^TestSessionTitles'`：`rc=0`，顶层 `top_pass == top_run == list_n`（`^--- PASS: ` 计数与无 `/` 的 `^=== RUN   ...$` 计数都等于 2）、`FAIL == 0`、`SKIP == 0`、`build failed == 0`、`^ok` 1 行、`no tests to run` 为 0；并且 `^--- PASS: TestSessionTitles (` 与 `^--- PASS: TestSessionTitlesAgreesWithSessionTitle (` **各恰 1 次**（杜绝正则零命中造成的假绿）。两个测试都不用 `t.Parallel`、不用 `t.Run` 子测试、无 `time.Sleep`，确定性好复现；它们经 `openStateDB` → `OpenStateForTest` 开库，传入 `FOREBRAIN_TEST_DATABASE_URL` 时真实跑 MySQL/PG 且同样应 PASS 不 SKIP。
- `git status --porcelain` 排序后恰好是 `session_store.go` 与 `session_store_test.go` 两行 ` M ...`。末行 marker 形如 `S2_VERIFY_OK list=2 top_run=2 top_pass=2 fail=0 skip=0 p1=1 p2=1`。

<!-- BEGIN EDIT id=s2-session-titles-tests path=pkg/state/session_store_test.go group=s2 -->
Find:
```go
	if got, err := ours.LastActiveByIDs(ctx, nil); err != nil || got == nil {
		t.Fatalf("empty input = %v, %v; want an empty map and no error", got, err)
	}
}
```
Replace with:
```go
	if got, err := ours.LastActiveByIDs(ctx, nil); err != nil || got == nil {
		t.Fatalf("empty input = %v, %v; want an empty map and no error", got, err)
	}
}

// TestSessionTitles pins the batch read the log page names its rows with: exact
// ids in (never a table scan), rows for this agent's sessions only, the three
// ways a session reads as unnamed (no row, a title equal to the id, or a title
// that trims to empty under Go strings.TrimSpace), repeated input ids handled
// without wrong output, bounded-chunk reads past sessionTitlesChunk, and an
// empty non-nil map for empty input.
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
	// fb_sessions.title carries CHECK (TRIM(title) <> '') on all three engines,
	// and SQL TRIM strips only 0x20 spaces, so "\t" is stored verbatim while Go
	// strings.TrimSpace reads it as empty. Spaces-only titles cannot be stored.
	if err := ours.Ensure(ctx, "blank", "\t"); err != nil {
		t.Fatalf("Ensure blank tab title (SQL TRIM strips only 0x20 spaces): %v", err)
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

	// One named row in chunk 1 and one in chunk 2, with a repeated input of the
	// first straddling the input boundary, so dropping or resetting a chunk
	// fails. After input deduplication cleaned holds 452 ids: 400 in chunk 1
	// and 52 in chunk 2, with "named" at index 0 and "tail-named" at index 451.
	// Only the two named rows exist as database rows, so the test stays fast.
	many := make([]string, 0, sessionTitlesChunk+50)
	for i := 0; i < sessionTitlesChunk+50; i++ {
		many = append(many, fmt.Sprintf("bulk-%d", i))
	}
	if err := ours.SetTitle(ctx, "named", "跨块之后还在"); err != nil {
		t.Fatal(err)
	}
	if err := ours.Ensure(ctx, "tail-named", "第二块的名字"); err != nil {
		t.Fatal(err)
	}
	many = append([]string{"named"}, many...)
	many = append(many, "tail-named", "named")
	got, err = ours.SessionTitles(ctx, many)
	if err != nil {
		t.Fatalf("chunked query: %v", err)
	}
	if len(got) != 2 || got["named"] != "跨块之后还在" || got["tail-named"] != "第二块的名字" {
		t.Fatalf("chunked query lost or duplicated rows across the cap: %v", got)
	}

	if got, err := ours.SessionTitles(ctx, nil); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("nil input = %v, %v; want an empty non-nil map and no error", got, err)
	}
	if got, err := ours.SessionTitles(ctx, []string{}); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("empty input = %v, %v; want an empty non-nil map and no error", got, err)
	}
	if got, err := ours.SessionTitles(ctx, []string{"", "   "}); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("whitespace-only input = %v, %v; want an empty non-nil map and no error", got, err)
	}
	var nilStore *SessionStore
	if got, err := nilStore.SessionTitles(ctx, []string{"named"}); err != nil || got != nil {
		t.Fatalf("nil store input = %v, %v; want nil map and no error", got, err)
	}
}

// TestSessionTitlesAgreesWithSessionTitle is the only thing that can silently
// break here: two methods answering the same question, drifting apart. Every id
// the batch read is given must come back with exactly what the single read says,
// where an absent map key and an empty string are the same map-index answer.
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
	if err := ours.Ensure(ctx, "blank", "\t"); err != nil {
		t.Fatalf("Ensure blank tab title (SQL TRIM strips only 0x20 spaces): %v", err)
	}
	if err := theirs.Ensure(ctx, "foreign", "别人的名字"); err != nil {
		t.Fatal(err)
	}

	ids := []string{"named", "unnamed", "padded", "blank", "foreign", "never-created"}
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
	if len(batch) != 2 || batch["named"] != "第一个名字" || batch["padded"] != "前后有空格" {
		t.Fatalf("SessionTitles present entries = %v, want only named and trimmed padded titles", batch)
	}
}
```
<!-- END EDIT -->

**Verify 代码块**：

```bash
# plan485: s2-verify
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
WORK="$(mktemp -d /private/tmp/fb485-run.XXXXXX)"
export FOREBRAIN_HOME="$WORK/home"
export GOTMPDIR="$WORK/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
trap 'rm -rf "$WORK"' EXIT

gofmt -l pkg/state/session_store.go pkg/state/session_store_test.go > "$WORK/fmt.txt"
test ! -s "$WORK/fmt.txt" || { echo "FAIL gofmt store files:" >&2; cat "$WORK/fmt.txt" >&2; exit 1; }

set +e
go vet -tags fts5 ./pkg/state > "$WORK/vet.log" 2>&1
rc=$?
set -e
test "$rc" -eq 0 || { cat "$WORK/vet.log" >&2; echo "FAIL go vet pkg/state rc=$rc" >&2; exit 1; }

set +e
go test -tags fts5 ./pkg/state -count=1 -list '^TestSessionTitles' > "$WORK/list.log" 2>&1
lrc=$?
set -e
test "$lrc" -eq 0 || { cat "$WORK/list.log" >&2; echo "FAIL go test -list rc=$lrc" >&2; exit 1; }
list_n=$(grep -cE '^Test' "$WORK/list.log" || true)

set +e
go test -tags fts5 ./pkg/state -count=1 -v -run '^TestSessionTitles' > "$WORK/test.log" 2>&1
trc=$?
set -e
top_pass=$(grep -cE '^--- PASS: ' "$WORK/test.log" || true)
top_run=$(grep -cE '^=== RUN   [^/]+$' "$WORK/test.log" || true)
fail_n=$(grep -cE '^[[:space:]]*--- FAIL:' "$WORK/test.log" || true)
skip_n=$(grep -cE '^[[:space:]]*--- SKIP:' "$WORK/test.log" || true)
bf_n=$(grep -c 'build failed' "$WORK/test.log" || true)
ok_n=$(grep -cE '^ok[[:space:]]' "$WORK/test.log" || true)
no_t=$(grep -c 'no tests to run' "$WORK/test.log" || true)
p1=$(grep -cE '^--- PASS: TestSessionTitles [(]' "$WORK/test.log" || true)
p2=$(grep -cE '^--- PASS: TestSessionTitlesAgreesWithSessionTitle [(]' "$WORK/test.log" || true)

if [ "$trc" -ne 0 ] || [ "$list_n" != "2" ] || [ "$top_pass" != "$list_n" ] || [ "$top_run" != "$list_n" ] || [ "$fail_n" != "0" ] || [ "$skip_n" != "0" ] || [ "$bf_n" != "0" ] || [ "$ok_n" != "1" ] || [ "$no_t" != "0" ] || [ "$p1" != "1" ] || [ "$p2" != "1" ]; then
  tail -n 60 "$WORK/test.log" >&2
  echo "FAIL s2 store tests lrc=$lrc list=$list_n trc=$trc pass=$top_pass run=$top_run fail=$fail_n skip=$skip_n bf=$bf_n ok=$ok_n no_t=$no_t p1=$p1 p2=$p2" >&2
  exit 1
fi

git status --porcelain > "$WORK/status.raw" || { echo "FAIL git status" >&2; exit 1; }
LC_ALL=C sort "$WORK/status.raw" > "$WORK/status.got"
printf '%s\n' ' M pkg/state/session_store.go' ' M pkg/state/session_store_test.go' | LC_ALL=C sort > "$WORK/status.want"
diff -u "$WORK/status.want" "$WORK/status.got" || { echo "FAIL s2 dirty file set != 2 state files" >&2; exit 1; }

echo "S2_VERIFY_OK list=$list_n top_run=$top_run top_pass=$top_pass fail=$fail_n skip=$skip_n p1=$p1 p2=$p2"
```

### Step 3 — `s3`：把 `logSessionTitles` 换成一次批量调用

应用下面 `group="s3"` 的唯一一个 `EDIT` 块：整体替换 `pkg/gateway/list_page.go` 中 `logSessionTitles` 的 4 行 doc 注释与 22 行函数体（共 26 行 `Find`）。新 doc 明确写出「store 错误被吞并令本次所有标题为空（nil map），不返回部分 map、不让只读页变 500；调用方只索引 map；与旧循环一样不记日志」。

`logSessionTitles` 只有两个调用点且只做索引读（证据见 Current state 第 1 节引用的 `:344/:345/:348` 与 `:416/:422`）：返回 nil map 时 `titles[key]` 在 Go 中安全读出 `""` 不 panic。`s3-verify` 除了 `awk` 函数体批量锚检查外，还断言全文件 `logSessionTitles(` 总匹配数恰为 **3**（1 个定义 + 2 个调用）——如果你发现存在第 3 个调用点、或任一调用方对返回值做写入/`range`/要求非 nil map，按 STOP #6 停止汇报，不要盲改调用方。

Verify（`s3-verify` 块；失败触发 STOP #6）：
- `gofmt -l pkg/gateway/list_page.go` 为空；`go vet -tags fts5 ./pkg/gateway` 退出码 0。
- `awk` 只提取 `logSessionTitles` 函数（非空、列 0 `}` 恰 1 个）：其中点号限定方法调用 `.SessionTitles(` 计数 = 1（同时断言 `s.Sessions.SessionTitles(` = 1，避开签名 `logSessionTitles(` 后缀含裸 `SessionTitles(` 的子串陷阱）、`SessionTitle(` 计数 = **0**；全文件 `s.Sessions.SessionTitle(` = 0；`func (s *Server) logSessionTitles(...)` 签名 1 次；两个调用点精确字符串各 1 次；全文件 `logSessionTitles(` 总计 3 次。
- 既有 `^TestLogs` 测试：`-list` `list_n = 4`；`-v` 运行 `rc=0`、`top_pass = 4`、`top_run = 4`、`fail = 0`、`skip = 0`、`bf = 0`、`ok = 1`、`no tests to run` = 0，且 `^--- PASS: TestLogsListsRecordsWithNames (` 恰 1 次（它断言了已命名会话的 `session_title` 文本，是 JSON 输出未变的直接证据）。若它变红，触发 STOP #6，不要改它的断言去迁就。
- `git status --porcelain` 排序后恰好是前 3 个已改文件（2 个 `pkg/state` + `pkg/gateway/list_page.go`），不含任何其他路径。末行 marker 形如 `S3_VERIFY_OK list=4 top_run=4 top_pass=4 fail=0 skip=0 batch=1 single=0`。

<!-- BEGIN EDIT id=s3-log-session-titles-batch path=pkg/gateway/list_page.go group=s3 -->
Find:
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
		title, err := s.Sessions.SessionTitle(ctx, id)
		if err != nil {
			continue
		}
		titles[id] = title
	}
	return titles
}
```
Replace with:
```go
// logSessionTitles names the conversations it was given, in one batched read
// per chunk of ids. A server with no session store, and a conversation the
// store does not know, both leave the title empty: a log record outlives the
// session it belonged to, and that is not an error.
//
// A store error is swallowed and leaves every title of this call empty (a nil
// map), not a partial map and never a 500 on the page. That differs from the
// per-id loop only in dropping partial results on a store failure: every
// failed lookup in that loop already read as "" to callers, which all index
// the map and never write to it or iterate it. A title is decoration on a
// read-only page, so a state database hiccup must not turn the log into a 500.
// (Project names beside it are not decoration and do fail the request; that
// older inconsistency is not this function's to settle.) Like the loop before
// it, this swallows the error without logging and adds no import for logging.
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
<!-- END EDIT -->

**Verify 代码块**：

```bash
# plan485: s3-verify
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
WORK="$(mktemp -d /private/tmp/fb485-run.XXXXXX)"
export FOREBRAIN_HOME="$WORK/home"
export GOTMPDIR="$WORK/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
trap 'rm -rf "$WORK"' EXIT

gofmt -l pkg/gateway/list_page.go > "$WORK/fmt.txt"
test ! -s "$WORK/fmt.txt" || { echo "FAIL gofmt list_page.go:" >&2; cat "$WORK/fmt.txt" >&2; exit 1; }

set +e
go vet -tags fts5 ./pkg/gateway > "$WORK/vet.log" 2>&1
rc=$?
set -e
test "$rc" -eq 0 || { cat "$WORK/vet.log" >&2; echo "FAIL go vet pkg/gateway rc=$rc" >&2; exit 1; }

awk '/^func \(s \*Server\) logSessionTitles\(/{f=1} f{print} f && /^\}/{exit}' pkg/gateway/list_page.go > "$WORK/lsfn.txt"
test -s "$WORK/lsfn.txt" || { echo "FAIL logSessionTitles body extraction empty" >&2; exit 1; }
cls=$(grep -c '^}' "$WORK/lsfn.txt" || true)
batch_n=$(grep -cF '.SessionTitles(' "$WORK/lsfn.txt" || true)
batch_full=$(grep -cF 's.Sessions.SessionTitles(' "$WORK/lsfn.txt" || true)
single_n=$(grep -cF 'SessionTitle(' "$WORK/lsfn.txt" || true)
loop_single=$(grep -cF 's.Sessions.SessionTitle(' pkg/gateway/list_page.go || true)
call_a=$(grep -cF 'titles := s.logSessionTitles(r.Context(), ids)' pkg/gateway/list_page.go || true)
call_b=$(grep -cF 'titles := s.logSessionTitles(ctx, sessions)' pkg/gateway/list_page.go || true)
all_calls=$(grep -cF 'logSessionTitles(' pkg/gateway/list_page.go || true)
test "$cls" = "1" && test "$batch_n" = "1" && test "$batch_full" = "1" && test "$single_n" = "0" && test "$loop_single" = "0" && test "$call_a" = "1" && test "$call_b" = "1" && test "$all_calls" = "3" || { echo "FAIL logSessionTitles body/call anchors cls=$cls batch=$batch_n single=$single_n loop_single=$loop_single call_a=$call_a call_b=$call_b all_calls=$all_calls" >&2; exit 1; }

set +e
go test -tags fts5 ./pkg/gateway -count=1 -list '^TestLogs' > "$WORK/list.log" 2>&1
lrc=$?
set -e
test "$lrc" -eq 0 || { cat "$WORK/list.log" >&2; echo "FAIL go test -list rc=$lrc" >&2; exit 1; }
list_n=$(grep -cE '^Test' "$WORK/list.log" || true)

set +e
go test -tags fts5 ./pkg/gateway -count=1 -v -run '^TestLogs' > "$WORK/test.log" 2>&1
trc=$?
set -e
top_pass=$(grep -cE '^--- PASS: ' "$WORK/test.log" || true)
top_run=$(grep -cE '^=== RUN   [^/]+$' "$WORK/test.log" || true)
fail_n=$(grep -cE '^[[:space:]]*--- FAIL:' "$WORK/test.log" || true)
skip_n=$(grep -cE '^[[:space:]]*--- SKIP:' "$WORK/test.log" || true)
bf_n=$(grep -c 'build failed' "$WORK/test.log" || true)
ok_n=$(grep -cE '^ok[[:space:]]' "$WORK/test.log" || true)
no_t=$(grep -c 'no tests to run' "$WORK/test.log" || true)
p_named=$(grep -cE '^--- PASS: TestLogsListsRecordsWithNames [(]' "$WORK/test.log" || true)

if [ "$trc" -ne 0 ] || [ "$list_n" != "4" ] || [ "$top_pass" != "$list_n" ] || [ "$top_run" != "$list_n" ] || [ "$fail_n" != "0" ] || [ "$skip_n" != "0" ] || [ "$bf_n" != "0" ] || [ "$ok_n" != "1" ] || [ "$no_t" != "0" ] || [ "$p_named" != "1" ]; then
  tail -n 60 "$WORK/test.log" >&2
  echo "FAIL s3 ^TestLogs lrc=$lrc list=$list_n trc=$trc pass=$top_pass run=$top_run fail=$fail_n skip=$skip_n bf=$bf_n ok=$ok_n p_named=$p_named" >&2
  exit 1
fi

git status --porcelain > "$WORK/status.raw" || { echo "FAIL git status" >&2; exit 1; }
LC_ALL=C sort "$WORK/status.raw" > "$WORK/status.got"
printf '%s\n' ' M pkg/gateway/list_page.go' ' M pkg/state/session_store.go' ' M pkg/state/session_store_test.go' | LC_ALL=C sort > "$WORK/status.want"
diff -u "$WORK/status.want" "$WORK/status.got" || { echo "FAIL s3 dirty file set != 3 files" >&2; exit 1; }

echo "S3_VERIFY_OK list=$list_n top_run=$top_run top_pass=$top_pass fail=$fail_n skip=$skip_n batch=$batch_n single=$single_n"
```

### Step 4 — `s4`：在 `pkg/gateway` 新增多会话页面测试与 store 失败 nil-map 测试

应用下面 `group="s4"` 的唯一一个 `EDIT` 块：在 `list_page_test.go` 的 `TestLogsListsRecordsWithNames` 之后插入 `TestLogsNamesEveryDistinctSessionOnThePage` 与 `TestLogsTitlesAreNilWhenSessionStoreFails` 两个函数（都匹配 `^TestLogs`，且互不互为前缀，逐个点名 grep 各自计数 1）。

两个测试均复用本文件既有夹具与已 import 包（`state`、`filepath`、`context`、`json`、`http`、`time`、`telemetry`、`require`），不新增 import、不开子测试、不调 `t.Parallel()`：
- 页面测试通过真实路由对应的 handler（`api_routes.go:404` 注册 `api.Get("/logs", s.handleLogs)`，测试与既有一致用 `fixture.get(t, "/api/logs", fixture.server.handleLogs)`）拉取 `/api/logs`；`newLogFixture` 默认 `at = now - 5m` 落在默认 1 小时窗口内，默认页大小 50 足够装下 5 条记录。两个 `"cli-0003"` 行（`Msg` 分别为 `"named"` 与 `"named-again"`）钉住同一 session id 在一页多条记录里都被正确命名，结果按 `Msg` 建 map 比较，不依赖列表排序。
- 错误测试把 `fixture.server.Sessions` 换成绑在**独立已关闭 `*sql.DB`** 上的 `state.NewSessionStore(closedDB, "main")`，原 `fixture.server.Projects` 仍连健康的 fixture DB——这样 `logProjectsByKey` 正常返回而只有 `SessionTitles` 触发 `sql.ErrDBClosed` 失败，能干净区分「`logSessionTitles` 吞错返回 nil」与「项目名查询失败 500」。断言 `require.Nil(t, titles)` 钉死 nil map（若 store 错误分支被改成返回 `map[string]string{}` 或部分 map，这条 `require.Nil` 立刻红），再断言 `handleLogs` HTTP 200、1 条记录、`SessionTitle` 为空。

Verify（`s4-verify` 块；失败触发 STOP #7）：
- `gofmt -l` `list_page.go` 与 `list_page_test.go` 为空；`go vet -tags fts5 ./pkg/gateway` 退出码 0。
- `'^TestLogs'`（RE2 裸 `|` 规则同前，此处单前缀无需 `|`）`-list` 输出 `list_n == 6`（基线实测 4 + 本组新增 2）；`-v` 运行 `rc=0`、`top_pass = 6`、`top_run = 6`、`FAIL = 0`、`SKIP = 0`、`build failed = 0`、`^ok` 1 行、`no tests to run` = 0；两个新测试名各自 `^--- PASS: <名> (` 计数恰 1。
- `git status --porcelain` 排序后恰好等于 4 个范围 `.go` 文件的 ` M ...` 行，无任何 untracked 非忽略文件或越界修改。末行 marker 形如 `S4_VERIFY_OK list=6 top_run=6 top_pass=6 fail=0 skip=0 p_new1=1 p_new2=1`。

<!-- BEGIN EDIT id=s4-log-tests path=pkg/gateway/list_page_test.go group=s4 -->
Find:
```go
	require.Equal(t, "cli-gone", body.Records[0].Session)
	require.Empty(t, body.Records[0].SessionTitle)
}
```
Replace with:
```go
	require.Equal(t, "cli-gone", body.Records[0].Session)
	require.Empty(t, body.Records[0].SessionTitle)
}

// TestLogsNamesEveryDistinctSessionOnThePage pins that a page mentioning several
// conversations names each of them (including two rows naming the same session),
// and that a conversation reads as unnamed both when its stored title is its own
// id and when the store has no row for it: no session_title in the JSON either way.
// The titles arrive in one batched read now; this is the page-level proof that
// the batch answers what the per-id loop did on healthy stores.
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
		telemetry.Record{Time: at.Add(2 * time.Second), Level: "INFO", Kind: "log", Msg: "named-again", Session: "cli-0003"},
		telemetry.Record{Time: at.Add(3 * time.Second), Level: "INFO", Kind: "log", Msg: "unnamed", Session: "cli-0002"},
		telemetry.Record{Time: at.Add(4 * time.Second), Level: "INFO", Kind: "log", Msg: "gone", Session: "cli-9999"},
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
	require.Len(t, body.Records, 5)

	// Keyed by message, not by position: the page serves newest first, and
	// pinning an order here would pin telemetry's sort instead of the naming.
	titles := map[string]string{}
	for _, row := range body.Records {
		titles[row.Msg] = row.SessionTitle
	}
	require.Equal(t, map[string]string{
		"fixture":     "Gemini 工具循环 400 排查",
		"named":       "第三个会话",
		"named-again": "第三个会话",
		"unnamed":     "",
		"gone":        "",
	}, titles)
}

// TestLogsTitlesAreNilWhenSessionStoreFails pins the store-error contract of
// logSessionTitles: a failing session store yields a nil map (not a partial or
// non-nil empty map), and the log handler still serves HTTP 200 with empty
// session_title rather than panicking or returning 500. A separate closed DB
// backs Sessions here so Projects (and logProjectsByKey) stay healthy.
func TestLogsTitlesAreNilWhenSessionStoreFails(t *testing.T) {
	fixture := newLogFixture(t)
	ctx := context.Background()
	closedDB, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "closed.db"))
	require.NoError(t, err)
	require.NoError(t, closedDB.Close())
	fixture.server.Sessions = state.NewSessionStore(closedDB, "main")

	titles := fixture.server.logSessionTitles(ctx, []string{fixture.session, "cli-0003"})
	require.Nil(t, titles)

	fixture.writeRecords(t,
		telemetry.Record{Time: fixture.at, Level: "INFO", Kind: "log", Msg: "still served", Session: fixture.session},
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
	require.Len(t, body.Records, 1)
	require.Equal(t, "still served", body.Records[0].Msg)
	require.Empty(t, body.Records[0].SessionTitle)
}
```
<!-- END EDIT -->

**Verify 代码块**：

```bash
# plan485: s4-verify
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
WORK="$(mktemp -d /private/tmp/fb485-run.XXXXXX)"
export FOREBRAIN_HOME="$WORK/home"
export GOTMPDIR="$WORK/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
trap 'rm -rf "$WORK"' EXIT

gofmt -l pkg/gateway/list_page.go pkg/gateway/list_page_test.go > "$WORK/fmt.txt"
test ! -s "$WORK/fmt.txt" || { echo "FAIL gofmt gateway files:" >&2; cat "$WORK/fmt.txt" >&2; exit 1; }

set +e
go vet -tags fts5 ./pkg/gateway > "$WORK/vet.log" 2>&1
rc=$?
set -e
test "$rc" -eq 0 || { cat "$WORK/vet.log" >&2; echo "FAIL go vet pkg/gateway rc=$rc" >&2; exit 1; }

set +e
go test -tags fts5 ./pkg/gateway -count=1 -list '^TestLogs' > "$WORK/list.log" 2>&1
lrc=$?
set -e
test "$lrc" -eq 0 || { cat "$WORK/list.log" >&2; echo "FAIL go test -list rc=$lrc" >&2; exit 1; }
list_n=$(grep -cE '^Test' "$WORK/list.log" || true)

set +e
go test -tags fts5 ./pkg/gateway -count=1 -v -run '^TestLogs' > "$WORK/test.log" 2>&1
trc=$?
set -e
top_pass=$(grep -cE '^--- PASS: ' "$WORK/test.log" || true)
top_run=$(grep -cE '^=== RUN   [^/]+$' "$WORK/test.log" || true)
fail_n=$(grep -cE '^[[:space:]]*--- FAIL:' "$WORK/test.log" || true)
skip_n=$(grep -cE '^[[:space:]]*--- SKIP:' "$WORK/test.log" || true)
bf_n=$(grep -c 'build failed' "$WORK/test.log" || true)
ok_n=$(grep -cE '^ok[[:space:]]' "$WORK/test.log" || true)
no_t=$(grep -c 'no tests to run' "$WORK/test.log" || true)
p_new1=$(grep -cE '^--- PASS: TestLogsNamesEveryDistinctSessionOnThePage [(]' "$WORK/test.log" || true)
p_new2=$(grep -cE '^--- PASS: TestLogsTitlesAreNilWhenSessionStoreFails [(]' "$WORK/test.log" || true)

if [ "$trc" -ne 0 ] || [ "$list_n" != "6" ] || [ "$top_pass" != "$list_n" ] || [ "$top_run" != "$list_n" ] || [ "$fail_n" != "0" ] || [ "$skip_n" != "0" ] || [ "$bf_n" != "0" ] || [ "$ok_n" != "1" ] || [ "$no_t" != "0" ] || [ "$p_new1" != "1" ] || [ "$p_new2" != "1" ]; then
  tail -n 60 "$WORK/test.log" >&2
  echo "FAIL s4 ^TestLogs lrc=$lrc list=$list_n trc=$trc pass=$top_pass run=$top_run fail=$fail_n skip=$skip_n bf=$bf_n ok=$ok_n no_t=$no_t p_new1=$p_new1 p_new2=$p_new2" >&2
  exit 1
fi

git status --porcelain > "$WORK/status.raw" || { echo "FAIL git status" >&2; exit 1; }
LC_ALL=C sort "$WORK/status.raw" > "$WORK/status.got"
printf '%s\n' ' M pkg/gateway/list_page.go' ' M pkg/gateway/list_page_test.go' ' M pkg/state/session_store.go' ' M pkg/state/session_store_test.go' | LC_ALL=C sort > "$WORK/status.want"
diff -u "$WORK/status.want" "$WORK/status.got" || { echo "FAIL s4 dirty file set != exact 4 scope files" >&2; exit 1; }

echo "S4_VERIFY_OK list=$list_n top_run=$top_run top_pass=$top_pass fail=$fail_n skip=$skip_n p_new1=$p_new1 p_new2=$p_new2"
```

### Step 5 — 预提交全量门禁与唯一一次提交

严格**串行**依次执行下面四个 bash 块（前一个退出码 0 且看到对应 marker 再跑下一个）：

1. `step5-gate-state`：`gofmt -l` 恰好 4 个范围 `.go` 文件输出为空（不把 `.json` 传给 `gofmt`）；`go vet -tags fts5 ./pkg/state ./pkg/gateway` 退出码 0；全量 `go test -tags fts5 ./pkg/state -count=1` `rc=0`、`ok` 1、`FAIL` 0、`build failed` 0、`panic` 0。末行打印 `STEP5_GATE_STATE_OK`。
2. `step5-gate-gateway`（必须在 block 1 跑完之后串行执行，绝不并发）：全量 `go test -tags fts5 ./pkg/gateway -count=1` **严格 clean-only**（`rc=0`、`^ok` 1、`FAIL` 0、`DATA RACE` 0、`build failed` 0、`panic` 0），无任何隔离重跑 fallback；末行打印 `STEP5_GATE_GATEWAY_OK`。全量包级 `SKIP` 不硬编码为 0（gateway 其他既有测试可能有合法平台/环境 skip），但上方聚焦 `^TestLogs` 已严格断言 `SKIP = 0`。
3. `step5-gate-arch`：全量 `go test -tags fts5 ./pkg/architecture -count=1` `rc=0`、`ok` 1、`FAIL`/`build failed` 0；再单独 `-v` 跑 4 个明确守卫测试（`TestSQLiteStatementsUnchanged`、`TestFanOutOnlyShrinks`、`TestImportsAreGroupedStdlibFirst`、`TestStatementsHaveDialectArms`）断言 4 个 RUN、4 个顶层 PASS、各指定测试 `^--- PASS: <名> (` 恰 1、`FAIL`/`SKIP`/`build failed` 全 0。打印 `ARCH_GUARDS_OK pass=4 fanout=1 import_group=1 sqlite_snapshot=1 dialect_arms=1` 与末行 `STEP5_GATE_ARCH_OK`。
4. `step5-commit`（仅在以上三块全绿后执行一次）：把 4 个范围 `.go` 文件 `git add` 进暂存区，断言暂存文件集恰好是排序后的 4 个文件、无未暂存残留改动、无 untracked 非忽略文件；生成提交信息到 `mktemp /private/tmp/fb-485-msg.XXXXXX` 文件，先跑 `bash scripts/check-commit-message.sh "$msg"` 预检，再执行**一次** `git commit -s -F "$msg"`（不带 `--no-verify`，不带 `--amend`）；提交后核对 `git status --porcelain` 完全为空、本提交 `git diff-tree --no-commit-id --name-only -r HEAD` 恰好是 4 个范围文件、已提交消息再次过 `check-commit-message.sh`、`Signed-off-by:` 总计 1 且 `Signed-off-by: wubin1989 <328454505@qq.com>` 恰 1、`Executed-by:` 总计 1、`kmodel` 计数 0。打印完整 commit SHA 并以单独一行 `COMMIT_OK` 结尾。

提交前再提醒一次 trailer 规则：若你的 UI footer 不是 `qoqo/Kimi-K3.2-Flash@max`，**先把 heredoc 中 `Executed-by:` 那一行改成你 UI footer 的原样 `Model@Effort`** 再执行本块；`done-scope` 不锁定具体模型字符串，只查 `Executed-by:` 计数、格式脚本和 `kmodel == 0`。若 Step 5 任一门禁或提交检查失败，触发 STOP #8：不要 `--amend` 修补、不要补第二个提交、不要绕过 hook、不要临时把失败测试改成 skip。

**Step 5 预提交块 1（`step5-gate-state`）**：

```bash
# plan485: step5-gate-state
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
WORK="$(mktemp -d /private/tmp/fb485-run.XXXXXX)"
export FOREBRAIN_HOME="$WORK/home"
export GOTMPDIR="$WORK/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
trap 'rm -rf "$WORK"' EXIT

gofmt -l pkg/state/session_store.go pkg/state/session_store_test.go pkg/gateway/list_page.go pkg/gateway/list_page_test.go > "$WORK/fmt.txt"
test ! -s "$WORK/fmt.txt" || { echo "FAIL gofmt 4 scope files:" >&2; cat "$WORK/fmt.txt" >&2; exit 1; }

set +e
go vet -tags fts5 ./pkg/state ./pkg/gateway > "$WORK/vet.log" 2>&1
rc=$?
set -e
test "$rc" -eq 0 || { cat "$WORK/vet.log" >&2; echo "FAIL go vet state+gateway rc=$rc" >&2; exit 1; }

set +e
go test -tags fts5 ./pkg/state -count=1 > "$WORK/state.log" 2>&1
rc=$?
set -e
ok_n=$(grep -cE '^ok[[:space:]]' "$WORK/state.log" || true)
fail_n=$(grep -cE '^[[:space:]]*--- FAIL:' "$WORK/state.log" || true)
bf_n=$(grep -c 'build failed' "$WORK/state.log" || true)
panic_n=$(grep -cE '^panic:' "$WORK/state.log" || true)
if [ "$rc" -ne 0 ] || [ "$ok_n" != "1" ] || [ "$fail_n" != "0" ] || [ "$bf_n" != "0" ] || [ "$panic_n" != "0" ]; then
  tail -n 80 "$WORK/state.log" >&2
  echo "FAIL full pkg/state rc=$rc ok=$ok_n fail=$fail_n bf=$bf_n panic=$panic_n" >&2
  exit 1
fi
grep -E '^ok[[:space:]]' "$WORK/state.log"
echo STEP5_GATE_STATE_OK
```

**Step 5 预提交块 2（`step5-gate-gateway`）**：

```bash
# plan485: step5-gate-gateway
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
WORK="$(mktemp -d /private/tmp/fb485-run.XXXXXX)"
export FOREBRAIN_HOME="$WORK/home"
export GOTMPDIR="$WORK/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
trap 'rm -rf "$WORK"' EXIT

set +e
go test -tags fts5 ./pkg/gateway -count=1 > "$WORK/gw.log" 2>&1
rc=$?
set -e
ok_n=$(grep -cE '^ok[[:space:]]' "$WORK/gw.log" || true)
fail_n=$(grep -cE '^[[:space:]]*--- FAIL:' "$WORK/gw.log" || true)
bf_n=$(grep -c 'build failed' "$WORK/gw.log" || true)
race_n=$(grep -c 'DATA RACE' "$WORK/gw.log" || true)
panic_n=$(grep -cE '^panic:' "$WORK/gw.log" || true)
if [ "$rc" -ne 0 ] || [ "$ok_n" != "1" ] || [ "$fail_n" != "0" ] || [ "$bf_n" != "0" ] || [ "$race_n" != "0" ] || [ "$panic_n" != "0" ]; then
  tail -n 100 "$WORK/gw.log" >&2
  echo "FAIL full pkg/gateway strict clean-only rc=$rc ok=$ok_n fail=$fail_n bf=$bf_n race=$race_n panic=$panic_n (no isolated-recheck fallback)" >&2
  exit 1
fi
grep -E '^ok[[:space:]]' "$WORK/gw.log"
echo STEP5_GATE_GATEWAY_OK
```

**Step 5 预提交块 3（`step5-gate-arch`）**：

```bash
# plan485: step5-gate-arch
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
WORK="$(mktemp -d /private/tmp/fb485-run.XXXXXX)"
export FOREBRAIN_HOME="$WORK/home"
export GOTMPDIR="$WORK/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
trap 'rm -rf "$WORK"' EXIT

set +e
go test -tags fts5 ./pkg/architecture -count=1 > "$WORK/arch.log" 2>&1
rc=$?
set -e
ok_n=$(grep -cE '^ok[[:space:]]' "$WORK/arch.log" || true)
fail_n=$(grep -cE '^[[:space:]]*--- FAIL:' "$WORK/arch.log" || true)
bf_n=$(grep -c 'build failed' "$WORK/arch.log" || true)
if [ "$rc" -ne 0 ] || [ "$ok_n" != "1" ] || [ "$fail_n" != "0" ] || [ "$bf_n" != "0" ]; then
  tail -n 80 "$WORK/arch.log" >&2
  echo "FAIL full pkg/architecture rc=$rc ok=$ok_n fail=$fail_n bf=$bf_n" >&2
  exit 1
fi

set +e
go test -tags fts5 ./pkg/architecture -count=1 -v -run '^TestSQLiteStatementsUnchanged$|^TestFanOutOnlyShrinks$|^TestImportsAreGroupedStdlibFirst$|^TestStatementsHaveDialectArms$' > "$WORK/guards.log" 2>&1
grc=$?
set -e
g_pass=$(grep -cE '^--- PASS: ' "$WORK/guards.log" || true)
g_run=$(grep -cE '^=== RUN   [^/]+$' "$WORK/guards.log" || true)
g_fail=$(grep -cE '^[[:space:]]*--- FAIL:' "$WORK/guards.log" || true)
g_skip=$(grep -cE '^[[:space:]]*--- SKIP:' "$WORK/guards.log" || true)
g_bf=$(grep -c 'build failed' "$WORK/guards.log" || true)
g_sql=$(grep -cE '^--- PASS: TestSQLiteStatementsUnchanged [(]' "$WORK/guards.log" || true)
g_fan=$(grep -cE '^--- PASS: TestFanOutOnlyShrinks [(]' "$WORK/guards.log" || true)
g_imp=$(grep -cE '^--- PASS: TestImportsAreGroupedStdlibFirst [(]' "$WORK/guards.log" || true)
g_dial=$(grep -cE '^--- PASS: TestStatementsHaveDialectArms [(]' "$WORK/guards.log" || true)
if [ "$grc" -ne 0 ] || [ "$g_pass" != "4" ] || [ "$g_run" != "4" ] || [ "$g_fail" != "0" ] || [ "$g_skip" != "0" ] || [ "$g_bf" != "0" ] || [ "$g_sql" != "1" ] || [ "$g_fan" != "1" ] || [ "$g_imp" != "1" ] || [ "$g_dial" != "1" ]; then
  tail -n 60 "$WORK/guards.log" >&2
  echo "FAIL explicit architecture guards grc=$grc pass=$g_pass run=$g_run fail=$g_fail skip=$g_skip bf=$g_bf sql=$g_sql fan=$g_fan imp=$g_imp dial=$g_dial" >&2
  exit 1
fi
grep -E '^ok[[:space:]]' "$WORK/arch.log"
echo "ARCH_GUARDS_OK pass=$g_pass fanout=$g_fan import_group=$g_imp sqlite_snapshot=$g_sql dialect_arms=$g_dial"
echo STEP5_GATE_ARCH_OK
```

**Step 5 唯一提交块（`step5-commit`）**：

```bash
# plan485: step5-commit
set -eu
WORK="$(mktemp -d /private/tmp/fb485-commit.XXXXXX)"
msg=$(mktemp /private/tmp/fb-485-msg.XXXXXX)
trap 'rm -rf "$WORK"; rm -f "$msg"' EXIT

git add -- pkg/state/session_store.go pkg/state/session_store_test.go pkg/gateway/list_page.go pkg/gateway/list_page_test.go || { echo "FAIL git add 4 scope files" >&2; exit 1; }
git diff --cached --name-only > "$WORK/cached.raw" || { echo "FAIL git diff --cached" >&2; exit 1; }
LC_ALL=C sort "$WORK/cached.raw" > "$WORK/cached.txt"
cat > "$WORK/want.txt" <<'EOF'
pkg/gateway/list_page.go
pkg/gateway/list_page_test.go
pkg/state/session_store.go
pkg/state/session_store_test.go
EOF
diff -u "$WORK/want.txt" "$WORK/cached.txt" || { echo "FAIL staged files != exact 4 scope files" >&2; exit 1; }
git diff --name-only > "$WORK/unstaged.txt" || { echo "FAIL git diff unstaged" >&2; exit 1; }
test ! -s "$WORK/unstaged.txt" || { echo "FAIL unstaged changes remain" >&2; cat "$WORK/unstaged.txt" >&2; exit 1; }
git ls-files --others --exclude-standard > "$WORK/untracked.txt" || { echo "FAIL git ls-files others" >&2; exit 1; }
test ! -s "$WORK/untracked.txt" || { echo "FAIL untracked non-ignored files present" >&2; cat "$WORK/untracked.txt" >&2; exit 1; }

cat > "$msg" <<'EOF'
perf(state): batch session title lookups for log pages

Why: /api/logs resolves session titles one query per distinct id, issuing up
to listMaxPageSize=100 serial SQL round trips per page (up to 100 network
round trips on MySQL or PostgreSQL).

What: add SessionStore.SessionTitles with chunk size 400, input id trim and
deduplication, agent-scoped IN (...) queries, and SessionTitle-equivalent
trim/id rules. Switch logSessionTitles to one batched SessionTitles call
returning a nil map on nil store or store error (callers only index the map).
SessionTitle and sessionTitleSelectSQL are unchanged.

Verification: go vet -tags fts5 ./pkg/state ./pkg/gateway; go test -tags fts5
./pkg/state -count=1; go test -tags fts5 ./pkg/gateway -count=1; go test -tags
fts5 ./pkg/architecture -count=1; live MySQL/PostgreSQL legs reported from
done-live-db output tokens (never assumed OK when NOT_RUN).

Executed-by: qoqo/Kimi-K3.2-Flash@max
EOF

bash scripts/check-commit-message.sh "$msg" || { echo "FAIL check-commit-message pre-commit" >&2; exit 1; }
git commit -s -F "$msg" || { echo "FAIL git commit -s -F" >&2; exit 1; }

test -z "$(git status --porcelain)" || { echo "FAIL git status not clean after commit" >&2; git status --porcelain >&2; exit 1; }
git diff-tree --no-commit-id --name-only -r HEAD > "$WORK/committed.raw" || { echo "FAIL git diff-tree HEAD" >&2; exit 1; }
LC_ALL=C sort "$WORK/committed.raw" > "$WORK/committed.txt"
diff -u "$WORK/want.txt" "$WORK/committed.txt" || { echo "FAIL committed file set != exact 4 scope files" >&2; exit 1; }

git log -1 --format=%B > "$WORK/head.msg" || { echo "FAIL git log HEAD message" >&2; exit 1; }
bash scripts/check-commit-message.sh "$WORK/head.msg" || { echo "FAIL check-commit-message HEAD" >&2; exit 1; }
so_all=$(grep -c '^Signed-off-by:' "$WORK/head.msg" || true)
so_exact=$(grep -c '^Signed-off-by: wubin1989 <328454505@qq.com>$' "$WORK/head.msg" || true)
eb_all=$(grep -c '^Executed-by:' "$WORK/head.msg" || true)
km=$(grep -c 'kmodel' "$WORK/head.msg" || true)
test "$so_all" = "1" && test "$so_exact" = "1" && test "$eb_all" = "1" && test "$km" = "0" || { echo "FAIL commit trailers so_all=$so_all so_exact=$so_exact eb_all=$eb_all km=$km" >&2; exit 1; }

git rev-parse HEAD
echo COMMIT_OK
```

## Done criteria

提交完成后，**按顺序串行**执行下面 5 个 Done bash 块（全部在你已提交的工作树里运行；`done-gates-*` 与 `done-live-db` 不含 `BASE` 默认字面量、也不做 `$BASE` 依赖检查，`$BASE` 变量只出现在 `done-scope` 内；`done-scope` 含唯一的第 2 行 `BASE` 默认字面量，对它唯一允许的编辑是在 `START_BASE` 不同时把第 2 行的 hex 值替换为顶部 Drift 打印的真实 `START_BASE`）。全部满足下列条件才算 Done：

- [ ] **`done-gates-1`**：退出码 0，最后一行精确为 `DONE_GATES_1_OK`。证明 `gofmt -l` 恰好 4 个 `.go` 文件为空、`go vet -tags fts5 ./pkg/state ./pkg/gateway` 退出码 0、全量 `./pkg/state` `rc=0` 且 `ok` 1 / `FAIL` 0 / `build failed` 0 / `panic` 0（同时打印 `ok` 包行）。
- [ ] **`done-gates-2`**：在 `done-gates-1` 完成后串行执行，退出码 0，最后一行精确为 `DONE_GATES_2_OK`。证明全量 `./pkg/gateway` 严格 clean-only（`rc=0`、`ok` 1、`FAIL` 0、`DATA RACE` 0、`build failed` 0、`panic` 0，无隔离重跑 fallback）。
- [ ] **`done-gates-3`**：退出码 0，最后两行精确为 `ARCH_GUARDS_OK pass=4 fanout=1 import_group=1 sqlite_snapshot=1 dialect_arms=1` 和 `DONE_GATES_3_OK`（其中 `ARCH_GUARDS_OK` 前还有 `^ok` 行）。证明全量 `./pkg/architecture` `ok`，且 `TestSQLiteStatementsUnchanged`、`TestFanOutOnlyShrinks`、`TestImportsAreGroupedStdlibFirst`、`TestStatementsHaveDialectArms` 四个守卫各 PASS 1 次、`SKIP`/`FAIL` 为 0（快照未变、fan-out 未涨、import 分组合规、新查询不违方言臂规则）。
- [ ] **`done-live-db`**：退出码为 0，最后一行是 `LIVE_DB_SUMMARY mysql=<mstate> pg=<pstate>`，其中 `mstate` 与 `pstate` 各取自 `OK` 或 `NOT_RUN`（绝不出现 `FAIL`）。**块退出码 0 的充要规则是没有任何引擎落到 `FAIL`**，合法汇总恰好 4 种：`LIVE_DB_SUMMARY mysql=OK pg=OK`、`LIVE_DB_SUMMARY mysql=OK pg=NOT_RUN`、`LIVE_DB_SUMMARY mysql=NOT_RUN pg=OK`、`LIVE_DB_SUMMARY mysql=NOT_RUN pg=NOT_RUN`。机器 token 细则：
  - 端口探测只用 Python `socket.create_connection(("127.0.0.1", port), timeout=1.5)` 探 `13306`（MySQL）与 `15432`（PG），两引擎互相独立，**绝不用 `docker` CLI、不启动容器、不拉镜像、不碰网络安装**。探测失败时**不运行该引擎的 `go test`**，打印含 `reason=unreachable ...` 的 `LIVE_DB_MYSQL_DETAIL ...`（或 `LIVE_DB_PG_DETAIL ...`）行和独立一行 `LIVE_DB_MYSQL=NOT_RUN`（或 `LIVE_DB_PG=NOT_RUN`），该引擎计为 `NOT_RUN`。
  - 端口可达时，直接用 `scripts/test-db.sh:28-29` 的 URL 设置 `FOREBRAIN_TEST_DATABASE_URL`（`'mysql://root:fb@127.0.0.1:13306/fbt'` / `'postgres://postgres:fb@127.0.0.1:15432/postgres?sslmode=disable'`）跑 `go test -tags fts5 ./pkg/state -v -count=1 -timeout=60s -run '^TestSessionTitles'`：必须 `rc=0`、`^ok` 1、顶层 `RUN=2`、`PASS=2`、`FAIL=0`、`SKIP=0`（**任何测试 SKIP 都判该引擎 FAIL，杜绝 skip 假绿**）、`build failed=0`、`no tests to run=0`，且 `TestSessionTitles` 与 `TestSessionTitlesAgreesWithSessionTitle` 各 `^--- PASS:` 1 次——全部满足才打印 `LIVE_DB_MYSQL=OK`（或 `LIVE_DB_PG=OK`）；任一不满足则打印 `LIVE_DB_MYSQL=FAIL`（或 `LIVE_DB_PG=FAIL`），绝不打印 `=OK`，令该引擎为 `FAIL` 并最终退出码 1（触发 STOP #10）。注意本块针对的是**真实在线服务器**：如果两台服务器端口恰好在线而测试通过，会真实打印 `OK`；如果执行机端口关闭则如实打印 `NOT_RUN`。
  - 块结束断言 `git status --porcelain` 仍为空（临时文件全在 `/private/tmp` 的 `WORK` 内并由 `trap` 清理，工作树保持干净）。
  - **执行者最终报告义务**：把 `done-live-db` 实际打印的 `LIVE_DB_MYSQL_DETAIL ...`、`LIVE_DB_MYSQL=...`、`LIVE_DB_PG_DETAIL ...`、`LIVE_DB_PG=...`、`LIVE_DB_SUMMARY ...` 行原样贴进报告。`NOT_RUN` 是环境不可达事实，**允许块退出 0、不触发 STOP #10**，但必须如实上报给 owner/advisor（提交信息里本就没有预先虚报 live DB OK）；只有端口在线却测试失败的 `FAIL` 才触发 STOP #10。
- [ ] **`done-scope`**：退出码 0，最后一行精确为 `DONE_SCOPE_OK base=<你生效的BASE 40位小写hex> commits=1`（默认 `BASE` 未被替换时就是字面行 `DONE_SCOPE_OK base=72ee4016884b2bf79e0e4f43104d917aac544477 commits=1`）。块内逐项强制：
  - `BASE`（第 2 行字面量）严格匹配 locale 无关的小写十六进制集合（`LC_ALL=C` 加显式字符类 `[!0123456789abcdef]`，UTF-8 locale 下大写 `A` 也必被拒）且长度恰 40、`git merge-base --is-ancestor "$BASE" HEAD` 为真、`72ee4016` 也是 `HEAD` 祖先、`git rev-list --count "$BASE..HEAD"` 恰为 **1**。
  - 已提交 diff 文件清单 `git diff --name-only "$BASE" HEAD`（LC_ALL=C 排序）与 4 个范围文件 `want` 精确相等（`diff -u` 为空）；`git diff --name-only "$BASE" HEAD` 口径下 `plans/` 与 `pkg/architecture/testdata/graph.json` 相对 `$BASE` 零 diff（用 `git diff --quiet "$BASE" HEAD -- plans/ pkg/architecture/testdata/graph.json`）；`sqlite_sql_snapshot.json` 相对 `$BASE` 零 diff（相对 `START_BASE` 比，所以即便 490 在你开工前改过快照也照样正确）。
  - 对 `"$BASE..HEAD"` 内每个提交：把消息写入临时文件跑 `bash scripts/check-commit-message.sh <文件路径>` 退出码 0，`Signed-off-by:` 总计 1 且精确 `Signed-off-by: wubin1989 <328454505@qq.com>` 计 1，`^Executed-by:` 总计 1，`kmodel` 计数 0。
  - `SessionTitle` 函数体（`awk` 从 `^func (s *SessionStore) SessionTitle(` 提取到首个 `^}`，两侧提取非空且各含 1 个 `^}`）与 `git show "$BASE:pkg/state/session_store.go"` 提取结果 `diff -u` 完全为空（逐字节未动）。
  - `SessionTitles` 方法签名恰 1 处；`const sessionTitlesChunk = 400` 计数恰 1；`logSessionTitles` 函数提取非空且 `^}` 恰 1 个，其中 `.SessionTitles(` 与 `s.Sessions.SessionTitles(` 计数各 1、`SessionTitle(` 计数 0，全文件 `s.Sessions.SessionTitle(` 为 0，两个调用点与函数签名锚各 1 次，全文件 `logSessionTitles(` 总计 3 次；4 个新测试函数定义（`^func Name(`）各恰 1 个。
  - 所有静态检查通过后 `git status --porcelain` **完全为空**（无未提交改动、无 staged 改动、无 untracked 非忽略文件）。任一不符以退出码 **1** 失败且不打印 `DONE_SCOPE_OK`，触发 STOP #9。

**Done 块 1（`done-gates-1`）**：

```bash
# plan485: done-gates-1
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
WORK="$(mktemp -d /private/tmp/fb485-run.XXXXXX)"
export FOREBRAIN_HOME="$WORK/home"
export GOTMPDIR="$WORK/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
trap 'rm -rf "$WORK"' EXIT

gofmt -l pkg/state/session_store.go pkg/state/session_store_test.go pkg/gateway/list_page.go pkg/gateway/list_page_test.go > "$WORK/fmt.txt"
test ! -s "$WORK/fmt.txt" || { echo "FAIL gofmt 4 scope files:" >&2; cat "$WORK/fmt.txt" >&2; exit 1; }

set +e
go vet -tags fts5 ./pkg/state ./pkg/gateway > "$WORK/vet.log" 2>&1
rc=$?
set -e
test "$rc" -eq 0 || { cat "$WORK/vet.log" >&2; echo "FAIL go vet state+gateway rc=$rc" >&2; exit 1; }

set +e
go test -tags fts5 ./pkg/state -count=1 > "$WORK/state.log" 2>&1
rc=$?
set -e
ok_n=$(grep -cE '^ok[[:space:]]' "$WORK/state.log" || true)
fail_n=$(grep -cE '^[[:space:]]*--- FAIL:' "$WORK/state.log" || true)
bf_n=$(grep -c 'build failed' "$WORK/state.log" || true)
panic_n=$(grep -cE '^panic:' "$WORK/state.log" || true)
if [ "$rc" -ne 0 ] || [ "$ok_n" != "1" ] || [ "$fail_n" != "0" ] || [ "$bf_n" != "0" ] || [ "$panic_n" != "0" ]; then
  tail -n 80 "$WORK/state.log" >&2
  echo "FAIL full pkg/state rc=$rc ok=$ok_n fail=$fail_n bf=$bf_n panic=$panic_n" >&2
  exit 1
fi
grep -E '^ok[[:space:]]' "$WORK/state.log"
echo DONE_GATES_1_OK
```

**Done 块 2（`done-gates-2`）**：

```bash
# plan485: done-gates-2
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
WORK="$(mktemp -d /private/tmp/fb485-run.XXXXXX)"
export FOREBRAIN_HOME="$WORK/home"
export GOTMPDIR="$WORK/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
trap 'rm -rf "$WORK"' EXIT

set +e
go test -tags fts5 ./pkg/gateway -count=1 > "$WORK/gw.log" 2>&1
rc=$?
set -e
ok_n=$(grep -cE '^ok[[:space:]]' "$WORK/gw.log" || true)
fail_n=$(grep -cE '^[[:space:]]*--- FAIL:' "$WORK/gw.log" || true)
bf_n=$(grep -c 'build failed' "$WORK/gw.log" || true)
race_n=$(grep -c 'DATA RACE' "$WORK/gw.log" || true)
panic_n=$(grep -cE '^panic:' "$WORK/gw.log" || true)
if [ "$rc" -ne 0 ] || [ "$ok_n" != "1" ] || [ "$fail_n" != "0" ] || [ "$bf_n" != "0" ] || [ "$race_n" != "0" ] || [ "$panic_n" != "0" ]; then
  tail -n 100 "$WORK/gw.log" >&2
  echo "FAIL full pkg/gateway strict clean-only rc=$rc ok=$ok_n fail=$fail_n bf=$bf_n race=$race_n panic=$panic_n (no isolated-recheck fallback)" >&2
  exit 1
fi
grep -E '^ok[[:space:]]' "$WORK/gw.log"
echo DONE_GATES_2_OK
```

**Done 块 3（`done-gates-3`）**：

```bash
# plan485: done-gates-3
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
WORK="$(mktemp -d /private/tmp/fb485-run.XXXXXX)"
export FOREBRAIN_HOME="$WORK/home"
export GOTMPDIR="$WORK/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
trap 'rm -rf "$WORK"' EXIT

set +e
go test -tags fts5 ./pkg/architecture -count=1 > "$WORK/arch.log" 2>&1
rc=$?
set -e
ok_n=$(grep -cE '^ok[[:space:]]' "$WORK/arch.log" || true)
fail_n=$(grep -cE '^[[:space:]]*--- FAIL:' "$WORK/arch.log" || true)
bf_n=$(grep -c 'build failed' "$WORK/arch.log" || true)
if [ "$rc" -ne 0 ] || [ "$ok_n" != "1" ] || [ "$fail_n" != "0" ] || [ "$bf_n" != "0" ]; then
  tail -n 80 "$WORK/arch.log" >&2
  echo "FAIL full pkg/architecture rc=$rc ok=$ok_n fail=$fail_n bf=$bf_n" >&2
  exit 1
fi

set +e
go test -tags fts5 ./pkg/architecture -count=1 -v -run '^TestSQLiteStatementsUnchanged$|^TestFanOutOnlyShrinks$|^TestImportsAreGroupedStdlibFirst$|^TestStatementsHaveDialectArms$' > "$WORK/guards.log" 2>&1
grc=$?
set -e
g_pass=$(grep -cE '^--- PASS: ' "$WORK/guards.log" || true)
g_run=$(grep -cE '^=== RUN   [^/]+$' "$WORK/guards.log" || true)
g_fail=$(grep -cE '^[[:space:]]*--- FAIL:' "$WORK/guards.log" || true)
g_skip=$(grep -cE '^[[:space:]]*--- SKIP:' "$WORK/guards.log" || true)
g_bf=$(grep -c 'build failed' "$WORK/guards.log" || true)
g_sql=$(grep -cE '^--- PASS: TestSQLiteStatementsUnchanged [(]' "$WORK/guards.log" || true)
g_fan=$(grep -cE '^--- PASS: TestFanOutOnlyShrinks [(]' "$WORK/guards.log" || true)
g_imp=$(grep -cE '^--- PASS: TestImportsAreGroupedStdlibFirst [(]' "$WORK/guards.log" || true)
g_dial=$(grep -cE '^--- PASS: TestStatementsHaveDialectArms [(]' "$WORK/guards.log" || true)
if [ "$grc" -ne 0 ] || [ "$g_pass" != "4" ] || [ "$g_run" != "4" ] || [ "$g_fail" != "0" ] || [ "$g_skip" != "0" ] || [ "$g_bf" != "0" ] || [ "$g_sql" != "1" ] || [ "$g_fan" != "1" ] || [ "$g_imp" != "1" ] || [ "$g_dial" != "1" ]; then
  tail -n 60 "$WORK/guards.log" >&2
  echo "FAIL explicit architecture guards grc=$grc pass=$g_pass run=$g_run fail=$g_fail skip=$g_skip bf=$g_bf sql=$g_sql fan=$g_fan imp=$g_imp dial=$g_dial" >&2
  exit 1
fi
grep -E '^ok[[:space:]]' "$WORK/arch.log"
echo "ARCH_GUARDS_OK pass=$g_pass fanout=$g_fan import_group=$g_imp sqlite_snapshot=$g_sql dialect_arms=$g_dial"
echo DONE_GATES_3_OK
```

**Done 块 4（`done-live-db`）**：

```bash
# plan485: done-live-db
set -eu
WORK="$(mktemp -d /private/tmp/fb485-live.XXXXXX)"
export FOREBRAIN_HOME="$WORK/home"
export GOTMPDIR="$WORK/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
unset FOREBRAIN_TEST_DATABASE_URL
trap 'rm -rf "$WORK"' EXIT

cat > "$WORK/probe.py" <<'PY'
import socket, sys
port = int(sys.argv[1])
try:
    s = socket.create_connection(("127.0.0.1", port), timeout=1.5)
    s.close()
except Exception as e:
    print("reason=unreachable %s: %s" % (type(e).__name__, e))
    sys.exit(1)
PY

RE_LIVE='^TestSessionTitles'
overall=0
mysql_state="NOT_RUN"
pg_state="NOT_RUN"

mprobe=0
python3 "$WORK/probe.py" 13306 > "$WORK/mysql_probe.log" 2>&1 || mprobe=$?
if [ "$mprobe" -ne 0 ]; then
  reason=$(cat "$WORK/mysql_probe.log")
  echo "LIVE_DB_MYSQL_DETAIL $reason"
  echo "LIVE_DB_MYSQL=NOT_RUN"
  mysql_state="NOT_RUN"
else
  set +e
  FOREBRAIN_TEST_DATABASE_URL='mysql://root:fb@127.0.0.1:13306/fbt' go test -tags fts5 ./pkg/state -v -count=1 -timeout=60s -run "$RE_LIVE" > "$WORK/mysql_test.log" 2>&1
  mrc=$?
  set -e
  mpass=$(grep -cE '^--- PASS: ' "$WORK/mysql_test.log" || true)
  mrun=$(grep -cE '^=== RUN   [^/]+$' "$WORK/mysql_test.log" || true)
  mfail=$(grep -cE '^[[:space:]]*--- FAIL:' "$WORK/mysql_test.log" || true)
  mskip=$(grep -cE '^[[:space:]]*--- SKIP:' "$WORK/mysql_test.log" || true)
  mbf=$(grep -c 'build failed' "$WORK/mysql_test.log" || true)
  mok=$(grep -cE '^ok[[:space:]]' "$WORK/mysql_test.log" || true)
  mno=$(grep -c 'no tests to run' "$WORK/mysql_test.log" || true)
  mp1=$(grep -cE '^--- PASS: TestSessionTitles [(]' "$WORK/mysql_test.log" || true)
  mp2=$(grep -cE '^--- PASS: TestSessionTitlesAgreesWithSessionTitle [(]' "$WORK/mysql_test.log" || true)
  if [ "$mrc" -eq 0 ] && [ "$mpass" = "2" ] && [ "$mrun" = "2" ] && [ "$mfail" = "0" ] && [ "$mskip" = "0" ] && [ "$mbf" = "0" ] && [ "$mok" = "1" ] && [ "$mno" = "0" ] && [ "$mp1" = "1" ] && [ "$mp2" = "1" ]; then
    echo "LIVE_DB_MYSQL_DETAIL pass=$mpass run=$mrun skip=$mskip fail=$mfail bf=$mbf rc=$mrc"
    echo "LIVE_DB_MYSQL=OK"
    mysql_state="OK"
  else
    echo "MYSQL leg failed on reachable port: rc=$mrc pass=$mpass run=$mrun fail=$mfail skip=$mskip bf=$mbf ok=$mok no=$mno p1=$mp1 p2=$mp2" >&2
    tail -n 60 "$WORK/mysql_test.log" >&2
    echo "LIVE_DB_MYSQL_DETAIL rc=$mrc pass=$mpass fail=$mfail skip=$mskip bf=$mbf"
    echo "LIVE_DB_MYSQL=FAIL"
    mysql_state="FAIL"
    overall=1
  fi
fi

pprobe=0
python3 "$WORK/probe.py" 15432 > "$WORK/pg_probe.log" 2>&1 || pprobe=$?
if [ "$pprobe" -ne 0 ]; then
  reason=$(cat "$WORK/pg_probe.log")
  echo "LIVE_DB_PG_DETAIL $reason"
  echo "LIVE_DB_PG=NOT_RUN"
  pg_state="NOT_RUN"
else
  set +e
  FOREBRAIN_TEST_DATABASE_URL='postgres://postgres:fb@127.0.0.1:15432/postgres?sslmode=disable' go test -tags fts5 ./pkg/state -v -count=1 -timeout=60s -run "$RE_LIVE" > "$WORK/pg_test.log" 2>&1
  prc=$?
  set -e
  ppass=$(grep -cE '^--- PASS: ' "$WORK/pg_test.log" || true)
  prun=$(grep -cE '^=== RUN   [^/]+$' "$WORK/pg_test.log" || true)
  pfail=$(grep -cE '^[[:space:]]*--- FAIL:' "$WORK/pg_test.log" || true)
  pskip=$(grep -cE '^[[:space:]]*--- SKIP:' "$WORK/pg_test.log" || true)
  pbf=$(grep -c 'build failed' "$WORK/pg_test.log" || true)
  pok=$(grep -cE '^ok[[:space:]]' "$WORK/pg_test.log" || true)
  pno=$(grep -c 'no tests to run' "$WORK/pg_test.log" || true)
  pp1=$(grep -cE '^--- PASS: TestSessionTitles [(]' "$WORK/pg_test.log" || true)
  pp2=$(grep -cE '^--- PASS: TestSessionTitlesAgreesWithSessionTitle [(]' "$WORK/pg_test.log" || true)
  if [ "$prc" -eq 0 ] && [ "$ppass" = "2" ] && [ "$prun" = "2" ] && [ "$pfail" = "0" ] && [ "$pskip" = "0" ] && [ "$pbf" = "0" ] && [ "$pok" = "1" ] && [ "$pno" = "0" ] && [ "$pp1" = "1" ] && [ "$pp2" = "1" ]; then
    echo "LIVE_DB_PG_DETAIL pass=$ppass run=$prun skip=$pskip fail=$pfail bf=$pbf rc=$prc"
    echo "LIVE_DB_PG=OK"
    pg_state="OK"
  else
    echo "PG leg failed on reachable port: rc=$prc pass=$ppass run=$prun fail=$pfail skip=$pskip bf=$pbf ok=$pok no=$pno p1=$pp1 p2=$pp2" >&2
    tail -n 60 "$WORK/pg_test.log" >&2
    echo "LIVE_DB_PG_DETAIL rc=$prc pass=$ppass fail=$pfail skip=$pskip bf=$pbf"
    echo "LIVE_DB_PG=FAIL"
    pg_state="FAIL"
    overall=1
  fi
fi

st=$(git status --porcelain || true)
if [ -n "$st" ]; then
  echo "LIVE DB legs left worktree dirty:" >&2
  git status --porcelain >&2
  overall=1
fi
echo "LIVE_DB_SUMMARY mysql=$mysql_state pg=$pg_state"
if [ "$overall" -eq 0 ]; then
  exit 0
fi
exit 1
```

**Done 块 5（`done-scope`）**：

```bash
# plan485: done-scope
BASE=72ee4016884b2bf79e0e4f43104d917aac544477
set -eu
LC_ALL=C
export LC_ALL=C
case "$BASE" in *[!0123456789abcdef]* | "") echo "FAIL BASE not lowercase hex: $BASE" >&2; exit 1 ;; esac
test "${#BASE}" = "40" || { echo "FAIL BASE length is not 40: ${#BASE}" >&2; exit 1; }

WORK="$(mktemp -d /private/tmp/fb485-scope.XXXXXX)"
trap 'rm -rf "$WORK"' EXIT

git merge-base --is-ancestor "$BASE" HEAD || { echo "FAIL BASE is not ancestor of HEAD" >&2; exit 1; }
git merge-base --is-ancestor 72ee4016884b2bf79e0e4f43104d917aac544477 HEAD || { echo "FAIL 72ee4016 is not ancestor of HEAD" >&2; exit 1; }

commits=$(git rev-list --count "$BASE..HEAD") || { echo "FAIL git rev-list count" >&2; exit 1; }
test "$commits" = "1" || { echo "FAIL commit count after BASE = $commits (want 1)" >&2; exit 1; }

git diff --name-only "$BASE" HEAD > "$WORK/got.raw" || { echo "FAIL git diff --name-only BASE HEAD" >&2; exit 1; }
sort "$WORK/got.raw" > "$WORK/got.txt"
cat > "$WORK/want.txt" <<'EOF'
pkg/gateway/list_page.go
pkg/gateway/list_page_test.go
pkg/state/session_store.go
pkg/state/session_store_test.go
EOF
diff -u "$WORK/want.txt" "$WORK/got.txt" || { echo "FAIL committed file set != exact 4 scope files" >&2; exit 1; }

git diff --quiet "$BASE" HEAD -- plans/ pkg/architecture/testdata/graph.json || { echo "FAIL plans/ or graph.json changed vs BASE" >&2; exit 1; }
git diff --quiet "$BASE" HEAD -- pkg/architecture/testdata/sqlite_sql_snapshot.json || { echo "FAIL sqlite_sql_snapshot.json changed vs BASE" >&2; exit 1; }

for c in $(git rev-list "$BASE..HEAD"); do
  git log -1 --format=%B "$c" > "$WORK/msg-$c.txt" || { echo "FAIL git log $c" >&2; exit 1; }
  bash scripts/check-commit-message.sh "$WORK/msg-$c.txt" || { echo "FAIL check-commit-message $c" >&2; exit 1; }
  so_all=$(grep -c '^Signed-off-by:' "$WORK/msg-$c.txt" || true)
  so_exact=$(grep -c '^Signed-off-by: wubin1989 <328454505@qq.com>$' "$WORK/msg-$c.txt" || true)
  eb_all=$(grep -c '^Executed-by:' "$WORK/msg-$c.txt" || true)
  km=$(grep -c 'kmodel' "$WORK/msg-$c.txt" || true)
  test "$so_all" = "1" && test "$so_exact" = "1" && test "$eb_all" = "1" && test "$km" = "0" || { echo "FAIL commit $c trailers so_all=$so_all so_exact=$so_exact eb_all=$eb_all km=$km" >&2; exit 1; }
done

git show "$BASE:pkg/state/session_store.go" > "$WORK/ss_base.go" || { echo "FAIL git show BASE session_store.go" >&2; exit 1; }
awk '/^func \(s \*SessionStore\) SessionTitle\(/{f=1} f{print} f && /^\}/{exit}' "$WORK/ss_base.go" > "$WORK/st_base.txt" || { echo "FAIL awk BASE SessionTitle" >&2; exit 1; }
awk '/^func \(s \*SessionStore\) SessionTitle\(/{f=1} f{print} f && /^\}/{exit}' pkg/state/session_store.go > "$WORK/st_head.txt" || { echo "FAIL awk HEAD SessionTitle" >&2; exit 1; }
test -s "$WORK/st_base.txt" || { echo "FAIL SessionTitle extraction at BASE empty" >&2; exit 1; }
test -s "$WORK/st_head.txt" || { echo "FAIL SessionTitle extraction at HEAD empty" >&2; exit 1; }
stb_close=$(grep -c '^}' "$WORK/st_base.txt" || true)
sth_close=$(grep -c '^}' "$WORK/st_head.txt" || true)
test "$stb_close" = "1" && test "$sth_close" = "1" || { echo "FAIL SessionTitle extraction spans wrong function(s) close_base=$stb_close close_head=$sth_close" >&2; exit 1; }
diff -u "$WORK/st_base.txt" "$WORK/st_head.txt" || { echo "FAIL SessionTitle function body changed vs BASE" >&2; exit 1; }

m_sig=$(grep -cF 'func (s *SessionStore) SessionTitles(ctx context.Context, ids []string) (map[string]string, error)' pkg/state/session_store.go || true)
test "$m_sig" = "1" || { echo "FAIL SessionTitles method signature count=$m_sig" >&2; exit 1; }
c_chunk=$(grep -c 'const sessionTitlesChunk = 400' pkg/state/session_store.go || true)
test "$c_chunk" = "1" || { echo "FAIL const sessionTitlesChunk = 400 count=$c_chunk" >&2; exit 1; }

awk '/^func \(s \*Server\) logSessionTitles\(/{f=1} f{print} f && /^\}/{exit}' pkg/gateway/list_page.go > "$WORK/ls_fn.txt" || { echo "FAIL awk logSessionTitles" >&2; exit 1; }
test -s "$WORK/ls_fn.txt" || { echo "FAIL logSessionTitles extraction empty" >&2; exit 1; }
ls_close=$(grep -c '^}' "$WORK/ls_fn.txt" || true)
ls_batch=$(grep -cF '.SessionTitles(' "$WORK/ls_fn.txt" || true)
ls_batch_full=$(grep -cF 's.Sessions.SessionTitles(' "$WORK/ls_fn.txt" || true)
ls_single=$(grep -cF 'SessionTitle(' "$WORK/ls_fn.txt" || true)
ls_loop=$(grep -cF 's.Sessions.SessionTitle(' pkg/gateway/list_page.go || true)
call_a=$(grep -cF 'titles := s.logSessionTitles(r.Context(), ids)' pkg/gateway/list_page.go || true)
call_b=$(grep -cF 'titles := s.logSessionTitles(ctx, sessions)' pkg/gateway/list_page.go || true)
ls_sig=$(grep -cF 'func (s *Server) logSessionTitles(ctx context.Context, ids []string) map[string]string {' pkg/gateway/list_page.go || true)
ls_all=$(grep -cF 'logSessionTitles(' pkg/gateway/list_page.go || true)
test "$ls_close" = "1" && test "$ls_batch" = "1" && test "$ls_batch_full" = "1" && test "$ls_single" = "0" && test "$ls_loop" = "0" && test "$call_a" = "1" && test "$call_b" = "1" && test "$ls_sig" = "1" && test "$ls_all" = "3" || { echo "FAIL logSessionTitles body anchors close=$ls_close batch=$ls_batch single=$ls_single loop=$ls_loop call_a=$call_a call_b=$call_b sig=$ls_sig all=$ls_all" >&2; exit 1; }

tn1=$(grep -cE '^func TestSessionTitles\(' pkg/state/session_store_test.go || true)
tn2=$(grep -cE '^func TestSessionTitlesAgreesWithSessionTitle\(' pkg/state/session_store_test.go || true)
tn3=$(grep -cE '^func TestLogsNamesEveryDistinctSessionOnThePage\(' pkg/gateway/list_page_test.go || true)
tn4=$(grep -cE '^func TestLogsTitlesAreNilWhenSessionStoreFails\(' pkg/gateway/list_page_test.go || true)
test "$tn1" = "1" && test "$tn2" = "1" && test "$tn3" = "1" && test "$tn4" = "1" || { echo "FAIL new test func counts tn=$tn1,$tn2,$tn3,$tn4" >&2; exit 1; }

git status --porcelain > "$WORK/porcelain.txt" || { echo "FAIL git status --porcelain" >&2; exit 1; }
test ! -s "$WORK/porcelain.txt" || { echo "FAIL worktree/index dirty or untracked files exist:" >&2; cat "$WORK/porcelain.txt" >&2; exit 1; }

echo "DONE_SCOPE_OK base=$BASE commits=$commits"
```

## STOP conditions

出现下列任一情况立即停止并报告（写明触发的编号 对应编号（如 STOP #4）、执行的块/命令、退出码与相关日志输出），不要即兴改断言、缩范围、跳测试或改本计划文件：

1. **STOP #1（Drift 不符）**：顶部 `drift` 块非零退出或未打印 `DRIFT_OK`（4 个范围 `.go` 文件相对 `002ae1f2` 或 `002ae1f2..HEAD` 有 diff、工作区这 4 个文件脏、`72ee4016` 或 `002ae1f2` 非 `HEAD` 祖先、旧 `logSessionTitles` 逐 id 锚点或调用点锚点计数不符、`sessionTitlesChunk` 已存在、`grep -rnw 'SessionTitles'` 在指定范围非空、4 个新测试名已存在）。不要强行套 `Find` 或自己改造漂移代码。
2. **STOP #2（Bootstrap 失败）**：`bootstrap` 块非零退出或未打印 `BOOTSTRAP_OK`（主树 `third_party/libtokenizers`、`third_party/pdfium`、`pkg/gateway/dist` 缺失、链接建立失败、`third_party/silk` 目录不存在、或结束后 `git status --porcelain` 非空）。不要跑 `make ui`、`pnpm install`、`package-graph.sh` 或网络下载补齐。
3. **STOP #3（Step 0 基线不干净）**：`step0-state`、`step0-gateway` 或 `step0-arch` 任一未打印对应 `STEP0_*_OK`（包括 `pkg/state` 非全绿、`pkg/gateway` 全量非严格 clean-only `ok` 含 TempDir 负载 flake 或 `DATA RACE`、`pkg/architecture` 非全绿、`^TestLogs` 基线不是精确 `list=4 pass=4 run=4 fail=0 skip=0`）。**禁止对 `pkg/gateway` 基线做隔离单测重跑去掩盖 flake**；原样报告失败日志给 advisor，绝不在脏基线上开始改代码。
4. **STOP #4（EDIT 锚点或 `s1` 验证/快照异常）**：任一 `EDIT` 的 `Find` 在应用前 `strings.Count != 1`（或需要改文件路径/顺序才能套上）；或 `s1-verify` 非零 / 未打印 `S1_VERIFY_OK`（`gofmt`/`go vet`/`TestLastActiveByIDs` 失败、`TestSQLiteStatementsUnchanged` 或 `TestStatementsHaveDialectArms` 失败、快照相对提交前 `HEAD` 有 diff、`s1` 工作区脏文件不止 `session_store.go`）。**绝不运行 `go run ./scripts/sqlite-sql-snapshot` 重新生成快照，绝不用 `fmt.Sprintf` 或拆字符串变量把 SQL 藏出 AST 字面量扫描**。若确属快照口径需要扩到第 5 个文件，报告 advisor 由 advisor/owner 裁决。
5. **STOP #5（`s2` store 测试验证失败）**：`s2-verify` 非零或未打印要求的 `S2_VERIFY_OK ...`（`list_n != 2`、`top_pass`/`top_run` 不等于 `list_n`、`FAIL`/`SKIP`/`build failed`/`no tests to run` 非 0、两个新测试名未各 PASS 恰 1 次、`go vet`/`gofmt` 失败、脏文件集超出 2 个 state 文件）。不要削弱跨块或 CHECK 约束断言、不要硬编码与 `SessionTitle` 矛盾的 `"\t"` 期望值、不要给测试加 `t.Skip`。
6. **STOP #6（`logSessionTitles` 调用契约或 `s3` 验证失败）**：`logSessionTitles(` 在 `list_page.go` 中不是精确 3 处匹配（出现第 3 个调用点）、或某调用方对返回 map 做写入/`range`/要求非 nil（而不只是 `titles[key]` 索引读）；或既有 `TestLogsListsRecordsWithNames` 及其他 `^TestLogs` 在替换后变红（说明 JSON 形状/行为改变）；或 `s3-verify` 因 `logSessionTitles` 体内 `.SessionTitles(` 或 `s.Sessions.SessionTitles(` != 1 / `SessionTitle(` != 0、其他锚计数不对、`go vet`/`gofmt` 失败、`^TestLogs` 计数或 PASS/FAIL/SKIP 不符、脏文件集不对而非零或未打印 `S3_VERIFY_OK ...`。
7. **STOP #7（`s4` gateway 新测试验证失败）**：`s4-verify` 非零或未打印要求的 `S4_VERIFY_OK list=6 ...`（`list_n != 6`、顶层 `RUN`/`PASS` 不等于 6、`FAIL`/`SKIP`/`build failed` 非 0、两个新测试未各 PASS 恰 1 次、`go vet`/`gofmt` 失败、工作区脏文件集不等于精确 4 个范围文件）。不要把错误路径测试改成接受非 nil 空 map。
8. **STOP #8（Step 5 预提交门禁或唯一提交失败）**：`step5-gate-state`、`step5-gate-gateway`、`step5-gate-arch` 任一未全绿/未打印对应 `STEP5_GATE_*_OK`（含 `TestFanOutOnlyShrinks`、import 分组、`TestSQLiteStatementsUnchanged`、方言臂守卫失败）；或 `step5-commit` 非零 / 未打印 `COMMIT_OK`（暂存或提交文件集不等于 4 个范围文件、untracked 文件存在、`check-commit-message.sh` 不过、提交后 `git status --porcelain` 非空、`Signed-off-by`/`Executed-by`/`kmodel` 计数不对）。不要用 `--no-verify`、`--amend`、补第二个提交、临时改既有测试或 `t.Skip` 强行过门；若误已提交多个提交，停止汇报 advisor，不自行 `reset`/`rebase` 主分支。
9. **STOP #9（Done `done-gates-*` 或 `done-scope` 失败）**：`done-gates-1`、`done-gates-2`、`done-gates-3` 任一非零或缺对应 `DONE_GATES_*_OK`（以及 `done-gates-3` 的 `ARCH_GUARDS_OK pass=4 fanout=1 import_group=1 sqlite_snapshot=1 dialect_arms=1` 行）；或 `done-scope` 退出码 1 / 未打印 `DONE_SCOPE_OK base=<BASE> commits=1`（包括 `BASE` 非 40 位小写 hex/长度错/非祖先/大写 hex、`$BASE..HEAD` 提交数 != 1、提交文件集 != 4 文件、`plans/`/`graph.json`/快照有 diff、提交 message 或 signoff/`Executed-by`/`kmodel` 计数不符、`SessionTitle` 函数体 diff 非空、分块常量或 `logSessionTitles` 批量锚不符、4 个新测试函数数不符、工作区或 untracked 非空）。唯一允许的处置是：若失败原因仅是你忘记按规则把第 2 行 `BASE` 默认值替换成真实 `START_BASE`，核对 Drift 记录的 `START_BASE` 后只替换那一行 hex 再原样重跑 `done-scope`；替换正确后仍失败则停止汇报，绝不删改 `done-scope` 其他断言。
10. **STOP #10（live DB 端口可达但服务器方言测试失败）**：`done-live-db` 中 MySQL（`13306`）或 PostgreSQL（`15432`）端口 TCP 探测**可达**，但对应 `go test` 非零退出、指定 2 个测试未全 PASS、出现 `--- SKIP:` 或 `--- FAIL:`、`build failed`，导致打印 `LIVE_DB_MYSQL=FAIL` / `LIVE_DB_PG=FAIL`、汇总行含 `FAIL` 且块退出码为 1。这表示真实服务器在线而批量 SQL（如 Postgres `$N` 占位符编号、MySQL 驱动行为或 `CHECK` 约束）在该方言上失败——停止并附上完整 `LIVE_DB_*` 行与失败日志汇报。**明确区分：端口不可达产生的 `NOT_RUN`（含 `reason=unreachable ...`）是正常退出码 0 的合法结果，不触发本条 STOP**，也不允许为此去启动 Docker 或拉镜像。
11. **STOP #11（越界范围或造假验证要求）**：执行中或上游指令要求顺手做以下任一事项时，停止并汇报而不是照做：把 `logProjectsByKey` 或其他 `SessionTitle` N+1（roster/心跳等）一起批量化；改 `SessionTitle`/`sessionTitleSelectSQL`/schema/HTTP 错误状态码语义；触碰快照、`graph.json`、`plans/`（含 `README.md`）或第 5 个源码文件；新增 import 或新建文件；用假 SQL driver、把 `s.Sessions` 改接口、墙钟断言、`t.Skip` 或改弱断言的方式伪造通过；或要求 push、开 PR、自行合并回 `dev`、运行 `package-graph.sh`/`make ui`/`pnpm install`/Docker 容器启动。

## Maintenance notes

- **`SessionTitles` 与 `SessionTitle` 是语义孪生，改一边必须同步审另一边。** `TestSessionTitlesAgreesWithSessionTitle` 是自动发现漂移的护栏；若它将来变红，先查两边 trim / `title == id` / agent 边界 / 输入 id trim 哪里不一致，不要「顺手把测试期望值改成两边都错」。特别注意 `SessionTitle` 里 `if title = strings.TrimSpace(title); title == id` 的赋值语义：当 title 全为 Go 可 trim 空白（如 `"\t"`）时，`title` 变量已被赋成 `""`，函数末尾 `return title` 返回的就是 `""`；批量版用 `title == "" || title == id` 跳过该键，map 索引同样读出 `""`——两者一致依赖这条语义。
- **`SessionTitles` 与 `LastActiveByIDs` 是结构孪生。** `rows.Close()` 在 Scan 错误、`rows.Err()`、正常结束三处显式调用是刻意的：分块循环里绝不要改成 `defer rows.Close()`（`defer` 会把多块结果集一直占着数据库连接直到函数返回）。将来若出现第三个同形批量读方法，再评估抽公共分块迭代 helper；当前两个方法不值得为此抽象。
- **`sessionTitlesChunk = 400` 与参数上界。** 400 加 1 个 `agent_id` 绑定参数共 401 个，低于 SQLite 默认 `999` 上限并远离 MySQL/PostgreSQL 参数上限。`const sessionTitlesChunk = 400` 在本文件必须恰好 1 处；若将来调整分块值或合并常量，需同步复核 `TestSessionTitles` 的跨块构造（452 个去重 id 跨两块）与本计划风格的一致性。
- **store 去重与 nil map 读取契约。** 输入 id 的 trim 与 `seen` 去重放在 `SessionTitles` 内部；调用方 `logSessionTitles` 不重复去重、不做防御性 map 拷贝。`logSessionTitles` 契约是返回「可读索引的 map（可能是 nil）」，**只许索引读取**——未来若加新调用方要 `range`、`len` 写入依赖或修改该 map，先改契约评审再改代码（读取 nil map 的 `len` 虽为 0，但向 nil map 赋值会 panic；本计划保证现有两个调用点只读）。
- **页大小上界与 `handleLogExchange`。** `listMaxPageSize = 100` 是 `GET /api/logs` 一页查询数从 `D <= 100` 降为 `ceil(D/400)`（即最多 `100 -> 1`）的量级来源。若将来调大 `listMaxPageSize`，`SessionTitles` 仍按 400 自动分块，但 `logProjectsByKey` 的 `logProjectWindow = 500` / `logProjectScanMax = 5000` 与 telemetry 单页解码量需要独立评估，不在本计划内顺手改。
- **明确推迟的后续项。** `pkg/gateway/agents_api.go:161`（roster）与 `pkg/gateway/api_extra_settings.go:1073`（心跳列表）的 `SessionTitle` 调用也是循环 N+1，但它们在 store 出错时返回错误或 500，批量化若沿用本计划的吞错 nil map 会改变 HTTP 状态码；必须另立独立 finding 明确错误语义后再做，本计划不碰。快照扫描器对运行时拼接 `IN (...)` 的处理与 `LastActiveByIDs` 一致（只记入 `DynamicSQLSites` 日志、不入字面量快照），将来若仓库决定把动态 SQL 也纳入快照或方言静态检查，需全仓一起迁移而不是单独改本方法绕过规则。
## Review notes

- **Cold-read convergence 汇总**：独立完整冷读 **1 轮 `APPROVE`**（`FINDINGS: none`，fresh `plan` reviewer 运行于 `glm-5.3-flash` `high` 档；闭环轮 0、REVISE 轮 0、执行前无需修改）。冷读验证时计划 `EXEC_DIGEST` 首尾均为 `20c9c3068b748a86cf159d5a36fdae79c11fdb4b2e489dcb1d9ca4f03e79fbd5`。
- **评审独立实测证据摘要（fresh clone，评审内层 linked worktree 仅建在自己的 clone 内，主仓未动）**：
  - 主链原块顺序全部 `rc=0` 且 marker 精确：`drift` `DRIFT_OK`（`START_BASE=ef0a19a4…`）、`bootstrap` ×2 `BOOTSTRAP_OK`、`step0-state` `STEP0_STATE_OK`、`step0-gateway` `STEP0_LOGS_BASELINE list=4 pass=4 run=4 fail=0 skip=0` + `STEP0_GATEWAY_OK`（61.6s，严格 clean-only 零重跑）、`step0-arch` `STEP0_ARCH_OK`（`snapshot_entries_at_start=306` 仅信息打印未硬断言）、`s1` `S1_VERIFY_OK`、`s2` `S2_VERIFY_OK list=2 top_run=2 top_pass=2 fail=0 skip=0 p1=1 p2=1`、`s3` `S3_VERIFY_OK list=4 top_run=4 top_pass=4 fail=0 skip=0 batch=1 single=0`、`s4` `S4_VERIFY_OK list=6 top_run=6 top_pass=6 fail=0 skip=0 p_new1=1 p_new2=1`、`step5-gate-state`/`step5-gate-gateway`/`step5-gate-arch`（`ARCH_GUARDS_OK pass=4 fanout=1 import_group=1 sqlite_snapshot=1 dialect_arms=1`）、`step5-commit` `COMMIT_OK`（4 文件 +308/−20）、Done `done-gates-1/2/3` 全过（墙钟均 <62s 单块，远 <170s）。`top_run` 公式 `^=== RUN   [^/]+$` 在 Go 1.26.9 下实测等于 `-list` 值 2/4/6。
  - 源码审读确认：`SessionTitles` 空/nil 守卫、先 `TrimSpace`+去空+`seen` 再去重分块、`dbx.Placeholders(d,1,len(chunk))` 与 `dbx.Placeholder(d,len(chunk)+1)` 参数序与 `LastActiveByIDs` 一致、直接 `QueryContext` 无双 `Rebind`、`rows.Close()` 在 3 个出口显式调用（无循环内 `defer` 多游标同开）、`rows.Err()` 检查、错误返回 `nil, err` 不返回部分 map；`SessionTitle` SQL 无 SQL `TRIM`（投影原 `title`）两边同用 Go `strings.TrimSpace` 故 `"\t"` 行也一致；快照因 `*ast.BinaryExpr` 拼接不被 `BasicLit` 扫描器收集、全链快照零 diff，且与 490 提前改快照完全兼容（模拟快照 306→307 作为 `START_BASE` 时 Drift 与替换 `BASE` 后的 `done-scope` 均通过）。
  - `done-scope`：未替换默认 `72ee4016` 在非默认起点 `ef0a19a4` 实测 `rc=1` 报 `FAIL commit count after BASE = 3 (want 1)` 拒止；替换 line 2 字面 `BASE` 后 `rc=0` 输出 `DONE_SCOPE_OK base=... commits=1`。10+ 负例全 `rc=1` 且命中精确错误行（含 `LC_ALL=en_US.UTF-8` 下 `A`*40 干净 `FAIL BASE not lowercase hex` 非 128、隔离 `kmodel` 在官方脚本 rc=0 下被 `km=1` 拒）。评审一次在错误 cwd 运行 `done-scope` 实测块以 `FAIL BASE is not ancestor of HEAD` fail-closed。
  - `done-live-db`：关端口 `NOT_RUN`（rc=0、零 `=OK`）、双 dummy（`rc=1`、3.1s、`mysql=FAIL pg=FAIL`）、单 dummy 13306（`rc=1`、3.2s、`mysql=FAIL pg=NOT_RUN`）全过且端口在监听关闭后恢复拒连；dummy 腿 `RUN=2` 且分别打印 mysql/postgres 驱动握手错误，实证两个测试经 `openStateDB`→`OpenStateForTest` 真正走服务器驱动而非悄悄开本地 SQLite。Done 散文也只声明 store 两测试的 live 覆盖、未虚称 gateway MySQL/PG 覆盖。
  - 变异：`logSessionTitles` 回 per-id 循环时页面 JSON 测试单独仍绿（计划如实披露），但 `done-scope` 函数体静态锚 `FAIL logSessionTitles body anchors close=1 batch=0 single=1 ...` 精确拦下；分块丢尾变异两 store 测试行为变红（`bf=0`）；`logSessionTitles` 错误分支改返回空 map 被 `TestLogsTitlesAreNilWhenSessionStoreFails` 行为抓红；去掉 `title==id` 过滤和去掉 title `TrimSpace` 均被行为测试抓红；去掉 `seen` 去重行为测试不抓（`rc=0`）——与计划自己披露的「去重由结构审查钉住、map 输出幂等无数据正确性缺口」边界完全一致，非未披露缺陷。
  - 评审过程透明披露：评审曾误删共享工具 `/private/tmp/fb_plan_blocks.py` 并立即按字节恢复（advisor 随后独立用该工具对剩余 6 份计划 `482/483/490/484/485/569` 重算 `EXEC_DIGEST`，全部与已知批准值逐项相等，确认工具完好）。
## Implementation Status

- **Verdict**: **APPROVE（已合并 `dev`，未 push）**。独立冷读 **1 轮直接 `APPROVE`**（`FINDINGS: none`，fresh `plan` reviewer 运行于 `glm-5.3-flash` `high`；REVISE 轮 0、闭环轮 0，执行前未改计划文本）。批准与执行前后 `EXEC_DIGEST` 均为 `20c9c3068b748a86cf159d5a36fdae79c11fdb4b2e489dcb1d9ca4f03e79fbd5`（`4` EDIT、`18` bash）。源码执行 **0 修订轮、18 个计划脚本各只跑 1 次全部首轮通过**（advisor 复核 `APPROVE` 后 `--ff-only` 合入）。执行模型 `zhipuai/glm-5.3-flash`（`high`），提交 footer `Executed-by: zhipuai/glm-5.3-flash@high`。
- **Worktree / branch**: `.worktrees/exec-485-titles` / `exec-485-titles`（复核完成后已 `git worktree remove --force` / `git branch -d` / `git worktree prune` 删除；合并后 `git worktree list` 只剩主检出；未 push）。
- **BASE / commit**: `START_BASE = 9450961322ea52b25eb9aaaf60d2e9b674d03c24`（含 490 与 484；快照在 `START_BASE` 已为 308 条），唯一一笔提交 **`d380505caf5e09727c5b0698509b523fe4879639`**（`perf(state): batch session title lookups for log pages`），精确 4 文件 `numstat`：`18 20 pkg/gateway/list_page.go`、`82 0 pkg/gateway/list_page_test.go`、`81 0 pkg/state/session_store.go`、`127 0 pkg/state/session_store_test.go`（+308/−20）。提交后 `git status --porcelain` 完全为空；`sqlite_sql_snapshot.json`（相对 `START_BASE`）、`graph.json`、`plans/` 提交 diff 均 0 字节。trailer：`Signed-off-by` 精确 1/总 1、`Executed-by: zhipuai/glm-5.3-flash@high` 1、`kmodel` 0；`scripts/check-commit-message.sh` 通过。
- **执行与脚本替换**：4 个 `EDIT` 全部用 `edit_file` 按 `s1`(`session_store.go`) → `s2`(`session_store_test.go`) → `s3`(`list_page.go`) → `s4`(`list_page_test.go`) 各组验证绿后再做下一组，每次事前只读 `parse_plan` 断言 `Find` `count==1`；零 `write_file`、零 Python 改源码、零新增 import 或新文件。18 个 `# plan485:` bash 由 advisor 预提取并 sha256 锁定（执行器未改脚本）：16 个逐字等于计划块，2 个仅含 1 行许可预烘焙替换（`done-scope` 第 2 行 `BASE=` 换字面 `START_BASE`；`step5-commit` heredoc `Executed-by:` 换 `zhipuai/glm-5.3-flash@high`，独立 unified diff 核验无其他行差异）。
- **18 个 slug 实测 marker（执行顺序，全部 `.rc=0`）**：`drift`（`START_BASE=94509613…`、`DRIFT_OK`）→ `bootstrap`（`BOOTSTRAP_OK`）→ `step0-state`（`STEP0_STATE_OK`，ok 9.206s）→ `step0-gateway`（`STEP0_LOGS_BASELINE list=4 pass=4 run=4 fail=0 skip=0` + `STEP0_GATEWAY_OK`，严格 clean-only 无隔离重跑，ok 39.714s）→ `step0-arch`（`snapshot_entries_at_start=308` 信息行、`STEP0_ARCH_OK`）→ `s1` `S1_VERIFY_OK` → `s2` `S2_VERIFY_OK list=2 top_run=2 top_pass=2 fail=0 skip=0 p1=1 p2=1` → `s3` `S3_VERIFY_OK list=4 top_run=4 top_pass=4 fail=0 skip=0 batch=1 single=0` → `s4` `S4_VERIFY_OK list=6 top_run=6 top_pass=6 fail=0 skip=0 p_new1=1 p_new2=1` → `step5-gate-state`（`STEP5_GATE_STATE_OK`）→ `step5-gate-gateway`（`STEP5_GATE_GATEWAY_OK`，clean-only ok 28.280s）→ `step5-gate-arch`（`ARCH_GUARDS_OK pass=4 fanout=1 import_group=1 sqlite_snapshot=1 dialect_arms=1` + `STEP5_GATE_ARCH_OK`）→ `step5-commit`（`COMMIT_OK`，提交 `d380505c`）→ 提交后按序 `done-gates-1`（`DONE_GATES_1_OK`）、`done-gates-2`（`DONE_GATES_2_OK`）、`done-gates-3`（`ARCH_GUARDS_OK pass=4 ...` + `DONE_GATES_3_OK`）、`done-live-db`（`rc=0`，双 `NOT_RUN`）、`done-scope`（末行精确 `DONE_SCOPE_OK base=9450961322ea52b25eb9aaaf60d2e9b674d03c24 commits=1`）。每块后 porcelain 均干净。透明披露一处轮询壳事件：执行器一次把规定 `5×5s` 轮询循环写成 `10×5s` 致该前台 `shell` 30s 超时（exit 124），**后台计划脚本本身继续正常运行至完成**且未重跑 start，后续按 5×5s 轮询读到 `.rc=0`；advisor 磁盘复核确认 18 个 `.rc` 全为 `0`、无重跑产物。
- **advisor 独立复核（全部亲自做）**：
  1. `EXEC_DIGEST` 复算匹配、分支/1 提交/精确 4 文件 scope/porcelain 空/暂存空/`check-commit-message.sh`/trailer 计数独立通过；`sqlite_sql_snapshot.json`、`graph.json`、`plans` 相对 `START_BASE` diff 全 0 字节。
  2. 从 `START_BASE` git blob 在一次性 `/private/tmp` 目录纯回放全部 **4 个 `EDIT` 机器块**（`count(Find)==1`），所得 4 文件与提交 `d380505c` 的 4 个 blob **逐字节相等**（`REPLAY_BYTES_MATCH_OK machine_blocks=4 files=4`）；通读 `session_store.go` 与 `list_page.go` 完整生产 diff 并审读 4 个新测试 diff（分块 400、`Placeholders`/`Placeholder` 参数序、3 处显式 `rows.Close()`、错误返回 `nil, err`、测试用独立关闭 DB 使 `Sessions` 失败而 `Projects` 健康以验证 nil-map + HTTP 200 契约）。
  3. 核对 18 个脚本 sha256 与 advisor `manifest.json` 全等未改；核对 18 组磁盘 `.out`/`.rc` 恰 18 个无多余 tag、`.rc` 全 `0`、所有末行/两行 marker 精确匹配、`done-live-db` 零 `=OK`。
  4. advisor 用 `parse_plan`/`bash_with` **从计划重新提取 5 个 Done 块**（前 4 个原样、`done-scope` 仅换字面 `BASE` 为 `START_BASE`，不复制执行器脚本）在提交后 worktree 串行重跑，每块后断言 worktree `git status --porcelain` 为空：全部 `rc=0`（`ADV_ALL_485_DONE_OK`）——`done-gates-1` `ok ... pkg/state 8.556s` `DONE_GATES_1_OK`；`done-gates-2` `ok ... pkg/gateway 22.469s` `DONE_GATES_2_OK`（全量严格 clean-only）；`done-gates-3` `ok ... pkg/architecture 6.632s` + `ARCH_GUARDS_OK pass=4 fanout=1 import_group=1 sqlite_snapshot=1 dialect_arms=1` + `DONE_GATES_3_OK`；`done-live-db` `rc=0` 双 `NOT_RUN`；`done-scope` `DONE_SCOPE_OK base=9450961322ea52b25eb9aaaf60d2e9b674d03c24 commits=1`。
  5. 复核后已清理全部执行器与 advisor 的 `/private/tmp/fb485-exec-*`、`fb485-scripts/`、`adv485-done/` 临时文件。
- **Merge close-out 与合并后 smoke**：主检出 `dev` 在 `94509613` 确认非 `plans/` 工作区干净、暂存为空后 `git merge --ff-only exec-485-titles` 快进到 `d380505caf5e09727c5b0698509b523fe4879639`，同批删 worktree/分支/`git worktree prune`（`git worktree list` 仅主检出、`exec-*` 分支列表为空、非 `plans/` porcelain 与暂存均为 0）。合并后主检出串行亲跑 smoke（`GOPROXY=off`、私有 `GOTMPDIR`/`FOREBRAIN_HOME` 带 trap 清理、先落日志文件再读 rc）：全量 `go test -tags fts5 ./pkg/state -count=1` `ok ... 10.135s`（`rc=0`）、聚焦 `go test -tags fts5 ./pkg/gateway -run '^TestLogs' -count=1 -v` 顶层 PASS **6**（4 基线 + 2 新，`rc=0`）、全量 `go test -tags fts5 ./pkg/architecture -count=1` `ok ... 4.848s`（`rc=0`），合计 `MAIN_SMOKE_485_OK`。`plans/` 未提交未 stage，从未 push。
- **MySQL / PostgreSQL live 腿状态（诚实披露）**：**`NOT RUN (environment)`** —— `127.0.0.1:13306` 与 `15432` 端口关闭（`ConnectionRefusedError: [Errno 61] Connection refused`），规则禁止启动 Docker。`done-live-db` 原样输出（executor 与 advisor 两次一致）：
  `LIVE_DB_MYSQL_DETAIL reason=unreachable ConnectionRefusedError: [Errno 61] Connection refused`、`LIVE_DB_MYSQL=NOT_RUN`、`LIVE_DB_PG_DETAIL reason=unreachable ConnectionRefusedError: [Errno 61] Connection refused`、`LIVE_DB_PG=NOT_RUN`、`LIVE_DB_SUMMARY mysql=NOT_RUN pg=NOT_RUN`（`rc=0`、零 `=OK`）。手动复跑：先 `bash scripts/test-db.sh up` 起库，再分别设 `FOREBRAIN_TEST_DATABASE_URL='mysql://root:fb@127.0.0.1:13306/fbt'` 与 `'postgres://postgres:fb@127.0.0.1:15432/postgres?sslmode=disable'` 直接执行 `go test -tags fts5 ./pkg/state -v -count=1 -timeout=60s -run '^TestSessionTitles'`（期望 `rc=0`、`^ok` 1、顶层 `RUN=2 PASS=2 FAIL=0 SKIP=0`、`TestSessionTitles` 与 `TestSessionTitlesAgreesWithSessionTitle` 各 `^--- PASS:` 1——任何 SKIP 都不得算 OK）。冷读已用 dummy TCP listener 负例实证这两个测试确实经 `openStateDB`→`OpenStateForTest` 走 mysql/postgres 驱动握手而非偷开本地 SQLite；注意本 live 腿只覆盖 store 两测试，不声称 gateway 的 MySQL/PG 覆盖。
- **Maintenance 披露与边界（随代码交付）**：
  1. **语义孪生与 `seen` 去重边界**：`SessionTitles` 与 `SessionTitle` 靠同一组 `TrimSpace` 与 `title == id` 判据保持一致（`SessionTitle` 中 `if title = strings.TrimSpace(title); title == id` 在 `"\t"` 标题时已把变量赋空返回 `""`，批量版 `title == "" || title == id` 跳过该键，map 索引读出同为 `""`）；`TestSessionTitlesAgreesWithSessionTitle` 是漂移护栏。`TrimSpace`+去空+`seen` 去重在 store 内完成；冷读变异实证去掉 `seen` 行为测试不抓（`rc=0`），因为 map 按键写入幂等、输出无数据正确性差异——去重只省重复绑定参数，由结构审查承重（计划已明示，非未披露缺陷）。
  2. **分块与资源释放**：`sessionTitlesChunk = 400`（全文件常量计数恰 1，400+1 绑定参数远低于 SQLite 默认 999 上限），改分块值须同步复核 `TestSessionTitles` 的 452-id（400+52）跨块构造；SQL 占位符用 `dbx.Placeholders(d,1,len(chunk))` 与 `dbx.Placeholder(d,len(chunk)+1)`（末参 `s.AgentID()`），直接 `QueryContext` 不再二次 `Rebind`；`rows.Close()` 显式写在 Scan 失败、`rows.Err()`、正常结束三处，绝不在分块循环内用 `defer` 把多页结果集连接攥到函数返回。
  3. **nil map 契约与调用方限制**：`s == nil || s.db == nil` 返回 `(nil, nil)`；查询/Scan/迭代错误返回 `(nil, err)` 不返回部分 map；`logSessionTitles` 在 `s.Sessions == nil` 或 store 出错时返回 `nil` map（吞错不加日志不增 import、页面保持 HTTP 200）。调用方只允许**索引读** `titles[key]`（读 nil map 安全得 `""`，配合 JSON `omitempty` 输出与单行版不可区分）；**未来调用方若要 `range` 或写该 map 必须先改契约评审**（写 nil map 会 panic），与旧逐 id 循环唯一的语义差别是 >400 跨多块场景下 store 中途失败会丢掉已读部分而非保留部分 map（页面 `listMaxPageSize=100` 恒单块全有或全无）。
  4. **页大小上界与未改的相邻不一致**：100→1 次 SQL 往返来自 `listMaxPageSize = 100`（页大小若调大需另评估 `logProjectsByKey` 的 500/5000 与 telemetry 解码量，本计划不改）；`logSessionTitles` 注释明示「项目名在旁边出错会让请求失败、标题只是装饰不置 500」这一旧有不一致不在本函数职责内、未顺手改。
  5. **快照 0-diff 机制与明确推迟项**：`SessionTitles` 的 SQL 用字符串 `BinaryExpr` 动态拼接 `IN (...)` 占位符（与既有 `LastActiveByIDs` 同构），快照扫描器只收集 `BasicLit` 字面量故不触发 `sqlite_sql_snapshot.json` 变化（动态 SQL 按仓库现行口径记入 `DynamicSQLSites` 日志），且全链快照相对 `START_BASE` 字节不变；若未来 SQL 扫描口径改变导致快照守卫变红，必须报告 advisor/owner 裁决，绝不本地重生成快照或改 `fmt.Sprintf` 绕过。另两处同形标题 N+1（`agents_api.go:161` roster、`api_extra_settings.go:1073` 心跳）因错误路径要求 HTTP 500，吞错批量化会改状态码，**明确留作后续 finding、本次未改**；`logProjectsByKey` 也未顺手批量化。
