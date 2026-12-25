# Plan 572: `forebrain gateway stop` 真的能停网关（补上 `POST /admin/shutdown`）

- **Generated and delivered by**: qkey/kmodel_latest
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in "STOP conditions" occurs, stop and report. When done, update this
> plan's status row in `plans/README.md` unless your reviewer maintains it.
>
> **Drift check (run first)**: `git diff --stat 26983161 -- pkg/gateway/http_server.go pkg/gateway/http_server_test.go pkg/gateway/server.go pkg/gateway/controlplane_test.go`
> and `git status --porcelain -- <same paths>`; on content mismatch, STOP.

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: MED
- **Depends on**: none
- **Category**: bug
- **Planned at**: commit `26983161`, 2026-12-25

## Why this matters

`forebrain gateway stop`（`cmd/forebrain/gateway.go:41-48` → `gateway.GatewayShutdownRequest`，
`pkg/gateway/http_server.go:664-700`）向 `http://<addr>/admin/shutdown` 发 `POST`，带上控制面令牌。
**服务端从来没有注册过这条路由**：`grep -rn '"/admin' pkg/gateway` 只有客户端那一行和一条 stub 测试。
所以这个在 `README.md:122`、`docs/deploy/linux-host.md:102` 里写着的命令永远拿到 404，只回
「The gateway answered HTTP 404 — the shutdown may not have been accepted.」。用户按文档停不掉网关，
代码里还留着一个半接好的管理面。

修法：在 `RestServer` 上加一个「请求停机」信号，`Run` 的 select 监听它；在 `AttachREST` 注册
`POST /admin/shutdown`。鉴权不用新做 —— 控制面中间件（`pkg/gateway/controlplane.go:375-400`）
对「不在豁免表、不是匿名 GET」的路径一律要求令牌，`/admin/shutdown` 天然落在其中。

## Current state

- 客户端（不动）：`pkg/gateway/http_server.go:664-677`：

```go
func GatewayShutdownRequest(ctx context.Context, w io.Writer) error {
	rt, err := process.Resolve()
	...
	url := "http://" + addr + "/admin/shutdown"
	client := &http.Client{Timeout: gatewayProbeTimeout}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
	if tok := gatewayControlPlaneAuthToken(rt); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
```

- 服务器类型 `pkg/gateway/http_server.go:54-80`：

```go
type RestServer struct {
	router      *Router
	middlewares []func(http.Handler) http.Handler
	*http.Server
}
```

- 服务循环 `pkg/gateway/http_server.go:243-271`（`Run`）：`select` 只等信号和 `serveErr`：

```go
	select {
	case <-c:
	case err := <-serveErr:
		if err != nil {
			return fmt.Errorf("gateway serve: %w", err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return srv.Shutdown(ctx)
```

- 路由装配 `pkg/gateway/server.go:865-871`（`AttachREST`）：

```go
	srv.Get("/health", ok)
	srv.Get("/healthz", ok)
	srv.Get("/readyz", ok)

	s.AttachExtraRoutes(srv)
```

- 控制面鉴权中间件 `pkg/gateway/controlplane.go:375-400`：豁免表只看项目渠道路径、`POST /api/auth/session`、
  `OPTIONS`、匿名 GET 白名单，其余一律 `authorizeControlPlane`（没有令牌 → 401）。

## Commands you will need

| Purpose | Command | Expected on success |
|---------|---------|---------------------|
| gofmt | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/gateway ./cmd/...` | exit 0 |
| 聚焦测试 | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'Shutdown\|ControlPlane' -count=1` | ok |
| 构建 | `CGO_ENABLED=1 go build -tags fts5 ./...` | exit 0 |

## Scope

**In scope**:
- `pkg/gateway/http_server.go`（`RestServer` 字段 + `NewRestServer` 初始化 + `RequestShutdown` + `Run` 的 select）
- `pkg/gateway/server.go`（`AttachREST` 注册路由；只加这一个路由）
- `pkg/gateway/http_server_test.go`、`pkg/gateway/controlplane_test.go`（测试）

**Out of scope**:
- `GatewayShutdownRequest` 客户端与 `cmd/forebrain/gateway.go` 的命令（不改）。
- README / docs 文案（它们已经写着这条命令，落地后即正确）。
- 另外的 admin 端点（status/restart 之类）：只加 shutdown 一条。
- 多副本场景的「只停本进程」语义：本计划只让本进程体面退出，不广播给其它副本（写进 Maintenance）。

## Git workflow

- Worktree: `.worktrees/572-gateway-stop-endpoint`，从 `dev` HEAD 建。
- 每步一个提交；不要 push。

## Steps

### Step 1: `RestServer` 应答停机请求

- `RestServer` 增加字段：`shutdownOnce sync.Once` 与 `shutdown chan struct{}`（`NewRestServer` 里
  `shutdown: make(chan struct{})`）。
- 新增方法：

```go
// RequestShutdown asks Run to stop serving and shut the server down. It is the
// hook POST /admin/shutdown calls; repeated calls are harmless.
func (srv *RestServer) RequestShutdown() {
	if srv == nil {
		return
	}
	srv.shutdownOnce.Do(func() { close(srv.shutdown) })
}
```

- `Run` 的 `select` 增加一臂 `case <-srv.shutdown:`（与信号臂同义，落到底部的
  `srv.Shutdown(ctx)`）。

**Verify**: `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go build -tags fts5 ./pkg/gateway` → exit 0

### Step 2: 注册 `POST /admin/shutdown`

在 `pkg/gateway/server.go` 的 `AttachREST` 里、`s.AttachExtraRoutes(srv)` 之前加一个只在停机时用到的处理函数（写成一个未导出的方法或紧邻的闭包均可）：

```go
	srv.Post("/admin/shutdown", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"ok":true}`))
		srv.RequestShutdown()
	})
```

先回答再触发停机（不能在自己的 handler 里等 `Shutdown` 返回，那会等到 15 秒超时）。
不要把这个路径加进 `GatewayControlPlaneAuthExemptPath` 的豁免表或匿名 GET 白名单 ——
鉴权靠它「不是豁免路径」这一事实。

**Verify**: `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'TestAttachREST' -count=1` → 若该测试不存在，改为 `-run 'TestServer'` 并记录结果

### Step 3: 两条测试

- `pkg/gateway/http_server_test.go`：新增
  `TestAdminShutdownEndpointEndsRun`：`srv := NewRestServer("127.0.0.1:0")`，注册与 Step 2 相同的那个处理函数
  （把注册逻辑提成一个包内函数 `attachAdminShutdownRoute(srv *RestServer)`，`AttachREST` 与测试都调它，
  避免测试复制一段 handler 代码），`go func(){ srv.Run(func(a net.Addr){ close(ready); addr = a.String() }) }()`，
  等到 `ready` 后 `POST http://<addr>/admin/shutdown` → 断言 202 且 `Run` 在 5 秒内返回 `nil`。
- `pkg/gateway/controlplane_test.go`：照该文件里已有的「豁免/非豁免路径」用例（先
  `grep -n "GatewayControlPlaneAuthExemptPath\|func TestControlPlane" pkg/gateway/controlplane_test.go`），
  加一条：走 `ServeHTTPChain` 的链，`POST /admin/shutdown` 不带令牌 → 401；带 `Authorization: Bearer <token>` → 不是 401。

**Verify**: `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'Shutdown\|ControlPlane' -count=1` → ok，两个新用例 PASS

### Step 4: 全句检查

**Verify**: `grep -rn '"/admin' pkg/gateway` → 恰 2 处：`http_server.go:673`（客户端 URL）与 `server.go` 的路由注册（+ 测试里的断言不算）

## Test plan

见 Step 3。回归点：`/health` `/healthz` `/readyz` 仍在；`GatewayShutdownRequest` 的既有测试
（`http_server_test.go:335-355`）不改也应该仍绿。

## Done criteria

- [ ] `gofmt -l cmd pkg third_party plugins` 无输出
- [ ] `CGO_ENABLED=1 go vet -tags fts5 ./pkg/gateway ./cmd/...` exit 0
- [ ] `go test ./pkg/gateway -count=1` 全 ok（整包约 3-5 分钟，可接受），两个新用例 PASS
- [ ] `grep -n "admin/shutdown" pkg/gateway/controlplane.go` 无输出（没有被加进豁免表）
- [ ] `git status` 只有 scope 内文件
- [ ] `plans/README.md` 状态行更新

## STOP conditions

Stop and report if:

- `RestServer` / `Run` / `AttachREST` 的形状与摘录不一致。
- `pkg/gateway` 里已有一条叫 shutdown 或 `/admin` 的路由注册（说明已有人实现，别重复）。
- 注册路由后 `pkg/architecture` 或 `pkg/gateway` 的既有测试因「多了一个未鉴权路径」而变红。
- 发现 `ServeHTTPChain` 对非 `/api` 路径根本不套控制面中间件（那样这条路由就是裸奔的）——
  这是安全前提，立刻 STOP 并报告，不要自己另写一套鉴权。

## Maintenance notes

- 停机是**本进程**体面退出；多副本共享一个 home 时只有被连上的那个副本会停，其余副本照常。
  若将来要「全停」，那是另一个机制（广播或管理端点），不在本次范围。
- 评审重点：handler 是否先回 202 再触发停机；`/admin/shutdown` 是否没有进入豁免表。
- 真机验证：起一个网关后跑 `forebrain gateway stop`，确认输出 `Shutdown requested — the gateway at ... is stopping.` 且进程退出（`pkg/gateway/http_server_test.go` 的单元测试已覆盖同一路径）。

## Implementation record

- **Verdict**: APPROVE, zero revision rounds (advisor review, 2026-12-25).
- **Executor**: `deepseek/deepseek-flash@max`, isolated worktree
  `.worktrees/572-gateway-stop-endpoint`, branch `572-gateway-stop-endpoint` from
  `26983161`, three commits (rebased onto `dev` `085ce595` → `2d959ab4`,
  `edcc817f`, `277e69ab`); 4 files, +122/−3. Landed on `dev` by
  `git merge --ff-only` (`085ce595..277e69ab`); worktree and branch removed;
  not pushed.
- **Checks re-run by the reviewer in the worktree**: `gofmt -l cmd pkg third_party plugins`
  no output · `CGO_ENABLED=1 go vet -tags fts5 ./pkg/gateway ./cmd/...` exit 0 ·
  `go test -tags fts5 ./pkg/gateway -run 'Shutdown|ControlPlane' -count=1 -v` ok
  (`TestAdminShutdownEndpointEndsRun`, `TestAdminShutdownRequiresControlPlaneAuth`
  and the existing gateway-shutdown cases all PASS) ·
  `grep -n "admin/shutdown" pkg/gateway/controlplane.go` no output ·
  `grep -rn '"/admin' pkg/gateway | grep -v _test` = exactly the route in
  `server.go` and the client URL in `http_server.go`.
- **Auth wiring confirmed independently**: `pkg/gateway/serve_run.go:361` wraps the
  RestServer handler in `ServeHTTPChain`, so the route really passes through the
  control-plane middleware (STOP 4 does not apply).
- **Real run (executor, reported)**: a throwaway home with
  `gateway.auth.token` on `127.0.0.1:16060` — `forebrain gateway stop` printed
  `Shutdown requested — the gateway at http://127.0.0.1:16060 is stopping.`,
  access log showed `POST /admin/shutdown status=202`, gateway exited 0.
- **Plan erratum found while executing**: the plan's `-run 'Shutdown\|ControlPlane'`
  keeps `\|` literal in a shell and matches nothing; run
  `-run 'Shutdown|ControlPlane'`.
- **Observation, out of scope (not changed)**: `forebrain gateway start` mints a
  temporary token when `gateway.auth.token` is unset without writing it back to
  the config, so `gateway stop` (which reads the token from config) gets 401 in
  that setup — pre-existing auth/config design, not part of this plan.
