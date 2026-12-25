# Plan 573: 控制面响应加安全头（CSP/防点击劫持/nosniff），鉴权失败日志不再写出令牌原文

- **Generated and delivered by**: qkey/kimi-k3.1-pro@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in "STOP conditions" occurs, stop and report. When done, update this
> plan's status row in `plans/README.md` unless your reviewer maintains it.
>
> **Drift check (run first)**: `git diff --stat 26983161 -- pkg/gateway/http_server.go pkg/gateway/controlplane.go pkg/gateway/controlplane_test.go pkg/telemetry/redact.go pkg/telemetry/redact_test.go`
> and `git status --porcelain -- <same paths>`; on content mismatch, STOP.

## Status

- **Priority**: P2
- **Effort**: M
- **Risk**: MED
- **Depends on**: none
- **Category**: security
- **Planned at**: commit `26983161`, 2026-12-25

## Why this matters

两件事合在一个计划里，都落在网关的「对外表面」上，文件不相交、互不依赖：

1. **没有任何响应加固头**。`serveSPA`（`pkg/gateway/http_server.go:494-517`）只写
   `Content-Type`；全仓 `Content-Security-Policy` / `X-Frame-Options` 的非测试命中只有产物与附件
   那三条（`pkg/gateway/session_files.go:409,432,441`、`pkg/gateway/files_write.go:512`）。
   控制面与 SPA 同一个源，页面里握着 30 天有效的会话 cookie
   （`pkg/gateway/controlplane.go:562-585`），任一 XSS（markdown 渲染、编辑器）就等于拿到整台控制面
   （会话、审批、配置写入）；没有 `frame-ancestors`/`X-Frame-Options` 时，审批按钮可被同站页面套框点击。
2. **鉴权失败日志会写出令牌原文**。`pkg/gateway/controlplane.go:259`：
   `slog.Error("gateway control plane auth failed", "path", r.URL.Path, "auth", telemetry.RedactLogLine(r.Header.Get("Authorization")))`，
   而 `telemetry.RedactLogLine`（`pkg/telemetry/redact.go:7-11`）只匹配 `Bearer <x>` 一种形状。
   客户端把令牌放在 `Authorization` 里但不带 `Bearer ` 前缀时（手写脚本很常见），令牌整串进
   `<home>/logs`，还能从 `GET /api/logs` 读回来。

## Current state

- `pkg/gateway/http_server.go:494-517`（`serveSPA` 的两条出口，都没有加固头）：

```go
func serveSPA(w http.ResponseWriter, r *http.Request, fsys fs.FS) {
	name := cleanFSPath(r.URL.Path)
	if name != "" {
		if f, err := fsys.Open(name); err == nil {
			st, statErr := f.Stat()
			_ = f.Close()
			if statErr == nil && !st.IsDir() {
				http.ServeFileFS(w, r, fsys, name)
				return
			}
		}
	}
	...
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(index)
}
```

- 中间件合成点 `pkg/gateway/controlplane.go:366-370` 起（`ControlPlaneHTTPMiddleware`），
  外层入口是 `ServeHTTPChain(env, gw, inner)`（`grep -n "func ServeHTTPChain" pkg/gateway/*.go`）。

- `pkg/gateway/controlplane.go:259`（日志泄漏点）与 `pkg/telemetry/redact.go` 全文：

```go
var bearerLike = regexp.MustCompile(`(?i)\bBearer\s+\S+`)

func RedactLogLine(s string) string {
	s = bearerLike.ReplaceAllString(s, "Bearer [REDACTED]")
	return s
}
```

- 令牌读取（两种 header）：`pkg/gateway/controlplane.go:34-46` `ControlPlaneTokenFromRequest`
  先看 `Authorization: Bearer ...`，再退回 `X-API-Key`。

## Commands you will need

| Purpose | Command | Expected on success |
|---------|---------|---------------------|
| gofmt | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/gateway ./pkg/telemetry` | exit 0 |
| 聚焦测试 | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'ControlPlane\|SPA\|Static\|Header' -count=1` | ok |
| telemetry 测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/telemetry -count=1` | ok |

## Scope

**In scope**:
- `pkg/gateway/controlplane.go`（新中间件 + 第 259 行的日志）
- `pkg/gateway/controlplane_test.go`
- `pkg/telemetry/redact.go`、`pkg/telemetry/redact_test.go`
- `pkg/gateway/http_server.go`（只在需要时，若 `serveSPA` 出口漏头导致测试不过）

**Out of scope**:
- 产物/附件那三条已有的 CSP（`session_files.go`、`files_write.go`）—— 它们已经正确，不改。
- CORS 配置、cookie 的 `SameSite`/`HttpOnly` 属性（现状已符合预期，不在此计划）。
- 前端代码（不加 meta CSP、不改构建）。
- `ControlPlaneTokenFromRequest` 的凭据来源（`Authorization`/`X-API-Key` 两种都保留）。

## Git workflow

- Worktree: `.worktrees/573-gateway-web-hardening`，从 `dev` HEAD 建。
- 两个逻辑单元各一个提交；不要 push。

## Steps

### Step 1: 一个响应加固中间件，挂在控制面链的最外层

在 `pkg/gateway/controlplane.go` 新增（名字可自定，但要点如下）：

```go
// hardenControlPlaneResponses stamps the headers every control-plane response
// carries. The SPA shares this origin with the API and holds a session cookie,
// so a page that is framed by, or injected into from, another origin must not
// be able to act with it.
func hardenControlPlaneResponses(inner http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy",
			"default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; "+
				"img-src 'self' data: blob:; font-src 'self' data:; "+
				"connect-src 'self' ws: wss:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		inner.ServeHTTP(w, r)
	})
}
```

把它套到 `ServeHTTPChain` 返回的链的最外层（即最靠近浏览器的那一层），使 `/`、静态资源、`/api`、
`/admin/**` 都带上同一组头。不要改 `serveSPA` 去重复设置这些头。

**Verify**: `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'ControlPlane' -count=1` → ok

### Step 2: 用真实浏览器确认这组头没有把 SPA 打坏

构建前端产物并在隔离 home 上起一个网关（照 `docs`/仓库脚本的既有方式；`make ui` 会把
`frontend` 构建进 `pkg/gateway/dist`），用无头浏览器打开首页和一次真实会话页，读控制台：
不得出现 `Content-Security-Policy` 违规，页面可正常收发消息（`ws://` 连接成功）。

若控制台出现违规且无法在不动前端的前提下修好，**在同一提交里**改成
`Content-Security-Policy-Report-Only`（同名头的 Report-Only 变体）并在报告里逐条写出违规 URL，其余三个头保留强制。
这是本计划唯一允许的降级，不要删掉 `frame-ancestors`/`X-Frame-Options`。

**Verify**: 把浏览器控制台的违规条数（0 条，或 Report-Only 下的 N 条）写进报告。

### Step 3: 日志不再写 Authorization 原文

- `pkg/gateway/controlplane.go:259` 把 `"auth", telemetry.RedactLogLine(r.Header.Get("Authorization"))`
  改成只写形状，不写值：

```go
slog.Error("gateway control plane auth failed", "path", r.URL.Path, "auth_scheme", gatewayAuthScheme(r))
```

  新增未导出函数 `gatewayAuthScheme(r *http.Request) string`：`Authorization` 以 `Bearer `（不区分大小写）
  开头 → `"bearer"`；`Authorization` 非空 → `"other"`；`X-API-Key` 非空 → `"api-key"`；都没有 → `"none"`。
- 先 `grep -rn 'RedactLogLine' pkg cmd` 与 `grep -rn 'Header.Get("Authorization")' pkg cmd` 看还有没有
  别的「把凭据值写进日志」的调用点；有就一起改成只写形状（写进报告）。

**Verify**: `grep -rn 'RedactLogLine(r.Header.Get("Authorization"))' pkg` → 无输出

### Step 4: 两条回归测试

- `pkg/gateway/controlplane_test.go`：起一个带错误令牌（`Authorization: <token-without-bearer>`）的请求，
  用 `slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))`（`t.Cleanup` 恢复）捕获日志，
  断言 `buf` 里不含令牌字符串、且含 `auth_scheme=other`。
- 同文件（或 `serve_run_test.go` 里已有 SPA 测试的话）：走 `ServeHTTPChain`，断言响应头含
  `X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY`，`Content-Security-Policy` 以 `default-src 'self'` 开头，
  且含 `frame-ancestors 'none'`。

**Verify**: `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'ControlPlane\|Header' -count=1` → ok

## Test plan

见 Step 4；另外 `pkg/telemetry` 全包重跑确认 `RedactLogLine` 未受影响（若要改它的正则，先在
`redact_test.go` 加用例）。

## Done criteria

- [ ] `gofmt -l cmd pkg third_party plugins` 无输出
- [ ] `CGO_ENABLED=1 go vet -tags fts5 ./pkg/gateway ./pkg/telemetry` exit 0
- [ ] `go test ./pkg/gateway -count=1`（整包）与 `go test ./pkg/telemetry -count=1` 全 ok，新用例 PASS
- [ ] `grep -rn 'RedactLogLine(r.Header.Get("Authorization"))' pkg` 无输出
- [ ] Step 2 的浏览器验证结论写进报告（违规 0 条，或 Report-Only + 违规清单）
- [ ] `git status` 只有 scope 内文件
- [ ] `plans/README.md` 状态行更新

## STOP conditions

Stop and report if:

- `ServeHTTPChain` 不存在，或控制面链不是统一入口（那说明头会覆盖不到静态资源 —— 需要另议，不要自己改多处）。
- 浏览器验证时出现违规、且降级到 Report-Only 后仍有功能性失败（页面根本打不开）—— 立刻报告，不要删头了事。
- 发现日志里还有别处输出令牌值，且修它需要动 `pkg/llm` 或 `pkg/config` 等 scope 外文件。
- `X-Frame-Options` 与已经存在的响应头冲突（例如某处已经设成 `SAMEORIGIN`）。

## Maintenance notes

- 将来前端引入 `eval` 或内联脚本时，`script-src 'self'` 会拦住它：改前端或显式放宽，别悄悄删掉整条 CSP。
- `connect-src` 里的 `ws: wss:` 是为网关自己的 WebSocket 留的；若以后引入第三方域名（CDN、字体），
  要在这一步同步扩这一行并说明理由。
- 评审重点：加固头是否套在最外层（`serveSPA`、`/api`、`/admin` 全部受益）；日志里是否只剩 scheme 和 path。
