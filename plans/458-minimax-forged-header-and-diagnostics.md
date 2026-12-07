# Plan 458: MiniMax 登录包对齐修正（时区头符号、无登录诊断、登录文件名）

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you
> maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch pkg/llm/minimax/transport.go`
> 必须成功——本计划修的是 plan 449（`plans/449-minimax-m-plan-login.md`，若 461 已落地则名为
> `457-minimax-m-plan-login.md`）的代码；该计划写就时它还是 dev `a55d086e` 上的**未提交**工作区改动
> （`pkg/llm/minimax/` 整目录未跟踪），所以先决条件是它已提交到 dev。然后
> `git diff --stat a55d086e -- pkg/llm/minimax pkg/run/config.go` 与
> `git status --porcelain -- pkg/llm/minimax pkg/run/config.go pkg/run/config_test.go`；
> 任一 in-scope 文件有未提交改动或与下文「Current state」摘录不一致即 STOP。

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW
- **Depends on**: plan 449（MiniMax M 计划登录）已提交到 dev
- **Category**: bug
- **Planned at**: commit `a55d086e`, 2026-12-07（含当时未提交的 plan 449 工作区改动）

## Why this matters

owner 给 plan 449 的指令是「严格对齐协议和语义、伪造 minimax-code 请求头」。核对官方源码后发现伪造头之一
`X-Mavis-Timezone-Offset` 的**符号反了**：本机 UTC+8 时 forebrain 发 `-28800`，官方客户端发 `28800`
（已用真实 `Transport` 复现）。测试只断言该头非空，所以没钉住。同一包里还有两处小错：无登录时的报错指向
一个并未被读取的文件、并两次写「run /connect」；无 DB store 时的登录文件名把厂商前缀叠了两遍
（`minimax-minimax-<id>.json`）。三处都在 `pkg/llm/minimax`，外加 `pkg/run/config.go` 一行。

## Current state

- `pkg/llm/minimax/transport.go` — 给请求贴登录令牌与客户端身份头的 RoundTripper。`RoundTrip` 里（写就时 54–65 行）：

```go
	switch ident {
	case IdentityCode:
		// The official agent client hands its Anthropic transport a
		// placeholder key and authorizes the call with the bearer token; the
		// gateway reads both.
		clone.Header.Set("x-api-key", PlaceholderAPIKey)
		clone.Header.Set("X-Mavis-Agent-Id", "main")
		_, offset := time.Now().Zone()
		clone.Header.Set("X-Mavis-Timezone-Offset", strconv.Itoa(-offset))
```

  官方实现在本机参考仓库（不在本仓库内，只读参考）
  `/Users/doudou/workspace/unionj-cloud/minimax-code/packages/local-runtime/src/runtime/model-resolver-helpers.ts:50`
  （v2 同式 `.../local-runtime-v2/.../model-resolver-helpers.ts:43`）：

```ts
    'X-Mavis-Timezone-Offset': String(new Date().getTimezoneOffset() * -60),
```

  JS `getTimezoneOffset()` 是「UTC − 本地」的分钟数（UTC+8 → `-480`），乘 `-60` 得 **UTC 东秒数** `28800`。
  Go `time.Time.Zone()` 的 `offset` 本身就是 UTC 东秒数（UTC+8 → `28800`），所以正确写法是 `strconv.Itoa(offset)`，
  现在的 `-offset` 把东半球报成西半球。

- `pkg/llm/minimax/transport_test.go:66-76` — `TestTransportForCodeAnnouncesTheAgentIdentity` 逐头比对，
  但时区头只查非空：

```go
	if seen.Get("X-Mavis-Timezone-Offset") == "" {
		t.Fatalf("no timezone header: %v", seen)
	}
```

- `pkg/llm/minimax/auth.go:99-116` — `LoadProcessCredentials`：装了 DB store 时（`pkg/process/config_db.go`
  的 `installCredentialStores`），store 对「没有这一行」回 `nil, nil`（`pkg/state/config_store.go:347-359`
  `LoadCredential`：Absent is not an error … reported as a nil value），这里却报成：

```go
		if raw == nil {
			return Credentials{}, fmt.Errorf("MiniMax credentials in %s are incomplete; run /connect to log in", path)
		}
```

  `path` 是文件路径，而这条分支根本没读文件；原因也说错了（不是「不完整」，是「没存」）。文件分支
  `Load(path)`（33–44 行）对不存在的文件直接回 `os.PathError`。

- `pkg/run/config.go:644-646` — `newMiniMaxLLM` 的存在性检查把上面的错再包一层，于是用户读到
  「…run /connect: MiniMax credentials in …/minimax-minimax-mcode.json are incomplete; run /connect to log in」：

```go
	if _, err := client.Load(context.Background()); err != nil {
		return nil, fmt.Errorf("MiniMax M plan login required for provider %s; run /connect: %w", prov, err)
	}
```

  `errors` 已在该文件导入（第 9 行）。

- `pkg/llm/minimax/endpoints.go:56-60, 190-199` — 文件名由前缀加 provider id 拼成，而 provider id 自带
  `minimax-`（`ProviderID` → `"minimax-" + ident`），于是 `DefaultPath(home, "minimax-mcode")` =
  `<home>/minimax-minimax-mcode.json`：

```go
	CredentialsPrefix = "minimax-"
	CredentialsSuffix = ".json"
...
func CredentialsFile(provider string) string {
	return CredentialsPrefix + strings.ToLower(strings.TrimSpace(provider)) + CredentialsSuffix
}
```

  `CredentialsPrefix` 除 `endpoints.go` 外无人引用（`grep -rn CredentialsPrefix --include=*.go .` 只此一处）；
  外部只用 `minimax.DefaultPath`（`pkg/subscription/minimax_test.go:201`、`pkg/run/config_test.go:3892`）。
  写就时 `~/.forebrain/` 下没有任何 `minimax-*.json`。

- 仓库惯例：注释用英文、写「为什么」（照 `transport.go` 现有注释的口吻）；行为由以行为命名的测试钉住；
  `pkg/architecture` 要求测试文件以被测文件命名——新断言放进现有 `transport_test.go`，不新建文件。
- 提交信息：Conventional Commits＋DCO（`git commit -s`，`scripts/check-commit-message.sh` 校验）。

## Commands you will need

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
```

（`./pkg/run` 经 `pkg/pdf` 需要 cgo 的 PDFium；Makefile 只在 make 内设它。）

| Purpose | Command | Expected on success |
|---|---|---|
| Format | `gofmt -l pkg/llm/minimax pkg/run` | 无输出 |
| Vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/llm/minimax/ ./pkg/run/` | 无输出，exit 0 |
| Tests | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 ./pkg/llm/minimax/ ./pkg/subscription/ ./pkg/run/` | 三行 `ok` |
| Race | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -race -tags fts5 -count=1 ./pkg/llm/minimax/` | `ok` |

## Scope

**In scope**（只改这些）：
- `pkg/llm/minimax/transport.go`
- `pkg/llm/minimax/transport_test.go`
- `pkg/llm/minimax/auth.go`
- `pkg/llm/minimax/endpoints.go`
- `pkg/run/config.go`（仅 `newMiniMaxLLM` 的报错分支）
- `pkg/run/config_test.go`（仅 `TestMiniMaxRowWithoutALoginPointsAtConnect` 的断言）

**Out of scope**：
- `pkg/llm/minimax/login.go` 的 `refresh` 把一切 4xx 映射成「登录过期」——**不要改**：官方 CLI
  `/Users/doudou/workspace/unionj-cloud/cli/src/auth/refresh.ts:64-66` 同样把任意 4xx 当作
  「session expired and could not be refreshed」，现状即对齐（审计已据此撤回该条 finding）。
- Plan grant（`minimax-mplan*`）不发 `X-Mavis-*` 头——`doc.go` 写明的刻意取舍。
- 其它 provider（opencode/chatgpt/openai）的任何代码。
- `pkg/gateway`、三端 UI。

## Git workflow

- 在 `.worktrees/458-minimax-alignment` 隔离 worktree 里做（从 dev HEAD 建）。
- 每个逻辑单元一个提交，Conventional Commits＋DCO：`fix(llm): send the MiniMax timezone offset east-positive`
  （正文 Why/What/Verification，Verification 只写实际跑过的）。
- **不要** merge 进 dev、不要 push——合并由 owner 授权（项目惯例，见 `plans/README.md` 449 行的记录）。
  若 operator 禁止提交，保留未提交改动并在报告里说明。

## Steps

### Step 1: 时区头改发 UTC 东秒数

`pkg/llm/minimax/transport.go` 的 `case IdentityCode:` 分支，把

```go
		_, offset := time.Now().Zone()
		clone.Header.Set("X-Mavis-Timezone-Offset", strconv.Itoa(-offset))
```

改成

```go
		// Seconds east of UTC, which is what Zone already reports and what the
		// official client computes (getTimezoneOffset() * -60 there): UTC+8 is
		// 28800, not -28800.
		_, offset := time.Now().Zone()
		clone.Header.Set("X-Mavis-Timezone-Offset", strconv.Itoa(offset))
```

**Verify**: `CGO_ENABLED=1 go build ./pkg/llm/minimax/` → exit 0。

### Step 2: 测试钉住符号

`pkg/llm/minimax/transport_test.go` 的 `TestTransportForCodeAnnouncesTheAgentIdentity`，把非空检查换成精确值
（`time` 已导入；`strconv` 若未导入则加）：

```go
	_, offset := time.Now().Zone()
	if got, want := seen.Get("X-Mavis-Timezone-Offset"), strconv.Itoa(offset); got != want {
		t.Fatalf("X-Mavis-Timezone-Offset = %q, want %q (seconds east of UTC, the official client's getTimezoneOffset()*-60)", got, want)
	}
```

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 -run TestTransportForCodeAnnouncesTheAgentIdentity ./pkg/llm/minimax/` → `ok`。
然后把 Step 1 临时改回 `-offset` 再跑一次必须 **FAIL**，改回 `offset` 再跑必须 ok（证明测试钉住了符号；最终提交里是 `offset`）。

### Step 3: 「没有登录」成为哨兵错误，报错只说一次

`pkg/llm/minimax/auth.go`：

1. 加导出的哨兵：
   ```go
   // ErrNoLogin is the answer when no sign-in is stored for a provider:
   // nothing is wrong with what is stored — nothing is stored at all.
   var ErrNoLogin = errors.New("no MiniMax sign-in stored on this machine")
   ```
2. `Load`（文件分支）里 `os.ReadFile` 出错且 `os.IsNotExist(err)` 时回 `Credentials{}, ErrNoLogin`。
3. `LoadProcessCredentials` 的 store 分支 `raw == nil` 时回 `Credentials{}, ErrNoLogin`（删掉现在那句带 `path` 的 `fmt.Errorf`）。
   `parseCredentials` 的「incomplete」报错保持不变（那是真的存了半截）。

`pkg/run/config.go` 的 `newMiniMaxLLM` 存在性检查改成两种原因各一句：

```go
	if _, err := client.Load(context.Background()); err != nil {
		if errors.Is(err, minimax.ErrNoLogin) {
			return nil, fmt.Errorf("MiniMax M plan login required for provider %s; run /connect", prov)
		}
		return nil, fmt.Errorf("MiniMax M plan login for provider %s is unreadable; run /connect again: %w", prov, err)
	}
```

`pkg/run/config_test.go` 的 `TestMiniMaxRowWithoutALoginPointsAtConnect` 把断言收紧为：错误包含
`login required` 与 `/connect`，且**不**包含 `are incomplete`、不包含 `.json`。

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 -run 'TestMiniMax' ./pkg/run/` → `ok`；
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 ./pkg/llm/minimax/ ./pkg/subscription/` → 两行 `ok`
（`Probe`/`Account`/`Offers`/`Usage` 只判 `err != nil`，不受影响）。

### Step 4: 登录文件名去掉叠加前缀

`pkg/llm/minimax/endpoints.go`：删除 `CredentialsPrefix` 常量（连同它的注释），`CredentialsFile` 改为

```go
// CredentialsFile is the login file's name for one provider id (which already
// carries the vendor prefix), resolved against FOREBRAIN_HOME.
func CredentialsFile(provider string) string {
	return strings.ToLower(strings.TrimSpace(provider)) + CredentialsSuffix
}
```

`DefaultPath` 不动。先 `ls ~/.forebrain/minimax-*.json 2>/dev/null`：若有文件**不要删**，在报告里列出
（那是用户数据；写就时该目录为空）。

**Verify**: `grep -rn "CredentialsPrefix" --include=*.go .` → 无输出；
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 ./pkg/llm/minimax/ ./pkg/subscription/ ./pkg/run/` → 三行 `ok`。

### Step 5: 门禁

**Verify**: 上表四条命令全部符合预期；`git status --porcelain` 只列出 Scope 内 6 个文件。

## Test plan

- `transport_test.go`：时区头精确值（Step 2）——本计划修的回归。
- `pkg/run/config_test.go`：无登录报错措辞（Step 3）。
- 现有 `login_test.go`/`models_test.go`/`usage_test.go` 与 `pkg/subscription/minimax_test.go` 全部保持通过
  （它们经 `DefaultPath` 取路径，不受 Step 4 影响）。
- Verification：Tests 行命令 → 全部 `ok`，无新增失败。

## Done criteria

- [ ] `gofmt -l pkg/llm/minimax pkg/run` 无输出；Vet 行命令 exit 0
- [ ] Tests 行命令三包 `ok`；Race 行命令 `ok`
- [ ] `grep -rn "strconv.Itoa(-offset)" pkg/llm/minimax` 无输出
- [ ] `grep -rn "CredentialsPrefix" --include=*.go .` 无输出
- [ ] `grep -n "ErrNoLogin" pkg/llm/minimax/auth.go pkg/run/config.go` 两文件各有命中
- [ ] `git status --porcelain` 只有 Scope 内文件
- [ ] `plans/README.md` 本计划状态行已更新

## STOP conditions

- `git ls-files --error-unmatch pkg/llm/minimax/transport.go` 失败（plan 449 尚未提交到 dev）。
- 任一 in-scope 文件与「Current state」摘录不一致（已漂移）。
- `grep -rn CredentialsPrefix` 发现 `endpoints.go` 之外的引用（Step 4 需要动 Scope 外文件）。
- 某步验证在合理修正后仍失败两次。
- `~/.forebrain/` 下存在 `minimax-minimax-*.json`（需 owner 决定是否迁移，不要自行处理）。

## Maintenance notes

- 审计撤回的 finding：`refresh` 对任意 4xx 报「登录过期」——与官方 `cli/src/auth/refresh.ts:64-66` 一致，不是漂移。
- 评审重点：Step 2 的「改回去必须 FAIL」证据是否真的跑过；Step 3 后 `ErrNoLogin` 是否被 `errors.Is` 而非字符串匹配。
- 以后若官方客户端改了时区头的算法，`model-resolver-helpers.ts` 是唯一出处；本仓库只跟它对齐。
- 延后：真登录（需 owner 账号）仍是 plan 449 的遗留，不在本计划内。

## Implementation Status

- **Verdict**: APPROVE（2026-12-07 `execute`，advisor 复核执行器 `general-purpose`）。
- **Worktree**: `.worktrees/458-minimax-alignment`／分支同名，起点 dev `f5ef76f4`；提交 `7a4e8277`（时区头）、`105c9447`（`ErrNoLogin`＋报错措辞）、`465dcb40`（登录文件名）。已 `--no-ff` 并入 dev（合并提交 `fe6b951a`），未 push；`plans/README.md` 与本计划文件由评审方维护，执行器未动。
- **advisor 亲跑**: `gofmt -l pkg/llm/minimax pkg/run` 无输出；`go vet -tags fts5 ./pkg/llm/minimax/ ./pkg/run/` 静默；`pkg/llm/minimax`＋`pkg/subscription`＋`pkg/run` 三包 `ok`（run 49.2s）；`-race ./pkg/llm/minimax/` `ok`；`grep -rn "strconv.Itoa(-offset)"` 与 `grep -rn "CredentialsPrefix" --include=*.go pkg` 均无输出；`ErrNoLogin` 在 `auth.go:17` 与 `pkg/run/config.go:645` 各有命中；负证亲跑：`-overlay` 把 Step 1 改回 `-offset` 后 `TestTransportForCodeAnnouncesTheAgentIdentity` FAIL（`X-Mavis-Timezone-Offset = "-28800", want "28800"`），原文件不变即为 `offset`。
- **执行器报告（advisor 未复跑）**: `pkg/run` 侧负证（把旧 `auth.go`/`config.go` stash 后收紧断言 FAIL，报 `…run /connect: open …/minimax-minimax-mcode.json: no such file or directory`）；三条提交各过 `scripts/check-commit-message.sh`。
- **偏差（已接受）**: ①`auth.go` 的 `Credentials` 文档注释一并改（`FOREBRAIN_HOME/minimax-<provider>.json` → `FOREBRAIN_HOME/<provider id>.json`）——Step 4 使原注释为假，同文件、同一次提交；②`LoadProcessCredentials` 的 store 分支（`raw == nil`）没有既有测试能驱动，该改动的证据是阅读加文件分支的等价性，未新增测试（新增需要动 `pkg/state` 之外的夹具，超出 Scope）。
