# Plan 477: `ActionService` 的五个状态转换把 `RowsAffected` 的错误丢掉，DB 故障被报成「这个审批已经不在了」

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you
> maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch pkg/state/action_service.go
> pkg/state/action_service_test.go` 成功后，跑
> `git diff --stat 10a49b81 -- <这两个文件>` 与 `git status --porcelain -- <这两个文件>`。
> 再确认内容锚（**行号漂移不算，内容不一致才算 STOP**）：
>
> ```bash
> grep -c '_ = err' pkg/state/action_service.go     # 期望 5
> grep -c 'RowsAffected' pkg/state/action_service.go  # 期望 7
> ```

## Status

- **状态：本期不做（owner 裁决 2026-12-11）**。三个驱动的 `RowsAffected()` 恒返回 nil 错误，
  这条今天构造不出来；计划保留在 `plans/` 里，等换一个会报错的驱动（或 `dbx.Exec` 改成返回
  延迟求值的 result）时再派发。**不要**因为它还在 `plans/` 里就派发。
- **Priority**: P3（防御性一致性：`go.mod` 里的三个驱动——mattn/go-sqlite3、go-sql-driver/mysql、
  jackc/pgx——`RowsAffected()` 都**恒返回 nil 错误**，所以这条今天不可复现；改它是为了与同文件
  `AnswerAsk`/`ExpireIfPending` 的既有写法对齐，避免将来换一个会报错的驱动时把 DB 故障翻译成
  「这个审批已经不在了」这种**错的业务结论**）
- **Effort**: S
- **Risk**: LOW（照抄同文件已有的正确写法；不改任何 SQL、签名或状态机）
- **Depends on**: 无。与 plan 483 不同文件（483 只改 `pkg/run/image_input.go` 与 `pkg/run/image_input_test.go`，
  `pkg/state/*` 明确在它的范围外）；与 plan 485 同包不同文件（485 改 `pkg/state/session_store.go`），
  两者可并行，但**各自的 done 判据只核自己的文件**（见 Done criteria）。若同时落地，按符号定位而非行号。
- **Category**: correctness / 可观测性（state）
- **Planned at**: commit `10a49b81`（dev），2026-12-10，源码零改动。下文行号均指该提交。

## Why this matters

`pkg/state/action_service.go` 里有 **7 处** `res.RowsAffected()`，
其中 **5 处**紧跟一行 `_ = err`，把驱动报出的错误直接扔掉：

| 方法 | 行 | 现状 |
|---|---|---|
| `ApproveWithAnswer` | `:378-382` | `n, err := res.RowsAffected()` / `_ = err` / `if n == 0 { return nil, ErrNotPending }` |
| `Deny` | `:400-404` | 同上 |
| `DenyWithAnswer` | `:426-430` | 同上 |
| `Cancel` | `:452-456` | 同上 |
| `DenyIfPending` | `:580-582` | `n, err := res.RowsAffected()` / `_ = err` / `return n > 0, nil` |

同文件另外两处是**正确的写法**，可以直接照抄：

`AnswerAsk`（`:347-353`）：

```go
	n, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, ErrNotPending
	}
```

`ExpireIfPending`（`:562-563`）：

```go
	n, err := res.RowsAffected()
	return n > 0, err
```

**后果**：`RowsAffected` 一旦报错，`n` 就是 0，于是这五个方法把一次**数据库故障**
报成 `ErrNotPending`（`DenyIfPending` 报成 `(false, nil)`）。
`ErrNotPending` 在调用方眼里是一个**明确的业务结论**——「你要批的这个审批已经不在了」
（它已被别人批过、已过期、或已取消），界面上据此说话。
也就是说，一次驱动层的失败会被翻译成一个错误的、可读的事实告诉用户和模型，
而真正的错误连日志都没有。

**诚实边界（复核时逐个驱动读过，务必不要把这条当成可复现缺陷）**：`go.mod` 里的三个驱动
——`mattn/go-sqlite3`（`SQLiteResult.RowsAffected` 直接 `return r.changes, nil`）、
`go-sql-driver/mysql`（`mysqlResult.RowsAffected` 只读 `affectedRows`，不返回错误）、
`jackc/pgx/v5` 的 `stdlib`（`driver.RowsAffected(commandTag.RowsAffected())`）——
**`RowsAffected()` 都恒返回 nil 错误**，而 `dbx.Exec`（`pkg/state/dbx/tx.go:144-163`）
返回的是一个已经物化的 `sql.Result`，`sql.ErrTxDone` 不会由它冒出。
所以今天无论哪个方言都构造不出这个失败：这是**防御性一致性**（与同文件
`AnswerAsk`/`ExpireIfPending` 对齐），不是能演示的 bug。它的价值在于：换一个会报错的驱动、
或将来 `dbx.Exec` 改成返回延迟求值的 result 时，这五处不会把故障翻译成错的业务结论。

`Approve`/`Deny`/`Cancel`/`DenyWithAnswer` 是审批生命周期的写入端点（plan review 的
「引擎已关闭」判别就写在 `DenyWithAnswer` 的 answer 列里）。`DenyIfPending` 目前**没有生产调用方**
（全仓只有定义 `action_service.go:566` 与测试），改它是为了与 `ExpireIfPending` 同形。

## Current state

**五个方法的完整形状**（以 `Deny` 为例，`:386-406`，其余四个同形）：

```go
func (s *ActionService) Deny(ctx context.Context, id string, reason string) (*Action, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("nil db")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, ErrActionNotFound
	}
	now := time.Now().Unix()
	res, err := dbx.Exec(ctx, s.DB, updateActionStatusAndErrorSQL.For(dbx.DialectOf(s.DB)),
		string(ActionDenied), strings.TrimSpace(reason), now, id, string(ActionPending))
	if err != nil {
		return nil, err
	}
	n, err := res.RowsAffected()
	_ = err
	if n == 0 {
		return nil, ErrNotPending
	}
	return s.Get(ctx, id)
}
```

**`DenyIfPending`**（`:566-583`）返回的是 `(bool, error)`，形状略不同：

```go
	n, err := res.RowsAffected()
	_ = err
	return n > 0, nil
```

**既有测试**：

- `TestServiceLifecycle`（`pkg/state/action_service_test.go:163`）已经钉住
  「对已转换的 action 再调一次 → `ErrNotPending`」：`:202` `Approve`、`:217` `Deny`、`:232` `Cancel`、
  `:191` `AnswerAsk`。**`DenyWithAnswer` 没有这一条**；`DenyIfPending` 已经有
  （`:236-247`：第一次 `(true, nil)`、第二次 `(false, nil)`），只有「不存在的 id」那一格没人钉。
- `TestServiceDatabaseErrors`（`:352-387`）用「关掉 DB」制造错误，
  但那是 `dbx.Exec` 自己失败（走 `if err != nil { return … }` 那一支），
  **碰不到 `RowsAffected`**。
- 测试脚手架：`openActionsDB(t)`（`:403-412`，`OpenStateForTest` + `ensureSessionsForRuns`）
  ＋`svc := &ActionService{DB: db}`。

## Approach

**照抄同文件已有的两处正确写法，不引入新抽象。**

1. `ApproveWithAnswer` / `Deny` / `DenyWithAnswer` / `Cancel`：把 `_ = err` 换成
   ```go
   	n, err := res.RowsAffected()
   	if err != nil {
   		return nil, err
   	}
   	if n == 0 {
   		return nil, ErrNotPending
   	}
   ```
   （即 `AnswerAsk` 的 `:347-353`）。
2. `DenyIfPending`：把 `_ = err` + `return n > 0, nil` 换成 `return n > 0, err`
   （即 `ExpireIfPending` 的 `:562-563`）。
3. **不新增 helper。** 七处里已有两处是正确的内联写法，再抽一个
   `rowsAffectedOrNotPending(res)` 只会让同文件出现两种风格；
   本仓库的既有约定就是内联这四行。
4. **不改 SQL、不改签名、不改 `ErrNotPending` 的语义**：`n == 0`（且无错误）仍然且只表示
   「这条 action 不是 pending 状态」，`WHERE … AND status='pending'` 没匹配到行。

> **诚实的验收边界**：`RowsAffected` 的错误在本仓库的**三个方言上都构造不出来**
> （三个驱动的 `RowsAffected()` 都恒返回 nil 错误，见 Why 的诚实边界），所以这条修复没有
> 「先红后绿」的端到端用例。
> 承重验证是：①`_ = err` 在本文件归零（grep 判据）；
> ②**语义没被改坏**——`n == 0` 仍然报 `ErrNotPending`，由既有 `TestServiceLifecycle`
> 与新增的 `DenyWithAnswer`/`DenyIfPending` 两例钉住。
> 不要为了让它「可测」而注册一个假 SQL 驱动：驱动注册是进程全局的，会污染同包其它测试。

## Files to change

| 文件 | 改动 |
|---|---|
| `pkg/state/action_service.go` | 五处 `_ = err` 改为传播错误（四处内联四行，一处 `return n > 0, err`） |
| `pkg/state/action_service_test.go` | 新增 `DenyWithAnswer` / `DenyIfPending` 的「非 pending」语义用例 |

**不改**：任何 SQL 常量、`ActionService` 的方法签名、`ErrNotPending`/`ErrActionNotFound` 的定义与用法、
`AnswerAsk` 与 `ExpireIfPending`（已经正确）、`pkg/state` 的其它文件、任何调用方。

## Verification

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins        # 必须无输出
CGO_ENABLED=1 go vet -tags fts5 ./...       # 必须无输出
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state -count=1 -run 'TestService'
```

> 本计划不改 import，`pkg/architecture` 与 `scripts/package-graph.sh` 不需要跑。
> 三平台：无平台分支；MySQL/PostgreSQL 路径由既有 CI 覆盖，本机只跑 SQLite。

## Steps

**Step 0 — 基线与负证。** 跑上面五条，确认全绿。确认锚点：

```bash
grep -n '_ = err' pkg/state/action_service.go      # 期望 5 行：379/401/427/453/581
grep -n 'ErrNotPending' pkg/state/action_service_test.go   # 记下既有断言的行（实跑 8 行 = 4 条断言 × `if` + `t.Fatalf` 两行）
```

**Step 1 — 先补两例语义测试（此时应当绿，是特征化不是回归）。**
在 `pkg/state/action_service_test.go` 追加，放在 `TestServiceLifecycle` 之后：

1. `TestDenyWithAnswerRefusesAnActionThatIsNotPending`：
   `openActionsDB(t)` → `svc.CreatePending(ctx, "conv", "approve", nil)` →
   `svc.Deny(ctx, act.ID, "first")` 成功 →
   再 `svc.DenyWithAnswer(ctx, act.ID, "second", `+"`"+`{"engine":"closed"}`+"`"+`)`
   必须 `errors.Is(err, ErrNotPending)`，且 `svc.Get` 回来的 `Status` 仍是 `ActionDenied`、
   `Error` 仍是 `"first"`（第二次调用一个字都没写进去）。
2. `TestDenyIfPendingReportsWhetherItChangedAnything`：
   前两格（pending → `(true, nil)`、已 denied → `(false, nil)`）**已被既有 `TestServiceLifecycle:236-247`
   钉住**，本例只为补上缺的那一格：对**不存在的 id**（`"nope"`）调一次，必须返回 `(false, nil)`
   （`WHERE` 匹配 0 行，不是错误）。前两格可以照抄进同一个用例当回归，但不要声称它们是新增覆盖。

跑 `-run 'TestDeny'`，两例应绿（它们钉的是 `n == 0` 的既有语义，Step 2 不能把它改坏）。

**Step 2 — 修。** 按 Approach 第 1、2 条改五处。
验证：`go build -tags fts5 ./pkg/state` 通过；`gofmt -l pkg/state` 空；
`grep -c '_ = err' pkg/state/action_service.go` 输出 `0`。

**Step 3 — 语义回归。** 跑：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state -count=1 -run 'TestService|TestDeny|TestExpire|TestAskAnswer'
```

必须全绿。**特别确认 `TestServiceLifecycle`（`:163`）与 `TestServiceDatabaseErrors`（`:352`）仍绿**——
前者证明 `n == 0` 仍报 `ErrNotPending`，后者证明「DB 关掉」这条路径的错误仍然从
`dbx.Exec` 那一支出来（没有被本次改动改变形状）。

**Step 4 — 下游回归。** 审批写入的调用方在 `pkg/run` 与 `pkg/gateway`：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/gateway ./pkg/turn -count=1
```

必须全绿（本计划不改任何签名，这三包应当**零改动**通过；若有红，说明有调用方依赖了
「RowsAffected 失败被吞掉」的行为——停下报告，见 STOP conditions）。

**Step 5 — 全量门禁。** 重跑 Verification 五条。

## Test plan

1. `DenyWithAnswer` 对非 pending 的 action → `ErrNotPending`，且原状态与原 reason 不被覆盖（新增）。
2. `DenyIfPending` 对不存在的 id → `(false, nil)`（新增）；对 pending / 已 denied 两格由既有 `TestServiceLifecycle:236-247` 覆盖（回归）。
3. `Approve`/`Deny`/`Cancel`/`AnswerAsk` 对已转换的 action → `ErrNotPending`（既有 `TestServiceLifecycle:191/202/217/232`，回归）。
4. DB 已关闭时五个方法仍报错（既有 `TestServiceDatabaseErrors:378-386` 覆盖 Approve/Deny/DenyIfPending，回归）。
5. 全仓 `_ = err` 在 `pkg/state/action_service.go` 归零（grep 判据，不是测试）。
6. **明确不写**：注册假 SQL 驱动去构造 `RowsAffected` 错误（进程全局副作用，污染同包其它测试）。

## Done criteria

- `gofmt -l cmd pkg third_party plugins` 空；`go vet -tags fts5 ./...` 静默。
- `go test -tags fts5 ./pkg/state ./pkg/run ./pkg/gateway ./pkg/turn -count=1` 全绿。
- `grep -c '_ = err' pkg/state/action_service.go` 输出 `0`。
- `grep -c 'RowsAffected' pkg/state/action_service.go` 仍是 `7`（没有把某处调用删掉）。
- 新增两例的名字出现在 `go test -run 'TestDeny' -v` 的输出里且 PASS。
- 只改「Files to change」列出的两个文件：`git status --porcelain -- pkg/state/action_service.go pkg/state/action_service_test.go`
  只列出这两个文件，且 `git diff --stat 10a49b81 -- pkg/state/session_store.go pkg/state/session_store_test.go` 为空。
  （不要用 `git diff -- pkg/state/`：485 与本计划同批、也改 `pkg/state`；不带提交参数的 `git diff` 在你提交之后恒空。）

## STOP conditions

- Drift check 的两条 grep 计数不符（有人已经改过这五处，或又加了新的 `_ = err`）。
- Step 4 出现红：说明某个调用方**依赖**了「`RowsAffected` 失败被当成 `ErrNotPending`」——
  停下报告调用点，不要为了让它绿而保留 `_ = err`。
- 发现 `pkg/state` 其它文件里还有 `_ = err` 吞掉行数错误的同类写法：
  **不要顺手一起改**（超出本计划范围，且可能各自有不同的语义）；把位置写进报告，另立计划。
- 需要改 SQL 常量、方法签名或 `ErrNotPending` 语义才能让错误传播——停下报告。

## Maintenance

- 这五个方法的契约现在是**三态**：`(action, nil)`＝转换成功；
  `(nil, ErrNotPending)`＝这条 action 当时不是 pending（业务结论，界面据此说话）；
  `(nil, 其它 error)`＝数据库层失败（**不是**业务结论，界面应当报「出错了」而不是「已经不在了」）。
  新增同类转换方法时照 `AnswerAsk` 的四行写，不要再写 `_ = err`。
- `DenyIfPending` / `ExpireIfPending` 的契约是 `(bool, error)`：
  `bool` 只表示「有没有改到一行」，错误单独走第二个返回值。
  `DenyIfPending` 今天**没有生产调用方**（全仓只有定义与测试）；将来把它接进收尾路径
  （例如撤销子代理结束后没人来批的 gate）时，调用方必须**先看 error 再看 bool**——
  本次修复之后 `false` 不再可能是「其实出错了」。
- `dbx.Exec`（`pkg/state/dbx/tx.go:144-163`）在 MySQL/PostgreSQL 上把单条写包进事务并提交，
  在 SQLite 上是裸 `ExecContext`；三个方言返回的 `sql.Result` 都是已物化的，
  `RowsAffected()` 恒不报错（见 Why 的诚实边界）。本计划不新增方言测试。
