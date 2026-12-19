# Plan 530: 只有可信代理的直接请求才可用 X-Forwarded-For 命名客户端

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index. Do not commit, push or merge unless the owner explicitly
> asks.
>
> **Drift check (run first)**: 基线完整 SHA 是
> `1cec849d1a090429140ddbbfad421dbda2182030`。先对 Files to change 的既有文件跑
> `git diff --stat 1cec849d -- <路径>` 与 `git status --porcelain -- <路径>`；
> 有改动就逐项重读并保留别人的工作。再确认内容锚（**行号漂移不算，内容不一致才算 STOP**）：
>
> ```bash
> grep -c 'func ClientIP(r \*http.Request) string' pkg/telemetry/accesslog.go       # 实测 1
> grep -c 'r.Header.Get("X-Forwarded-For")' pkg/telemetry/accesslog.go              # 实测 1
> grep -c '"remote", ClientIP(r)' pkg/telemetry/accesslog.go                         # 实测 1
> grep -c 'rl.allow(telemetry.ClientIP(r))' pkg/gateway/controlplane.go               # 实测 1
> grep -c 'func ServeHTTPChain(env \*process.Environment, gw \*Server, inner http.Handler) http.Handler' pkg/gateway/controlplane.go # 实测 1
> grep -c 'HTTPAddr string\|Auth     GatewayAuth' pkg/config/config.go                # 实测 2
> grep -c '"gateway.http_addr"\|"gateway.auth.token"' pkg/config/file_keys.go         # 实测 2
> grep -c 'ClientIPResolver\|TrustedProxies\|trusted_proxies' pkg/telemetry/accesslog.go pkg/gateway/controlplane.go pkg/config/config.go pkg/config/file_keys.go # 实测四个文件均 0
> grep -c 'httpSrv.Handler = ServeHTTPChain(h, gw, gddHandler)' pkg/gateway/serve_run.go # 实测 1
> grep -c 'require.Equal(t, \[\]string{"gateway.http_addr", "gateway.auth.token", "credentials.chatgpt", "database.url"}' pkg/gateway/api_extra_test.go # 实测 1
> grep -c '^type Server struct {' pkg/gateway/server.go                                # 实测 1
> grep -c 'slog.Warn("gateway web sign-in rejected", "remote", telemetry.ClientIP(r))' pkg/gateway/controlplane.go # 实测 1
> grep -c 'Handler:           telemetry.AccessLogMiddleware(mux)' pkg/mcp/oauth_listener.go # 实测 1
> grep -c 'ServeHTTPChain(' pkg/gateway/controlplane_test.go pkg/gateway/run_control_test.go pkg/gateway/serve_run.go # 实测依次 4 / 1 / 1
> grep -c 'pkg/telemetry' pkg/gateway/server.go                                        # 实测 0
> grep -c 'clientIP telemetry.ClientIPResolver' pkg/gateway/server.go                  # 实测 0
> grep -c 'TrustedProxies \[\]string' pkg/config/config.go                              # 实测 0
> grep -c '"gateway.trusted_proxies"' pkg/config/file_keys.go                          # 实测 0
> grep -c 'func AccessLogMiddlewareWithClientIP' pkg/telemetry/accesslog.go             # 实测 0
> ```
>
> 若已经有可信代理解析器、ServeHTTPChain 已改签名，或调用点不再是上述 6 处，STOP 并重估；不要保留两套客户端 IP 规则。
>
> 续写核验：2026-12-18 HEAD 已到 `ee897030e2ebdf3249cfcd46ee3435a6133cae5d`；
> `git diff --stat 1cec849d..HEAD -- <本任务相关源码>` 为空，工作树这些文件也无改动。
> 因此 Planned at 保持基线不变，上述实测计数没有被后续提交改变。

## Status

- **Priority**: P2
- **Effort**: M
- **Risk**: MED（改变访问日志归属、限流分桶和一个 HTTP 链构造函数签名；可信代理解析错误必须在监听前暴露）
- **Depends on**: none
- **Category**: security（2026-12-10 审计 F6）
- **Planned at**: commit `1cec849d`（dev），2026-12-18

## Why this matters

未认证请求今天可以自行写 `X-Forwarded-For`。`ClientIP` 无条件取第一项，pre-auth limiter 又用它作 key：攻击者每次换一个值就得到一个新桶，持续猜测 gateway token 或调用匿名 sign-in 接口时不会按真实直连对端受限；访问日志和登录拒绝日志还会把伪造值记成 remote，破坏审计归因。

修复后默认只信 TCP 直连对端 `RemoteAddr`。只有该对端精确命中 operator 配置的 IP/CIDR 时才读 XFF；访问日志、限流器、登录拒绝日志共享同一个预解析 resolver。伪造 XFF 的直连客户端不再能绕过限流，显式反向代理部署仍能恢复真实客户端分桶与日志。

## Current state

### ClientIP 无条件让 XFF 覆盖直连对端

`pkg/telemetry/accesslog.go:183-204` 原文：

```go
// ClientIP is who a request came from, for the access log's "remote" field and
// any limiter that keys on the caller: the first X-Forwarded-For entry when
// one is present (the address that made the hop the proxy saw), otherwise the
// host of RemoteAddr without its port. A RemoteAddr that does not parse as
// host:port is returned as-is rather than dropped.
func ClientIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For"))
	if xff != "" {
		parts := strings.Split(xff, ",")
		if len(parts) > 0 {
			return strings.TrimSpace(parts[0])
		}
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}
```

`pkg/telemetry/accesslog_test.go:367-398` 的 `TestClientIPPrecedence` 还把「forwarded for wins」钉成预期，说明这是当前明确行为而非陌生分支。该测试必须改写成新契约，不能保留旧断言再增加一个永不被调用的安全 helper。

### 同一个值同时进入访问日志与 pre-auth 限流

访问日志在 `pkg/telemetry/accesslog.go:27-71` 包装请求，:62 写：

```go
				"remote", ClientIP(r),
```

`pkg/gateway/controlplane.go:428-475` 的 `ServeHTTPChain` 在 :429 建一个 `newIPRateLimiter(40, 120)`，:435 让 access log 包住 limiter，:442 在控制面鉴权前分桶：

```go
		if !requestAuthorized(env, r) && !rl.allow(telemetry.ClientIP(r)) {
			http.Error(w, "too many requests", http.StatusTooManyRequests)
			return
		}
```

`pkg/gateway/http_server.go:530-580` 的 limiter 是 `map[string]*rate.Limiter`，key 就是传入字符串；所以伪造不同 XFF 确实会得到不同 limiter，不只是日志显示不同。

第三个实际调用点是 `pkg/gateway/controlplane.go:579-583`：无效 token 的登录拒绝日志也使用 `telemetry.ClientIP(r)`。虽然原 finding 只点名访问日志与限流，这一处也属于同一安全审计语义，必须共享 resolver，不能只修两处留下一个伪造来源。

既有完整链测试 `pkg/gateway/controlplane_test.go:447-477` 只证明「stranger 最终 429、signed-in owner 不 429」，没有伪造 XFF 用例；:479-539 只验证请求都有日志，没有验证 remote 是否可信。

### 配置入口与其它 HTTP server 的约束

`pkg/config/config.go:3-6` 的 `Gateway` 目前只有：

```go
type Gateway struct {
	HTTPAddr string      `yaml:"http_addr,omitempty" json:"http_addr,omitempty"`
	Auth     GatewayAuth `yaml:"auth,omitempty" json:"auth,omitempty"`
}
```

`Gateway` 属于 `FileRoot`（`pkg/config/file_keys.go:17-33`），新 key 必须同时加入 `FileSupportedKeys`（:43-56）。`TestFileSupportedKeysCoverFileRoot`（`file_keys_test.go:14-28`）会用反射强制二者一致；`pkg/gateway/api_extra_test.go:548-562` 还把 file-schema 的完整 key 列表逐字断言，必须同步更新。否则新配置会被文件加载器静默忽略或测试变红。

`AccessLogMiddleware` 还用于 `pkg/mcp/oauth_listener.go:58-61` 的 loopback OAuth callback。这个 server 没有 gateway 配置，也不应该开始信任 XFF；保留原函数作为「RemoteAddr only」默认包装，不为它增加配置或平台分支。

生产构链只有 `pkg/gateway/serve_run.go:347-362` 一处：`httpSrv.Handler = ServeHTTPChain(...)` 后进入 `httpSrv.Run`，且函数本身能返回 error。测试调用点为 controlplane_test 4 处、run_control_test 1 处；已全部枚举，没有其它 Go 调用方。

## Approach

### A. 新配置：默认可信集合为空，不隐式信任环回

在 `config.Gateway` 增加：

```go
TrustedProxies []string `yaml:"trusted_proxies,omitempty" json:"trusted_proxies,omitempty"`
```

并加入 `FileSupportedKeys` 的 `gateway.trusted_proxies`。每项只接受：

- IP literal（例如 IPv4/IPv6 单地址）；或
- CIDR prefix。

默认 nil/空列表表示**没有可信代理**，包括 loopback 也不自动可信。需要本机反代时由 operator 显式写对应环回地址。hostname 不接受、不 DNS 解析，避免启动/请求时网络查询与 DNS 变化改变安全边界。

在 `pkg/telemetry/accesslog.go` 增加：

```go
type ClientIPResolver struct { /* 已解析、不可变的 []netip.Prefix */ }
func NewClientIPResolver(trustedProxies []string) (ClientIPResolver, error)
func (r ClientIPResolver) ClientIP(req *http.Request) string
```

constructor 在构链时一次性解析并 canonicalize IP/prefix；第 i 项无效就返回带 `gateway.trusted_proxies[i]` 的 error。不要把无效项静默跳过或退回「信任所有 XFF」。零值 resolver 是合法的空可信集合。

判定顺序：

1. nil request 返回空字符串；
2. 从 `RemoteAddr` 取直连 host；real `net/http` 是 host:port，测试中的 bare IP 也可识别；不能识别为 IP 时永远不信任 XFF；
3. 直连 IP 不命中任何 trusted entry → 返回直连 host，完全忽略 XFF；
4. 命中 → 保留当前「XFF 第一项、trim」语义；无 XFF 时仍返回直连 host；
5. 不读 `X-Real-IP`、不读 forwarded proto、不新增 forwarded header 信任。

这里的 trust 是「信任该代理提供的 XFF 内容」。本计划保留第一项语义，不发明多跳链遍历；Maintenance 明确写出 trusted proxy 必须覆盖/清洗客户端自带的 XFF。

### B. 访问日志保留默认入口，gateway 显式注入同一 resolver

保留：

```go
func ClientIP(r *http.Request) string
func AccessLogMiddleware(next http.Handler) http.Handler
```

但 `ClientIP` 改为零值 resolver 的调用，因此默认永远 RemoteAddr。新增 `AccessLogMiddlewareWithClientIP(next, clientIP)` 承载现有唯一中间件实现；旧 `AccessLogMiddleware` 只转调它并传默认 `ClientIP`。这样 MCP OAuth listener 和既有直接测试自动获得安全默认，不需要修改 mcp 源码。

`ServeHTTPChain` 改为：

```go
func ServeHTTPChain(...) (http.Handler, error)
```

开头从 live config 读取 `Gateway.TrustedProxies`，调用一次 constructor；error 原样包装后返回，不生成一个半安全配置 handler。成功后将同一个 resolver 用于：

- `AccessLogMiddlewareWithClientIP(..., resolver.ClientIP)`；
- `rl.allow(resolver.ClientIP(r))`；
- `gw.clientIP = resolver`，供 `handleWebSessionCreate` 的拒绝日志使用。

`env == nil` 或 live config 为 nil 时，trustedProxies 就是空列表，仍构造零信任 resolver；**只有 `gw != nil` 才把 resolver 保存到 `gw.clientIP`**。既有 `ServeHTTPChain(nil, nil, ...)`（`controlplane_test.go:487-499` 的 `TestServeHTTPChainLogsEveryRequest`）仍应得到可用的 RemoteAddr-only 链，不因 nil env/gw 报错或 panic；给该测试请求加伪造 XFF 时，日志 remote 仍应是 RemoteAddr host。

`Server` 增加私有值字段 `clientIP telemetry.ClientIPResolver`。零值即 RemoteAddr-only，因此直接调用 handler 的既有测试不需要 nil guard 或防御性 fallback。该赋值发生在 listener 启动前，不加锁、不引入并发写；配置变更在**下次构链/进程重启**后生效，不新增 watcher 或定时器。

`serve_run.go` 在 `httpSrv.Run` 前接收 handler+error，错误直接返回，已有 `defer core.Close()` 会清理。**签名变更与全部调用点的机械迁移必须落在 Step 4 同一步**：controlplane_test 4 处、run_control_test 1 处和 serve_run.go 都先接收并检查 error，再跑包测试；不得为了少改测试而保留一个忽略 error 的旧 ServeHTTPChain 包装。

### C. 两处语义的明确结果

- **访问/登录日志**：默认 `remote` 是直连对端；可信代理场景才是 XFF 第一项。伪造 header 不再冒充日志来源。
- **限流**：默认所有伪造 XFF 仍共享直连 IP 的桶；可信代理之后不同真实客户端才分桶。已认证 owner 继续按既有 `requestAuthorized` 逻辑绕过 stranger limiter，本计划不改这一点。

### 行为变更与代价

1. 未配置 `trusted_proxies` 的现有反代部署，日志会显示代理 IP，陌生人共享代理的限流桶；这是有意的 fail-closed 默认，owner 必须显式配置代理 IP/CIDR 恢复客户端粒度。
2. 直接暴露 gateway 的部署不再受客户端伪造 XFF 影响，状态码与正常合法请求不变。
3. 无效代理项使 gateway 在监听前返回配置错误，而不是静默使用不安全/部分配置。
4. 可信集合在构链时固定；改配置需重启/重新构链。解析成本从「每请求」变成「每次启动一次」，resolver 内存随配置项数量有界于该配置本身，不新增 goroutine、timer 或网络调用。

## Files to change

| 文件 | 改动 |
|---|---|
| `pkg/config/config.go` | `Gateway.TrustedProxies` 配置字段 |
| `pkg/config/file_keys.go` | 文件白名单新增 `gateway.trusted_proxies` |
| `pkg/config/file_keys_test.go` | FileRoot/白名单 round-trip 覆盖新字段 |
| `pkg/config/load_test.go` | 真实文件加载 IPv4/IPv6 地址与 CIDR；空默认 |
| `pkg/telemetry/accesslog.go` | 预解析 `ClientIPResolver`；默认 ClientIP 只看 RemoteAddr；共享 access-log 实现 |
| `pkg/telemetry/accesslog_test.go` | 默认忽略 XFF、可信 IP/CIDR、IPv6、非法配置、日志 remote |
| `pkg/gateway/controlplane.go` | 构链时创建一次 resolver；limiter/access log/sign-in 共用；ServeHTTPChain 返回 error |
| `pkg/gateway/server.go` | 私有零值可用的 `clientIP` resolver 字段 |
| `pkg/gateway/serve_run.go` | 在 Run 前传播构链错误 |
| `pkg/gateway/controlplane_test.go` | XFF 伪造限流红→绿、可信代理分桶、日志与 sign-in 同源、更新 4 个调用点 |
| `pkg/gateway/run_control_test.go` | 更新唯一 ServeHTTPChain 调用点并断言 no error |
| `pkg/gateway/api_extra_test.go` | file-schema 期望新增 `gateway.trusted_proxies` |

**不改**：`pkg/mcp/oauth_listener.go`（继续使用安全默认包装）；`pkg/gateway/http_server.go` 的 limiter 算法/TTL；`X-Forwarded-Proto`；前端、go.mod、schema、平台分支、定时器。不得修改或回滚其它 agent 的在途文件。

## Verification

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
# 改动前先存基线：
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort > /tmp/arch-530-before.txt

gofmt -l cmd pkg third_party plugins        # 必须空
CGO_ENABLED=1 go vet -tags fts5 ./...       # 必须静默
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/config ./pkg/telemetry ./pkg/gateway ./pkg/mcp -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort | diff /tmp/arch-530-before.txt -   # 必须无输出
```

本任务登记的 architecture 基线为 4 个预存 FAIL，判据是无新增 FAIL。`server.go` 虽新增 telemetry import，但 `pkg/gateway` 已经依赖 `pkg/telemetry`，包图不变；其余新增 import 均为标准库。因此不重跑 `scripts/package-graph.sh`，不改 graph.json。

## Steps

### Step 1 — 用完整 HTTP 链复现伪造 XFF 绕过限流

在 `pkg/gateway/controlplane_test.go` 新增 `TestRateLimitCannotBeAvoidedByForgingForwardedFor`：构造带有效 gateway token 配置、但 TrustedProxies 为空的 Server/Env；inner 返回 200。每个未认证请求保持同一 `RemoteAddr`，只改变 XFF 第一项，最多发送 400 次。期望修复后必须出现 429；当前代码每次都获得新桶，测试因从未限流而红。

同时改写 `TestClientIPPrecedence`：默认带 XFF 的 request 必须返回 RemoteAddr host，而不是 header。先运行并保存两类红输出。

**Verify**：
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/telemetry ./pkg/gateway -run 'TestClientIPPrecedence|TestRateLimitCannotBeAvoidedByForgingForwardedFor' -count=1 -v`
→ 两测试先 FAIL；gateway 用例必须是「400 次内没有 429」，不是编译/fixture 错。

### Step 2 — 贯通配置字段与文件白名单

修改 `config.go`、`file_keys.go`，更新 file_keys_test、load_test 和 api_extra_test 的 schema 期望。真实 Load 测试只使用文档测试 IP 段，不包含任何本机秘密；验证 nil 默认、IPv4、IPv6、CIDR 原样读入。

**Verify**：
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/config ./pkg/gateway -run 'TestFileSupportedKeysCoverFileRoot|TestFileRootIsTheWholeFile|TestLoad.*TrustedProxies|TestConfigFileSchemaNamesTheSupportedKeys' -count=1` → `ok`。

### Step 3 — 实现预解析 resolver 与安全默认 access log

实现 `ClientIPResolver`、constructor、method 和 `AccessLogMiddlewareWithClientIP`；旧 ClientIP/AccessLogMiddleware 成为零信任默认入口。表测覆盖：无可信集合+伪造 XFF、精确 IP 命中、CIDR 命中/未命中、IPv4/IPv6、无 XFF、bare IP、非法 RemoteAddr、nil request、非法 trusted entry 返回 error。

新增 access-log 集成断言：默认 middleware 带 XFF 时日志 remote 仍是 RemoteAddr；显式可信 resolver 时才是 XFF 第一项。

**Verify**：
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/telemetry -run 'TestClientIP|TestAccessLog.*Client|TestAccessLogMiddlewareReportsOneRecordPerRequest' -count=1` → `ok`。

### Step 4 — gateway 三处共享 resolver，并在同一步迁移所有调用点

修改 ServeHTTPChain、Server 和 sign-in 日志。用有效配置构链后，limiter 与 access log 必须调同一个 method value；不要在任一处重新调用 constructor。nil env/config 使用空可信集合；仅 gw 非 nil 时保存 resolver。无效配置测试断言 handler 为 nil、error 含具体配置下标。

**在同一编辑单元内**完成双返回值机械迁移，然后才允许跑测试：

- `serve_run.go` 接收 handler+error，在 `Run` 之前返回错误；
- `controlplane_test.go` 的 4 个调用点全部接收并断言 no error；
- `run_control_test.go` 的唯一调用点先接收 handler+error，再传给 `httptest.NewServer`。

这样既不会把旧单值调用留在编译期，也不新增忽略错误的兼容 wrapper。既有 `TestServeHTTPChainLogsEveryRequest` 的 nil/nil 调用同步迁移，并增加「伪造 XFF 不改变 remote」断言。

**Verify**：
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'TestRateLimitCannotBeAvoidedByForgingForwardedFor|TestServeHTTPChainRejectsInvalidTrustedProxy|TestWebSessionRoutesThroughFullChain|TestServeHTTPChainLogsEveryRequest|TestRunBoundRoutesForwardToTheOwningReplica' -count=1` → `ok`；该命令会编译整个 gateway 测试包，任何遗漏的旧签名调用都会立即失败，不得留到 Step 6。

### Step 5 — 证明可信代理恢复分桶，直接伪造仍不能绕过

新增 `TestRateLimitUsesForwardedForOnlyFromTrustedProxy`，每个分场景用一条新链，避免共享上一场景的桶：

- **未命中 trusted**：同一 RemoteAddr 每次改变 XFF，仍共用 RemoteAddr 桶并最终 429，与 Step 1 相呼应；
- **可信代理的独立桶**：固定可信 RemoteAddr，先用 XFF=A 连续请求直到亲眼看到 429（最多 400 次），随后**立即**发同 RemoteAddr、XFF=B 的第一个请求，断言它不是 429 且到达 inner。请求顺序不能改成 A/B 交替，也不能只断言最终两个都 429；
- **可信代理无 XFF**：新链上固定可信 RemoteAddr、完全不带 XFF，连续请求直到 429；随后首次带 XFF=B 应进入另一个桶而非 429。配合 resolver 单测，证明无 XFF 的 key 是 RemoteAddr，不是空字符串或上一个 XFF。

新增 access log 与无效 sign-in 各一条端到端断言，确认 remote 与 resolver 结果一致。

**Verify**：
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'TestRateLimit|Test.*SignIn.*Remote|TestServeHTTPChainLogsEveryRequest' -count=1 -v` → 相关测试全 PASS。

### Step 6 — 只对实际执行路径做反证，并审计调用点

调用点迁移已在 Step 4 完成，本步不再编辑它们。反证必须落在完整链实际使用的 `ClientIPResolver.ClientIP`：临时把该方法改为不看 trusted peer、任何请求都先取首个 XFF，再运行 Step 1 的完整链测试；它必须因伪造 XFF 重新分桶而变红，恢复后变绿。**不要只改包级 `ClientIP`**——完整链调用的是 `resolver.ClientIP`，那样反证根本碰不到目标路径。不得 stash/reset 整个工作树。

**Verify**：反证红、恢复绿；`rg -n 'ServeHTTPChain\\(' --glob '*.go' .` 的每个调用都处理两个返回值，无旧单值调用残留。若反证不红，说明测试或修复接错了路径，STOP。

### Step 7 — 全量门禁与范围核对

运行 Verification 全部门，以及 Test plan 的聚焦 `-v` 命令。报告默认行为变化与需要重启的限制，不宣称已做真实反代联调。

**Verify**：gofmt 空、vet 静默、四包测试通过、architecture diff 空；scope 只含 Files to change。

## Test plan

| 测试 | 文件 | 钉住什么 | 红→绿 |
|---|---|---|---|
| `TestRateLimitCannotBeAvoidedByForgingForwardedFor` | `gateway/controlplane_test.go` | 同一 RemoteAddr + 每次不同 XFF 仍必须 429 | 是，当前永不 429 |
| `TestClientIPPrecedence`（改写） | `telemetry/accesslog_test.go` | 默认 RemoteAddr 优先，XFF 不再无条件覆盖 | 是 |
| `TestClientIPResolverTrustsOnlyConfiguredPeers` | 同上 | 精确 IP、CIDR、未命中、IPv4/IPv6、无 XFF | 是（新 API） |
| `TestClientIPResolverRejectsInvalidConfiguration` | 同上 | 非法项有下标错误，不静默忽略 | 是（新 API） |
| `TestAccessLogTrustsForwardedForOnlyFromTrustedProxy` | 同上 | 默认与可信时日志 remote 的两种结果 | 是 |
| `TestRateLimitUsesForwardedForOnlyFromTrustedProxy` | `gateway/controlplane_test.go` | 未命中共享桶；可信时 A 连续至 429、紧接 B 首请求非 429；无 XFF 独立归 RemoteAddr 桶 | 是 |
| `TestServeHTTPChainRejectsInvalidTrustedProxy` | 同上 | 监听前返回 error/nil handler | 是（新签名） |
| `TestServeHTTPChainLogsEveryRequest`（扩展） | 同上 | nil env/nil gw 仍可构链，空可信集合；伪造 XFF 不改变 remote | 回归护栏 |
| 无效 sign-in remote 集成用例 | 同上 | 第三调用点也使用同一 resolver | 是 |
| `TestLoadReadsTrustedProxies` / file-schema | config + gateway tests | 新 key 真实加载且 UI 能发现 | 是（字段当前不存在） |
| 既有 MCP OAuth 与 access-log 套件 | telemetry/mcp | 默认包装行为安全且无回归 | 回归护栏 |

## Done criteria

```bash
grep -c 'type ClientIPResolver struct' pkg/telemetry/accesslog.go                         # 1
grep -c 'func NewClientIPResolver(trustedProxies \[\]string) (ClientIPResolver, error)' pkg/telemetry/accesslog.go # 1
grep -c 'func AccessLogMiddlewareWithClientIP' pkg/telemetry/accesslog.go                 # 1
grep -c 'TrustedProxies \[\]string' pkg/config/config.go                                 # 1
grep -c '"gateway.trusted_proxies"' pkg/config/file_keys.go                               # 1
grep -n 'rl.allow(telemetry.ClientIP(r))\|"remote", ClientIP(r)' pkg/gateway/controlplane.go # 空
grep -n 'telemetry.ClientIP(r)' pkg/gateway/controlplane.go                               # 空（第三处登录日志也已统一）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'TestRateLimitCannotBeAvoidedByForgingForwardedFor|TestRateLimitUsesForwardedForOnlyFromTrustedProxy|TestServeHTTPChainRejectsInvalidTrustedProxy' -count=1 -v
```

- [ ] 三条 gateway 新测试均显示 `--- PASS`，伪造 XFF 用例有改前不 429 → 改后 429 的证据；可信代理用例明确看到 A 先 429、紧接的 B 首请求非 429，无 XFF 的 RemoteAddr 桶另测。
- [ ] 默认 ClientIP、访问日志、登录拒绝日志均忽略不可信 XFF；可信 IP/CIDR 时才取第一项；`ServeHTTPChain(nil, nil, ...)` 仍可用且为零信任。
- [ ] 所有 6 个 ServeHTTPChain 调用点在 Step 4 同一步处理 error并通过包编译；无忽略错误的兼容包装。Step 6 的反证修改的是 resolver method，能实际让完整链测试变红。
- [ ] 默认可信集合为空，无隐式 loopback、hostname DNS、X-Real-IP 或平台分支。
- [ ] resolver 每链只解析一次，无请求期 DNS/goroutine/timer 新增；MCP 默认路径未改源码且测试通过。
- [ ] Verification 全过，architecture 无新增 FAIL；只有本计划文件被修改。
- [ ] 交付报告写明反代部署需显式配置、配置更改需重启，以及未做真实反代联调。

## STOP conditions

1. Drift 锚不一致、已有 resolver/新配置字段，或 ServeHTTPChain 出现本计划未枚举的新调用方。
2. Step 1 没有先红，或红因不是「不同 XFF 让 stranger 永远拿到新桶」；不要继续按猜测修。
3. owner 要求配置热更新立即生效；本计划的构链时解析不承诺这一点，需要先设计并发发布机制，STOP 而不是加锁/watcher 自行扩张。
4. 为保留旧签名而需要忽略 constructor error、无效项静默跳过或「解析失败就信任 XFF」；这些都不是可接受的替代方案。
5. 实际部署需要多跳 trusted-chain 选择或只信代理追加链的特定位置；本计划只保留可信直连时的第一项语义，不能擅自发明另一种链算法。
6. 为修 finding 而修改 limiter TTL/速率、新增平台分支/定时器、改 X-Forwarded-Proto 或把可信判断复制到每个调用点。
7. architecture 出现新 FAIL，或同一验证合理修正后连续失败两次。

## Maintenance

- `ClientIP` 的安全默认是 RemoteAddr-only。未来新增调用点若需要真实客户端，必须复用该 HTTP 链已经构造的 resolver；不要再读一次 XFF 或每请求解析配置。
- `trusted_proxies` 信任的是**当前直连代理**。采用「第一项 XFF」意味着代理必须覆盖/清洗客户端传入的既有 XFF；若代理只是追加且允许客户端伪造首项，需在部署侧修正。支持多跳链是另一项设计，不能悄悄改遍历方向。
- 新配置字段必须继续留在 `FileSupportedKeys`、FileRoot 反射测试和 file-schema 期望中；不要另建环境变量开关或第二来源。
- 无效代理配置阻止启动是有意行为。修改错误文本时保留配置 key 与索引，不能输出任何 gateway token 或请求 header 内容。
- 默认可信集合为空会导致反代后的 stranger 共享桶，这是安全默认的可用性代价。owner 配置反代 IP/CIDR 并重启后，应做一次真实代理 smoke：伪造首跳直连请求、合法代理请求、访问日志与 429 分桶各检查一次。

## Implementation Status

**VERDICT: APPROVE**（advisor 只派发与复核，2026-12-19）。**已 ff-only 合入 dev `29bd1e35`，worktree 与同名分支已删除，未 push**。

- **Worktree/分支**: `.worktrees/exec-530-trusted-proxies`，分支 `exec-530-trusted-proxies`，基线 `4d7e1813`；已删除。
- **Commit**: `29bd1e35` fix(gateway): take forwarded-for only from configured trusted proxies（12 文件，+626/−35）。
- **评审亲跑**: gofmt 空、vet 静默、`pkg/config`/`pkg/telemetry`/`pkg/mcp` ok；`pkg/gateway` 仅 3 条基线既有 `TestParseSlashCommand*` 失败；architecture worktree 仅既有 `TestWebBuildLoadsNoExternalAsset`；新测试与 resolver/limiter/sign-in 同源断言齐备。行为变更：反代部署须显式配置 `gateway.trusted_proxies`（默认空、环回不隐式信任），配置固定于构链时；真实反代 smoke 未做。
