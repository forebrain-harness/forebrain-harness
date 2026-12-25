# Plan 575: 项目与任务搜索复用 `escapeLikeArg`，`%`/`_` 不再是通配符

- **Generated and delivered by**: qkey/kmodel_latest
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in "STOP conditions" occurs, stop and report. When done, update this
> plan's status row in `plans/README.md` unless your reviewer maintains it.
>
> **Drift check (run first)**: `git diff --stat 26983161 -- pkg/state/project_store.go pkg/state/task_store.go pkg/state/project_store_test.go pkg/state/task_store_test.go`
> and `git status --porcelain -- <same paths>`; on content mismatch, STOP.

## Status

- **Priority**: P2
- **Effort**: S
- **Risk**: LOW
- **Depends on**: none
- **Category**: bug
- **Planned at**: commit `26983161`, 2026-12-25

## Why this matters

会话列表的标题搜索已经在用 `escapeLikeArg` + `titleLikeFor`
（`pkg/state/session_store.go:754-785`，注释里写清楚为什么：不转义时 `%` 是「任意串」、
`_` 是「任意单字符」，而 MySQL/PostgreSQL 默认的反斜杠转义又让同一个词在三台引擎上有三种含义）。

项目列表和任务列表没跟上：`project_store.go:961-972` 与 `task_store.go:685-693` 直接把
`"%"+q+"%"` 拼进 `(I)LIKE`，既没有 `ESCAPE` 也没有转义。后果：搜 `proj_1` 会命中 `projX1`，
搜 `%` 命中全部，在 MySQL/PG 上一条末尾带 `\` 的搜索词含义还会和 SQLite 不同。
参数是绑定的，所以不是注入，是「同一个搜索在三台引擎上返回不同结果」。

## Current state

- 会话侧的正确实现 `pkg/state/session_store.go:754-785`：

```go
func escapeLikeArg(s string) string {
	if !strings.ContainsAny(s, `%_!`) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 4)
	for _, ch := range s {
		if ch == '%' || ch == '_' || ch == '!' {
			b.WriteByte('!')
		}
		b.WriteRune(ch)
	}
	return b.String()
}

func titleLikeFor(d dbx.Dialect, column, placeholder string) string {
	switch d {
	case dbx.MySQL:
		return `LOWER(` + column + `) LIKE LOWER(` + placeholder + `) ESCAPE '!'`
	case dbx.Postgres:
		return column + ` ILIKE ` + placeholder + ` ESCAPE '!'`
	default:
		return column + ` LIKE ` + placeholder + ` ESCAPE '!'`
	}
}
```

- 项目侧 `pkg/state/project_store.go:955-973`（注意 `:948-954` 有一段重复的注释，顺手删掉重复的那段）：

```go
func (s *ProjectStore) projectListWhere(d dbx.Dialect, opts ListProjectsOptions) (string, []any) {
	where := "agent_id=" + dbx.Placeholder(d, 1)
	args := []any{s.agentID}
	if q := strings.TrimSpace(opts.Search); q != "" {
		like := "%" + q + "%"
		switch d {
		case dbx.Postgres:
			where += " AND (name ILIKE " + dbx.Placeholder(d, 2) + " OR root ILIKE " + dbx.Placeholder(d, 3) + ")"
		case dbx.MySQL:
			where += " AND (LOWER(name) LIKE LOWER(" + dbx.Placeholder(d, 2) + ") OR LOWER(root) LIKE LOWER(" + dbx.Placeholder(d, 3) + "))"
		default:
			where += " AND (name LIKE " + dbx.Placeholder(d, 2) + " OR root LIKE " + dbx.Placeholder(d, 3) + ")"
		}
		args = append(args, like, like)
	}
	return where, args
}
```

- 任务侧 `pkg/state/task_store.go:681-695` 同形（三列 `t.title` / `t.external_ref` / `t.id`，占位符 3/4/5）。

## Commands you will need

| Purpose | Command | Expected on success |
|---------|---------|---------------------|
| gofmt | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/state` | exit 0 |
| 聚焦测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state -run 'Project\|Task\|EscapeLike' -count=1` | ok |
| 全包 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state -count=1` | ok |

## Scope

**In scope**:
- `pkg/state/project_store.go`
- `pkg/state/task_store.go`
- `pkg/state/project_store_test.go`、`pkg/state/task_store_test.go`

**Out of scope**:
- `pkg/state/session_store.go`（已经正确，不改）。
- 其它 `LIKE` 用法（先 `grep -rn "LIKE" pkg/state/*.go | grep -v _test` 看一遍，命中而不在这两处的写进报告，不要改）。
- 排序/分页逻辑。

## Git workflow

- Worktree: `.worktrees/575-search-like-escaping`，从 `dev` HEAD 建。
- 一个提交；不要 push。

## Steps

### Step 1: 项目搜索改用共享表达式

`projectListWhere` 的 search 分支改为（`like := "%" + escapeLikeArg(q) + "%"`）：

```go
		like := "%" + escapeLikeArg(q) + "%"
		where += " AND (" + titleLikeFor(d, "name", dbx.Placeholder(d, 2)) +
			" OR " + titleLikeFor(d, "root", dbx.Placeholder(d, 3)) + ")"
		args = append(args, like, like)
```

顺手把 `:948-954` 那段重复的 `projectListWhere` 注释删成一段。

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state -run 'Project' -count=1` → ok

### Step 2: 任务搜索同样处理

`taskListWhere` 的 search 分支改用 `escapeLikeArg(q)` 与三次 `titleLikeFor(d, "t.title"|"t.external_ref"|"t.id", placeholder)`，
占位符仍为 3/4/5，`args` 仍追加三个 `like`。

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state -run 'Task' -count=1` → ok

### Step 3: 四条回归用例

- `pkg/state/project_store_test.go`：建三个项目 `alpha_1`、`alphaX1`、`beta`；
  搜 `alpha_1` 只返回 `alpha_1`（旧实现会同时返回 `alphaX1`）；搜 `%` 只返回名字里真的含 `%` 的行（旧实现返回全部）。
- `pkg/state/task_store_test.go`：同样两条针对任务标题（可用 `alpha_1` 标题与含 `%` 的标题）。

用例结构照这两个文件里现有的搜索用例（同一建库夹具 `OpenStateForTest` 一类）。

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state -count=1` → ok，新用例 4 条 PASS

## Test plan

见 Step 3。回归点：普通关键词（不含 `%`/`_`/`!`）的搜索仍返回同样的行；大小写不敏感行为不变
（SQLite LIKE 与 MySQL LOWER/LIKE、PG ILIKE 的既有语义由 `titleLikeFor` 保持）。

## Done criteria

- [ ] `gofmt -l cmd pkg third_party plugins` 无输出
- [ ] `CGO_ENABLED=1 go vet -tags fts5 ./pkg/state` exit 0
- [ ] `go test ./pkg/state -count=1` 全 ok，新用例 4 条 PASS
- [ ] `grep -n 'like := "%" + q + "%"' pkg/state/*.go` 无输出
- [ ] `git status` 只有 scope 内 4-5 个文件
- [ ] `plans/README.md` 状态行更新

## STOP conditions

Stop and report if:

- `projectListWhere` / `taskListWhere` 的形状与摘录不一致。
- `escapeLikeArg` / `titleLikeFor` 不在 `pkg/state` 包内（被挪走或改名）。
- 加了 `ESCAPE '!'` 后 SQLite 的既有搜索用例变红（说明某处已有转义依赖），先报告。

## Maintenance notes

- 三个搜索面（会话/项目/任务）现在共用一套转义规则；再加第四处搜索时直接用这两个 helper。
- 评审重点：`args` 追加的 `like` 个数是否与占位符编号对齐（项目 2 个、任务 3 个）。

## Implementation record

- **Verdict**: APPROVE, zero revision rounds (advisor review, 2026-12-25).
- **Executor**: `qkey/kmodel_latest@default`, isolated worktree
  `.worktrees/575-search-like-escaping`, branch `575-search-like-escaping` from
  `26983161`, one commit (rebased onto `dev` `58fa7734` → `e9cd9176`);
  4 files, +71/−22. Landed on `dev` by `git merge --ff-only`
  (`58fa7734..e9cd9176`); worktree and branch removed; not pushed.
- **Reproduction re-run by the reviewer** (source files reverted to `26983161`,
  the new tests kept): all four subtests fail for exactly the stated reason —
  search `alpha_1` returns both `alpha_1` and the `alphaX1` decoy, search `%`
  returns all four rows; with the change restored they pass.
- **Checks re-run by the reviewer in the worktree**: `gofmt -l cmd pkg third_party plugins`
  no output · `CGO_ENABLED=1 go vet -tags fts5 ./pkg/state` exit 0 ·
  `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state -count=1`
  ok (23.3s) · `grep -n 'like := "%" + q + "%"' pkg/state/*.go` no output.
- **Documented deviations, accepted**: the tests add a fourth row (`100% full`)
  so the `%` case has a positive row to assert; the identical duplicated comment
  above `taskListWhere` (same in-scope file, sibling function) was deduplicated
  too — 2 lines, same shape as the one the plan named.
- **Noted, not changed**: other `LIKE` sites outside scope —
  `pkg/state/schema_dialect.go:44-45` (`table_name/tablename LIKE 'fb\_%'` with no
  explicit `ESCAPE`), `pkg/state/schema_migrations.go:281` (already explicit) and
  the channel-prefix `id LIKE ?` in `session_store.go`.
- **Not verified here**: MySQL/PostgreSQL branches of the new expression were not
  run against real engines; they go through the same shared `titleLikeFor`
  helper the existing session search already uses.
