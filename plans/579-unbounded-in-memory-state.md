# Plan 579: 只增不减的内存表补上清理（PKCE 表、压缩器缓存、流式文本缓冲、VS Code 会话 socket）

- **Generated and delivered by**: qkey/kmodel_latest
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in "STOP conditions" occurs, stop and report. When done, update this
> plan's status row in `plans/README.md` unless your reviewer maintains it.
>
> **Drift check (run first)**: `git diff --stat 26983161 -- pkg/gateway/mcp_oauth_api.go pkg/gateway/stream_parts.go pkg/tool/shell_output.go editors/vscode/src/sessionSocket.ts`
> 以及各自对应的 `_test.go` / `*.test.ts`；内容不一致即 STOP。

## Status

- **Priority**: P3
- **Effort**: S
- **Risk**: LOW
- **Depends on**: none
- **Category**: perf
- **Planned at**: commit `26983161`, 2026-12-25

## Why this matters

四处「进得快、出得慢」的内存表，四处都只改几行，但长期运行的进程会慢慢长胖，其中两处还会
吐出用户不该看到的内容：

1. `pkg/gateway/mcp_oauth_api.go:28-53`：`mcpOAuthPKCE` 表只在 `mcpPKCETake` 时删除，
   `ExpiresUnix` 字段写了却没人用 —— 每放弃一次 MCP OAuth 授权就永久留一条
   `{state, codeVerifier}`。
2. `pkg/tool/shell_output.go:493-518`：`compressors` 以 state root 为键永久持有，
   同一根下 `c.db` 换了就新建一个并覆盖，**旧 `c.store` 没有 `Close()`**
   （`ResetCompressors` 里是关的，覆盖路径没关）。
3. `pkg/gateway/stream_parts.go:129,138`：子代理的 `content` / `reasoning` 无上限拼接，
   同文件 `:12-17` 只给工具输出设了 `streamPartMaxBytes`（256 KiB 尾部截断），文本没有；
   而且 `s.runs` 只在终止事件时删除（`:96-104`），漏一个终止事件就永久驻留，还会被
   `sessionSnapshots` 推给新绑定的页面。
4. `editors/vscode/src/sessionSocket.ts:99-120`：`open()` 先 `this.opening.push({resolve, reject})`
   再 `await request('ws.open')`；请求抛错时直接 reject，`opened` 这个 Promise 永远 pending，
   `opening` 数组项也只在 `markUp()` 才被清掉 —— 每重试一次就多一条。

## Current state

- `pkg/gateway/mcp_oauth_api.go:28-38`（只插不剪）：

```go
func (s *Server) mcpPKCEPut(state string, e gatewayMcpPKCE) {
	if s == nil {
		return
	}
	s.mcpOAuthPKCEMu.Lock()
	defer s.mcpOAuthPKCEMu.Unlock()
	if s.mcpOAuthPKCE == nil {
		s.mcpOAuthPKCE = make(map[string]gatewayMcpPKCE)
	}
	s.mcpOAuthPKCE[state] = e
}
```

- `pkg/tool/shell_output.go:499-518`（覆盖前不关旧 store）：

```go
	compressorsMu.Lock()
	defer compressorsMu.Unlock()
	if c, ok := compressors[stateRoot]; ok && c.db == db {
		return c
	}
	c := &Compressor{db: db}
	...
	compressors[stateRoot] = c
	return c
```

- `pkg/gateway/stream_parts.go:11-18`（工具输出的上限，文本没有对应的）与 `:129,138`：

```go
const streamPartMaxBytes = 256 << 10
```

```go
		run.textFor(p.AgentID).content += p.Text
		...
		run.textFor(p.AgentID).reasoning += p.Text
```

- `editors/vscode/src/sessionSocket.ts:99-120`（`open()`）：

```ts
    const opened = new Promise<void>((resolve, reject) => this.opening.push({ resolve, reject }));
    const answer = await this.options.server.request<{ socket: number }>('ws.open', undefined);
    ...
    this.markUp();
    return opened;
```

## Commands you will need

| Purpose | Command | Expected on success |
|---------|---------|---------------------|
| gofmt | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/gateway ./pkg/tool` | exit 0 |
| gateway 聚焦 | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'PKCE\|StreamPart\|MCP' -count=1` | ok |
| tool 聚焦 | 同上包换 `./pkg/tool -run 'ShellOutput\|Compressor'` | ok |
| vscode host | `cd editors/vscode && pnpm typecheck && pnpm exec vitest run src/sessionSocket.test.ts` | 全过 |

## Scope

**In scope**:
- `pkg/gateway/mcp_oauth_api.go`、`pkg/gateway/mcp_oauth_api_test.go`（若不存在，用同包既有 MCP OAuth 测试文件）
- `pkg/gateway/stream_parts.go`、`pkg/gateway/stream_parts_test.go`
- `pkg/tool/shell_output.go`、`pkg/tool/shell_output_test.go`
- `editors/vscode/src/sessionSocket.ts`（以及该目录下已有的对应测试文件）

**Out of scope**:
- `pkg/gateway/stream_parts.go` 的推送协议与前端消费方式（只改缓存上限与淘汰，不改帧格式）。
- `mcpPKCETake` 的语义（仍是「取一次就删」）。
- `CompressorFor` 的缓存键与 store 借用主 db 的设计。

## Git workflow

- Worktree: `.worktrees/579-unbounded-in-memory-state`，从 `dev` HEAD 建。
- 四步四个提交（各自独立可合）；不要 push。

## Steps

### Step 1: MCP PKCE 表按过期时间剪枝

在 `mcpPKCEPut` 里（拿到锁之后、插入之前）按 `ExpiresUnix` 删掉已过期项：
`for k, v := range s.mcpOAuthPKCE { if v.ExpiresUnix > 0 && v.ExpiresUnix < now { delete(s.mcpOAuthPKCE, k) } }`；
再加一个条数上限（例如 128）：插入后若 `len > cap`，删掉 `ExpiresUnix` 最小的一条直到不超。

**Verify**: `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'PKCE' -count=1` → ok

### Step 2: 覆盖压缩器缓存前先关掉旧 store

`pkg/tool/shell_output.go` 的 `CompressorFor`：在 `compressors[stateRoot] = c` 之前，若
`old, ok := compressors[stateRoot]; ok && old.store != nil { _ = old.store.Close() }`
（注意：`old.store` 借用主 db，只关 store 不关 db —— 先看 `state.OutputHistory.Close` 的实现确认这一点再写；不确定就 STOP）。

**Verify**: `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run 'Compressor' -count=1` → ok

### Step 3: 流式文本缓冲加上限，并淘汰陈旧 run

- 给 `content` / `reasoning` 的累加套一个尾部截断（与工具输出的 `streamPartMaxBytes` 用同一个常量与同样的「保留尾部」语义）：
  超过上限时丢最前面的字节，并把开头对齐到下一个 UTF-8 rune 边界（`utf8.RuneStart`）。
- 在 `sessionSnapshots`（或等价的定期路径）里，按每个 run 最后一次事件时间淘汰超过 30 分钟没有变化的条目，
  只删 `s.runs` 里的条目，不动其它状态。

**Verify**: `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'StreamPart' -count=1` → ok

### Step 4: VS Code `SessionSocket.open()` 失败不留悬挂

把 `this.opening.push(...)` 移到 `await request('ws.open')` 成功之后（在 `markUp()` 之前），
或在 `catch` 里 `splice` 掉刚推入的那一项并 reject。要求：`open()` 抛错时
`this.opening.length === 0` 且没有未结算的 Promise。

**Verify**: `cd editors/vscode && pnpm typecheck && pnpm exec vitest run src/sessionSocket.test.ts` → 全过

## Test plan

- `pkg/gateway`（MCP OAuth 测试文件）：插两条，一条 `ExpiresUnix` 已过期、一条未过期，再插一条 → 过期的被剪掉，表长度符合上限。
- `pkg/gateway/stream_parts_test.go`：喂超过上限的 delta，断言保留的文本长度 == 上限且是尾部（首字符为原文尾部）。
- `pkg/tool/shell_output_test.go`：同一 stateRoot 先 `db1` 后 `db2` 调 `CompressorFor` → 返回新实例且不 panic（若 `Close` 可观察，断言旧 store 已关）。
- `editors/vscode/src/sessionSocket.test.ts`：mock `request` 抛错 → `open()` reject 且再次 `open()` 不会让 `opening` 增长。

## Done criteria

- [ ] `gofmt -l cmd pkg third_party plugins` 无输出
- [ ] `CGO_ENABLED=1 go vet -tags fts5 ./pkg/gateway ./pkg/tool` exit 0
- [ ] `go test ./pkg/gateway ./pkg/tool -count=1` 对应包 ok，新用例 PASS
- [ ] `cd editors/vscode && pnpm typecheck && pnpm exec vitest run src/sessionSocket.test.ts` 全过
- [ ] `git status` 只有 scope 内文件
- [ ] `plans/README.md` 状态行更新

## STOP conditions

Stop and report if:

- `mcpPKCETake` / `CompressorFor` / `streamPartMaxBytes` / `open()` 的形状与摘录不一致。
- `state.OutputHistory.Close()` 会关闭借来的主 db（那 Step 2 不能这么改，需要另议）。
- 尾部截断让 `pkg/gateway` 的既有 `stream_parts` 用例变红（说明前端依赖「完整文本」语义）。
- `editors/vscode/src` 下没有 `sessionSocket.test.ts` 且测试结构不同。

## Maintenance notes

- 这些上限都是「够用即可」的经验值（PKCE 128 条、文本 256 KiB、run 30 分钟）：写进注释说明依据。
- 评审重点：Step 3 的截断是否保持 UTF-8 边界；Step 4 是否只在失败路径改动（成功路径行为不变）。
- 未覆盖：`pkg/gateway` 里其它只在终止事件删除的 map（Step 3 只处理 `s.runs`）。

## Implementation record

- **Verdict**: APPROVE, zero revision rounds (advisor review, 2026-12-25).
- **Executor**: isolated worktree `.worktrees/579-unbounded-in-memory-state`,
  branch `579-unbounded-in-memory-state` from `26983161`, four commits
  (`4ac38664` PKCE prune, `4add3cc8` compressor store close, `e511dbf6` stream
  text cap + idle-run eviction, `f411ac50` vscode `open()`), rebased twice onto
  moving `dev` (`cd56781d`) with no conflict, 8 files +239/−8; landed on `dev`
  by `git merge --ff-only` (`cd56781d..f411ac50`); worktree and branch removed;
  not pushed.
- **Checks re-run by the reviewer on the rebased worktree**:
  `gofmt -l cmd pkg third_party plugins` no output ·
  `CGO_ENABLED=1 go vet -tags fts5 ./pkg/gateway ./pkg/tool` exit 0 ·
  `FOREBRAIN_HOME=$(mktemp -d) CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway ./pkg/tool -count=1`
  → ok/ok (18.4s / 36.2s).
- **Red-first evidence (executor, mutation-verified by stashing the source
  change)**: the compressor test fails on the old code
  (`the replaced compressor's store is still open`) and `sessionSocket.test.js`
  goes 7 pass / 1 fail before the change, 8/8 after. Steps 1 and 3 are
  resource-bound changes pinned by new tests
  (`pkg/gateway/mcp_oauth_api_test.go` for the expired-entry prune and the
  128-entry cap, `pkg/gateway/stream_parts_test.go` for the tail cap and the
  30-minute idle drop); no existing test asserted an exact capped tool-output
  length, so `appendToolOutput` reusing `streamPartTail` kept every existing
  `stream_parts` case green.
- **Documented deviations, accepted**: Step 2 was applied only after confirming
  `state.Store.Close()` does not close the borrowed main db; Step 3 made
  `appendToolOutput` reuse the new
  `streamPartTail` helper (same cap, same keep-the-tail semantics, cut aligned
  to a rune start); Step 4 ran the package's own `pnpm typecheck` + `pnpm test`
  (editors/vscode has no vitest; `sessionSocket.test.ts` is `node:test`).
- **Follow-up commit `72fda911` on `dev`**: the full-suite gate caught two
  pkg/architecture guards rejecting the new
  `pkg/gateway/mcp_oauth_api_test.go` — file names may carry at most two
  underscores (it has three), and a test file must be named after the
  production file beside it (`mcp_oauth_api.go` cannot have a test file of its
  own name for that same reason). The two PKCE cases moved unchanged into
  `pkg/gateway/login_api_test.go`, next to the login table they mirror, with a
  comment saying why they live there. The executor's focused package runs
  never executed `./pkg/architecture`.
- **Known limits left as planned**: the primary agent's in-flight text still
  comes from `turn.StreamPartial` and is not capped here; idle eviction happens
  only in `sessionSnapshots`, i.e. when a page binds to the session.
