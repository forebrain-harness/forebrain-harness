# Plan 573: 控制面响应加固安全头（严格 CSP/防套框/nosniff），鉴权失败日志只记 `auth_scheme`

- **Generated and delivered by**: qoqo/Kimi-K3.2-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in "STOP conditions" occurs, stop and report — do not
> improvise. This is a refreshed, self-contained plan; do not consult or merge
> older versions of plan 573.
>
> **How to apply code edits**: Every code change is a machine-readable
> `<!-- BEGIN EDIT ... group=... -->` block with `Find:` and `Replace with:`
> fenced `go` blocks. Apply them with your normal file-edit tool (`edit_file`)
> in group order (`s1` first, then `s2`), in the order listed. Before each
> replacement, verify the `Find:` text (with its tabs and trailing newline as
> shown) occurs **exactly once** (`strings.Count(content, find) == 1`) in the
> named file. You do NOT need Python. `Replace with:` blocks are already
> `gofmt`-formatted and top-level functions start at column 0 — do not add
> extra leading spaces when copying.
>
> **Order of red and green**: `group=s1` edits **only**
> `pkg/gateway/controlplane_test.go` and references **only** symbols that already
> exist on base. Apply `s1`, then run `# plan573: s1-red` and confirm behavioral
> RED (`rc=1`, exact `^--- FAIL:` counts, zero compile/panic markers) **before**
> applying `s2`. Then apply `s2` and run the green gates in Step 2.
>
> **Ownership and house rules**:
> - `plans/README.md` and this plan file (`plans/573-gateway-web-hardening.md`)
>   are **advisor-owned**: never edit, stage, or commit them. Your final `git
>   status --porcelain` must be empty and committed diff vs `BASE` must be the
>   exact 2 in-scope Go files.
> - Shell blocks are POSIX `/bin/sh`: do not add `set -o pipefail`, process
>   substitution `<(...)`, or `set -e` around unguarded expected-red `go test`.
>   Every block is self-contained; variables and cwd do not persist across
>   separate shell calls.
> - Never run `make ui`, never run `pnpm install`, never set
>   `FOREBRAIN_E2E_REAL_LLM=1`, never push or open a PR, never run `go clean -cache`.
>   Frontend builds and `web_e2e.sh` always use scratch output dirs so the
>   worktree's `pkg/gateway/dist` is never overwritten.

**Drift check (run first, on a clean executor worktree before any edit and before Bootstrap)**:

Compares ONLY the 2 in-scope files against `002ae1f2` (`002ae1f22d7a488e944b4d78c701adefac55974b`, ancestor of refresh base `80d33f903105b9fcae969b0894229a4426fba302`), plus symbol/name anchors:

```bash
# plan573: top-drift
set -eu
FILES="pkg/gateway/controlplane.go pkg/gateway/controlplane_test.go"
test -z "$(git diff 002ae1f22d7a488e944b4d78c701adefac55974b -- $FILES)"
test -z "$(git status --porcelain -- $FILES)"
test -z "$(git diff 002ae1f22d7a488e944b4d78c701adefac55974b 80d33f903105b9fcae969b0894229a4426fba302 -- $FILES)"
test "$(grep -c 'func ServeHTTPChain(' pkg/gateway/controlplane.go || true)" = "1"
test "$(grep -c 'func ControlPlaneHTTPMiddleware(' pkg/gateway/controlplane.go || true)" = "1"
test "$(grep -Fc 'RedactLogLine(r.Header.Get("Authorization"))' pkg/gateway/controlplane.go || true)" = "1"
test "$(grep -c 'func attachmentWantsInline(' pkg/gateway/files_write.go || true)" = "1"
test "$(grep -c 'func captureDefaultSlogAt(' pkg/gateway/http_server_test.go || true)" = "1"
test "$(grep -c 'func tokenAuthEnv(' pkg/gateway/controlplane_test.go || true)" = "1"
test "$(grep -c 'func NewRestServer(' pkg/gateway/http_server.go || true)" = "1"
absent=$(grep -rnE 'gatewayAuthScheme|hardenControlPlaneResponses|isControlPlaneInlinePreview|controlPlaneCSP|TestControlPlaneSecurityHeadersOnServeHTTPChain|TestControlPlaneAuthFailureLogsOnlyScheme|TestHardenControlPlaneResponsesInnerCSPOverride' --include='*.go' pkg 2>/dev/null || true)
test -z "$absent"
echo "START_BASE=$(git rev-parse HEAD)"
echo "TOP_DRIFT_OK"
```

Expected: exit 0, prints `START_BASE=<40-hex start HEAD>` and `TOP_DRIFT_OK`. **Record `START_BASE` (the literal 40-hex SHA printed on the `START_BASE=` line)**: you will paste it into `BASE=` at the top of `# plan573: done-scope` in place of the default `80d33f903105b9fcae969b0894229a4426fba302` if different. Any non-empty diff/status on the 2 files or failed anchor count is STOP #1.

## Status

- **Priority**: P2
- **Effort**: M
- **Risk**: MED
- **Depends on**: none (567、568 已合入 `80d33f90` 且经 `git show --stat` 核实与本计划 2 文件不相交；568 未改 `attachmentWantsInline`；570 `dda7c965` 只改 `pkg/channel`/`pkg/config/channels.go`，亦不相交；本计划只按符号名调用 `attachmentWantsInline`)
- **Category**: security
- **Planned at**: commit `80d33f90` (`80d33f903105b9fcae969b0894229a4426fba302`), 2026-12-30 (2 文件 drift 锚定 `002ae1f2` 起至今零差异)

## Why this matters

两个网关对浏览器的安全问题合在一个计划修，改动只落在 `controlplane.go` 与 `controlplane_test.go`：

1. **控制面网络链与 SPA 没有统一安全响应头**。`ServeHTTPChain`（`pkg/gateway/controlplane.go:437-498`）最外层只包了 access log；`serveSPA`（`pkg/gateway/http_server.go:514-555`）只写 `Cache-Control`/`Vary`/`Content-Type`（本计划不改它）。`X-Frame-Options` 与 `Referrer-Policy` 在非测试生产代码中为 0 命中，`Content-Security-Policy` 只在 `pkg/gateway/session_files.go:409,432`（产物 HTML/SVG 的 `sandbox` CSP）出现。SPA 与控制面同源，持有 30 天会话 cookie（`controlplane.go` `webSessionCookie` `MaxAge: 2592000`、`HttpOnly`、`SameSite=Strict`）。统一加严 `nosniff`、`Referrer-Policy: no-referrer`、默认 `X-Frame-Options: DENY` + CSP `frame-ancestors 'none'`，并允许 Shiki oniguruma WASM（`script-src 'self' 'wasm-unsafe-eval'`）。
   - **严格 `img-src 'self' data: blob:`（不含 `https:`）是 owner 明文裁决的安全策略**：阻止助手 Markdown 外链图片把会话内容编码进 URL 外泄或被追踪。外链图片被拦截是**有意行为**，永远不构成改成 `Content-Security-Policy-Report-Only` 的理由；浏览器探针页面本身不加载任何外部图片。
   - **精确的 4 种内联预览 GET 路由形状例外给 `X-Frame-Options: SAMEORIGIN` + `Content-Security-Policy: frame-ancestors 'self'`**：SPA 用同源 `<iframe>` 预览附件 PDF（`frontend/src/components/chat/AttachmentPreviewDialog.vue:9`）与产物 PDF/HTML/office_pdf（`frontend/src/components/chat/ArtifactPreview.vue:41,51,99`）。一刀切 `DENY` 会打死这些 iframe；只允许这 4 种精确 GET 形状同源嵌入，仍拒绝一切外源套框。
   - **必须包在 `ServeHTTPChain` 最外层返回链、且不包装 `ResponseWriter`**：`/ws/chat`（`controlplane.go:468-475`）、内部端点（`:479-495`）与陌生人限流 429（`:464-467`）都在 `withChannels` 之前直写返回；包在最外层才能全部覆盖。不包装 `w` 才能保住内层 `statusRecorder` 的 `Hijacker`/`Flusher`。用 `h.Set` 而非 `h.Add`：HTML/SVG 产物 handler 在内层 `Set` 自己的 `sandbox` CSP（`session_files.go:409,432`）时才能干净覆盖外层 CSP，而不是两条 CSP 取交集导致沙箱内联脚本被外层 `script-src 'self'` 拦死。
2. **鉴权失败日志把非 Bearer 令牌原文写进日志并可被 `/api/logs` 读回**。`writeControlPlaneAuthError` 默认分支（`controlplane.go:258`）写：
   `slog.Error("gateway control plane auth failed", "path", r.URL.Path, "auth", telemetry.RedactLogLine(r.Header.Get("Authorization")))`。
   `telemetry.RedactLogLine`（`pkg/telemetry/redact.go:7-10`）正则只有 `(?i)\bBearer\s+\S+`：客户端发 `Authorization: <raw-token>` 或 `Basic ...` 等非 Bearer 值时原文保留，进入事件日志（`eventlog.go:333` 再调一次 `RedactLogLine` 同样无效），并经 `GET /api/logs` 暴露。修根因在日志调用点：只写固定枚举 `auth_scheme`（`bearer`/`other`/`api-key`/`none`），从不把请求头值传给日志。`TestRedactLogLine_NonBearerAuthHeaders`（`pkg/telemetry/analytics_metadata_test.go`）明确锁定 `RedactLogLine` **不**脱敏非 Bearer 头，所以**不改 `redact.go`**，也**绝不创建不存在的 `redact_test.go`**。

## Current state

以下事实与摘录均逐字核对自基线 `b46f4aaf` 与当前 `dev` `80d33f90`（两者在 `controlplane.go`/`controlplane_test.go` 上零差异，且与 `002ae1f2` 在这 2 个文件上也零差异）：

- **唯一 TCP 网络链装配点**：`pkg/gateway/serve_run.go:358-365` 调 `ServeHTTPChain(h, gw, gddHandler)`，把返回的 `chain` 赋给 `httpSrv.Handler` 后 `Run`。（`pkg/appserver/appserver.go` 的 `NewRestServer` 用于 stdio JSON-RPC，不监听浏览器 HTTP，属正常结构。）
- `pkg/gateway/controlplane.go:33-46`（`gatewayAuthScheme` 镜像的取值规则）：

```go
func ControlPlaneTokenFromRequest(r *http.Request) string {
	if r == nil {
		return ""
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	token := ""
	if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		token = strings.TrimSpace(auth[7:])
	}
	if token == "" {
		token = strings.TrimSpace(r.Header.Get("X-API-Key"))
	}
	return token
}
```

- `pkg/gateway/controlplane.go:79-94`（`authorizeControlPlane`）：`errGatewayTokenMissing` 只在**服务端配置的** `cfg.Gateway.Auth.Token` 为空时返回（`:81-83`）。当 `tokenAuthEnv("gw-secret")` 配置了非空 token 时，错误 token、错误 API key、无凭证请求都落到 `:93` `return "", errGatewayUnauthorized` → `writeControlPlaneAuthError` 的 `default` 分支。
- `pkg/gateway/controlplane.go:247-261`（`writeControlPlaneAuthError` 当前全文，`:258` 为泄漏行）：

```go
func writeControlPlaneAuthError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, errGatewayTokenMissing):
		slog.Error("gateway control plane token missing", "path", r.URL.Path)
		writeControlPlaneUnauthorized(w, `{"error":"gateway token missing"}`)
	case errors.Is(err, errGatewayCrossOrigin):
		slog.Warn("gateway control plane refused a cross-origin request", "path", r.URL.Path, "origin", r.Header.Get("Origin"))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"cross-origin request refused"}`))
	default:
		slog.Error("gateway control plane auth failed", "path", r.URL.Path, "auth", telemetry.RedactLogLine(r.Header.Get("Authorization")))
		writeControlPlaneUnauthorized(w, `{"error":"unauthorized"}`)
	}
}
```

- `pkg/gateway/controlplane.go:437-498`（`ServeHTTPChain` 当前关键结构；`controlplane.go` 已 import `"log/slog"`、`"net/http"`、`"strings"` 与 `"pkg/telemetry"`，本计划生产代码**零新增 import**，删掉 `:258` 的 `telemetry.RedactLogLine` 后 `"telemetry"` 仍被 `:444` `telemetry.NewClientIPResolver` 与 `:457` `telemetry.AccessLogMiddlewareWithClientIP` 使用，**必须保留**）：

```go
func ServeHTTPChain(env *process.Environment, gw *Server, inner http.Handler) (http.Handler, error) {
	// ... trustedProxies / resolver / gw.clientIP / rl := newIPRateLimiter(40, 120) ...
	withChannels := ControlPlaneHTTPMiddleware(env, gw, gw.channelHandler(inner))
	// The access log wraps the whole chain, limiter and websocket included, so
	// every request an operator could wonder about is reported.
	return telemetry.AccessLogMiddlewareWithClientIP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !requestAuthorized(env, r) && !rl.allow(resolver.ClientIP(r)) {
			http.Error(w, "too many requests", http.StatusTooManyRequests)
			return
		}
		if r.URL.Path == "/ws/chat" {
			if gw != nil {
				gw.HandleChatWS(w, r)
			} else {
				http.NotFound(w, r)
			}
			return
		}
		// ... internalWSPath / internalRunOpPath branch returns directly ...
		withChannels.ServeHTTP(w, r)
	}), resolver.ClientIP), nil
}
```

- `pkg/gateway/http_server.go`（**Out of scope，不改**）：
  - `NewRestServer(addr)`（`:71-87`）创建空 `Router` 并设 `http.Server{Handler: router}`；`attachStaticUI(srv)`（`:486-496`）在 `s.resolveStaticFS()` 非 nil 时只注册 `GET /` 与 `GET /*filepath` 到 `serveSPA`。`serveSPA`（`:514-555`）对 `/api`、`/ws` 前缀不匹配文件时 `http.NotFound`（404），其余未命中文件回退 `index.html`。
  - `Router.ServeHTTP`（`:437-476`）在路径匹配其它 method 时（`:462-468`）返回 **405 `http.StatusMethodNotAllowed`**——因此测试里 `POST /api/files/f1/download?disposition=inline` 带合法 Bearer token 到达 inner router 时状态码是 **405**（未授权请求早在 `ControlPlaneHTTPMiddleware` 以 401 拦下）。
  - `http.NotFound` / `http.Error` 只 `Set` `Content-Type` 与 `X-Content-Type-Options: nosniff`，不会清除外层已 `Set` 的 `Content-Security-Policy`、`X-Frame-Options`、`Referrer-Policy`。
- 测试直接复用的既有 helper（签名已核对；测试只放 `pkg/gateway/controlplane_test.go`）：
  - `tokenAuthEnv(token string) *process.Environment`（`controlplane_test.go:92`）——构造 `Gateway.Auth.Token = token` 的 config。
  - `captureDefaultSlogAt(t *testing.T, level slog.Level) *bytes.Buffer`（`http_server_test.go:246`）——内部 `bytes.Buffer` **非并发安全**，用 `slog.SetDefault` 并在 `t.Cleanup` 恢复原 default。调用它的测试及子测试**严禁 `t.Parallel()`**（Go 保证非 parallel 顶层测试串行运行，且先于暂停的 parallel 测试执行，互不重叠）。
  - `attachmentWantsInline(r *http.Request) bool`（`files_write.go:526-528`）——`strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("disposition")), "inline")`（同包函数，直接按名调用）。
- 4 种内联预览形状对照真实路由与前端 URL（`frontend/src/lib/artifacts.ts:233-234`、`api.ts` `attachmentUrl`、组件测试逐字验证）：

| # | 精确 URL 形状（仅 GET） | 真实路由与 handler | inline 判据与内层 CSP |
|---|------------------------|--------------------|----------------------|
| 1 | `/api/files/<id>/download?disposition=inline` | `api_routes.go:365` `handleFileDownload`（`api_extra_workspace.go:846`）→ `serveAttachmentFile` | 需 `attachmentWantsInline(r)`；PDF 给 `inline`；handler 不 Set CSP、Set `nosniff` |
| 2 | `/api/chat/sessions/<sid>/messages/<row>/attachments/<n>?disposition=inline` | `api_routes.go:169` `handleChatMessageAttachment` → `serveAttachmentFile(..., attachmentWantsInline(r))` | 需 `attachmentWantsInline(r)`；handler 不 Set CSP、Set `nosniff` |
| 3 | `/api/chat/sessions/<sid>/artifacts/<aid>/content?disposition=inline` | `api_routes.go:234` `handleSessionArtifactContent`（`session_files.go:373`） | 需 `attachmentWantsInline(r)`；HTML/SVG 内层 `h.Set` 自己的 `sandbox` CSP（`session_files.go:409,432`）覆盖外层 `frame-ancestors 'self'`，外层 `SAMEORIGIN` 保留 |
| 4 | `/api/chat/sessions/<sid>/artifacts/<aid>/preview.pdf` | `api_routes.go:235` `handleSessionArtifactPreviewPDF` → `serveArtifactPDF`（`session_files.go:644-648`） | `serveArtifactPDF` 恒 `Content-Disposition: inline`，SPA `previewUrl` **不带 query**，所以 `preview.pdf` 不要求 `disposition=inline` |

  匹配实现按 `strings.Split(r.URL.Path, "/")` 的**精确段数与非空参数段**判断，因此 `/api/files/a/b/download?disposition=inline`（多一段）、`/api/chat/sessions/s1/messages/12/attachments/0/extra?disposition=inline`（多一段）、非 `/api` 路径、`disposition=attachment`、POST 全部得 `DENY` + `frame-ancestors 'none'`。
- 网关 `101` WebSocket 握手由 gorilla 手写响应头、不回显预置 `w.Header()`（CSP 对 WS 101 本不适用）；测试只对 `/ws/chat` 非 `101` 的未授权 401 响应断言加固头，浏览器验证只验证 WS 正常建立与收发。

## Commands you will need

所有 `go` 命令块均自带 `PKG_CONFIG_PATH`、`CGO_ENABLED=1`、`-tags fts5`、scratch `FOREBRAIN_HOME`（`mktemp -d`）与 worktree 外私有 `GOTMPDIR`。`mktemp` 后立即用 `cd "$DIR" && pwd -P"` 规范化真实路径：macOS 的 `TMPDIR` 以 `/var`（指向 `/private/var` 的 symlink）开头，而 `pkg/telemetry` 的 `TestResolveRootAndCallerFallbacks` 等测试会把 `resolveRoot` 的 `EvalSymlinks` 结果与 `t.TempDir()` 原串比较，`GOTMPDIR`/`TMPDIR` 带未解析 symlink 前缀会让它在本计划无关的基线上也误失败。含 `|` 的 `-run` 正则只出现在下方各步骤围栏 `bash` 块中，不写入表格。

| Purpose | Command / 位置 | Expected on success |
|---------|----------------|---------------------|
| Top drift & anchors | 见上方 `# plan573: top-drift` 代码块 | 输出 `TOP_DRIFT_OK` |
| Worktree Bootstrap | 见 `## Git workflow` `# plan573: bootstrap` 代码块 | 输出 `BOOTSTRAP_OK`，`git status --porcelain` 空 |
| Step 0 官方 E2E 基线捕获 | Step 0 `# plan573: e2e-base-launch` / `# plan573: e2e-base-poll` 代码块 | 输出 `E2E_BASE_CAPTURED rc=...`（当前基线预期 `rc=1`、`n_failed=1`、`n_passed=9`） |
| s1 预修复行为性 RED | 见 Step 1 `# plan573: s1-red` 代码块 | 两个单测 `rc=1`、`^--- FAIL:`=1、0 编译错，输出 `S1_RED_CONFIRMED` |
| s2 新测试 GREEN（单测/内部覆盖/双测） | 见 Step 2 `# plan573: s2-green` 代码块 | 1 / 1 / 1 / 2 个顶层 PASS，输出 `S2_GREEN_CONFIRMED` |
| 既有+新 `TestControlPlane*`/SPA 回归 | 见 Step 2 `# plan573: regression` 代码块 | 选中 17 个顶层测试、0 FAIL、`rc=0`，输出 `REGRESSION_CONFIRMED` |
| `gofmt` 与 `go vet` | 见 Step 2 `# plan573: vet-gofmt` 代码块 | `gofmt -l` 无输出、`go vet` exit 0，输出 `VET_GOFMT_OK` |
| `pkg/telemetry` 全包测试（`RedactLogLine` 未受影响） | `go test -tags fts5 ./pkg/telemetry -count=1`（完整环境见 `# plan573: telemetry-test` 块） | `ok`、exit 0，输出 `TELEMETRY_TEST_OK` |
| `pkg/architecture` 全包架构守卫 | `go test -tags fts5 ./pkg/architecture -count=1`（完整环境见 `# plan573: architecture-test` 块） | `ok`、exit 0，输出 `ARCHITECTURE_TEST_OK` |
| 浏览器验收 Part A（修后 SAME-SET）/ Part B | Step 3A `# plan573: e2e-after-launch`/`poll`/`e2e-sameset-compare` 与 Step 3B launch/poll 代码块（后台运行，前台单次轮询 <140s） | `STEP3A_E2E_SAMESET_OK` 与 `CSP_PROBE_VERIFIED` |
| 提交与最终门禁 | Step 4 `# plan573: commit` 与 `## Done criteria` 两个代码块 | `COMMIT_OK`、`DONE_GATES_OK`、`SCOPE_AND_COMMITS_OK` |

## Scope

**In scope**（只修改、只提交这 **2** 个文件；Done 的 `want` 集合严格等于这两个文件的排序结果）：
- `pkg/gateway/controlplane.go`
- `pkg/gateway/controlplane_test.go`

**Out of scope (do NOT touch / do NOT create)**（即使看起来相关也绝不修改、绝不创建、绝不 stage）：
- `pkg/gateway/http_server.go` 与 `serveSPA`（无论在哪个文件，均保持现状；不改 `attachStaticUI`/`NewRestServer`）。
- `pkg/telemetry/redact.go`、`pkg/telemetry/redact_test.go`（后者当前不存在，**绝不创建**）、`pkg/telemetry/analytics_metadata_test.go` 及 `pkg/telemetry` 全部文件。
- `pkg/gateway/session_files.go`（HTML/SVG `sandbox` CSP 与 `nosniff` 保持不动，靠 `h.Set` 自然覆盖外层 CSP）。
- `pkg/gateway/files_write.go`（只按符号名复用 `attachmentWantsInline`，不改其实现或附件 handler）。
- `pkg/mcp/bridge.go`（`:765` 是向 MCP server 转发 `Authorization` 请求头，不是日志，绝不能改）。
- `ControlPlaneTokenFromRequest` 的凭据来源（`Authorization` 与 `X-API-Key` 均保留）；CORS 与 cookie 属性（`SameSite=Strict`/`HttpOnly`/`Secure` 现状不动）。
- `frontend/` 前端源码与构建配置、**`frontend/e2e/` 全部 e2e spec（特别是 `frontend/e2e/artifacts.spec.ts` 与 `ArtifactCard.vue`——`:97` 的 `'Markdown'` 文案断言失败是基线既有产品/spec 漂移，本计划不修复，只用 Step 0 基线 SAME-SET 对比并报告 owner）**、`pkg/gateway/dist` 内容（`pkg/gateway/dist` 只在 Bootstrap 从主树离线拷贝既有产物供 embed 测试；浏览器构建一律输出到 scratch 目录）。
- `plans/`（含 `plans/README.md` 与本计划文件）——advisor 专有，executor 不修改、不 stage、不提交。

## Git workflow

- Worktree：派发指定的隔离 worktree（约定 `.worktrees/573-gateway-web-hardening`），从 `dev` 干净 HEAD 创建。开工先跑顶部 `# plan573: top-drift` 记录 `START_BASE` 字面量，再跑下方 Bootstrap。
- **Bootstrap（fresh worktree 自举，离线 symlink/拷贝 gitignored 依赖；绝不在 symlink 目录里写文件或 `make clean`，绝不 `pnpm install`）**：
  - `third_party/libtokenizers` 与 `third_party/pdfium` 建成**真实目录**，只对其平台子目录做 `ln -s`（`[ ! -e ... ]` guard），防止 `web_e2e.sh` 内的 `fetch-libtokenizers.sh` 穿透写入主 checkout；`third_party/silk` 保持原样不动。
  - `pkg/gateway/dist/.` 从主树拷入（`dist/.` 不是 `dist`，避免嵌套出 `dist/dist`），让 `go:embed` 的 `FS()` 找到 `index.html`、`TestEmbeddedStaticServing` 真实运行而非 skip。
  - `node_modules`、`frontend/node_modules`、`ai-elements-vue/packages/elements/node_modules`、`ai-elements-vue/packages/shadcn-vue/node_modules` 从 `$MAIN` symlink（vite alias 指向 worktree 内 `@repo/elements` 与 `@repo/shadcn-vue` 源码，其裸 import 需沿目录向上解析到这些 `node_modules`）。
  - `assets/fonts/.` 从 `$MAIN` 拷入（`assets/fonts/*.otf` 是 gitignored 的 PDFium CJK 字体，`scripts/install-assets.sh` → `llm.InstallAssetsFor` 会从 worktree `assets/fonts` 复制它们，缺失会报错；`assets/models.json` 与 `assets/tokenizers` 已被 git 跟踪，随 checkout 自带）。

```bash
# plan573: bootstrap
set -eu
MAIN="$(git rev-parse --path-format=absolute --git-common-dir)"
MAIN="${MAIN%/.git}"
for d in third_party/pdfium third_party/libtokenizers node_modules frontend/node_modules \
  ai-elements-vue/packages/elements/node_modules ai-elements-vue/packages/shadcn-vue/node_modules \
  pkg/gateway/dist assets/fonts; do
  if [ ! -e "$MAIN/$d" ]; then
    echo "missing dependency in main checkout: $MAIN/$d" >&2
    exit 1
  fi
done
test -d third_party/silk
for sub in libtokenizers pdfium; do
  mkdir -p "third_party/$sub"
  for p in darwin_amd64 darwin_arm64 windows_amd64 linux_amd64 linux_arm64; do
    if [ -d "$MAIN/third_party/$sub/$p" ] && [ ! -e "third_party/$sub/$p" ]; then
      ln -s "$MAIN/third_party/$sub/$p" "third_party/$sub/$p"
    fi
  done
done
for d in node_modules frontend/node_modules \
  ai-elements-vue/packages/elements/node_modules ai-elements-vue/packages/shadcn-vue/node_modules; do
  if [ ! -e "$d" ]; then
    ln -s "$MAIN/$d" "$d"
  fi
done
mkdir -p pkg/gateway/dist
cp -R "$MAIN/pkg/gateway/dist/." pkg/gateway/dist/
mkdir -p assets/fonts
cp -R "$MAIN/assets/fonts/." assets/fonts/
test -f pkg/gateway/dist/index.html
test -f "third_party/pdfium/$(go env GOOS)_$(go env GOARCH)/pdfium.pc"
test -f "third_party/libtokenizers/$(go env GOOS)_$(go env GOARCH)/libtokenizers.a"
test -d third_party/silk
test -z "$(git status --porcelain)"
echo "BOOTSTRAP_OK"
```

- 预期输出 `BOOTSTRAP_OK`，且最后一条 `test -z "$(git status --porcelain)"` 已通过（上述 symlink/拷贝全部被 gitignore 或内容与 tracked `.gitkeep`/`README.md` 完全一致）。清理 worktree 时由派发方 `git worktree remove --force`；不要对 symlink 目录递归删除内容。
- **一个逻辑提交**（Step 4 用 msg 文件 `git commit -s -F "$msg"`）：Conventional Commits 小写标题 ≤100 字符无尾点，正文含 `Why:` / `What:` / `Verification:`（只写实际跑过的真实命令与 flags，不写 `<...>` 占位符）。
- **`Executed-by` 规则**：抄你 UI footer 的面向用户 Model 显示名加 `@` 加 Effort（本批派发预期 `Executed-by: qoqo/Kimi-K3.2-Flash@max`；若你自己的 UI footer 显示名不同，用你自己的显示名并同步把 commit/scope 检查里对应 `grep` 字面量改成同一值）。**绝不用内部模型 id（如 `kmodel`）**。`git commit -s` 自动生成匹配 author 的 `Signed-off-by`（本仓库身份 `wubin1989 <328454505@qq.com>`）。
- 不 push、不合并进用户分支。`plans/README.md` 与本计划文件由 advisor 维护。

## Steps

### Step 0: 官方 `web_e2e.sh` 预修复基线捕获（在应用任何 `s1`/`s2` 代码编辑前跑一次）

Part A（官方 fake-model `scripts/acceptance/web_e2e.sh` 定向 3 个 spec）采用 **SAME-SET 基线对比**，而不是盲目要求 `10 passed`：

- 选中的 3 个 spec 共 **10** 个 test（均无 `test.skip`）：`e2e/auth.spec.ts`（7 tests：登录页、错 token、登录解锁、cookie 属性、`#token=` 链接登录、`/ws/chat` cookie WebSocket 聊天收发、上传图片经 cookie 读取）、`e2e/code-theme.spec.ts`（1 test：Shiki `.shiki` 高亮颜色）、`e2e/artifacts.spec.ts`（2 tests：fake `[[e2e:tool-call]]` 触发 `present_files` 交付后 `.md`/`.png`/`.docx` 预览）。
- **已核实的基线既有漂移（Out of scope，绝不在本计划修改）**：在当前 `dev`（`80d33f90`，同样存在于 `b46f4aaf`）上，`e2e/artifacts.spec.ts:97` 断言卡片含文案 `'Markdown'`（后续还断言 `'图片'`/`'文档'`），但 `frontend/src/components/chat/ArtifactCard.vue`（`ed2e7e0c` 后）模板只渲染目录/文件名、徽标与图标按钮，不渲染类型文案（`chat.artifactKindMarkdown` 只在 `ArtifactPreview.vue` 使用），因此基线 pristine 树上这一条 `toContainText('Markdown')` 会失败（`1 failed, 9 passed`），与 CSP/加固头无关。`frontend/`（含全部 e2e spec）在 Out of scope，**禁止**改 spec 或 `ArtifactCard.vue` 去凑全绿。
- 所以这里在任何 `s1`/`s2` 编辑前（Bootstrap 已完成、tracked 树 pristine）跑一次官方 `web_e2e.sh` 作为基线；Step 3A 在 `s2` 完成后再跑一次同样命令/env 的官方脚本。判定口径（`# plan573: e2e-sameset-compare`）：
  - 基线 `base.rc` 与修后 `after.rc`（两者均为 `web_e2e.sh` 的真实退出码；`>=2` 表示脚本未正常跑到测试阶段或抽取校验失败）相等；若 `base.rc == 0` 则修后也必须 `10 passed` 且含 `web e2e: PASS`。
  - 两侧提取出的失败测试集合 `base.fails` 与 `after.fails` `diff` 为空；`passed` 数与 `failed` 数分别与基线相等；两侧 `passed + failed == 10`（确保 10 个测试全部真实执行、无 skip 静默消失），且 `.fails` 行数等于 `n_failed`。
  - 两侧日志中匹配 `Refused to|Content Security Policy`（忽略大小写）的行数满足 `after_csp <= base_csp`（基线为 0 时修后必须为 0），且无 `build failed`、`pkg/gateway/dist` 未被写入。
- 全程 fake 模型：`env -u FOREBRAIN_HOME -u FOREBRAIN_E2E_REAL_LLM -u FOREBRAIN_STATIC_DIST` 清掉 ambient 覆盖，**绝不设置 `FOREBRAIN_E2E_REAL_LLM=1`**、绝不 `make ui`。工作目录 `FOREBRAIN_E2E_WORK` 在 `$STATE_DIR/$TAG-work`（worktree 外 scratch），官方脚本自己设置 `FOREBRAIN_STATIC_DIST` 指向 `$WORK/webui` 并在其 `EXIT` trap 杀掉本 run 的 gateway/fake provider 进程。状态目录为 worktree 专属 `/private/tmp/fb-573-state-$(basename "$PWD")`，直到 Done 里所有对比通过后才由 `# plan573: e2e-sameset-cleanup` 删除（中途不要删，Step 3A 还要用 `$STATE_DIR/extract_e2e.py` 与 `$STATE_DIR/run_official_capture.sh`）。
- `.rc` 由 wrapper 的 `EXIT` trap 通过 `$TAG.rc.tmp` + `mv -f` **原子写入**。launch 块立即返回；poll 块每次前台最多等 `28*5=140s`（< 3 分钟），若输出 `E2E_BASE_STILL_RUNNING` 就原样重跑同一 poll 块，直到输出 `E2E_BASE_CAPTURED`。

运行基线 launch 块一次：

```bash
# plan573: e2e-base-launch
set -eu
STATE_DIR="/private/tmp/fb-573-state-$(basename "$PWD")"
mkdir -p "$STATE_DIR"
test -z "$(git status --porcelain)"
test -x scripts/acceptance/web_e2e.sh
cat > "$STATE_DIR/extract_e2e.py" <<'PYEOF'
import re
import sys
from pathlib import Path

log_path, prefix = sys.argv[1], sys.argv[2]
text = Path(log_path).read_text(errors='replace')

for marker in ('build failed', '[setup failed]', 'go build failed', 'frontend build failed'):
    if marker in text:
        sys.stderr.write('build failure marker in log: ' + marker + '\n')
        sys.exit(2)

failed_counts = [int(m.group(1)) for m in re.finditer(r'(?m)^\s*(\d+) failed\b', text)]
passed_counts = [int(m.group(1)) for m in re.finditer(r'(?m)^\s*(\d+) passed\b', text)]
n_failed = failed_counts[-1] if failed_counts else 0
if passed_counts:
    n_passed = passed_counts[-1]
else:
    p2 = [int(m.group(1)) for m in re.finditer(r'\b(\d+) passed\b', text)]
    n_passed = p2[-1] if p2 else 0
total = n_failed + n_passed

def item_from(line):
    m = re.search(r'(e2e/[^\s:]+\.spec\.ts:\d+:\d+\s+›\s+[^\n]+)', line)
    if not m:
        return None
    return re.sub(r'\s+', ' ', m.group(1)).strip()

lines = text.splitlines()
items = []
# Strategy A: Playwright list summary block right after a standalone `N failed` line.
for i, line in enumerate(lines):
    if not re.match(r'^\s*\d+ failed\s*$', line):
        continue
    block = []
    for nxt in lines[i + 1:]:
        s = nxt.strip()
        if re.match(r'^\d+\s+(passed|failed|skipped|flaky|interrupted)\b', s):
            break
        if not s:
            if block:
                break
            continue
        it = item_from(s)
        if it and it not in block:
            block.append(it)
    if block:
        items = block
        break

# Strategy B fallback: numbered failure headers `1) ... e2e/... › ...`.
if not items and n_failed > 0:
    for line in lines:
        if re.match(r'^\s*\d+\)\s+', line):
            it = item_from(line)
            if it and it not in items:
                items.append(it)

fails = sorted(set(items))
if len(fails) != n_failed:
    sys.stderr.write(f'failed count {n_failed} != extracted unique fails {len(fails)}: {fails}\n')
    sys.exit(3)
if total != 10:
    sys.stderr.write(f'expected total 10 tests, got passed={n_passed} failed={n_failed} total={total}\n')
    sys.exit(4)
if n_failed == 0 and 'web e2e: PASS' not in text:
    sys.stderr.write('10 passed but official marker "web e2e: PASS" missing\n')
    sys.exit(5)

Path(prefix + '.fails').write_text(('\n'.join(fails) + '\n') if fails else '')
Path(prefix + '.stats').write_text(f'n_failed={n_failed}\nn_passed={n_passed}\ntotal={total}\n')
csp_lines = [l for l in lines if re.search(r'Refused to|Content Security Policy', l, flags=re.I)]
Path(prefix + '.csp').write_text(('\n'.join(csp_lines) + '\n') if csp_lines else '')
sys.exit(0)
PYEOF
cat > "$STATE_DIR/run_official_capture.sh" <<'CAP_SH'
#!/bin/sh
set -u
STATE_DIR="$1"
REPO_ROOT="$2"
TAG="$3"
finish() {
  code=$?
  printf '%s\n' "$code" > "$STATE_DIR/$TAG.rc.tmp"
  mv -f "$STATE_DIR/$TAG.rc.tmp" "$STATE_DIR/$TAG.rc"
}
trap finish EXIT
trap 'exit 1' HUP INT TERM

WORK="$STATE_DIR/$TAG-work"
mkdir -p "$WORK"
free_port() {
  python3 -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1]);s.close()'
}
GW_PORT="$(free_port)"
LLM_PORT="$(free_port)"
PROXY_PORT="$(free_port)"
while [ "$LLM_PORT" = "$GW_PORT" ]; do LLM_PORT="$(free_port)"; done
while [ "$PROXY_PORT" = "$GW_PORT" ] || [ "$PROXY_PORT" = "$LLM_PORT" ]; do PROXY_PORT="$(free_port)"; done

rc=0
env -u FOREBRAIN_HOME -u FOREBRAIN_E2E_REAL_LLM -u FOREBRAIN_STATIC_DIST \
  FOREBRAIN_E2E_WORK="$WORK" \
  FOREBRAIN_E2E_GW_PORT="$GW_PORT" FOREBRAIN_E2E_LLM_PORT="$LLM_PORT" \
  FOREBRAIN_E2E_PROXY_PORT="$PROXY_PORT" \
  FOREBRAIN_E2E_SPEC="e2e/auth.spec.ts e2e/code-theme.spec.ts e2e/artifacts.spec.ts" \
  scripts/acceptance/web_e2e.sh > "$STATE_DIR/$TAG.log" 2>&1 || rc=$?

python3 "$STATE_DIR/extract_e2e.py" "$STATE_DIR/$TAG.log" "$STATE_DIR/$TAG"
extract_rc=$?
if [ "$extract_rc" -ne 0 ]; then
  echo "extract_e2e failed rc=$extract_rc" >&2
  exit "$extract_rc"
fi
exit "$rc"
CAP_SH
chmod +x "$STATE_DIR/run_official_capture.sh"
/bin/sh -n "$STATE_DIR/run_official_capture.sh"
python3 -c 'import ast,sys;ast.parse(open(sys.argv[1]).read())' "$STATE_DIR/extract_e2e.py"
rm -f "$STATE_DIR/base.rc" "$STATE_DIR/base.rc.tmp"
REPO_ROOT="$(pwd -P)"
nohup /bin/sh "$STATE_DIR/run_official_capture.sh" "$STATE_DIR" "$REPO_ROOT" base > "$STATE_DIR/base.wrapper.out" 2>&1 &
echo $! > "$STATE_DIR/base.pid"
echo "E2E_BASE_LAUNCHED PID=$(cat "$STATE_DIR/base.pid") STATE_DIR=$STATE_DIR"
```

运行基线 poll 块（重复直到 `E2E_BASE_CAPTURED`）：

```bash
# plan573: e2e-base-poll
set -eu
STATE_DIR="/private/tmp/fb-573-state-$(basename "$PWD")"
TAG=base
test -d "$STATE_DIR"
for _ in $(seq 1 28); do
  if [ -f "$STATE_DIR/$TAG.rc" ]; then break; fi
  sleep 5
done
if [ ! -f "$STATE_DIR/$TAG.rc" ]; then
  pid="$(cat "$STATE_DIR/$TAG.pid")"
  if ! kill -0 "$pid" 2>/dev/null; then
    echo "E2E_BASE_LAUNCHER_EXITED_WITHOUT_RC"
    tail -n 60 "$STATE_DIR/$TAG.log" || true
    exit 1
  fi
  echo "E2E_BASE_STILL_RUNNING re-run this same poll block"
  tail -n 15 "$STATE_DIR/$TAG.log" 2>/dev/null || true
  exit 0
fi
rc="$(cat "$STATE_DIR/$TAG.rc")"
case "$rc" in ''|*[!0-9]*) echo "non-numeric rc: $rc" >&2; exit 1 ;; esac
test -f "$STATE_DIR/$TAG.fails"
test -f "$STATE_DIR/$TAG.stats"
test -f "$STATE_DIR/$TAG.csp"
echo "E2E_BASE_RC=$rc"
cat "$STATE_DIR/$TAG.stats"
cat "$STATE_DIR/$TAG.fails" || true
echo "BASE_CSP_LINES=$(wc -l < "$STATE_DIR/$TAG.csp" | tr -d ' ')"
if [ "$rc" -ge 2 ]; then
  echo "capture/extract or build-level failure rc=$rc" >&2
  tail -n 60 "$STATE_DIR/$TAG.log" >&2 || true
  cat "$STATE_DIR/base.wrapper.out" >&2 || true
  exit 1
fi
echo "E2E_BASE_CAPTURED rc=$rc"
```

基线捕获成功后进入 Step 1（不要删除 `$STATE_DIR`）。当前基线预期 `E2E_BASE_CAPTURED rc=1`（`n_failed=1`、`n_passed=9`、`total=10`，失败项恰为 `e2e/artifacts.spec.ts:97:1 › ...`），`BASE_CSP_LINES` 预期 0；若你的机器基线全绿（`rc=0`、`n_passed=10`），Step 3A 同一比较逻辑同样支持并强制修后全绿。

### Step 1: `group=s1` — 只在 `controlplane_test.go` 加导入与两条行为测试，跑出预修复 RED

本步**只改 `pkg/gateway/controlplane_test.go`**：
- 新增唯一 import `"testing/fstest"`（位于 `"testing"` 与 `"time"` 之间，符合 `gofmt`/标准库字母序；`TestImportsAreGroupedStdlibFirst` 分组不变，仍全在标准库组）。
- 新增两个顶层测试 `TestControlPlaneSecurityHeadersOnServeHTTPChain` 与 `TestControlPlaneAuthFailureLogsOnlyScheme`。
- 两条测试**只调用基线已存在的标识符**（`ServeHTTPChain`、`NewRestServer`、`s.attachStaticUI`、`tokenAuthEnv`、`captureDefaultSlogAt`、`http`/`httptest`/`strings`/`slog`/`testing`/`fstest`/`require`），**绝不直接引用** `hardenControlPlaneResponses`、`isControlPlaneInlinePreview`、`gatewayAuthScheme` 或 `controlPlaneCSP`——因此在预修复代码上编译干净，只会在断言上失败（行为性 RED，杜绝 compile error 假红）。
- 两个测试及其子测试**都不调用 `t.Parallel()`**。

依次应用以下 2 个 `group=s1` 块：

<!-- BEGIN EDIT id=s1-import path=pkg/gateway/controlplane_test.go group=s1 -->
Find:
```go
	"strings"
	"testing"
	"time"
```
Replace with:
```go
	"strings"
	"testing"
	"testing/fstest"
	"time"
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s1-new-tests path=pkg/gateway/controlplane_test.go group=s1 -->
Find:
```go
	if reached != 1 {
		t.Fatalf("authenticated POST /admin/shutdown reached the handler %d times, want 1", reached)
	}
}
```
Replace with:
```go
	if reached != 1 {
		t.Fatalf("authenticated POST /admin/shutdown reached the handler %d times, want 1", reached)
	}
}

func TestControlPlaneSecurityHeadersOnServeHTTPChain(t *testing.T) {
	s := &Server{Env: tokenAuthEnv("gw-secret")}
	s.StaticFS = fstest.MapFS{
		"index.html":         {Data: []byte("<!doctype html><title>ui</title>")},
		"assets/app-HASH.js": {Data: []byte("console.log('hashed asset');\n")},
	}
	srv := NewRestServer("")
	s.attachStaticUI(srv)
	chain, err := ServeHTTPChain(s.Env, s, srv.Handler)
	require.NoError(t, err)

	imgSrcDirective := func(csp string) string {
		for _, part := range strings.Split(csp, ";") {
			d := strings.TrimSpace(part)
			if strings.HasPrefix(d, "img-src ") {
				return strings.TrimSpace(strings.TrimPrefix(d, "img-src "))
			}
		}
		return ""
	}

	assertDeny := func(method, target string, auth bool, wantCode int) {
		t.Helper()
		req := httptest.NewRequest(method, target, nil)
		if auth {
			req.Header.Set("Authorization", "Bearer gw-secret")
		}
		rr := httptest.NewRecorder()
		chain.ServeHTTP(rr, req)
		require.Equal(t, wantCode, rr.Code, target)
		h := rr.Header()
		require.Equal(t, "nosniff", h.Get("X-Content-Type-Options"), target)
		require.Equal(t, "DENY", h.Get("X-Frame-Options"), target)
		require.Equal(t, "no-referrer", h.Get("Referrer-Policy"), target)
		csp := h.Get("Content-Security-Policy")
		require.Contains(t, csp, "default-src 'self'", target)
		require.Contains(t, csp, "script-src 'self' 'wasm-unsafe-eval'", target)
		require.Contains(t, csp, "img-src 'self' data: blob:;", target)
		require.Equal(t, "'self' data: blob:", imgSrcDirective(csp), target)
		require.NotContains(t, imgSrcDirective(csp), "https:", target)
		require.Contains(t, csp, "frame-ancestors 'none'", target)
		require.Contains(t, csp, "connect-src 'self' ws: wss:", target)
	}

	assertDeny(http.MethodGet, "/", true, http.StatusOK)
	assertDeny(http.MethodGet, "/", false, http.StatusOK)
	assertDeny(http.MethodGet, "/assets/app-HASH.js", true, http.StatusOK)
	assertDeny(http.MethodGet, "/settings", true, http.StatusOK)
	assertDeny(http.MethodPost, "/api/resources", false, http.StatusUnauthorized)
	assertDeny(http.MethodGet, "/api/does-not-exist", true, http.StatusNotFound)
	assertDeny(http.MethodGet, "/ws/chat", false, http.StatusUnauthorized)

	previewURLs := []string{
		"/api/chat/sessions/s1/artifacts/a1/content?disposition=inline",
		"/api/chat/sessions/s1/messages/12/attachments/0?disposition=inline",
		"/api/chat/sessions/s1/artifacts/a1/preview.pdf",
		"/api/files/f1/download?disposition=inline",
	}
	for _, target := range previewURLs {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("Authorization", "Bearer gw-secret")
		rr := httptest.NewRecorder()
		chain.ServeHTTP(rr, req)
		require.Equal(t, http.StatusNotFound, rr.Code, target)
		h := rr.Header()
		require.Equal(t, "nosniff", h.Get("X-Content-Type-Options"), target)
		require.Equal(t, "SAMEORIGIN", h.Get("X-Frame-Options"), target)
		require.Equal(t, "no-referrer", h.Get("Referrer-Policy"), target)
		require.Equal(t, "frame-ancestors 'self'", h.Get("Content-Security-Policy"), target)
	}

	negativeURLs := []string{
		"/api/files/f1/download?disposition=attachment",
		"/api/files/f1/download",
		"/api/chat/sessions/s1/artifacts/a1/content",
		"/api/chat/sessions/s1/messages/12/attachments/0?disposition=attachment",
		"/api/files/f1/text?disposition=inline",
		"/api/files/a/b/download?disposition=inline",
		"/api/chat/sessions/s1/messages/12/attachments/0/extra?disposition=inline",
	}
	for _, target := range negativeURLs {
		assertDeny(http.MethodGet, target, true, http.StatusNotFound)
	}
	assertDeny(http.MethodPost, "/api/files/f1/download?disposition=inline", true, http.StatusMethodNotAllowed)
}

func TestControlPlaneAuthFailureLogsOnlyScheme(t *testing.T) {
	runCase := func(name, headerKey, headerVal, secret, wantScheme string) {
		t.Run(name, func(t *testing.T) {
			// captureDefaultSlogAt swaps the process-global slog default with a
			// non-thread-safe bytes.Buffer: never call t.Parallel here or in subtests.
			logs := captureDefaultSlogAt(t, slog.LevelInfo)
			s := &Server{Env: tokenAuthEnv("gw-secret")}
			chain, err := ServeHTTPChain(s.Env, s, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			}))
			require.NoError(t, err)

			req := httptest.NewRequest(http.MethodPost, "/api/resources", nil)
			if headerKey != "" {
				req.Header.Set(headerKey, headerVal)
			}
			rr := httptest.NewRecorder()
			chain.ServeHTTP(rr, req)
			require.Equal(t, http.StatusUnauthorized, rr.Code)

			out := logs.String()
			if headerVal != "" {
				require.NotContains(t, out, headerVal)
			}
			if secret != "" {
				require.NotContains(t, out, secret)
			}
			require.NotContains(t, out, "auth=")
			require.Contains(t, out, "gateway control plane auth failed")
			require.Contains(t, out, "auth_scheme="+wantScheme)
		})
	}

	runCase("bearer", "Authorization", "Bearer wrong-bearer-token-7788", "wrong-bearer-token-7788", "bearer")
	runCase("other", "Authorization", "raw-token-without-scheme-9922", "raw-token-without-scheme-9922", "other")
	runCase("api-key", "X-API-Key", "wrong-api-key-6633", "wrong-api-key-6633", "api-key")
	runCase("none", "", "", "", "none")
}
```
<!-- END EDIT -->

**Verify（`# plan573: s1-red`，应用完 `s1` 后、应用 `s2` 前运行）**：

每个单测独立 `go test -v -run ... -count=1`，预期：
- `TestControlPlaneSecurityHeadersOnServeHTTPChain`：base 无加固头，`require.Equal("nosniff", ...)` 失败 → `rc=1`、顶层 `=== RUN` 计数=1、顶层 `^--- PASS:`=0、顶层 `^--- FAIL:`=1。
- `TestControlPlaneAuthFailureLogsOnlyScheme`：4 个顺序子用例在 base 上全部失败（`other` 泄漏原文；`bearer`/`api-key`/`none` 含旧 `auth=` 键且缺 `auth_scheme`），父测试汇总失败 → 顶层 `^--- PASS:`=0、顶层 `^--- FAIL:`=1、`rc=1`。
- **顶层计数口径（Go 1.26.9 实跑核对，勿沿用“子测试 `=== RUN` 有缩进”的旧假设）**：本机 `go version go1.26.9 darwin/arm64` 的 `-v` 输出里，`--- PASS:`/`--- FAIL:`/`--- SKIP:` 的子测试行有 4 空格缩进（列 0 锚点 `^--- PASS:` 等只数顶层）；但 **`=== RUN` 的子测试行在列 0 不带缩进**（实测 2 子测试测试 `grep -c '^=== RUN   Test'` = 3 而非 1）！因此块内顶层 `=== RUN` 计数统一用 `grep -Ec '^=== RUN   Test[A-Za-z0-9_]*$'`（无 `/`、匹配到行尾）：两条单测（含带 4 个子用例的 auth 测试）该计数均为 **1**，双测合并为 **2**，回归扫为 **17**，与 `go test -list` 顶层名实测数量完全一致。
- 两日志均不含 `build failed`、`[setup failed]`、`undefined:`、`panic:`。

```bash
# plan573: s1-red
set -eu
test -z "$(gofmt -l pkg/gateway/controlplane_test.go)"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
GTMP="$(mktemp -d "${TMPDIR:-/tmp}/plan573-gotmp.XXXXXX")"
GTMP="$(cd "$GTMP" && pwd -P)"
FH="$(mktemp -d "${TMPDIR:-/tmp}/plan573-fhome.XXXXXX")"
FH="$(cd "$FH" && pwd -P)"
export GOTMPDIR="$GTMP"
LOG1="$(mktemp "${TMPDIR:-/tmp}/plan573-s1red-h.XXXXXX")"
LOG2="$(mktemp "${TMPDIR:-/tmp}/plan573-s1red-a.XXXXXX")"
rc1=0
FOREBRAIN_HOME="$FH" go test -tags fts5 ./pkg/gateway -v -run '^TestControlPlaneSecurityHeadersOnServeHTTPChain$' -count=1 -timeout 120s > "$LOG1" 2>&1 || rc1=$?
rc2=0
FOREBRAIN_HOME="$FH" go test -tags fts5 ./pkg/gateway -v -run '^TestControlPlaneAuthFailureLogsOnlyScheme$' -count=1 -timeout 120s > "$LOG2" 2>&1 || rc2=$?
r1=$(grep -Ec '^=== RUN   Test[A-Za-z0-9_]*$' "$LOG1" || true)
p1=$(grep -c '^--- PASS:' "$LOG1" || true)
f1=$(grep -c '^--- FAIL:' "$LOG1" || true)
b1=$(grep -Ec 'build failed|\[setup failed\]|undefined:|panic:' "$LOG1" || true)
r2=$(grep -Ec '^=== RUN   Test[A-Za-z0-9_]*$' "$LOG2" || true)
p2=$(grep -c '^--- PASS:' "$LOG2" || true)
f2=$(grep -c '^--- FAIL:' "$LOG2" || true)
b2=$(grep -Ec 'build failed|\[setup failed\]|undefined:|panic:' "$LOG2" || true)
cat "$LOG1"
cat "$LOG2"
rm -rf "$FH" "$GTMP"
rm -f "$LOG1" "$LOG2"
test "$rc1" -eq 1
test "$r1" -eq 1
test "$p1" -eq 0
test "$f1" -eq 1
test "$b1" -eq 0
test "$rc2" -eq 1
test "$r2" -eq 1
test "$p2" -eq 0
test "$f2" -eq 1
test "$b2" -eq 0
echo "S1_RED_CONFIRMED h_rc=$rc1 h_fail=$f1 a_rc=$rc2 a_fail=$f2"
```

预期最后输出 `S1_RED_CONFIRMED h_rc=1 h_fail=1 a_rc=1 a_fail=1`，脚本 exit 0。若出现 `build failed`/`undefined:` 或 `rc` 不是 1，命中 STOP #3。

### Step 2: `group=s2` — 在 `controlplane.go` 落地加固中间件与 `auth_scheme` 日志（含内层覆盖测试），全绿

`group=s2` 改动 `pkg/gateway/controlplane.go` 与 `pkg/gateway/controlplane_test.go`（`controlplane_test.go` 只追加 `s2` 直接单元测试 `TestHardenControlPlaneResponsesInnerCSPOverride`——它在 `s2` 实现已就位后才加入，所以不会污染 `s1` 预修复编译）：

1. `controlPlaneCSP` 常量（owner 定死全文，Go 字符串 `+` 拼接）：
   `default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self' ws: wss:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'`
   严格 `img-src 'self' data: blob:`，**没有 `https:`**；`script-src` 有 `'wasm-unsafe-eval'`，无 `'unsafe-eval'`/`'unsafe-inline'`。
2. `hardenControlPlaneResponses(inner)` 直接对 `w.Header()` 用 `h.Set` 写头后调 `inner.ServeHTTP(w, r)`，**不包装 `ResponseWriter`**（保住 `statusRecorder` 的 `Hijacker`/`Flusher`/`io.ReaderFrom` 路径）。
3. `isControlPlaneInlinePreview(r)` 只匹配 `GET` 且精确段数的 4 种路由形状，复用 `attachmentWantsInline(r)`（`preview.pdf` 恒 true）。
4. `ServeHTTPChain` 把 `telemetry.AccessLogMiddlewareWithClientIP(...)` 赋给局部变量 `chain`，`return hardenControlPlaneResponses(chain), nil` 包在**最外层**；不单独包 `withChannels`，不改 `ControlPlaneHTTPMiddleware`（直调它的既有测试与 channel webhook 行为保持原样）。
5. `gatewayAuthScheme(r)`：`TrimSpace(Authorization)` → 大小写不敏感 `bearer ` 前缀返回 `"bearer"` → trim 后非空返回 `"other"` → `TrimSpace(X-API-Key)` 非空返回 `"api-key"` → 否则 `"none"`。无 nil `r` 防御分支。`writeControlPlaneAuthError` 默认分支改为 `slog.Error("gateway control plane auth failed", "path", r.URL.Path, "auth_scheme", gatewayAuthScheme(r))`。保留 `"telemetry"` import 与 `pkg/telemetry` 不动。

依次应用以下 6 个 `group=s2` 块：

<!-- BEGIN EDIT id=s2-csp-middleware path=pkg/gateway/controlplane.go group=s2 -->
Find:
```go
// ServeHTTPChain builds the gateway's outermost HTTP chain: access log,
// stranger rate limiter, chat websocket and control plane, in that order.
```
Replace with:
```go
const controlPlaneCSP = "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob:; font-src 'self' data:; " +
	"connect-src 'self' ws: wss:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

// hardenControlPlaneResponses stamps security headers on the caller's header
// map and never wraps ResponseWriter, so statusRecorder keeps its Hijacker and
// Flusher. Use Set rather than Add: inline HTML and SVG artifact handlers set
// their own sandbox Content-Security-Policy after this runs and must replace
// the outer policy instead of intersecting with it.
func hardenControlPlaneResponses(inner http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		if isControlPlaneInlinePreview(r) {
			h.Set("X-Frame-Options", "SAMEORIGIN")
			h.Set("Content-Security-Policy", "frame-ancestors 'self'")
		} else {
			h.Set("X-Frame-Options", "DENY")
			h.Set("Content-Security-Policy", controlPlaneCSP)
		}
		inner.ServeHTTP(w, r)
	})
}

// isControlPlaneInlinePreview matches only the four exact GET route shapes the
// SPA loads in same-origin <iframe>s: artifact content/preview.pdf
// (ArtifactPreview.vue) and attachment downloads (AttachmentPreviewDialog.vue,
// api.ts). All other requests get DENY and frame-ancestors 'none'.
func isControlPlaneInlinePreview(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	parts := strings.Split(r.URL.Path, "/")
	if len(parts) == 5 && parts[1] == "api" && parts[2] == "files" && parts[3] != "" && parts[4] == "download" {
		return attachmentWantsInline(r)
	}
	if len(parts) < 8 || parts[1] != "api" || parts[2] != "chat" || parts[3] != "sessions" || parts[4] == "" {
		return false
	}
	if len(parts) == 8 && parts[5] == "artifacts" && parts[6] != "" && parts[7] == "preview.pdf" {
		return true
	}
	if !attachmentWantsInline(r) {
		return false
	}
	if len(parts) == 8 && parts[5] == "artifacts" && parts[6] != "" && parts[7] == "content" {
		return true
	}
	return len(parts) == 9 && parts[5] == "messages" && parts[6] != "" && parts[7] == "attachments" && parts[8] != ""
}

// ServeHTTPChain builds the gateway's outermost HTTP chain: response hardening,
// access log, stranger rate limiter, chat websocket and control plane, in that
// order.
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s2-chain-outer path=pkg/gateway/controlplane.go group=s2 -->
Find:
```go
	return telemetry.AccessLogMiddlewareWithClientIP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
```
Replace with:
```go
	chain := telemetry.AccessLogMiddlewareWithClientIP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s2-chain-return path=pkg/gateway/controlplane.go group=s2 -->
Find:
```go
		withChannels.ServeHTTP(w, r)
	}), resolver.ClientIP), nil
}
```
Replace with:
```go
		withChannels.ServeHTTP(w, r)
	}), resolver.ClientIP)
	return hardenControlPlaneResponses(chain), nil
}
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s2-auth-scheme path=pkg/gateway/controlplane.go group=s2 -->
Find:
```go
func writeControlPlaneAuthError(w http.ResponseWriter, r *http.Request, err error) {
```
Replace with:
```go
// gatewayAuthScheme classifies the credential header shape the same way
// ControlPlaneTokenFromRequest reads it, without ever returning the secret.
func gatewayAuthScheme(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		return "bearer"
	}
	if auth != "" {
		return "other"
	}
	if strings.TrimSpace(r.Header.Get("X-API-Key")) != "" {
		return "api-key"
	}
	return "none"
}

func writeControlPlaneAuthError(w http.ResponseWriter, r *http.Request, err error) {
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s2-auth-log-line path=pkg/gateway/controlplane.go group=s2 -->
Find:
```go
		slog.Error("gateway control plane auth failed", "path", r.URL.Path, "auth", telemetry.RedactLogLine(r.Header.Get("Authorization")))
```
Replace with:
```go
		slog.Error("gateway control plane auth failed", "path", r.URL.Path, "auth_scheme", gatewayAuthScheme(r))
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s2-inner-override-test path=pkg/gateway/controlplane_test.go group=s2 -->
Find:
```go
	runCase("none", "", "", "", "none")
}
```
Replace with:
```go
	runCase("none", "", "", "", "none")
}

func TestHardenControlPlaneResponsesInnerCSPOverride(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "sandbox allow-scripts allow-popups allow-popups-to-escape-sandbox")
		w.WriteHeader(http.StatusOK)
	})
	h := hardenControlPlaneResponses(inner)

	req := httptest.NewRequest(http.MethodGet, "/api/chat/sessions/s1/artifacts/a1/content?disposition=inline", nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	require.Equal(t, http.StatusOK, rr.Code)
	require.Equal(t, []string{"sandbox allow-scripts allow-popups allow-popups-to-escape-sandbox"}, rr.Header().Values("Content-Security-Policy"))
	require.Equal(t, "SAMEORIGIN", rr.Header().Get("X-Frame-Options"))
	require.Equal(t, "nosniff", rr.Header().Get("X-Content-Type-Options"))
	require.Equal(t, "no-referrer", rr.Header().Get("Referrer-Policy"))
}
```
<!-- END EDIT -->

#### Step 2A. 新测试 GREEN 门（`# plan573: s2-green`）

精确验证：
- `'^TestControlPlaneSecurityHeadersOnServeHTTPChain$'`：顶层 `=== RUN` 计数=1、`^--- PASS:`=1、`^--- FAIL:`=0、`rc=0`。
- `'^TestControlPlaneAuthFailureLogsOnlyScheme$'`：顶层 `=== RUN` 计数=1、`^--- PASS:`=1、`^--- FAIL:`=0、`rc=0`（含 4 个顺序子用例全过）。
- `'^TestHardenControlPlaneResponsesInnerCSPOverride$'`（s2 内层 `h.Set` 覆盖测试）：顶层 `=== RUN` 计数=1、`^--- PASS:`=1、`^--- FAIL:`=0、`rc=0`。它验证内层 handler `Set` 自己的 `sandbox` CSP 后 `Content-Security-Policy` **只有 1 个值**（等于内层 `sandbox` 策略），外层 `X-Frame-Options: SAMEORIGIN`、`nosniff`、`no-referrer` 保留——若误用 `h.Add` 会形成 2 个值使本测试失败。
- 双测合并 `'^TestControlPlane(AuthFailureLogsOnlyScheme|SecurityHeadersOnServeHTTPChain)$'`：顶层 `=== RUN` 计数=2、`^--- PASS:`=2、`^--- FAIL:`=0、`rc=0`。
- 静态 grep：泄漏模式 `RedactLogLine(r.Header.Get("Authorization"))` 在 `pkg` 零命中；`controlplane.go` 含 1 处 `"auth_scheme", gatewayAuthScheme(r)`，且 `telemetry.` 仍至少 2 处（import 未删）。

```bash
# plan573: s2-green
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
GTMP="$(mktemp -d "${TMPDIR:-/tmp}/plan573-gotmp.XXXXXX")"
GTMP="$(cd "$GTMP" && pwd -P)"
FH="$(mktemp -d "${TMPDIR:-/tmp}/plan573-fhome.XXXXXX")"
FH="$(cd "$FH" && pwd -P)"
export GOTMPDIR="$GTMP"
L1="$(mktemp "${TMPDIR:-/tmp}/plan573-g1.XXXXXX")"
L2="$(mktemp "${TMPDIR:-/tmp}/plan573-g2.XXXXXX")"
L3="$(mktemp "${TMPDIR:-/tmp}/plan573-g3.XXXXXX")"
L4="$(mktemp "${TMPDIR:-/tmp}/plan573-gdual.XXXXXX")"
rc1=0
FOREBRAIN_HOME="$FH" go test -tags fts5 ./pkg/gateway -v -run '^TestControlPlaneSecurityHeadersOnServeHTTPChain$' -count=1 -timeout 120s > "$L1" 2>&1 || rc1=$?
rc2=0
FOREBRAIN_HOME="$FH" go test -tags fts5 ./pkg/gateway -v -run '^TestControlPlaneAuthFailureLogsOnlyScheme$' -count=1 -timeout 120s > "$L2" 2>&1 || rc2=$?
rc3=0
FOREBRAIN_HOME="$FH" go test -tags fts5 ./pkg/gateway -v -run '^TestHardenControlPlaneResponsesInnerCSPOverride$' -count=1 -timeout 120s > "$L3" 2>&1 || rc3=$?
rc4=0
FOREBRAIN_HOME="$FH" go test -tags fts5 ./pkg/gateway -v -run '^TestControlPlane(AuthFailureLogsOnlyScheme|SecurityHeadersOnServeHTTPChain)$' -count=1 -timeout 120s > "$L4" 2>&1 || rc4=$?
r1=$(grep -Ec '^=== RUN   Test[A-Za-z0-9_]*$' "$L1" || true); p1=$(grep -c '^--- PASS:' "$L1" || true); f1=$(grep -c '^--- FAIL:' "$L1" || true)
r2=$(grep -Ec '^=== RUN   Test[A-Za-z0-9_]*$' "$L2" || true); p2=$(grep -c '^--- PASS:' "$L2" || true); f2=$(grep -c '^--- FAIL:' "$L2" || true)
r3=$(grep -Ec '^=== RUN   Test[A-Za-z0-9_]*$' "$L3" || true); p3=$(grep -c '^--- PASS:' "$L3" || true); f3=$(grep -c '^--- FAIL:' "$L3" || true)
r4=$(grep -Ec '^=== RUN   Test[A-Za-z0-9_]*$' "$L4" || true); p4=$(grep -c '^--- PASS:' "$L4" || true); f4=$(grep -c '^--- FAIL:' "$L4" || true)
notest=$(grep -c 'no tests to run' "$L4" || true)
leak_grep=$(grep -rnF 'RedactLogLine(r.Header.Get("Authorization"))' pkg 2>/dev/null || true)
scheme_line=$(grep -Fc '"auth_scheme", gatewayAuthScheme(r)' pkg/gateway/controlplane.go || true)
tel_refs=$(grep -Fc 'telemetry.' pkg/gateway/controlplane.go || true)
for f in "$L1" "$L2" "$L3" "$L4"; do tail -n 6 "$f"; done
rm -rf "$FH" "$GTMP"
rm -f "$L1" "$L2" "$L3" "$L4"
test "$rc1" -eq 0 && test "$r1" -eq 1 && test "$p1" -eq 1 && test "$f1" -eq 0
test "$rc2" -eq 0 && test "$r2" -eq 1 && test "$p2" -eq 1 && test "$f2" -eq 0
test "$rc3" -eq 0 && test "$r3" -eq 1 && test "$p3" -eq 1 && test "$f3" -eq 0
test "$rc4" -eq 0 && test "$r4" -eq 2 && test "$p4" -eq 2 && test "$f4" -eq 0
test "$notest" -eq 0
test -z "$leak_grep"
test "$scheme_line" -eq 1
test "$tel_refs" -ge 2
echo "S2_GREEN_CONFIRMED h_pass=$p1 a_pass=$p2 inner_pass=$p3 dual_pass=$p4"
```

预期末行 `S2_GREEN_CONFIRMED h_pass=1 a_pass=1 inner_pass=1 dual_pass=2`，exit 0。

#### Step 2B. 中间件与 SPA 回归扫（`# plan573: regression`）

选择器 `'^(TestControlPlane.*|TestServeSPA.*|TestStaticSPAHandlers|TestEmbeddedStaticServing)$'`：
- base 已有 **15** 个顶层测试匹配（11 个 `TestControlPlane*` + `TestServeSPAStaticAssetCaching`、`TestServeSPAGzipNegotiation`、`TestStaticSPAHandlers`、`TestEmbeddedStaticServing`）；加上 `s1`/`s2` 新增的 2 个 `TestControlPlane*` 测试后，本步共选中 **17** 个顶层测试。（`TestHardenControlPlaneResponsesInnerCSPOverride` 不以 `TestControlPlane` 开头，不计入这 17 个。）
- `^--- PASS:`/`^--- FAIL:`/`^--- SKIP:` 子测试行有缩进，列 0 锚点只统计顶层；Go 1.26.9 的 `=== RUN` 子测试行**无缩进**（已实跑核对），故顶层 `=== RUN` 用 `^=== RUN   Test[A-Za-z0-9_]*$` 只数顶层——选中顶层数 = **17**（与 `go test -list` 实测一致）。
- Bootstrap 已把主树 `pkg/gateway/dist` 拷入 worktree，编译期 `go:embed` 含 `index.html`，故 `TestEmbeddedStaticServing` 预期实际运行（`skip=0`）。断言仍写 `pass + skip == runs` 且 `fail == 0`、`rc == 0`，而不是盲目 `PASS == N`。

```bash
# plan573: regression
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
GTMP="$(mktemp -d "${TMPDIR:-/tmp}/plan573-gotmp.XXXXXX")"
GTMP="$(cd "$GTMP" && pwd -P)"
FH="$(mktemp -d "${TMPDIR:-/tmp}/plan573-fhome.XXXXXX")"
FH="$(cd "$FH" && pwd -P)"
export GOTMPDIR="$GTMP"
LOG="$(mktemp "${TMPDIR:-/tmp}/plan573-reg.XXXXXX")"
rc=0
FOREBRAIN_HOME="$FH" go test -tags fts5 ./pkg/gateway -v -run '^(TestControlPlane.*|TestServeSPA.*|TestStaticSPAHandlers|TestEmbeddedStaticServing)$' -count=1 -timeout 120s > "$LOG" 2>&1 || rc=$?
runs=$(grep -Ec '^=== RUN   Test[A-Za-z0-9_]*$' "$LOG" || true)
passes=$(grep -c '^--- PASS:' "$LOG" || true)
fails=$(grep -c '^--- FAIL:' "$LOG" || true)
skips=$(grep -c '^--- SKIP:' "$LOG" || true)
bad=$(grep -Ec 'no tests to run|build failed|\[setup failed\]' "$LOG" || true)
echo "regression: rc=$rc runs=$runs pass=$passes skip=$skips fail=$fails"
grep -E '^(--- (PASS|FAIL|SKIP):|ok|FAIL)' "$LOG" || true
rm -rf "$FH" "$GTMP"
rm -f "$LOG"
test "$rc" -eq 0
test "$runs" -eq 17
test "$fails" -eq 0
test "$((passes + skips))" -eq 17
test "$bad" -eq 0
echo "REGRESSION_CONFIRMED runs=$runs pass=$passes skip=$skips fail=$fails"
```

预期末行 `REGRESSION_CONFIRMED runs=17 pass=17 skip=0 fail=0`（`skip` 若因异常非 0，需先查明 `dist` embed 原因；块本身以 `pass+skip==17` 与 `0 FAIL`、`rc=0` 判定）。

#### Step 2C. `gofmt`、`go vet`、`pkg/telemetry` 全包与 `pkg/architecture` 全包门

`gofmt` 与 `go vet`（`# plan573: vet-gofmt`）：

```bash
# plan573: vet-gofmt
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
GTMP="$(mktemp -d "${TMPDIR:-/tmp}/plan573-gotmp.XXXXXX")"
GTMP="$(cd "$GTMP" && pwd -P)"
FH="$(mktemp -d "${TMPDIR:-/tmp}/plan573-fhome.XXXXXX")"
FH="$(cd "$FH" && pwd -P)"
export GOTMPDIR="$GTMP"
LOG="$(mktemp "${TMPDIR:-/tmp}/plan573-vet.XXXXXX")"
rc=0
FOREBRAIN_HOME="$FH" go vet -tags fts5 ./pkg/gateway ./pkg/telemetry > "$LOG" 2>&1 || rc=$?
cat "$LOG"
fmt_all=$(gofmt -l cmd pkg third_party plugins)
fmt_2=$(gofmt -l pkg/gateway/controlplane.go pkg/gateway/controlplane_test.go)
rm -rf "$FH" "$GTMP"
rm -f "$LOG"
test "$rc" -eq 0
test -z "$fmt_2"
test -z "$fmt_all"
echo "VET_GOFMT_OK"
```

`pkg/telemetry` 全包 `go test`（证明 `RedactLogLine` 与其测试完全未动且全绿，`# plan573: telemetry-test`）：

```bash
# plan573: telemetry-test
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
GTMP="$(mktemp -d "${TMPDIR:-/tmp}/plan573-gotmp.XXXXXX")"
GTMP="$(cd "$GTMP" && pwd -P)"
FH="$(mktemp -d "${TMPDIR:-/tmp}/plan573-fhome.XXXXXX")"
FH="$(cd "$FH" && pwd -P)"
export GOTMPDIR="$GTMP"
LOG="$(mktemp "${TMPDIR:-/tmp}/plan573-tel.XXXXXX")"
rc=0
FOREBRAIN_HOME="$FH" go test -tags fts5 ./pkg/telemetry -count=1 -timeout 120s > "$LOG" 2>&1 || rc=$?
cat "$LOG"
oks=$(grep -Ec '^ok[[:space:]]' "$LOG" || true)
fails=$(grep -Ec '^(FAIL|--- FAIL)' "$LOG" || true)
rm -rf "$FH" "$GTMP"
rm -f "$LOG"
test "$rc" -eq 0
test "$oks" -eq 1
test "$fails" -eq 0
echo "TELEMETRY_TEST_OK"
```

`pkg/architecture` 全包架构守卫（`# plan573: architecture-test`）：

```bash
# plan573: architecture-test
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
GTMP="$(mktemp -d "${TMPDIR:-/tmp}/plan573-gotmp.XXXXXX")"
GTMP="$(cd "$GTMP" && pwd -P)"
FH="$(mktemp -d "${TMPDIR:-/tmp}/plan573-fhome.XXXXXX")"
FH="$(cd "$FH" && pwd -P)"
export GOTMPDIR="$GTMP"
LOG="$(mktemp "${TMPDIR:-/tmp}/plan573-arch.XXXXXX")"
rc=0
FOREBRAIN_HOME="$FH" go test -tags fts5 ./pkg/architecture -count=1 -timeout 120s > "$LOG" 2>&1 || rc=$?
cat "$LOG"
oks=$(grep -Ec '^ok[[:space:]]' "$LOG" || true)
fails=$(grep -Ec '^(FAIL|--- FAIL)' "$LOG" || true)
rm -rf "$FH" "$GTMP"
rm -f "$LOG"
test "$rc" -eq 0
test "$oks" -eq 1
test "$fails" -eq 0
echo "ARCHITECTURE_TEST_OK"
```

### Step 3: 真实浏览器验证（强制 CSP，fake 模型；executor 必跑）

先跑完 Step 1–2 的 Go 门禁再做浏览器验证。两步**串行**执行（不要同时跑两套网关/浏览器，避免 CPU 与端口抖动）。两套脚本都只用 fake provider，绝不设置 `FOREBRAIN_E2E_REAL_LLM=1`，绝不跑 `make ui`，绝不写 worktree 的 `pkg/gateway/dist`（UI 都构建到 scratch `--outDir` 并由 `FOREBRAIN_STATIC_DIST` 指过去）。

#### 3A. Part A（修后）：官方 fake-model `web_e2e.sh` 与 Step 0 基线做 SAME-SET 对比

在 Step 2 全部 Go 门通过后运行。命令、环境、spec 列表与 Step 0 完全相同（复用 Step 0 写入 `$STATE_DIR` 的 `extract_e2e.py` 与 `run_official_capture.sh`，`.rc` 同样经 `.tmp`+`mv` 原子写入）。先确认 Step 0 的 `base.rc` 已存在且基线进程已结束，再跑修后 capture。

官方脚本行为核对（均逐字读自 `scripts/acceptance/web_e2e.sh`）：
- `:26-40`：`WORK` 取 `FOREBRAIN_E2E_WORK`，端口取 `FOREBRAIN_E2E_GW_PORT`/`FOREBRAIN_E2E_LLM_PORT`/`FOREBRAIN_E2E_PROXY_PORT`，`SPEC` 取 `FOREBRAIN_E2E_SPEC`，`REAL_LLM="${FOREBRAIN_E2E_REAL_LLM:-0}"`。
- `:51-60`：先校验每个 `FOREBRAIN_E2E_SPEC` glob 存在（`compgen -G`），拼写错误立即 `die`（防假绿）。
- `:70-79`：脚本自己设置 `PKG_CONFIG_PATH`、`CGO_CFLAGS` 并 `unset CGO_LDFLAGS`；`:126` 的 `fetch-libtokenizers.sh` 因 `.version` 等于 `go.mod` 的 `v1.27.0` 直接 no-op，不联网。
- `:127,130`：二进制 `CGO_ENABLED=1 go build -tags fts5 -o "$BIN" ./cmd/forebrain` 与 UI `corepack pnpm build --outDir "$WEBUI" --emptyOutDir` 都输出到 `$WORK` scratch 目录（不碰 worktree 的 `pkg/gateway/dist`、不跑 `make ui`），`:135-136` 跑 `install-dictionary.sh`/`install-assets.sh`（`assets/fonts/*.otf` 已由 Bootstrap 备好）。
- `:211`：fake provider `python3 "$REPO/scripts/acceptance/fake_provider.py" reply "$LLM_PORT" E2E_REPLY_OK`；`:248-263` 用 `.forebrain/skills/run-forebrain/model_seed.sh` 预种 `deepseek deepseek-v4-flash` 等模型行（key 走 stdin）。
- `:268-271`：网关以 `FOREBRAIN_HOME`、`FOREBRAIN_GATEWAY_TOKEN`、`FOREBRAIN_STATIC_DIST="$WEBUI"` 启动；`:305` `gateway status` 内部断言 `'ok (HTTP 200)'`，全绿时 `:310` 打印 `web e2e: PASS`。有测试失败时 `web_e2e.sh` 非零退出（通常 1），其 `:90-102` `EXIT` trap 仍会杀掉 `GW_PID`/`LLM_PID`/`PROXY_PID` 并做按 `$BIN`/`LLM_PORT` 隔离的 `kill_stale`。

先运行修后 launch 块一次：

```bash
# plan573: e2e-after-launch
set -eu
STATE_DIR="/private/tmp/fb-573-state-$(basename "$PWD")"
test -d "$STATE_DIR"
test -f "$STATE_DIR/base.rc"
test -f "$STATE_DIR/base.fails"
test -f "$STATE_DIR/extract_e2e.py"
test -x "$STATE_DIR/run_official_capture.sh"
test -x scripts/acceptance/web_e2e.sh
/bin/sh -n "$STATE_DIR/run_official_capture.sh"
python3 -c 'import ast,sys;ast.parse(open(sys.argv[1]).read())' "$STATE_DIR/extract_e2e.py"
rm -f "$STATE_DIR/after.rc" "$STATE_DIR/after.rc.tmp"
REPO_ROOT="$(pwd -P)"
nohup /bin/sh "$STATE_DIR/run_official_capture.sh" "$STATE_DIR" "$REPO_ROOT" after > "$STATE_DIR/after.wrapper.out" 2>&1 &
echo $! > "$STATE_DIR/after.pid"
echo "E2E_AFTER_LAUNCHED PID=$(cat "$STATE_DIR/after.pid") STATE_DIR=$STATE_DIR"
```

再运行修后 poll 块（每次前台最多等 140s；若输出 `E2E_AFTER_STILL_RUNNING`，原样重复同一 poll 块直到 `E2E_AFTER_CAPTURED`）：

```bash
# plan573: e2e-after-poll
set -eu
STATE_DIR="/private/tmp/fb-573-state-$(basename "$PWD")"
TAG=after
test -d "$STATE_DIR"
for _ in $(seq 1 28); do
  if [ -f "$STATE_DIR/$TAG.rc" ]; then break; fi
  sleep 5
done
if [ ! -f "$STATE_DIR/$TAG.rc" ]; then
  pid="$(cat "$STATE_DIR/$TAG.pid")"
  if ! kill -0 "$pid" 2>/dev/null; then
    echo "E2E_AFTER_LAUNCHER_EXITED_WITHOUT_RC"
    tail -n 60 "$STATE_DIR/$TAG.log" || true
    exit 1
  fi
  echo "E2E_AFTER_STILL_RUNNING re-run this same poll block"
  tail -n 15 "$STATE_DIR/$TAG.log" 2>/dev/null || true
  exit 0
fi
rc="$(cat "$STATE_DIR/$TAG.rc")"
case "$rc" in ''|*[!0-9]*) echo "non-numeric rc: $rc" >&2; exit 1 ;; esac
test -f "$STATE_DIR/$TAG.fails"
test -f "$STATE_DIR/$TAG.stats"
test -f "$STATE_DIR/$TAG.csp"
echo "E2E_AFTER_RC=$rc"
cat "$STATE_DIR/$TAG.stats"
cat "$STATE_DIR/$TAG.fails" || true
echo "AFTER_CSP_LINES=$(wc -l < "$STATE_DIR/$TAG.csp" | tr -d ' ')"
if [ "$rc" -ge 2 ]; then
  echo "capture/extract or build-level failure rc=$rc" >&2
  tail -n 60 "$STATE_DIR/$TAG.log" >&2 || true
  cat "$STATE_DIR/after.wrapper.out" >&2 || true
  exit 1
fi
echo "E2E_AFTER_CAPTURED rc=$rc"
```

然后运行 SAME-SET 对比块（`# plan573: e2e-sameset-compare`）——必须输出 `STEP3A_E2E_SAMESET_OK` 且 exit 0：

```bash
# plan573: e2e-sameset-compare
set -eu
STATE_DIR="/private/tmp/fb-573-state-$(basename "$PWD")"
test -f "$STATE_DIR/base.rc"
test -f "$STATE_DIR/after.rc"
base_rc="$(cat "$STATE_DIR/base.rc")"
after_rc="$(cat "$STATE_DIR/after.rc")"
test "$after_rc" = "$base_rc"
diff -u "$STATE_DIR/base.fails" "$STATE_DIR/after.fails"
bf=$(sed -n 's/^n_failed=//p' "$STATE_DIR/base.stats")
bp=$(sed -n 's/^n_passed=//p' "$STATE_DIR/base.stats")
bt=$(sed -n 's/^total=//p' "$STATE_DIR/base.stats")
af=$(sed -n 's/^n_failed=//p' "$STATE_DIR/after.stats")
ap=$(sed -n 's/^n_passed=//p' "$STATE_DIR/after.stats")
at=$(sed -n 's/^total=//p' "$STATE_DIR/after.stats")
test "$bt" = "10"
test "$at" = "10"
test "$af" = "$bf"
test "$ap" = "$bp"
test "$bt" -eq "$((bp + bf))"
test "$at" -eq "$((ap + af))"
test "$(wc -l < "$STATE_DIR/base.fails" | tr -d ' ')" -eq "$bf"
test "$(wc -l < "$STATE_DIR/after.fails" | tr -d ' ')" -eq "$af"
if [ "$base_rc" = "0" ]; then
  test "$af" -eq 0
  test ! -s "$STATE_DIR/after.fails"
  grep -F '10 passed' "$STATE_DIR/after.log" > /dev/null
  grep -F 'web e2e: PASS' "$STATE_DIR/after.log" > /dev/null
fi
base_csp=$(wc -l < "$STATE_DIR/base.csp" | tr -d ' ')
after_csp=$(wc -l < "$STATE_DIR/after.csp" | tr -d ' ')
test "$after_csp" -le "$base_csp"
test "$(grep -c 'build failed' "$STATE_DIR/after.log" || true)" -eq 0
test -z "$(git status --porcelain -- pkg/gateway/dist)"
echo "STEP3A_E2E_SAMESET_OK base_rc=$base_rc after_rc=$after_rc base_failed=$bf after_failed=$af base_passed=$bp after_passed=$ap total=$at base_csp=$base_csp after_csp=$after_csp"
```

在报告中如实写明基线与修后的 `rc`、`n_failed`/`n_passed`、失败测试列表（若与 Step 0 基线一致为 `e2e/artifacts.spec.ts:97:1 › ...`，明确标注它是已在基线证实的 `ArtifactCard.vue` 文案漂移既有失败、Out of scope 未修）以及两侧 CSP grep 行数。`$STATE_DIR` 留到 Done 的检查全部通过后再清理。

#### 3B. Part B：自建隔离真实 Chrome CSP 探针（0 CSP 违规 + Shiki WASM + WS 聊天 + 严格头断言 + 反套框）

为什么 Part A 不够：官方 spec 不收集全局 CSP console 违规、不断言响应头，也不故意用严格 `img-src` 策略验证代码块高亮。Part B 在与 worktree 完全无关的 scratch home 与 scratch 端口上起一个真实 `gateway start` 并用真实 Chrome（`channel: 'chrome'` → `/Applications/Google Chrome.app/Contents/MacOS/Google Chrome` → Playwright bundled chromium 三级回退）验证：

- 隔离环境：`FOREBRAIN_HOME` 为 `mktemp -d`（不继承 ambient `FOREBRAIN_HOME`），`auth.mode: token` + `token: ${FOREBRAIN_GATEWAY_TOKEN}`（随机 `openssl rand -hex 32` token，进程环境注入），`FOREBRAIN_YOLO=1`，`FOREBRAIN_STATIC_DIST` 指向 scratch `$WEBUI`，隔离 `FOREBRAIN_PEERS_DIR`/`FOREBRAIN_PEER_SOCKET_DIR`。
- 构建命令逐字抄自 `web_e2e.sh:127,130`（`CGO_ENABLED=1 go build -tags fts5 -o "$BIN" ./cmd/forebrain` 与 `corepack pnpm build --outDir "$WEBUI" --emptyOutDir`，环境同 `web_e2e.sh:70-79`），二进制与 UI 全在 `$WORK` scratch 目录；`model_seed.sh` 调用逐字按 `web_e2e.sh:247-255`。
- fake 模型回复带代码块：`fake_provider.py` 的 `reply` 模式把第 3 个参数 `TEXT` 原样作为 `delta.content` 发出（`fake_provider.py:19,150`，已核对源码；普通 prompt 不含 `[[e2e:...]]` 标记，直接落到 `:150` 原样回包）。本探针传 `TEXT` 为 `E2E_REPLY_OK` 空行加 ` ```go ` 代码块 `func main() {}`，先在 live 会话里发消息验证 `/ws/chat` 收发与 `E2E_REPLY_OK` 出现，再按 `code-theme.spec.ts:45-48` 的重载路径打开会话等 `.shiki` 可见并断言含 `func main()`——**真实证明 `script-src 'self' 'wasm-unsafe-eval'` 下 Shiki WASM 编译与高亮成功**。
- **探针页面不加载任何外部图片**：fake 回复不含任何图片 URL，`verify.cjs` 断言主页面 `externalRequests`（非同源 http/https 请求）为 `[]`；跨源套框负例用独立 `attackerPage` 的 `page.route` 本地 fulfill `http://attacker.invalid/` HTML（不产生外部网络请求），验证外源 `<iframe>` 嵌 `/` 被拒（以已提交子 frame URL 判定：子 frame 落在 `chrome-error://`/`about:blank` 错误页而非网关 URL 且 `childFrames` 非空——headless Chrome 可能不向 `console` 事件发拒载文本，故不依赖日志字符串作判据；若输出了 `Refused to`/`X-Frame-Options` 日志也记入 `attackerRefusalLogs` 诊断字段）。该负例在独立 context/page 上跑，其日志与 frame 列表不计入主页面 0 CSP 违规统计。
- 收集主页面 `type === 'error'` 且匹配 CSP/`Refused to` 的 console 消息与 `pageerror`：断言 `cspErrors` 为 `[]`、`pageErrors` 为 `[]`、`content-security-policy-report-only` 恒为空。
- HTTP 头断言（Node 全局 `fetch`，带/不带 `Authorization: Bearer <token>`）：`/`（200）、实际 JS asset（200）带齐 `nosniff`、`DENY`、`no-referrer`、完整 `controlPlaneCSP`（含 `default-src 'self'`、`script-src 'self' 'wasm-unsafe-eval'`、精确 `img-src 'self' data: blob:;` 且按 `;` 解析出的 `img-src` 值恰为 `'self' data: blob:` 不含 `https:`、`frame-ancestors 'none'`）；4 个 inline preview URL 形状带 `SAMEORIGIN` + `frame-ancestors 'self'` + `nosniff`；`disposition=attachment` 负例与非 inline 负例、`/api/chat/sessions` 401 都是 `DENY` + `frame-ancestors 'none'`。
- 有界与清理：`ctx.setDefaultTimeout(30000)`、`verify.cjs` 自带 180s 全局 watchdog（超时 `process.exit(2)`）并在 `main()` 的 `finally` 关闭 browser；`run_probe.sh` 注册合并的 `EXIT` trap（先 `cleanup` 杀 `LLM_PID`/`GW_PID` 并 `rm -rf` scratch `$WORK`，再通过 `$RUN_DIR/probe.rc.tmp` + `mv -f` **原子写入 `probe.rc`** 并 `exit "$code"` 保留原退出码；同时注册 HUP/INT/TERM），保留 `$RUN_DIR` 下的 `probe.log`、`probe-summary.json` 与 `session-shiki.png` 供你复核后再跑清理块。

运行下面 launch 块（几秒返回，后台跑构建与探针）：

```bash
# plan573: csp-probe-launch
set -eu
RUN_DIR="$(mktemp -d "${TMPDIR:-/tmp}/plan573-csp-probe.XXXXXX")"
cat > "$RUN_DIR/run_probe.sh" <<'PROBE_SH'
#!/bin/sh
set -eu
RUN_DIR="$1"
REPO_ROOT="$2"
cd "$REPO_ROOT"

test -x scripts/acceptance/fake_provider.py
test -x scripts/install-dictionary.sh
test -x scripts/install-assets.sh
test -x .forebrain/skills/run-forebrain/model_seed.sh
test -f frontend/package.json
PDFIUM_DIR="$REPO_ROOT/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
test -f "$PDFIUM_DIR/pdfium.pc"
test -f "$REPO_ROOT/third_party/libtokenizers/$(go env GOOS)_$(go env GOARCH)/libtokenizers.a"

export CGO_ENABLED=1
export PKG_CONFIG_PATH="$PDFIUM_DIR"
export CGO_CFLAGS="-I$PDFIUM_DIR/include"
unset CGO_LDFLAGS

free_port() {
  python3 -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1]);s.close()'
}
GW_PORT="$(free_port)"
LLM_PORT="$(free_port)"
while [ "$LLM_PORT" = "$GW_PORT" ]; do LLM_PORT="$(free_port)"; done

GW_PID=""
LLM_PID=""
WORK="$(mktemp -d "${TMPDIR:-/tmp}/plan573-csp-work.XXXXXX")"
cleanup() {
  if [ -n "$LLM_PID" ]; then
    kill "$LLM_PID" 2>/dev/null || true
    sleep 0.2
    kill -9 "$LLM_PID" 2>/dev/null || true
    wait "$LLM_PID" 2>/dev/null || true
  fi
  if [ -n "$GW_PID" ]; then
    kill "$GW_PID" 2>/dev/null || true
    sleep 0.5
    kill -9 "$GW_PID" 2>/dev/null || true
    wait "$GW_PID" 2>/dev/null || true
  fi
  if [ -n "$WORK" ] && [ -d "$WORK" ]; then
    rm -rf "$WORK"
  fi
}
finish() {
  code=$?
  cleanup
  printf '%s\n' "$code" > "$RUN_DIR/probe.rc.tmp"
  mv -f "$RUN_DIR/probe.rc.tmp" "$RUN_DIR/probe.rc"
  exit "$code"
}
trap finish EXIT
trap 'exit 1' HUP INT TERM

HOME_DIR="$WORK/home"
PROJ="$WORK/proj"
WEBUI="$WORK/webui"
BIN="$WORK/forebrain"
mkdir -p "$HOME_DIR" "$PROJ" "$WEBUI" "$WORK/peers" "$WORK/socks" "$WORK/gotmp"
export GOTMPDIR="$WORK/gotmp"
git -C "$PROJ" init -q
printf '%s\n' "plan573 csp probe project" > "$PROJ/README.md"

# Build recipes copied verbatim from scripts/acceptance/web_e2e.sh:127-136 (scratch outDir, never make ui).
( cd "$REPO_ROOT" && CGO_ENABLED=1 go build -tags fts5 -o "$BIN" ./cmd/forebrain )
( cd "$REPO_ROOT/frontend" && corepack pnpm build --outDir "$WEBUI" --emptyOutDir )
test -f "$WEBUI/index.html"
"$REPO_ROOT/scripts/install-dictionary.sh" "$WORK"
"$REPO_ROOT/scripts/install-assets.sh" "$WORK"

TOKEN="$(openssl rand -hex 32)"
export FOREBRAIN_GATEWAY_TOKEN="$TOKEN"
export FOREBRAIN_YOLO=1

cat > "$HOME_DIR/forebrain.yaml" <<YAML
gateway:
  http_addr: 127.0.0.1:$GW_PORT
  auth:
    mode: token
    token: \${FOREBRAIN_GATEWAY_TOKEN}
features:
  memories: false
agents:
  defaults:
    enable_subagent: true
  definitions:
    main:
      primary: true
YAML

# Fake provider reply: exact TEXT arg is streamed verbatim by fake_provider.py:150, with a fenced go block for Shiki.
REPLY_TEXT="$(python3 -c 'q = chr(96) * 3; print("E2E_REPLY_OK\n\n" + q + "go\nfunc main() {}\n" + q)')"

( exec python3 "$REPO_ROOT/scripts/acceptance/fake_provider.py" reply "$LLM_PORT" "$REPLY_TEXT" > "$WORK/provider.log" 2>&1 ) &
LLM_PID=$!
i=0
while [ "$i" -lt 50 ]; do
  if grep -q LISTENING "$WORK/provider.log" 2>/dev/null; then break; fi
  if ! kill -0 "$LLM_PID" 2>/dev/null; then break; fi
  sleep 0.1
  i=$((i + 1))
done
grep -q LISTENING "$WORK/provider.log"

# Seed model row before gateway start (web_e2e.sh:247-255).
SEED="$REPO_ROOT/.forebrain/skills/run-forebrain/model_seed.sh"
NOW_MS="$(python3 -c 'import time; print(int(time.time()*1000))')"
printf '%s' "sk-local-fake" | "$SEED" "$BIN" "$HOME_DIR" deepseek deepseek-v4-flash "http://127.0.0.1:$LLM_PORT" e2e-primary "$NOW_MS"

# Start gateway from scratch project cwd (web_e2e.sh:268-271 + FOREBRAIN_YOLO=1 and isolated peer dirs).
( cd "$PROJ" && exec env FAKE_LLM_KEY=sk-local-fake FOREBRAIN_YOLO=1 FOREBRAIN_HOME="$HOME_DIR" \
  FOREBRAIN_GATEWAY_TOKEN="$TOKEN" FOREBRAIN_STATIC_DIST="$WEBUI" \
  FOREBRAIN_PEERS_DIR="$WORK/peers" FOREBRAIN_PEER_SOCKET_DIR="$WORK/socks" \
  "$BIN" gateway start > "$WORK/gateway.out" 2> "$WORK/gateway.err" ) &
GW_PID=$!

i=0
ready=0
while [ "$i" -lt 150 ]; do
  if curl -fsS --max-time 2 "http://127.0.0.1:$GW_PORT/healthz" > /dev/null 2>&1; then
    ready=1
    break
  fi
  if ! kill -0 "$GW_PID" 2>/dev/null; then break; fi
  sleep 0.2
  i=$((i + 1))
done
if [ "$ready" != "1" ]; then
  tail -n 50 "$WORK/gateway.err" >&2 || true
  exit 1
fi

env REPO_ROOT="$REPO_ROOT" BASE_URL="http://127.0.0.1:$GW_PORT" E2E_TOKEN="$TOKEN" \
  PROJ_ROOT="$PROJ" RUN_DIR="$RUN_DIR" node "$RUN_DIR/verify.cjs"
test -s "$RUN_DIR/probe-summary.json"
echo "BROWSER_PROBE=PASS"
PROBE_SH
cat > "$RUN_DIR/verify.cjs" <<'VERIFY_JS'
const assert = require('node:assert/strict')
const fs = require('node:fs')
const path = require('node:path')
const { createRequire } = require('node:module')
const reqFromFrontend = createRequire(path.join(process.env.REPO_ROOT, 'frontend', 'package.json'))
const { chromium } = reqFromFrontend('@playwright/test')

const BASE_URL = process.env.BASE_URL
const TOKEN = process.env.E2E_TOKEN
const PROJ_ROOT = process.env.PROJ_ROOT
const RUN_DIR = process.env.RUN_DIR
const CSP_RE = /Content Security Policy|Content-Security-Policy|Refused to/i
const FRAME_REFUSAL_RE = /Refused to (display|frame)|X-Frame-Options|frame-ancestors/i

const watchdog = setTimeout(() => {
  console.error('VERIFY_WATCHDOG_TIMEOUT')
  process.exit(2)
}, 180000)

function lh(h) {
  const out = {}
  for (const [k, v] of Object.entries(h)) out[k.toLowerCase()] = v
  return out
}

function imgSrcDirective(csp) {
  for (const part of String(csp || '').split(';')) {
    const d = part.trim()
    if (d.startsWith('img-src ')) return d.slice('img-src '.length).trim()
  }
  return ''
}

function assertDefaultHeaders(h, label) {
  assert.equal(h['x-content-type-options'], 'nosniff', label + ' nosniff')
  assert.equal(h['x-frame-options'], 'DENY', label + ' xfo')
  assert.equal(h['referrer-policy'], 'no-referrer', label + ' referrer')
  const csp = h['content-security-policy'] || ''
  assert.ok(csp.includes("default-src 'self'"), label + ' default-src: ' + csp)
  assert.ok(csp.includes("script-src 'self' 'wasm-unsafe-eval'"), label + ' script-src: ' + csp)
  assert.ok(csp.includes("img-src 'self' data: blob:;"), label + ' img-src exact: ' + csp)
  assert.equal(imgSrcDirective(csp), "'self' data: blob:", label + ' img-src parsed')
  assert.ok(!imgSrcDirective(csp).includes('https:'), label + ' img-src has https')
  assert.ok(csp.includes("frame-ancestors 'none'"), label + ' frame-ancestors: ' + csp)
  assert.equal(h['content-security-policy-report-only'] || '', '', label + ' report-only must be absent')
}

async function launchBrowser() {
  const attempts = [
    { channel: process.env.E2E_BROWSER_CHANNEL || 'chrome', headless: true },
    { executablePath: '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', headless: true },
    { headless: true },
  ]
  let lastErr
  for (const opts of attempts) {
    try {
      return await chromium.launch(opts)
    } catch (e) {
      lastErr = e
    }
  }
  throw lastErr
}

async function signInLikeSupport(page) {
  // Proven one-click link sign-in flow from frontend/e2e/support.ts signIn().
  await page.goto('/login#token=' + encodeURIComponent(TOKEN))
  try {
    await page.waitForURL((url) => !url.pathname.endsWith('/login'), { timeout: 15000 })
  } catch (_) {
    await page.reload({ waitUntil: 'load' })
    await page.waitForURL((url) => !url.pathname.endsWith('/login'), { timeout: 15000 })
  }
  await page.waitForLoadState('networkidle')
}

async function main() {
  let browser
  try {
    browser = await launchBrowser()
    const ctx = await browser.newContext({ baseURL: BASE_URL, viewport: { width: 1440, height: 900 } })
    ctx.setDefaultTimeout(30000)
    const page = await ctx.newPage()
    const cspErrors = []
    const consoleErrors = []
    const pageErrors = []
    const wsUrls = []
    const externalRequests = []
    const baseOrigin = new URL(BASE_URL).origin
    page.on('console', (m) => {
      if (m.type() === 'error') {
        consoleErrors.push(m.text())
        if (CSP_RE.test(m.text())) cspErrors.push(m.text())
      }
    })
    page.on('pageerror', (e) => pageErrors.push(e.message))
    page.on('websocket', (ws) => wsUrls.push(ws.url()))
    page.on('request', (req) => {
      const u = req.url()
      if (u.startsWith('http://') || u.startsWith('https://')) {
        if (new URL(u).origin !== baseOrigin) externalRequests.push(u)
      }
    })

    // 1. SPA /login document headers and login form render under enforced CSP.
    const loginResp = await page.goto(BASE_URL + '/login', { waitUntil: 'networkidle' })
    assert.ok(loginResp, 'login response missing')
    assert.equal(loginResp.status(), 200)
    assertDefaultHeaders(lh(await loginResp.allHeaders()), '/login document')
    await page.waitForSelector('#gateway-token', { timeout: 15000 })

    // 2. Proven sign-in flow (HttpOnly session cookie).
    await signInLikeSupport(page)

    // 3. Seed project + session via cookie-authenticated page.request (support.ts recipe).
    const pRes = await page.request.post('/api/v1/projects', { data: { name: 'csp-probe', root: PROJ_ROOT, trust: true } })
    let projectId = ''
    if (pRes.status() === 409) projectId = String(((await pRes.json()).project || {}).id || '')
    else if (pRes.ok()) projectId = String((await pRes.json()).id)
    assert.ok(projectId, 'project seed failed: ' + pRes.status())
    const sRes = await page.request.post('/api/chat/sessions', { data: { project_id: projectId } })
    assert.ok(sRes.ok(), 'session seed failed: ' + sRes.status())
    const sessionId = String((await sRes.json()).id)

    // 4. Live chat over /ws/chat: fake provider emits E2E_REPLY_OK + a fenced go code block.
    await page.goto(BASE_URL + '/?session=' + encodeURIComponent(sessionId), { waitUntil: 'networkidle' })
    await page.waitForSelector('textarea')
    await page.fill('textarea', 'ping from csp probe')
    await page.press('textarea', 'Enter')
    await page.waitForFunction(() => document.body.innerText.includes('E2E_REPLY_OK'), undefined, { timeout: 60000 })
    assert.ok(wsUrls.some((u) => u.includes('/ws/chat')), 'no /ws/chat websocket observed: ' + JSON.stringify(wsUrls))

    // 5. Reload session (code-theme.spec.ts proven render path) and assert Shiki WASM highlighted DOM.
    await page.goto(BASE_URL + '/?session=' + encodeURIComponent(sessionId), { waitUntil: 'networkidle' })
    await page.locator('.shiki').first().waitFor({ state: 'visible', timeout: 30000 })
    const shikiText = await page.locator('.shiki').first().evaluate((el) => el.textContent || '')
    assert.ok(shikiText.includes('func main()'), 'shiki block missing highlighted code: ' + shikiText)

    await page.screenshot({ path: path.join(RUN_DIR, 'session-shiki.png'), fullPage: false })

    // 6. HTTP header assertions on real server responses (Node fetch with Bearer token).
    const authHeaders = { Authorization: 'Bearer ' + TOKEN }
    const rootRes = await fetch(BASE_URL + '/', { headers: authHeaders })
    assert.equal(rootRes.status, 200)
    assertDefaultHeaders(lh(Object.fromEntries(rootRes.headers.entries())), 'GET / fetch')
    await rootRes.text()

    const assetSrc = await page.evaluate(() => {
      const s = Array.from(document.querySelectorAll('script[src]')).map((el) => el.getAttribute('src')).find((x) => x && x.includes('/assets/'))
      return s || ''
    })
    assert.ok(assetSrc, 'no script[src] /assets/ found on loaded page')
    const aRes = await fetch(new URL(assetSrc, BASE_URL).href, { headers: authHeaders })
    assertDefaultHeaders(lh(Object.fromEntries(aRes.headers.entries())), 'JS asset fetch ' + assetSrc)
    await aRes.text()

    const previewPaths = [
      `/api/chat/sessions/${sessionId}/artifacts/no-such-artifact/content?disposition=inline`,
      `/api/chat/sessions/${sessionId}/artifacts/no-such-artifact/preview.pdf`,
      `/api/chat/sessions/${sessionId}/messages/1/attachments/0?disposition=inline`,
      `/api/files/no-such-file/download?disposition=inline`,
    ]
    const previewResults = []
    for (const p of previewPaths) {
      const r = await fetch(BASE_URL + p, { headers: authHeaders })
      await r.text()
      const h = lh(Object.fromEntries(r.headers.entries()))
      assert.equal(h['x-frame-options'], 'SAMEORIGIN', p + ' xfo got ' + h['x-frame-options'])
      assert.ok((h['content-security-policy'] || '').includes("frame-ancestors 'self'"), p + ' csp got ' + h['content-security-policy'])
      assert.equal(h['x-content-type-options'], 'nosniff', p + ' nosniff')
      assert.equal(h['referrer-policy'], 'no-referrer', p + ' referrer')
      assert.equal(h['content-security-policy-report-only'] || '', '', p + ' report-only')
      previewResults.push({ path: p, status: r.status, xfo: h['x-frame-options'] })
    }
    const attachmentDisp = await fetch(BASE_URL + '/api/files/no-such-file/download?disposition=attachment', { headers: authHeaders })
    await attachmentDisp.text()
    assertDefaultHeaders(lh(Object.fromEntries(attachmentDisp.headers.entries())), 'disposition=attachment negative')

    const anon401 = await fetch(BASE_URL + '/api/chat/sessions')
    assert.equal(anon401.status, 401)
    await anon401.text()
    assertDefaultHeaders(lh(Object.fromEntries(anon401.headers.entries())), 'anon API 401')

    await page.waitForTimeout(500)
    assert.deepEqual(cspErrors, [], 'main-page CSP violations: ' + JSON.stringify(cspErrors))
    assert.deepEqual(pageErrors, [], 'main-page pageerrors: ' + JSON.stringify(pageErrors))
    assert.deepEqual(externalRequests, [], 'main page made external http(s) requests: ' + JSON.stringify(externalRequests))

    const summary = {
      cspViolations: cspErrors.slice(),
      pageErrors: pageErrors.slice(),
      nonCspConsoleErrors: consoleErrors.slice(),
      wsUrls,
      shikiText: shikiText.slice(0, 200),
      jsAssetChecked: assetSrc,
      previewHeaders: previewResults,
      externalRequests: externalRequests.slice(),
      strictImgSrc: "'self' data: blob:",
    }

    // 7. Cross-origin framing negative test on a SEPARATE context/page (local route fulfill, no external network).
    const attackerCtx = await browser.newContext()
    try {
      const attackerPage = await attackerCtx.newPage()
      const attackerLogs = []
      attackerPage.on('console', (m) => attackerLogs.push(m.text()))
      await attackerPage.route('http://attacker.invalid/', (route) => route.fulfill({
        status: 200,
        contentType: 'text/html',
        body: '<!doctype html><title>frame-test</title><iframe src="' + BASE_URL + '/" style="width:800px;height:600px"></iframe>',
      }))
      await attackerPage.goto('http://attacker.invalid/', { waitUntil: 'load' })
      for (let i = 0; i < 50; i++) {
        if (attackerLogs.some((t) => FRAME_REFUSAL_RE.test(t))) break
        await attackerPage.waitForTimeout(200)
      }
      const refusalLogs = attackerLogs.filter((t) => FRAME_REFUSAL_RE.test(t))
      const allFrames = attackerPage.frames()
      const childFrames = allFrames.filter((f) => f !== attackerPage.mainFrame())
      const frameUrls = allFrames.map((f) => f.url())
      const framedGateway = childFrames.some((f) => f.url().startsWith(BASE_URL))
      const errorOrBlankChild = childFrames.some((f) => f.url() === 'about:blank' || f.url().startsWith('chrome-error://'))
      // Headless Chrome may omit console text for blocked frames; committed child frame URL is authoritative.
      summary.crossOriginFramingBlocked = !framedGateway && errorOrBlankChild && childFrames.length > 0
      summary.attackerRefusalLogs = refusalLogs
      summary.attackerFrameUrls = frameUrls
      assert.ok(summary.crossOriginFramingBlocked, 'cross-origin framing not blocked: logs=' + JSON.stringify(attackerLogs) + ' frames=' + JSON.stringify(frameUrls))
    } finally {
      await attackerCtx.close()
    }

    fs.writeFileSync(path.join(RUN_DIR, 'probe-summary.json'), JSON.stringify(summary, null, 2))
    console.log(JSON.stringify(summary, null, 2))
    console.log('CSP_PROBE=PASS csp_violations=0')
  } finally {
    if (browser) await browser.close()
  }
}

main().then(() => {
  clearTimeout(watchdog)
  process.exit(0)
}).catch((e) => {
  clearTimeout(watchdog)
  console.error(e)
  process.exit(1)
})
VERIFY_JS
chmod +x "$RUN_DIR/run_probe.sh"
/bin/sh -n "$RUN_DIR/run_probe.sh"
node --check "$RUN_DIR/verify.cjs"
REPO_ROOT="$(pwd -P)"
node -e 'const path=require("node:path");const{createRequire}=require("node:module");const r=createRequire(path.join(process.argv[1],"frontend","package.json"));const pw=r("@playwright/test");if(typeof pw.chromium.launch!=="function")process.exit(1);console.log("PLAYWRIGHT_RESOLVE_OK");' "$REPO_ROOT"
printf '%s\n' "$RUN_DIR" > "${TMPDIR:-/tmp}/plan573-csp-probe-dir"
nohup /bin/sh "$RUN_DIR/run_probe.sh" "$RUN_DIR" "$REPO_ROOT" > "$RUN_DIR/probe.log" 2>&1 &
echo $! > "$RUN_DIR/launcher.pid"
echo "CSP_PROBE_LAUNCHED PID=$(cat "$RUN_DIR/launcher.pid") RUN_DIR=$RUN_DIR"
```

再运行下面 poll 块（每次前台最多等 140s；若输出 `PROBE_STILL_RUNNING`，原样重复运行同一 poll 块直到 `CSP_PROBE_VERIFIED` 或失败非零退出）：

```bash
# plan573: csp-probe-poll
set -eu
PTR="${TMPDIR:-/tmp}/plan573-csp-probe-dir"
test -f "$PTR"
RUN_DIR="$(cat "$PTR")"
test -n "$RUN_DIR"
test -d "$RUN_DIR"
for _ in $(seq 1 28); do
  if [ -f "$RUN_DIR/probe.rc" ]; then break; fi
  sleep 5
done
if [ ! -f "$RUN_DIR/probe.rc" ]; then
  pid="$(cat "$RUN_DIR/launcher.pid")"
  if ! kill -0 "$pid" 2>/dev/null; then
    echo "PROBE_LAUNCHER_EXITED_WITHOUT_RC"
    tail -n 60 "$RUN_DIR/probe.log" || true
    exit 1
  fi
  echo "PROBE_STILL_RUNNING re-run this same poll block"
  tail -n 15 "$RUN_DIR/probe.log" 2>/dev/null || true
  exit 0
fi
rc="$(cat "$RUN_DIR/probe.rc")"
echo "PROBE_RC=$rc"
tail -n 80 "$RUN_DIR/probe.log"
test "$rc" = "0"
grep -F 'CSP_PROBE=PASS csp_violations=0' "$RUN_DIR/probe.log" > /dev/null
grep -F 'BROWSER_PROBE=PASS' "$RUN_DIR/probe.log" > /dev/null
test -s "$RUN_DIR/probe-summary.json"
test -s "$RUN_DIR/session-shiki.png"
echo "CSP_PROBE_VERIFIED RUN_DIR=$RUN_DIR"
```

看到 `CSP_PROBE_VERIFIED` 后，在跑清理前：
1. 用 `read_file` 打开日志打印的 `$RUN_DIR/probe-summary.json`，确认 `cspViolations: []`、`pageErrors: []`、`externalRequests: []`、`crossOriginFramingBlocked: true`、`wsUrls` 含 `/ws/chat`、`shikiText` 含 `func main()`、`previewHeaders` 4 条全部 `xfo: "SAMEORIGIN"`、`strictImgSrc` 为 `'self' data: blob:`。
2. 用 `read_file` 打开 `$RUN_DIR/session-shiki.png` **目检截图**，确认页面正常渲染了对话与语法高亮代码块（不是只看 DOM 文本推断）。
3. 把 `cspViolations` 条数（预期 **0**）、`pageErrors` 条数（预期 **0**）、截图检查结论与 `probe-summary.json` 路径写进执行报告。

#### 3C. 清理 Part B 探针 scratch 目录（Part A 状态目录留到 Done 对比全过后清理）

Part B 的 `probe-summary.json` 与 `session-shiki.png` 复核完成后，运行下面块删除 Part B 的 `RUN_DIR` 与指针文件（路径经 `pwd -P` 规范化后做 `${TMPDIR:-/tmp}/plan573-*` 前缀白名单校验，兼容 macOS `TMPDIR` 尾斜杠）。Part B 子进程在 `run_probe.sh` 的 `EXIT` trap 中已停止；Part A（Step 0 / Step 3A）的 `$STATE_DIR` 保留到 Done 所有检查通过后由 `# plan573: e2e-sameset-cleanup` 删除：

```bash
# plan573: browser-cleanup
set -eu
TMP_ROOT="$(cd "${TMPDIR:-/tmp}" && pwd -P)"
ptr="$TMP_ROOT/plan573-csp-probe-dir"
if [ -f "$ptr" ]; then
  d="$(cat "$ptr")"
  if [ -n "$d" ] && [ -d "$d" ]; then
    d_real="$(cd "$d" && pwd -P)"
    case "$d_real" in
      "$TMP_ROOT"/plan573-*)
        rm -rf "$d_real"
        ;;
      *)
        echo "refuse to remove unexpected dir: $d_real" >&2
        exit 1
        ;;
    esac
  fi
  rm -f "$ptr"
fi
echo "BROWSER_CLEANUP_OK"
```

### Step 4: 提交（单一逻辑提交）

确认 Step 2 全部 Go 门、Step 3A SAME-SET 对比（`STEP3A_E2E_SAMESET_OK`）与 Step 3B 探针（`CSP_PROBE_VERIFIED` 且截图/JSON 已复核）均已通过，且 Part B `browser-cleanup` 已清理后，运行下面提交块。Step 0 / Step 3A 的 `$STATE_DIR` 继续保留到 Done 所有机器检查通过后清理。它会先断言未暂存 tracked diff 恰好是 2 个 in-scope 文件、无未跟踪非忽略文件，再用 `scripts/check-commit-message.sh "$msg"` 校验消息后 `git commit -s -F "$msg"`，并核对 `Signed-off-by: wubin1989 <328454505@qq.com>` 恰好 1 次、`Executed-by` 恰好 1 行。

若你 UI footer 的 Model 显示名与 `qoqo/Kimi-K3.2-Flash@max` 不同，把下面代码块 `EOF` 内 `Executed-by:` 一行与后面 `grep` 字面量里的 `qoqo/Kimi-K3.2-Flash@max` 同步改成你 UI footer 的显示名（绝不用内部 id `kmodel`）。

```bash
# plan573: commit
set -eu
want=$(printf '%s\n' pkg/gateway/controlplane.go pkg/gateway/controlplane_test.go | LC_ALL=C sort)
test "$(git diff --name-only | LC_ALL=C sort)" = "$want"
test -z "$(git ls-files --others --exclude-standard)"
test -z "$(gofmt -l pkg/gateway/controlplane.go pkg/gateway/controlplane_test.go)"
msg=$(mktemp /private/tmp/fb-573-commit.XXXXXX)
cat > "$msg" <<'EOF'
fix(gateway): add security headers and log auth scheme only

Why: control-plane and SPA responses lacked CSP, anti-framing, nosniff and referrer headers, and auth-failure logs passed non-Bearer Authorization values through telemetry.RedactLogLine which leaves them intact in event logs.

What: wrap ServeHTTPChain outermost handler in hardenControlPlaneResponses without wrapping ResponseWriter (DENY and frame-ancestors 'none' by default; SAMEORIGIN and frame-ancestors 'self' only on four exact inline-preview GET route shapes; script-src 'self' 'wasm-unsafe-eval' for Shiki WASM; strict img-src 'self' data: blob: without https:), and log fixed auth_scheme enum via gatewayAuthScheme instead of the header value.

Verification:
  - go test -tags fts5 ./pkg/gateway -v -run '^TestControlPlaneSecurityHeadersOnServeHTTPChain$' -count=1 -timeout 120s (CGO_ENABLED=1, PKG_CONFIG_PATH, scratch FOREBRAIN_HOME, scratch GOTMPDIR: 1 top PASS)
  - go test -tags fts5 ./pkg/gateway -v -run '^TestControlPlaneAuthFailureLogsOnlyScheme$' -count=1 -timeout 120s (CGO_ENABLED=1, PKG_CONFIG_PATH, scratch FOREBRAIN_HOME, scratch GOTMPDIR: 1 top PASS)
  - go test -tags fts5 ./pkg/gateway -v -run '^TestHardenControlPlaneResponsesInnerCSPOverride$' -count=1 -timeout 120s (CGO_ENABLED=1, PKG_CONFIG_PATH, scratch FOREBRAIN_HOME, scratch GOTMPDIR: 1 top PASS)
  - go test -tags fts5 ./pkg/gateway -v -run '^TestControlPlane(AuthFailureLogsOnlyScheme|SecurityHeadersOnServeHTTPChain)$' -count=1 -timeout 120s (CGO_ENABLED=1, PKG_CONFIG_PATH, scratch FOREBRAIN_HOME, scratch GOTMPDIR: 2 top PASS)
  - go test -tags fts5 ./pkg/gateway -v -run '^(TestControlPlane.*|TestServeSPA.*|TestStaticSPAHandlers|TestEmbeddedStaticServing)$' -count=1 -timeout 120s (CGO_ENABLED=1, PKG_CONFIG_PATH, scratch FOREBRAIN_HOME, scratch GOTMPDIR: 17 selected, 0 FAIL)
  - go test -tags fts5 ./pkg/telemetry -count=1 -timeout 120s (CGO_ENABLED=1, PKG_CONFIG_PATH, scratch FOREBRAIN_HOME, scratch GOTMPDIR: ok)
  - go test -tags fts5 ./pkg/architecture -count=1 -timeout 120s (CGO_ENABLED=1, PKG_CONFIG_PATH, scratch FOREBRAIN_HOME, scratch GOTMPDIR: ok)
  - go vet -tags fts5 ./pkg/gateway ./pkg/telemetry (CGO_ENABLED=1, PKG_CONFIG_PATH, scratch FOREBRAIN_HOME, scratch GOTMPDIR: exit 0)

Executed-by: qoqo/Kimi-K3.2-Flash@max
EOF
scripts/check-commit-message.sh "$msg"
git add pkg/gateway/controlplane.go pkg/gateway/controlplane_test.go
git commit -s -F "$msg"
body=$(mktemp /private/tmp/fb-573-body.XXXXXX)
git log -1 --format=%B > "$body"
scripts/check-commit-message.sh "$body"
signoff=$(grep -c '^Signed-off-by: wubin1989 <328454505@qq.com>$' "$body" || true)
signoff_all=$(grep -c '^Signed-off-by:' "$body" || true)
exec_line=$(grep -c '^Executed-by: qoqo/Kimi-K3.2-Flash@max$' "$body" || true)
exec_all=$(grep -c '^Executed-by:' "$body" || true)
kmodel_cnt=$(grep -ci 'kmodel' "$body" || true)
rm -f "$msg" "$body"
test "$signoff" -eq 1
test "$signoff_all" -eq 1
test "$exec_line" -eq 1
test "$exec_all" -eq 1
test "$kmodel_cnt" -eq 0
git show --stat --format='%h %s' HEAD
echo "COMMIT_OK $(git rev-parse HEAD)"
```

预期输出 `COMMIT_OK <40-hex sha>` 与 `git show --stat` 只含 `pkg/gateway/controlplane.go` 和 `pkg/gateway/controlplane_test.go` 两个文件。然后运行 `## Done criteria` 中全部机器检查块。

## Test plan

测试**全部且只加在 `pkg/gateway/controlplane_test.go`**，结构模式参照该文件既有 `TestControlPlaneHTTPMiddleware*`（`tokenAuthEnv` + `httptest.NewRecorder`）与 `http_server_test.go` 的 `captureDefaultSlogAt`：

1. `TestControlPlaneSecurityHeadersOnServeHTTPChain`（`s1` 加入，经真实 `ServeHTTPChain` + `NewRestServer` + `s.attachStaticUI`（`fstest.MapFS` 内存文件）+ `Server.Env`）：
   - `DENY` 正例：`GET /`（带/不带 token 均 200）、`GET /assets/app-HASH.js`（200）、`GET /settings`（SPA fallback 200）、`POST /api/resources`（无凭证 401）、`GET /api/does-not-exist`（带 token 404）、`GET /ws/chat`（无凭证非 101 401）：断言 `nosniff`、`no-referrer`、`DENY`、CSP 含 `default-src 'self'`、`script-src 'self' 'wasm-unsafe-eval'`、精确子串 `img-src 'self' data: blob:;`、解析出的 `img-src` 值恰为 `'self' data: blob:` 且不含 `https:`、`frame-ancestors 'none'`、`connect-src 'self' ws: wss:`。
   - 4 种 inline preview GET URL（`content?disposition=inline`、`attachments/0?disposition=inline`、`preview.pdf`、`download?disposition=inline`）：带合法 Bearer token 时经 `serveSPA` `/api` 分支回 404，断言 `SAMEORIGIN`、`CSP == "frame-ancestors 'self'"`（精确等值，外层 preview CSP 无 `default-src`）、`nosniff`、`no-referrer`。
   - 负例全为 `DENY` + `frame-ancestors 'none'`：`disposition=attachment`（附件与消息附件两类）、缺 `disposition` 参数、`/api/files/f1/text?disposition=inline`（非预览路由形状）、多一段路径 `/api/files/a/b/download?disposition=inline` 与 `.../attachments/0/extra?disposition=inline`，以及 `POST /api/files/f1/download?disposition=inline`（405，`Router` method 不匹配语义）。
   - 只调既有符号，预修复行为性 RED；不引用 `hardenControlPlaneResponses`。无 `t.Parallel()`。
2. `TestControlPlaneAuthFailureLogsOnlyScheme`（`s1` 加入）：
   - 经 `ServeHTTPChain` 向 `POST /api/resources` 发 4 个顺序子用例（无 `t.Parallel()`，用 `captureDefaultSlogAt(t, slog.LevelInfo)` 捕获含 access log 在内的日志，断言 `401`）：
     - `Authorization: Bearer wrong-bearer-token-7788` → 含 `auth_scheme=bearer`，不含完整 header 值与 secret 子串 `wrong-bearer-token-7788`。
     - `Authorization: raw-token-without-scheme-9922` → 含 `auth_scheme=other`，不含 `raw-token-without-scheme-9922`。
     - `X-API-Key: wrong-api-key-6633` → 含 `auth_scheme=api-key`，不含 `wrong-api-key-6633`。
     - 无凭证头 → 含 `auth_scheme=none`。
   - 每个子用例同时断言含 `"gateway control plane auth failed"`、不含旧键子串 `"auth="`（`"auth_scheme="` 中 `auth` 后是 `_`，不会误匹配 `"auth="`）。预修复 4 子用例全红 → 父测试 1 个顶层 `--- FAIL`。不直接调 `gatewayAuthScheme`。
3. `TestHardenControlPlaneResponsesInnerCSPOverride`（`s2` 加入）：直接测 `hardenControlPlaneResponses` 包内层 `Set("Content-Security-Policy", "sandbox ...")` 的 handler，断言 `Content-Security-Policy` 值切片恰好只有内层那 1 条（证明 `Set` 覆盖而非 `Add` 交集），且外层 `SAMEORIGIN`/`nosniff`/`no-referrer` 保留。因其名称以 `TestHarden` 开头，不改变 `TestControlPlane.*` 回归计数。
4. 包级门：`pkg/telemetry` 全包 `go test` 全 ok（证明 `RedactLogLine` 及其 `analytics_metadata_test.go` 测试未受影响）；`pkg/architecture` 全包 `go test` 全 ok（无新增 import/跨层依赖/日志 ctx 守卫违规）；`pkg/gateway` 17 个顶层中间件/SPA 回归测试 0 FAIL。
5. 真实浏览器：Step 0 与 Step 3A 官方 `web_e2e.sh` 定向 3 spec 共 10 tests（登录/cookie/WS 聊天/图片上传鉴权/Shiki 颜色/docx 产物预览）做修前/修后 **SAME-SET 基线对比**（失败测试集合与 `rc` 与基线一致、`passed+failed==10`、CSP 行数不增加——当前基线的唯一失败 `artifacts.spec.ts:97` 为既有文案漂移、Out of scope）；Step 3B 真实 Chrome 探针（强制严格 CSP 下 **0** 违规、Shiki WASM 代码块真实高亮、WS 收发、严格 `img-src` 无 `https:`、4 preview `SAMEORIGIN` 与负例 `DENY` 头、跨源套框拒载）。

## Done criteria

以下全部为机器可判定条件（全部满足才算 Done）。依次运行下面自包含检查块（`done-gates` 重跑所有 Go 绿态门；`done-scope` 核对 git 提交与精确 2 文件 scope；全部通过后 `e2e-sameset-cleanup` 清理 Step 0/3A 官方 E2E 状态目录）。

运行 `# plan573: done-gates`：

```bash
# plan573: done-gates
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
GTMP="$(mktemp -d "${TMPDIR:-/tmp}/plan573-gotmp.XXXXXX")"
GTMP="$(cd "$GTMP" && pwd -P)"
FH="$(mktemp -d "${TMPDIR:-/tmp}/plan573-fhome.XXXXXX")"
FH="$(cd "$FH" && pwd -P)"
export GOTMPDIR="$GTMP"
LV="$(mktemp "${TMPDIR:-/tmp}/plan573-dv.XXXXXX")"
LD="$(mktemp "${TMPDIR:-/tmp}/plan573-dd.XXXXXX")"
LI="$(mktemp "${TMPDIR:-/tmp}/plan573-di.XXXXXX")"
LR="$(mktemp "${TMPDIR:-/tmp}/plan573-dr.XXXXXX")"
LT="$(mktemp "${TMPDIR:-/tmp}/plan573-dt.XXXXXX")"
LA="$(mktemp "${TMPDIR:-/tmp}/plan573-da.XXXXXX")"
rc_vet=0
FOREBRAIN_HOME="$FH" go vet -tags fts5 ./pkg/gateway ./pkg/telemetry > "$LV" 2>&1 || rc_vet=$?
rc_d=0
FOREBRAIN_HOME="$FH" go test -tags fts5 ./pkg/gateway -v -run '^TestControlPlane(AuthFailureLogsOnlyScheme|SecurityHeadersOnServeHTTPChain)$' -count=1 -timeout 120s > "$LD" 2>&1 || rc_d=$?
rc_i=0
FOREBRAIN_HOME="$FH" go test -tags fts5 ./pkg/gateway -v -run '^TestHardenControlPlaneResponsesInnerCSPOverride$' -count=1 -timeout 120s > "$LI" 2>&1 || rc_i=$?
rc_r=0
FOREBRAIN_HOME="$FH" go test -tags fts5 ./pkg/gateway -v -run '^(TestControlPlane.*|TestServeSPA.*|TestStaticSPAHandlers|TestEmbeddedStaticServing)$' -count=1 -timeout 120s > "$LR" 2>&1 || rc_r=$?
rc_t=0
FOREBRAIN_HOME="$FH" go test -tags fts5 ./pkg/telemetry -count=1 -timeout 120s > "$LT" 2>&1 || rc_t=$?
rc_a=0
FOREBRAIN_HOME="$FH" go test -tags fts5 ./pkg/architecture -count=1 -timeout 120s > "$LA" 2>&1 || rc_a=$?

r_d=$(grep -Ec '^=== RUN   Test[A-Za-z0-9_]*$' "$LD" || true); p_d=$(grep -c '^--- PASS:' "$LD" || true); f_d=$(grep -c '^--- FAIL:' "$LD" || true)
r_i=$(grep -Ec '^=== RUN   Test[A-Za-z0-9_]*$' "$LI" || true); p_i=$(grep -c '^--- PASS:' "$LI" || true); f_i=$(grep -c '^--- FAIL:' "$LI" || true)
r_r=$(grep -Ec '^=== RUN   Test[A-Za-z0-9_]*$' "$LR" || true); p_r=$(grep -c '^--- PASS:' "$LR" || true); f_r=$(grep -c '^--- FAIL:' "$LR" || true); s_r=$(grep -c '^--- SKIP:' "$LR" || true)
ok_t=$(grep -Ec '^ok[[:space:]]' "$LT" || true); f_t=$(grep -Ec '^(FAIL|--- FAIL)' "$LT" || true)
ok_a=$(grep -Ec '^ok[[:space:]]' "$LA" || true); f_a=$(grep -Ec '^(FAIL|--- FAIL)' "$LA" || true)
n1=$(grep -c 'no tests to run' "$LD" || true); n2=$(grep -c 'no tests to run' "$LI" || true); n3=$(grep -c 'no tests to run' "$LR" || true); notest=$((n1 + n2 + n3))

for f in "$LV" "$LD" "$LI" "$LR" "$LT" "$LA"; do tail -n 4 "$f"; done
fmt_all=$(gofmt -l cmd pkg third_party plugins)
leak_grep=$(grep -rnF 'RedactLogLine(r.Header.Get("Authorization"))' pkg 2>/dev/null || true)
tel_refs=$(grep -Fc 'telemetry.' pkg/gateway/controlplane.go || true)
rm -rf "$FH" "$GTMP"
rm -f "$LV" "$LD" "$LI" "$LR" "$LT" "$LA"

test "$rc_vet" -eq 0
test -z "$fmt_all"
test "$rc_d" -eq 0 && test "$r_d" -eq 2 && test "$p_d" -eq 2 && test "$f_d" -eq 0
test "$rc_i" -eq 0 && test "$r_i" -eq 1 && test "$p_i" -eq 1 && test "$f_i" -eq 0
test "$rc_r" -eq 0 && test "$r_r" -eq 17 && test "$f_r" -eq 0 && test "$((p_r + s_r))" -eq 17
test "$rc_t" -eq 0 && test "$ok_t" -eq 1 && test "$f_t" -eq 0
test "$rc_a" -eq 0 && test "$ok_a" -eq 1 && test "$f_a" -eq 0
test "$notest" -eq 0
test -z "$leak_grep"
test "$tel_refs" -ge 2
test ! -e pkg/telemetry/redact_test.go
echo "DONE_GATES_OK dual_pass=$p_d reg_pass=$p_r reg_skip=$s_r"
```

预期末行 `DONE_GATES_OK dual_pass=2 reg_pass=17 reg_skip=0`（`reg_skip` 为 0 因 Bootstrap 拷入 `dist/index.html`；块断言 `p_r + s_r == 17` 且 `f_r == 0`、`rc == 0`），脚本 exit 0。

先检查下方 `BASE=` 字面值：默认 `80d33f903105b9fcae969b0894229a4426fba302`；若你在顶部 `# plan573: top-drift` 记录的 `START_BASE` 不同，把下面块首行 `BASE=` 改成你记录的完整 40-hex `START_BASE`（不改其他任何行），然后一次性运行：

```bash
# plan573: done-scope
set -eu
BASE=80d33f903105b9fcae969b0894229a4426fba302
case "$BASE" in
  *[!0-9a-f]* | "") echo "BAD_BASE: $BASE" >&2; exit 1 ;;
esac
test "${#BASE}" = "40"
want=$(printf '%s\n' pkg/gateway/controlplane.go pkg/gateway/controlplane_test.go | LC_ALL=C sort)
committed=$(git diff --name-only "$BASE" HEAD | LC_ALL=C sort)
test "$committed" = "$want"
changed=$( { git diff --name-only "$BASE"; git ls-files --others --exclude-standard; } | LC_ALL=C sort -u )
for f in $changed; do
  case "$f" in
    pkg/gateway/controlplane.go|pkg/gateway/controlplane_test.go) ;;
    *) echo "OUT_OF_SCOPE_FILE: $f" >&2; exit 1 ;;
  esac
done
test -z "$(git status --porcelain)"
test -z "$(git diff --name-only "$BASE" HEAD -- plans/)"
test -z "$(git status --porcelain -- plans/)"
test ! -e pkg/telemetry/redact_test.go
test -z "$(git diff --name-only "$BASE" HEAD -- pkg/gateway/http_server.go pkg/telemetry/redact.go pkg/telemetry/redact_test.go pkg/gateway/session_files.go pkg/gateway/files_write.go pkg/mcp/bridge.go)"
test "$(git rev-list --count "$BASE..HEAD")" -eq 1
for sha in $(git rev-list "$BASE..HEAD"); do
  body=$(mktemp /private/tmp/fb-573-scope-body.XXXXXX)
  git log -1 --format=%B "$sha" > "$body"
  scripts/check-commit-message.sh "$body"
  s1=$(grep -c '^Signed-off-by: wubin1989 <328454505@qq.com>$' "$body" || true)
  s2=$(grep -c '^Signed-off-by:' "$body" || true)
  e1=$(grep -c '^Executed-by: qoqo/Kimi-K3.2-Flash@max$' "$body" || true)
  e2=$(grep -c '^Executed-by:' "$body" || true)
  kc=$(grep -ci 'kmodel' "$body" || true)
  rm -f "$body"
  test "$s1" -eq 1
  test "$s2" -eq 1
  test "$e1" -eq 1
  test "$e2" -eq 1
  test "$kc" -eq 0
done
echo "SCOPE_AND_COMMITS_OK"
```

所有 Step 3A/3B 对比均已通过（`STEP3A_E2E_SAMESET_OK` 与 `CSP_PROBE_VERIFIED` 已记录）且上面 `done-gates`/`done-scope` 通过后，最后运行下面块清理 Step 0 / Step 3A 的官方 E2E `$STATE_DIR`（含两侧 scratch `work` 目录与保存的日志/对比文件；运行前先确认无残留进程引用它）：

```bash
# plan573: e2e-sameset-cleanup
set -eu
STATE_DIR="/private/tmp/fb-573-state-$(basename "$PWD")"
test -d "$STATE_DIR"
test -f "$STATE_DIR/base.rc"
test -f "$STATE_DIR/after.rc"
case "$STATE_DIR" in
  /private/tmp/fb-573-state-*) ;;
  *) echo "refuse to remove unexpected state dir: $STATE_DIR" >&2; exit 1 ;;
esac
if pgrep -f "$STATE_DIR" > /dev/null 2>&1; then
  echo "refuse to clean: process still references $STATE_DIR" >&2
  exit 1
fi
rm -rf "$STATE_DIR"
test ! -e "$STATE_DIR"
echo "E2E_SAMESET_CLEANUP_OK"
```

逐项勾选清单（ALL must hold）：

- [ ] `# plan573: top-drift` 在开工前输出 `TOP_DRIFT_OK`（2 文件 vs `002ae1f2` `git diff` 与 `git status --porcelain` 均为空），且 `# plan573: bootstrap` 输出 `BOOTSTRAP_OK` 且内部断言 `git status --porcelain` 为空。
- [ ] `group=s1` 后、`group=s2` 前 `# plan573: s1-red` 已实跑并输出 `S1_RED_CONFIRMED h_rc=1 h_fail=1 a_rc=1 a_fail=1`（两条测试行为性 RED，0 编译错/0 panic；报告里如实记录该红态输出）。
- [ ] `# plan573: s2-green` 输出 `S2_GREEN_CONFIRMED h_pass=1 a_pass=1 inner_pass=1 dual_pass=2`；`# plan573: regression` 输出 `runs=17`、`fail=0`（预期 `REGRESSION_CONFIRMED runs=17 pass=17 skip=0 fail=0`）；`# plan573: vet-gofmt`、`# plan573: telemetry-test`、`# plan573: architecture-test` 分别输出 `VET_GOFMT_OK`、`TELEMETRY_TEST_OK`、`ARCHITECTURE_TEST_OK`。
- [ ] `# plan573: done-gates` 实跑 exit 0 且输出 `DONE_GATES_OK`（`gofmt` 无输出、`go vet` exit 0、双测 2 PASS、内层覆盖测试 1 PASS、回归 17 选中 0 FAIL、`pkg/telemetry` 与 `pkg/architecture` 全包 `ok`、`RedactLogLine` 泄漏模式 0 命中、`redact_test.go` 不存在、`telemetry.` 引用保留）。
- [ ] Step 0 基线捕获输出 `E2E_BASE_CAPTURED`（在 `s1` 之前 pristine 树跑完），Step 3A 修后捕获输出 `E2E_AFTER_CAPTURED` 且 `# plan573: e2e-sameset-compare` 输出 `STEP3A_E2E_SAMESET_OK`（`after_rc == base_rc`、失败集合 `diff` 为空、`n_failed`/`n_passed` 分别相等、两侧 `passed+failed == 10`、`after_csp <= base_csp`、无 `build failed`、`pkg/gateway/dist` 未写入）。全程 fake 模型，未设 `FOREBRAIN_E2E_REAL_LLM=1`、未跑 `make ui`、未改 `frontend/` spec。报告已记录基线与修后的 `rc`/失败列表/通过数（基线既有 `artifacts.spec.ts:97` 漂移已如实说明）。
- [ ] Step 3B 输出 `CSP_PROBE_VERIFIED`，`probe-summary.json` 中 `cspViolations`、`pageErrors`、`externalRequests` 均为空数组（长度 0）、`crossOriginFramingBlocked` 为 `true`、`wsUrls` 含 `/ws/chat`、`shikiText` 含 `func main()`、4 个 `previewHeaders` 全部 `SAMEORIGIN`，且 `session-shiki.png` 已用 `read_file` 目检正常渲染高亮代码块。全部在强制 `Content-Security-Policy` 下完成（无 `Content-Security-Policy-Report-Only`，未自行降级，探针未加载任何外部图片）。
- [ ] `# plan573: browser-cleanup` 已输出 `BROWSER_CLEANUP_OK`（Part B scratch 已删），且 Done 的 `# plan573: e2e-sameset-cleanup` 在全部对比通过后输出 `E2E_SAMESET_CLEANUP_OK`（Step 0/3A `$STATE_DIR` 已删，无残留进程引用它）。
- [ ] `# plan573: commit` 输出 `COMMIT_OK` 与 `git show --stat` 恰好 2 个 in-scope 文件；`# plan573: done-scope`（`BASE` 为开工记录的 40-hex `START_BASE`）exit 0 且输出 `SCOPE_AND_COMMITS_OK`：`"$BASE..HEAD"` 恰好 1 个提交、`git diff --name-only "$BASE" HEAD` 排序后精确等于 `pkg/gateway/controlplane.go` 与 `pkg/gateway/controlplane_test.go`、`git status --porcelain` 完全为空（含 `plans/README.md` 与本计划文件零改动、无任何未跟踪非忽略文件）、`Signed-off-by` 与 `Executed-by` 计数均为 1 且 `kmodel` 计数为 0。
- [ ] `plans/README.md` 与本计划状态行**未由你更新或提交**（advisor-owned；上述 `done-scope` 与干净工作树检查已强制断言）。

## STOP conditions

命中以下任意一条，立即停止并报告（写清编号、原样命令/日志输出、`file:line` 或精确违规清单；不要自行扩大 scope、降级 CSP、删测试或改 `plans/`）：

1. **Drift / 锚点 / 名称预检失败**：`# plan573: top-drift` 非零退出（含 2 个 in-scope 文件相对 `002ae1f2` 有已提交或未提交差异、`002ae1f2..80d33f90` 这 2 文件有差异、`attachmentWantsInline`/`captureDefaultSlogAt`/`tokenAuthEnv`/`ServeHTTPChain` 计数不符、或拟定新符号/测试名已被占用）。若是开工时 `dev` 在 2 文件之外前进但 2 文件相对 `002ae1f2` 仍无差异，`top-drift` 本身不会失败，属正常继续。
2. **网络链拓扑或 token 读取规则漂移**：`ServeHTTPChain` 不再是 `gateway start` 监听链的唯一装配点（`pkg/gateway/serve_run.go` 不再把它装进 `httpSrv.Handler`；注意 `pkg/appserver` 的 stdio JSON-RPC 不走它是已知正常结构，不触发本条），或 `ControlPlaneTokenFromRequest` 的 trim/`bearer ` 规则与 `Current state` 摘录不一致，或最外层挂点无法让 `/`、静态资源、`/api`、`/ws/chat` 401、`/admin` 同时带头。
3. **红态不是干净的行为性 RED**：`group=s1` 需要改 `controlplane_test.go` 以外的文件才能编译，或 `# plan573: s1-red` 出现 `build failed`/`[setup failed]`/`undefined:`/`panic:`、`rc != 1`、顶层 `=== RUN` 计数 != 1、顶层 `^--- FAIL:` 不等于 1（如测试被误改成引用未实现的 `hardenControlPlaneResponses`/`gatewayAuthScheme` 导致编译错）。不要提前写 `s2` 生产代码来“修编译”。
4. **绿态 / 回归 / vet / gofmt / 包级门失败**：`s2-green`（含单测 1/1/1 与双测 `dual_pass=2`）、`regression`（`runs != 17` 或 `f_r != 0`）、`vet-gofmt`、`telemetry-test`、`architecture-test` 或 `done-gates` 任一门未达标。不要用放宽 `-run` 正则、写 `\|`、删断言、改测试名绕过或顺手改测试去适配错误实现来规避。
5. **浏览器 CSP 违规或功能失败（严禁 executor 自行降级 Report-Only）**：
   - 在本计划规定的强制 CSP（严格 `img-src 'self' data: blob:`、`script-src 'self' 'wasm-unsafe-eval'`）下，Step 3B 出现任何主页面 CSP console 违规（`cspErrors` 非空）、`pageErrors` 非空、`content-security-policy-report-only` 非空、外部 http(s) 请求、HTTP 头断言失败（含 preview `SAMEORIGIN` 或普通 `DENY` 不符）、`/ws/chat` 未建立、未收到 `E2E_REPLY_OK`、`.shiki` 未渲染或不含 `func main()`、`crossOriginFramingBlocked` 不为 `true`，或截图目检发现页面/代码块被 CSP 打坏。
   - 此时**立即停止并报告精确的违规指令（directive）、`blockedURI`/资源 URL、console 原文、失败功能与 `$RUN_DIR/probe-summary.json`、`session-shiki.png` 路径**，交由 advisor/owner 决定下一步。**executor 没有任何权限自行切换为 `Content-Security-Policy-Report-Only`**，也不得给 `img-src` 加 `https:`、给 `script-src` 加 `'unsafe-inline'`/`'unsafe-eval'`、或删除 `frame-ancestors`/`X-Frame-Options`。`X-Content-Type-Options`、`Referrer-Policy`、`X-Frame-Options` 始终保持强制。
   - Markdown 外链图片被 `img-src` 拦截本身是有意安全策略，本探针刻意不加载外部图片；不要把“外链图不显示”当作放宽 `img-src` 或改 Report-Only 的理由。
   - Step 3A（或 Step 0 基线）官方 `web_e2e.sh` SAME-SET 门未过：出现 capture/抽取异常 `rc >= 2`、失败集合 `after.fails` 与 `base.fails` 不完全一致（**新增**失败用例、或基线失败消失但伴随 pass 数不符）、`after.rc != base.rc`、`n_failed`/`n_passed` 与基线不等或 `passed+failed != 10`、`base_rc == 0` 而修后非全绿、日志出现 `build failed`、`pkg/gateway/dist` 被写入，或 CSP 行数 `after_csp > base_csp`（新增 CSP `Refused to`/`Content Security Policy` 错误）——命中本条 STOP！报告 `$STATE_DIR/base.log`、`after.log`（以及 `base.wrapper.out`/`after.wrapper.out`）路径与 `diff` 输出。**基线已证实的同一失败（如 `artifacts.spec.ts:97`）本身不触发本条**，但绝不得改用真模型（`FOREBRAIN_E2E_REAL_LLM=1`）或修改 `frontend/` spec/`ArtifactCard.vue` 去凑绿。
6. **需要触碰 Out of scope 文件**：修复需要改 `pkg/gateway/http_server.go`（或 `serveSPA`）、`pkg/gateway/session_files.go`、`pkg/gateway/files_write.go`、`pkg/telemetry/` 下任何文件、`pkg/mcp/bridge.go`、`frontend/`、`pkg/gateway/dist`（重新构建进 worktree `dist`）或 `plans/` 下任何文件，或需要创建 `pkg/telemetry/redact_test.go`——STOP 并说明为什么 2 文件内无法完成。
7. **发现范围外把请求凭证值写进生产日志的点**：Step 2 闭集审计（`grep -rnF 'RedactLogLine' pkg cmd --include='*.go'`、`grep -rnF 'Header.Get("Authorization")' pkg cmd --include='*.go'`）发现除已修点外还有把 `Authorization`/`Cookie`/`X-API-Key` **值**写进 slog 的生产点，且修它需要改 2 个 in-scope 文件之外的文件——STOP 并列出精确 `file:line` 与日志文本。以下已核实非日志泄漏点属正常保留：`ControlPlaneTokenFromRequest` 取值校验（`controlplane.go:37`）、`pkg/mcp/bridge.go:765` 向 MCP server 转发请求头、`http_log.go` 中 `redactHeaderValue` 已对名字含 `auth`/`key`/`token`/`secret` 等的 header 返回 `[REDACTED]`。
8. **未知的既有响应头冲突**：发现除已知的 `session_files.go:409,432` 两条 HTML/SVG `sandbox` CSP（由外层 `h.Set` + 内层 `h.Set` 正常覆盖）与既有同值 `nosniff`（`session_files.go:441,645`、`files_write.go:519`）外，还有生产代码给控制面响应写另一条 `Content-Security-Policy` 或非测试代码写 `X-Frame-Options` 造成冲突——STOP 报告冲突位置，不自行决定叠加优先级。
9. **Bootstrap 缺依赖或浏览器运行环境故障**：`$MAIN` 缺 `node_modules`/`pdfium`/`libtokenizers`/`dist`/`assets/fonts` 依赖，或 Chrome 三级启动回退全部失败、端口绑定失败、后台进程异常退出且无 `.rc`——STOP 并贴出 `$STATE_DIR/base.log`/`after.log`（或 `base.wrapper.out`/`after.wrapper.out`）与 Part B `probe.log`/`gateway.err` 关键尾部（日志所在 scratch 路径以当时实际目录为准）。**不要**自行 `pnpm install`、联网下载依赖、跑 `make ui` 或改端口为固定 `8761`/`8762` 去撞并行会话。
10. **Scope / commit / Done 检查失败**：`done-scope` 非零、出现第 3 个文件改动、`plans/README.md` 或本计划文件被改动、`git status --porcelain` 非空、签核或 `Executed-by` 计数不符——STOP，保留现场与日志路径报告；不要 `git reset`、不要 `git checkout --` 覆盖他人改动、不要 push。若后台浏览器脚本已结束（`.rc` 已生成、无引用进程），先跑 `# plan573: browser-cleanup` 与 `# plan573: e2e-sameset-cleanup` 清理 scratch 目录再报告（若进程仍在运行则保留现场先报告，不强删运行中目录）。

## Maintenance notes

- **`plans/README.md` 由 advisor 维护**：执行完成后 advisor 更新 573 行状态与描述（描述需反映严格 `img-src 'self' data: blob:` 无 `https:`、`wasm-unsafe-eval`、4 种 inline preview `SAMEORIGIN` 白名单、`auth_scheme` 枚举日志与精确 2 文件改动，去掉旧稿“允许降到 Report-Only”的说法）。
- **CSP 与前端产物的耦合**：
  - `'wasm-unsafe-eval'` 只放行 WebAssembly 编译（当前 `vue-stream-markdown`/Shiki 默认 oniguruma 引擎需要），不放行 JS `eval`/`new Function`。以后前端引入运行时 JS `eval` 或内联 `<script>` 会触发 `script-src` 违规，应改前端或报 owner 裁决，不要悄悄加 `'unsafe-eval'`/`'unsafe-inline'`。
  - 严格 `img-src 'self' data: blob:` 不含 `https:` 是 owner 防 Markdown 图片外泄/追踪的明确安全裁决。`vue-stream-markdown` 默认会原样渲染助手 Markdown 里的 `<img src>`，因此模型答案中的外链图片将被浏览器拦截——这是预期行为，修改它必须重新取得 owner 裁决，绝不改回 `https:` 或 Report-Only。同源 `/api/...` 图、`data:`、`blob:`（上传预览 `URL.createObjectURL` 等）不受影响。
  - `connect-src 'self' ws: wss:` 覆盖同源 API 与网关自己的 `ws://`/`wss://` 连接。以后若新增第三方直连或 CDN/字体源，在这里同步扩对应指令并写明理由。
- **内联预览白名单必须随 SPA `<iframe src>` 同步维护**：`isControlPlaneInlinePreview` 按精确段数只放行当前 SPA 的 4 类服务端 `<iframe>` URL。以后前端新增指向服务端 URL 的 `<iframe src>`（包括新的产物预览类型或下载预览路径），必须同步在 `isControlPlaneInlinePreview` 加精确形状并在 `controlplane_test.go` 补正/反例测试，否则会被外层 `DENY`/`frame-ancestors 'none'` 拦掉。库内 `srcdoc` iframe（docx-preview altChunk、markdown HTML previewer）不请求服务端 URL、不吃 `X-Frame-Options`，但继承父页 CSP，不在此列表。
- **内层 `h.Set` 覆盖外层 CSP 是有意设计**：HTML/SVG 产物 handler（`session_files.go:409,432`）在外层之后 `h.Set` 自己的 `sandbox` CSP，保留 HTML 产物沙箱内联脚本能力，同时外层 `X-Frame-Options: SAMEORIGIN` 继续限制只能同源嵌入。不要改成 `h.Add`（会叠加成两条 CSP 取交集而拦死内层脚本），`TestHardenControlPlaneResponsesInnerCSPOverride` 专门钉住这一点。
- **评审重点**：
  - 加固中间件挂在 `ServeHTTPChain` **最外层返回链**（`hardenControlPlaneResponses(chain)`），不包装 `ResponseWriter`（`statusRecorder` 的 `Hijacker`/`Flusher` 不受影响），因此 429 限流、`/ws/chat` 非 101 401/404、内部端点、`withChannels`、SPA 与 `/api` 全覆盖。
  - 鉴权失败日志只有 `path` 与固定枚举 `auth_scheme`（`bearer`/`other`/`api-key`/`none`），不含任何 `Authorization`/`X-API-Key` 值或旧 `"auth"` 键；`"telemetry"` import 与 `pkg/telemetry/redact.go` 完全未动，`redact_test.go` 未创建。
  - 改动文件严格只有 `pkg/gateway/controlplane.go` 与 `pkg/gateway/controlplane_test.go`。

## Review notes

以下为刷新作者在本批真实隔离 dry-run 环境（macOS `darwin/arm64`、`go version go1.26.9 darwin/arm64`、`node v22.22.1`、Playwright `1.64.0`、Chrome `channel: 'chrome'`）对**最终保存的计划文件**（仅 `## Review notes` 证据回填不改变任何 `EDIT`/`bash` 块，已用 `parse_plan` 前后快照比对证明）实测的结果。Executor 不需要重跑本节，按 Steps 与 Done 执行即可。

- **Dry-run 位置与预检 / Bootstrap**：在 `/private/tmp/fb-dry-573` detached worktree（`git worktree add --detach ... 80d33f903105b9fcae969b0894229a4426fba302`，start `BASE` = `80d33f903105b9fcae969b0894229a4426fba302`）实测。`git diff` 与 `git status --porcelain` 对 `controlplane.go`/`controlplane_test.go` vs `002ae1f22d7a488e944b4d78c701adefac55974b` 均为空，且 `git diff 002ae1f2 80d33f90 -- <2 files>` 为 0 字节（`b46f4aaf` 同样 0 字节）。`# plan573: top-drift` 输出 `TOP_DRIFT_OK`；`# plan573: bootstrap` 输出 `BOOTSTRAP_OK`，带全部 symlink 后 `git status --porcelain` 独立复核为空；`third_party/libtokenizers` 与 `pdfium` 为真实目录、内部平台目录为 symlink，`libtokenizers` `.version` = `v1.27.0` == `go.mod`（`fetch-libtokenizers.sh` 离线 no-op 前提成立）；`assets/fonts/*.otf` 已拷入。`git show --stat` 核实不相交：567（`a4a7c0dc`/`f89faab6`/`b46f4aaf`）、568（`80d33f90` 只改 `files_write*`/`pathguard*`，未改 `attachmentWantsInline`）、570（`dda7c965` 只改 `slack*`/`channel.go`/`channels.go`）。`web_e2e.sh` 引用行号逐行断言通过：`:26` `FOREBRAIN_E2E_WORK`、`:27` `GW_PORT`、`:28` `LLM_PORT`、`:31` `PROXY_PORT`、`:39` `SPEC`、`:40` `REAL_LLM`、`:58` 无匹配 spec 即 `die`、`:70` `PDFIUM_DIR`、`:78` `CGO_CFLAGS`、`:79` `unset CGO_LDFLAGS`、`:126` `fetch-libtokenizers.sh`、`:127` `go build -tags fts5 -o "$BIN" ./cmd/forebrain`、`:130` `corepack pnpm build --outDir "$WEBUI" --emptyOutDir`、`:135-136` `install-dictionary.sh`/`install-assets.sh`、`:211` `fake_provider.py reply "$LLM_PORT" E2E_REPLY_OK`、`:248` `model_seed.sh`、`:255` `deepseek deepseek-v4-flash`、`:268` `FAKE_LLM_KEY`、`:270` `FOREBRAIN_STATIC_DIST="$WEBUI"`、`:305` `ok (HTTP 200)`、`:310` `web e2e: PASS`。
- **Go 计数口径两个实测修正（与 explorer 静态估计不同，均已按真实运行修正）**：
  - Go 1.26.9 的 `-v` 输出里子测试 `--- PASS:`/`--- FAIL:` 行有缩进（列 0 `^--- PASS:` 只数顶层），但 **`=== RUN` 子测试行不带缩进**（实测 2 子测试测试 `grep -c '^=== RUN   Test'` 得 3）。因此块内顶层 `=== RUN` 计数用 `grep -Ec '^=== RUN   Test[A-Za-z0-9_]*$'`（无 `/` 且到行尾），实测单测均为 1、双测 2、回归 17，与 `go test -list` 实测数一致（base 回归 `-list` = 15；`s1`/`s2` 新增 2 个 `TestControlPlane*` 后回归 `-list` = 17；dual `-list` = 2）。回归选中数从 explorer 预期的修后 15 修正为 **17**（base 15 + 本计划 2 个新 `TestControlPlane*`），`s1-red` 断言的仍是每单测 `rc=1`、顶层 `PASS=0`/`FAIL=1`。
  - macOS `TMPDIR` 以 `/var`（指向 `/private/var` 的 symlink）开头：若 `GOTMPDIR` 保留未解析 `/var` 前缀，`pkg/telemetry` 的 `TestResolveRootAndCallerFallbacks` 会把 `resolveRoot` 的 `EvalSymlinks` 结果与 `t.TempDir()` 原串比较而失败（在 `b46f4aaf` 无关代码上同样复现，根因已证实；改到 `/private/tmp` 下 `GOTMPDIR` 即过）。故所有 Go 块 `mktemp` 后对 `GTMP`/`FH` 做 `cd ... && pwd -P` 规范化，随后 `telemetry-test` 全包 `ok`。
- **Go 红绿与包级门实测（全部 `rc=0` 门脚本自身 exit 0，每次 `subprocess` `timeout <= 170s`，测试包串行）**：
  - `group=s1` 只改 `pkg/gateway/controlplane_test.go`（`git status` 实测只有这一个文件）；`# plan573: s1-red` 输出 `S1_RED_CONFIRMED h_rc=1 h_fail=1 a_rc=1 a_fail=1`：header 单测因 `X-Content-Type-Options` 实际为 `""`（期望 `"nosniff"`）`require` 失败，auth 测试 4 个子用例全部断言失败（4 行缩进子 `--- FAIL` 实测），顶层 `^--- PASS:`=0、`^--- FAIL:`=1、`rc=1`，0 `build failed`/`[setup failed]`/`undefined:`/`panic:`。未引用任何新函数名。
  - `group=s2` 后：`# plan573: s2-green` 输出 `S2_GREEN_CONFIRMED h_pass=1 a_pass=1 inner_pass=1 dual_pass=2`（含内层 `Set` 覆盖测试 1 PASS、双测 2 PASS）；`# plan573: regression` 输出 `REGRESSION_CONFIRMED runs=17 pass=17 skip=0 fail=0`（`rc=0`，`skip=0`）；`# plan573: vet-gofmt` 输出 `VET_GOFMT_OK`（`go vet -tags fts5 ./pkg/gateway ./pkg/telemetry` rc=0、`gofmt -l` 在 2 文件与 `cmd pkg third_party plugins` 均为空）；`# plan573: telemetry-test` 输出 `TELEMETRY_TEST_OK` 且含 `ok` 行（全包 `ok`、exit 0，证明 `RedactLogLine` 与其测试未受影响）；`# plan573: architecture-test` 输出 `ARCHITECTURE_TEST_OK`（全包 `ok`、exit 0）。`# plan573: done-gates` 实测输出 `DONE_GATES_OK dual_pass=2 reg_pass=17 reg_skip=0`（初稿曾把整数 `notest` 写成 `test -z "$notest"` 误失败，已修为 `test "$notest" -eq 0` 并实测通过）。
- **Part A 官方 fake `web_e2e.sh` 基线 + 修后 SAME-SET 实测（各跑一次，通过计划 Step 0 与 Step 3A 原样 launch/poll/compare 块）**：
  - Step 0 基线（pristine `80d33f90`、未改 `controlplane.go`）：`E2E_BASE_CAPTURED rc=1`；`n_failed=1`、`n_passed=9`、`total=10`；提取失败项恰为 `e2e/artifacts.spec.ts:97:1 › the model delivers three files: one group at the end, each downloadable and previewable`；失败详情 `Expected substring: "Markdown"` / `Received string: " deliverables/季度报告.md"`；基线 CSP grep 行数 `base_csp=0`（无 `Refused to`/`Content Security Policy` 错误）。整个过程约 45s，后台运行 + 每次 <140s 短轮询。
  - Step 3A（应用 `s1`+`s2` 后，同一 invocation/env）：`E2E_AFTER_CAPTURED rc=1`，`# plan573: e2e-sameset-compare` 实测输出 `STEP3A_E2E_SAMESET_OK base_rc=1 after_rc=1 base_failed=1 after_failed=1 base_passed=9 after_passed=9 total=10 base_csp=0 after_csp=0`（`diff -u` 失败集合为空、`after_csp=0 <= base_csp=0`、`pkg/gateway/dist` 零写入）。
  - 该唯一失败根因（供 advisor/owner 知悉，不在 573 修）：`e2e/artifacts.spec.ts:97` 断言 `.first()` 卡片含 `'Markdown'`（后续还有 `'图片'`/`'文档'`），但 `frontend/src/components/chat/ArtifactCard.vue` 在 `ed2e7e0c` 后只渲染 `dirLabel`+`nameLabel`、`missing`/`changed` 徽标和预览/下载按钮，不渲染类型文案；`chat.artifactKindMarkdown` 只在 `ArtifactPreview.vue` 使用（另见 `frontend/src/lib/artifacts.ts`）。属于产品/spec 既有漂移，故计划改用基线 SAME-SET，禁止改 spec 或 `ArtifactCard.vue`，也禁止因它自行改 `Report-Only`。
- **Part B 真实 Chrome CSP 探针实测（计划原样 `csp-probe-launch` / `csp-probe-poll` / `browser-cleanup` 块）**：
  - 输出 `CSP_PROBE_VERIFIED RUN_DIR=...`，日志含 `CSP_PROBE=PASS csp_violations=0` 与 `BROWSER_PROBE=PASS`，脚本 `rc=0`。
  - `probe-summary.json` 实测关键值：`cspViolations: []`（长度 0）、`pageErrors: []`（0）、`externalRequests: []`（0，探针零外部 http/https 请求）、`crossOriginFramingBlocked: true`、`wsUrls` 含 `/ws/chat`（实测 `ws://127.0.0.1:<port>/ws/chat`）、`shikiText: "func main() {}"`、4 个 `previewHeaders` 全部 `xfo: "SAMEORIGIN"`（404 非存在 fixture 上外层头保留）、`strictImgSrc: "'self' data: blob:"`、`jsAssetChecked` 为实际 `/assets/index-*.js`。`nonCspConsoleErrors` 仅有登录前 session probe 的预期 1 条 `Failed to load resource: ... 401`（与 `support.ts` `watch401` 注释一致，非 CSP 违规）。`verify.cjs` 内还实际断言了 `/`（200）、JS asset（200）、`disposition=attachment` 负例、匿名 API 401（`status==401`）上的 `nosniff`、`DENY`、`no-referrer`、完整 `default-src 'self'`、`script-src 'self' 'wasm-unsafe-eval'`、精确 `img-src 'self' data: blob:;` 且解析后指令值不含 `https:`、`frame-ancestors 'none'` 及 `content-security-policy-report-only` 为空——全部通过。
  - 截图 `session-shiki.png`（1440x900）已用 `read_file` 目检：会话页正常渲染用户消息 `ping from csp probe`、回复 `E2E_REPLY_OK` 与 Shiki 高亮 Go 代码块卡片（`go` 语言标头、行号 `1`、着色 token `func main() {}`），侧栏与输入框正常，无 CSP 打坏迹象。
  - dry-run 中修掉的脚本细节（已在本计划最终文本体现并实测通过）：① fake provider 的 fenced Go 代码回复用 `python3 -c 'q = chr(96)*3 ...'` 生成（避免 bash 围栏内出现独立三反引号行导致 `fb_plan_blocks.py` 截断 bash 块）；② `run_probe.sh` 用合并 `finish()` `EXIT` trap 在 `cleanup` 杀 PID/删 `$WORK` **之后** 原子写 `$RUN_DIR/probe.rc`（初稿漏写 `probe.rc` 导致 poller 空等，已修并实测秒级命中）；③ 跨源套框负例以已提交子 frame URL（实测 `attackerFrameUrls` 含 `chrome-error://chromewebdata/` 且无网关 URL）判定拒载——headless Chrome 对 XFO 拒载可不产生 `console` 文本日志（实测 `attackerRefusalLogs` 为空但拒载已发生），故不依赖日志字符串；④ `browser-cleanup` 路径经 `pwd -P` 规范化，兼容 macOS `TMPDIR` 尾斜杠。
- **语法、模块解析、提交与 Scope 门实测**：
  - `/bin/sh -n`：20 个列 0 顶层 `bash` 块全部通过；内部 shell 脚本 `run_official_capture.sh`（`CAP_SH`）与 `run_probe.sh`（`PROBE_SH`）也通过 `/bin/sh -n`（共 22 个 shell 脚本检查全过，且无 `pipefail`/`<(...)`/BRE `\|`）。`node --check` 对提取的 `verify.cjs` 通过；`extract_e2e.py` 经 `ast.parse` 通过。所有 `mktemp` 模板均以 `X` 结尾（无 `.XXXXXX.log`）。
  - 模块解析：在 symlink 了 `frontend/node_modules` 的 dry worktree 中，用 `createRequire(path.join(worktree, 'frontend/package.json'))` 调 `require.resolve('@playwright/test')` 实测解析到主树 `.pnpm/@playwright+test@1.64.0/.../@playwright/test/index.js`，`chromium.launch` 为函数；`channel: 'chrome'` 启动与关闭真实 Chrome 已单独实测成功（`/Applications/Google Chrome.app/Contents/MacOS/Google Chrome` 存在）。未运行 `pnpm install`、未修改主树 symlink 目录内容。
  - 提交与 Final scope：在 dry worktree 按计划 `# plan573: commit` 实际 `git commit -s -F` 成功并输出 `COMMIT_OK`：`scripts/check-commit-message.sh "$msg"` 通过、标题小写 ≤100 无尾点、body 无 `<...>` 占位符、`git add` 精确 2 文件、`Signed-off-by: wubin1989 <328454505@qq.com>` 计数 1、`Executed-by: qoqo/Kimi-K3.2-Flash@max` 计数 1、`kmodel` 计数 0。提交前后 `# plan573: done-gates` 均输出 `DONE_GATES_OK dual_pass=2 reg_pass=17 reg_skip=0`。`# plan573: done-scope`（字面 `BASE=80d33f903105b9fcae969b0894229a4426fba302`，`want` 精确排序 2 文件，`"$BASE..HEAD"` 计数 1）正向 exit 0 输出 `SCOPE_AND_COMMITS_OK`；3 个负例实测全部 **`rc=1`** 且不输出成功标记：未替换占位 `BASE=__PASTE_START_BASE__`（rc=1）、tracked 文件脏改（rc=1）、多提交一个 scope 外文件 commit（rc=1）；负例清理后再次正向输出 `SCOPE_AND_COMMITS_OK`。`browser-cleanup` 输出 `BROWSER_CLEANUP_OK`，`e2e-sameset-cleanup` 输出 `E2E_SAMESET_CLEANUP_OK`（真实 Part A `$STATE_DIR` 与 scratch work 目录已删除，无进程残留）。
  - 清理确认：dry worktree `/private/tmp/fb-dry-573` 已通过 `git worktree remove --force`（及 `prune`）移除、不在 `git worktree list` 中；scratch `GOTMPDIR`/`FOREBRAIN_HOME` 已删除；未 `go clean -cache`、未访问外网、未写主 checkout 源码或 `pkg/gateway/dist`；authoring worktree 仅 `plans/573-gateway-web-hardening.md` 被修改（未 `git add`/`commit`），`plans/README.md` 未动。`plans/README.md` 与本计划状态行由 advisor 维护（`README_SUGGESTED_ROW_DESCRIPTION` 已在作者交付报告中给出，含 SAME-SET 说明）。

### 独立冷读评审结论（advisor 记录）

- **Reviewer / rounds**：全新独立 `subagent_type="plan"` 冷读评审（未参与起草；独立 `git clone --no-hardlinks` detached `dda7c965`，用 `/private/tmp` scratch gitdir/mainroot 跑原样 Bootstrap 与 E2E，不触碰主仓 `.git`）→ **第 1 个完整轮次 `VERDICT: APPROVE`，`FINDINGS: none`**（全部要求检查实跑，`NOT RUN` 为 0）。评审前后文件 sha256 均为 `d89cedd13c1e538cea2445dd351d08f11d4e654488d56902313dd78bc2440ec8`，正文（自 `> **Executor instructions**` 起）sha256 均为 `7ddaae3f1e71ce7b60f91ea185cff590783ed14b3dd12e60f59917efb2f82e94`；本节追加评审记录后 `EXEC_DIGEST` 复核不变（`07c526e0920b44fb186b8990629eaefad548036763e30d10865931ee3827904e`）。
- **评审独立实测要点**：
  - 块与机械卫生：自写解析器与 `parse_plan` 一致（8 EDIT `s1=2,s2=6`、20 个列首 bash 块与 20 个唯一 `# plan573:` 标记）；8 个 `Find` 在 `dda7c965` blob 顺序回放 `count==1`；路径集 == Scope == `done-scope` `want` 2 文件；`/bin/sh -n`、`ast.parse`、`node --check` 全过；Go 1.26.9 顶层计数口径实测吻合（1 / 2 / 17）。
  - 源码与契约审计：`ServeHTTPChain` 为网关 TCP 监听链唯一装配点（`serve_run.go:361-365`）；`hardenControlPlaneResponses` 包最外层且不包装 `ResponseWriter`，`statusRecorder` 的 `Hijack`/`Flush`/`Unwrap` 保留；额外临时测试（clone 内建后删）实测 429 限流（30 次）、`POST /admin/shutdown` 401、`/internal/v1/ws` 与 `/internal/v1/run-op` 401、`HEAD preview.pdf` 均带 `DENY` + `frame-ancestors 'none'` + `nosniff` + `no-referrer`。4 种 preview URL 形状与 `api_routes.go`、`attachmentWantsInline`（`EqualFold(TrimSpace(disposition), "inline")`）及前端 `artifacts.ts`/`api.ts`/`ArtifactPreview.vue`/`AttachmentPreviewDialog.vue` 实际 `<iframe>` URL 逐一吻合（`preview.pdf` handler 恒 `inline` 故无需 query）。`gatewayAuthScheme` 的 trim + 小写 `bearer ` 前缀规则与 `ControlPlaneTokenFromRequest` 一致，仅输出 4 种固定枚举；`telemetry.` 仍 ≥2 处使用，import 必需。原 fresh clone 无 `third_party` exclude 规则下实测顶层 symlink 出现 `??`、内部 symlink 干净。
  - 完整隔离回放全绿：`top-drift`（`START_BASE=dda7c965...`、`TOP_DRIFT_OK`）、`bootstrap` 两次幂等 `BOOTSTRAP_OK`；Step 0 官方 fake E2E 基线 `E2E_BASE_CAPTURED rc=1`（`1 failed / 9 passed / total=10`，唯一失败 `e2e/artifacts.spec.ts:97:1...`，`base_csp=0`）；`extract_e2e.py` 6 组合成日志测试（乱序列表/详情头、逗号摘要、skipped/flaky 致 total≠10 → rc=4、1 failed 0 条目 → rc=3、10 passed 缺 PASS 标记 → rc=5、干净 10 passed → rc=0 等）均正确防假绿；compare 块 7 组反例全 `rc=1`、2 组正例 `rc=0`。
  - Go 红绿与门禁：`s1-red` `S1_RED_CONFIRMED h_rc=1 h_fail=1 a_rc=1 a_fail=1`（真实复现缺 `nosniff` 与非 Bearer token 原文 `auth=` 泄漏，0 编译错/panic）；`s2-green` `S2_GREEN_CONFIRMED h_pass=1 a_pass=1 inner_pass=1 dual_pass=2`；`REGRESSION_CONFIRMED runs=17 pass=17 skip=0 fail=0`；`VET_GOFMT_OK`、`TELEMETRY_TEST_OK`、`ARCHITECTURE_TEST_OK`。
  - Step 3A 修后官方 E2E：`STEP3A_E2E_SAMESET_OK base_rc=1 after_rc=1 base_failed=1 after_failed=1 base_passed=9 after_passed=9 total=10 base_csp=0 after_csp=0`。
  - Step 3B 真实 Chrome 严格 CSP 探针：`CSP_PROBE_VERIFIED`、`CSP_PROBE=PASS csp_violations=0`、`BROWSER_PROBE=PASS`；`probe-summary.json` 的 `cspViolations`/`pageErrors`/`externalRequests` 全空、`crossOriginFramingBlocked=true`、`wsUrls` 含 `/ws/chat`、`shikiText="func main() {}"`、4 个 `previewHeaders` 全 `SAMEORIGIN`、`strictImgSrc="'self' data: blob:"`；评审亲自 `read_file` 目检 `session-shiki.png` 确认正常 SPA 与高亮 Go 代码块。`run_probe.sh` 审计确认 `probe.rc` 在 `EXIT` trap 清理完子进程与 `$WORK` 后经 `.tmp`+`mv` 原子写入、`verify.cjs` 有 30s 默认超时与 180s watchdog、端口动态分配。
  - 提交与 Done：`commit` 原块 `COMMIT_OK`（2 文件、signoff 1、`Executed-by: qoqo/Kimi-K3.2-Flash@max` 1、`kmodel` 0）；`done-gates` `DONE_GATES_OK dual_pass=2 reg_pass=17 reg_skip=0`；`done-scope` 把 `BASE` 改为字面 `START_BASE=dda7c965...` 后 `SCOPE_AND_COMMITS_OK`；反例证实不改 `BASE` 用默认 `80d33f90` 会因 570 的 4 文件混入而 `rc=1`（证明替换 `BASE` 必需且散文指示清晰），未跟踪脏文件、额外改 `http_server.go` 提交也均 `rc=1`；`browser-cleanup` 与 `e2e-sameset-cleanup` 均输出预期 `OK` 标记，所有临时 clone/scratch/进程确认清零，主 checkout 未动。

## Implementation Status

- **Verdict**: **APPROVE**（执行 **0 修订轮**；独立冷读门禁：第 1 个完整轮次直接 **APPROVE**、`FINDINGS: none`）。
- **Worktree / branch**: `.worktrees/573-gateway-web-hardening` / `573-gateway-web-hardening`（合并与复核完成后均已删除；未 push）。
- **BASE / commit**: `START_BASE=dda7c965f7b75f12c9511ffa59ea377e15d71117`，单提交 **`25430b3ace756152b3645c13e1a84dd438b9dbce`**（`fix(gateway): add security headers and log auth scheme only`），2 文件 `pkg/gateway/controlplane.go`、`pkg/gateway/controlplane_test.go`，`+219/−5`。
- **Merge close-out**: 2026-12-30 在主检出 `dev` 执行 `git merge --ff-only 573-gateway-web-hardening`（`dda7c965` → **`25430b3a`**），随后 `git worktree remove --force` 与 `git branch -d` 清理并 `git worktree prune`；未 push，`plans/` 保持未提交。
- **执行方式与零偏差证明**：两段全文内联投递 + 执行器从只读主树权威计划文件提取全部 20 个 bash 块与 8 个 `EDIT` 块的精确文本运行。advisor 在发送后对两段实际投递字符串与磁盘计划做了完整逐字节 diff，发现 2 处传输转录笔误（`s2-green` 一处 `$f2` 误为 `$f1`、`browser-cleanup` 漏一行 `;;`），均在执行开始前/早期通过勘误与「一律以只读计划文件块为准」双重保证规避；执行器自报并在 advisor 独立复核中再次证实：**从 `BASE` blob 顺序应用全部 8 个 `EDIT` 块，与提交后 2 个文件逐字节相等（`BLOCK_BYTE_IDENTITY_OK`）**——提交 diff 与冷读批准块零偏差。`done-scope` 仅把 `BASE=` 改为字面 `START_BASE=dda7c965...`（`diff -u` 确认单行改动）。
- **advisor 独立复核（全部亲跑，非信报告自证）**：
  1. **Scope / 提交元数据**：`git rev-list --count dda7c965..HEAD` = 1，`git diff --name-only BASE..HEAD` 精确等于 `controlplane.go` 与 `controlplane_test.go`，提交时 `git status --porcelain` 空；`scripts/check-commit-message.sh` rc=0，`Signed-off-by: wubin1989 <328454505@qq.com>` 恰 1、`Executed-by: qoqo/Kimi-K3.2-Flash@max` 恰 1、`kmodel` 0。通读 `controlplane.go` 全部 diff hunk：零新增 import，严格 CSP `img-src 'self' data: blob:` 无 `https:`，`script-src` 仅 `'self' 'wasm-unsafe-eval'`，最外层 `return hardenControlPlaneResponses(chain), nil` 且不包装 `ResponseWriter`，`gatewayAuthScheme` 4 枚举与 token 解析同规则。
  2. **Done 机器块亲跑**：`# plan573: done-gates` 原块 rc=0 输出 `DONE_GATES_OK dual_pass=2 reg_pass=17 reg_skip=0`（`pkg/telemetry`、`pkg/architecture` 全包 `ok`，vet/gofmt/泄漏 grep/`redact_test.go` 不存在检查全过）；`done-scope`（字面 `START_BASE`）rc=0 输出 `SCOPE_AND_COMMITS_OK`。
  3. **advisor 亲自跑真实 Chrome 严格 CSP 探针（提交 `25430b3a` 原块 `csp-probe-launch`/`csp-probe-poll`）**：`CSP_PROBE=PASS csp_violations=0`、`BROWSER_PROBE=PASS`、`CSP_PROBE_VERIFIED`。advisor 亲自读 `probe-summary.json`：`cspViolations: []`、`pageErrors: []`、`externalRequests: []`、`crossOriginFramingBlocked: true`、`shikiText: "func main() {}"`、`strictImgSrc: "'self' data: blob:"`、4 个 `previewHeaders` 全 `xfo: "SAMEORIGIN"`、`wsUrls` 含 `/ws/chat`；advisor 亲自用 `read_file` 目检 `session-shiki.png`（1440×900）确认完整 SPA 侧栏/顶栏/输入框、用户消息 `ping from csp probe`、回复 `E2E_REPLY_OK` 与带 `go` 标头/行号 `1`/着色 token 的 `func main() {}` 代码卡片正常渲染。随后原块 `browser-cleanup` 输出 `BROWSER_CLEANUP_OK` 并确认指针与 `RUN_DIR` 均已删除。
  4. **三组独立生产变异红测**（在临时 detached worktree `.worktrees/review-573-mut` 中完成，每组间 `git checkout` 恢复，临时 worktree 与 scratch 目录已全部清理）：
     - **Mut A 绕开外层加固包链**（`return hardenControlPlaneResponses(chain), nil` → `return chain, nil`）：编译正常 `bf=0`，双测 `rc=1`，`TestControlPlaneSecurityHeadersOnServeHTTPChain` 顶层红 1，而 `TestControlPlaneAuthFailureLogsOnlyScheme` 顶层 PASS 1，内层直接单测 `TestHardenControlPlaneResponsesInnerCSPOverride` 也 PASS——证明头测试精确钉住 `ServeHTTPChain` 外层接线、认证测试与直接单测互不冒功。
     - **Mut B 日志写原始凭证值**（`"auth_scheme", gatewayAuthScheme(r)` → `"auth_scheme", r.Header.Get("Authorization")`）：编译正常 `bf=0`，双测 `rc=1`，认证泄漏测试顶层红 1 而头测试顶层 PASS 1——证明 `NotContains` 凭证子串断言承重。
     - **Mut C′ 外层在 `inner.ServeHTTP` 之后覆写内层 CSP**：编译正常 `bf=0`，`TestHardenControlPlaneResponsesInnerCSPOverride` `rc=1`（`expected: []string{"sandbox ..."}` / `actual: []string{"frame-ancestors 'self'"}`），证明该测试真实钉住「外层先写头、内层 CSP 不被外层后写覆盖成单值」契约。
     - *advisor 精确性注记（非阻断，未改已批准块）*：Go `http.Header` 中内层用的是 `Set`（整体替换该 key 的 slice），因此外层在 `inner` 调用前用 `Set` 或 `Add` 对「内层 `Set` 后单值」结果等价——计划注释把原因单归于 `Set` vs `Add` 措辞略紧，真实承重机制是**外层在 `inner.ServeHTTP` 之前写头且不事后覆盖** + 内层 `Set` 覆盖；Mut C′ 已实测该机制被测试钉住，且 `previewHeaders`/`session_files.go` 真实路由行为已由 Chrome 探针与 17 回归测试验证。
  5. **E2E SAME-SET（执行器实跑与冷读评审独立实跑一致）**：基线与修后均 `rc=1`、`n_failed=1`、`n_passed=9`、`total=10`，唯一失败同为 `e2e/artifacts.spec.ts:97:1 › ...`（`ArtifactCard.vue` 既有文案漂移，Out of scope 未改），`base_csp=0`/`after_csp=0`，`STEP3A_E2E_SAMESET_OK`。
  6. **合入后 `dev` 主树 smoke**：`go test -tags fts5 ./pkg/gateway -run '^(TestControlPlane.*|TestHardenControlPlaneResponsesInnerCSPOverride)$' -count=1` `ok`（0.703s）；主树 `plans/` 外 `git status --porcelain` 为空。
- **执行器 NOTES / 维护披露（交 owner 知悉）**：
  - **严格 `img-src` 安全策略生效**：`img-src 'self' data: blob:` 不含 `https:`，助手 Markdown 中的外链图片将被浏览器拦截——这是 owner 裁决的预期防外泄行为，绝不改 `https:` 或降 Report-Only。同源 `/api/...`、`data:`、`blob:`（上传预览）不受影响。`script-src 'self' 'wasm-unsafe-eval'` 只放行 WASM 编译（Shiki oniguruma），不放行 JS `eval`/`new Function`/内联 `<script>`。`connect-src 'self' ws: wss:` 覆盖同源 API 与网关 WS。
  - **内联预览白名单耦合**：仅 4 种精确 GET 路由形状给 `SAMEORIGIN` + `frame-ancestors 'self'`，其余一律 `DENY` + `frame-ancestors 'none'`（含 `disposition=attachment`、缺 query、非预览路径、多段路径、POST 405）。以后前端新增指向服务端 URL 的 `<iframe src>` 必须同步加进 `isControlPlaneInlinePreview` 并补测试，否则会被 `DENY` 拦；库内 `srcdoc` iframe 不请求服务端 URL、不吃 XFO 但继承父页 CSP。内层 `h.Set` 覆盖外层 CSP 使 `session_files.go` HTML/SVG `sandbox` CSP 保留生效。
  - **闭集凭证日志审计干净**：`RedactLogLine` 非测试引用仅剩 `pkg/telemetry` 内部，全 `pkg/gateway` 0 命中；`Header.Get("Authorization")` 非测试仅剩 `mcp/bridge.go:765` 转发请求头、`ControlPlaneTokenFromRequest` 取值与 `gatewayAuthScheme` 枚举分类 3 处，无凭证值写入生产日志。
  - **相邻问题（只报告未修）**：官方 `web_e2e.sh` 基线既有失败 `frontend/e2e/artifacts.spec.ts:97`（`ArtifactCard.vue` 在 `ed2e7e0c` 后不再渲染 `Markdown`/`图片`/`文档` 类型文案，而 spec 仍断言；`chat.artifactKindMarkdown` 只在 `ArtifactPreview.vue` 使用）——建议另立小前端计划对齐卡片文案与 e2e 断言。
