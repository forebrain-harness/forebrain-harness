# Plan 537: 收敛到官方 openai-go，让 Chat Completions 与 Responses 共用一个 SDK

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**: 基线是
> `1cec849d1a090429140ddbbfad421dbda2182030`。先跑
> `git diff --stat 1cec849d1a090429140ddbbfad421dbda2182030 -- go.mod go.sum pkg/llm/openai pkg/architecture/cache_test.go plugins/subscriptions/qoqo`
> 与 `git status --porcelain -- go.mod go.sum pkg/llm/openai plugins/subscriptions/qoqo`。
> 有未提交改动先串行，不能覆盖他人工作。行号漂移不算，只核对内容锚：
>
> ```bash
> grep -c 'github.com/openai/openai-go v1.12.0' go.mod                                           # 基线/当前均 1
> grep -c 'github.com/sashabaranov/go-openai v1.43.0' go.mod                                     # 基线/当前均 1
> grep -c 'openaiclient "github.com/sashabaranov/go-openai"' pkg/llm/openai/compat_llm.go         # 基线/当前均 1
> grep -c 'openaigo "github.com/openai/openai-go"' pkg/llm/openai/error.go                        # 基线/当前均 1
> grep -c 'openaiclient "github.com/sashabaranov/go-openai"' pkg/llm/openai/error.go              # 基线/当前均 1
> grep -c '"github.com/openai/openai-go' pkg/llm/openai/responses_llm.go                          # 基线/当前均 4
> grep -c '"github.com/openai/openai-go"' pkg/architecture/cache_test.go                         # 基线/当前均 1
> grep -c '"github.com/sashabaranov/go-openai"' pkg/architecture/cache_test.go                   # 基线/当前均 1
> ```
>
> 任一计数不符，或 Current state 的代码摘录内容改变，STOP。最后一条不是允许旧 SDK 的
> import，而是 `TestLLMRootDoesNotImportProviderSDKs` 的 forbidden 字符串；完成后必须保留，
> 防止旧依赖回流。

## Status

- **Priority**: P3
- **Effort**: L（compat 的请求、unary、stream、reasoning、错误和测试一起迁移；先落协议 golden）
- **Risk**: MED（公开构造函数可保持不变，但 SDK 默认重试、请求头、SSE 解析和未知字段处理都可能悄悄改变线上协议）
- **Depends on**: none
- **Category**: dependencies / migration（F26）
- **Planned at**: commit `1cec849d`（dev），2026-12-18。所有仓库行号与摘录均指完整基线 `1cec849d1a090429140ddbbfad421dbda2182030`；依赖源码行号指本机已缓存的指定版本。

## Why this matters

同一 `pkg/llm/openai` 包目前让 `sashabaranov/go-openai` 负责 Chat Completions、让官方 `openai/openai-go` 负责 Responses，形成两套 request/stream/error 类型和默认行为。每次修 provider 兼容、重试或错误归一化都要判断“这条路径走哪个 SDK”，并可能只修到一半。官方版本已经覆盖本包需要的 Chat Completions unary/stream 与扩展字段；收敛后 `go.mod` 只有一个直接 OpenAI SDK，同时以协议 golden 证明 provider 可见行为没有变化。

## Current state

### 两个直接依赖与全部 import 点

`go.mod:29` 与 `:34` 实测：

```go
	github.com/openai/openai-go v1.12.0
	github.com/sashabaranov/go-openai v1.43.0
```

对基线执行 `git grep -n 'github.com/openai/openai-go\|github.com/sashabaranov/go-openai' <base> -- '*.go' go.mod`，生产、测试和架构守卫的完整归属如下；没有遗漏其它适配器目录。

| 文件 | 基线位置 | SDK | 承担的职责 |
|---|---|---|---|
| `pkg/llm/openai/compat_llm.go` | `:21` | sashabaranov | Chat Completions client、请求/消息/tools 类型、unary、SSE stream、finish/usage |
| `pkg/llm/openai/responses_llm.go` | `:18-21` | 官方 | Responses API client、typed params、stream、web search、reasoning/items |
| `pkg/llm/openai/error.go` | `:11-12` | 两者 | 把两套 SDK error 归一成 vendor-neutral `llm.APIError` |
| `pkg/llm/openai/compat_llm_test.go` | `:25` | sashabaranov | compat 请求/响应单测与旧 SDK 类型构造 |
| `pkg/llm/openai/error_test.go` | `:15-16` | 两者 | 两类 SDK error 的归一化测试 |
| `pkg/llm/openai/responses_llm_test.go` | `:21-24` | 官方 | Responses 协议测试 |
| `pkg/architecture/cache_test.go` | `:1226-1227` | 字符串而非 import | `TestLLMRootDoesNotImportProviderSDKs` 禁止 llm 根包引入两家 SDK；**两条都保留** |

### compat 的 wire 不只是 SDK struct

`compat_llm.go:80-104` 的顺序是现有兼容行为核心：

```go
	cfg := openaiclient.DefaultConfig(apiKey)
	if baseURL != "" {
		cfg.BaseURL = baseURL
	}
	if hc, ok := cfg.HTTPClient.(*http.Client); ok {
		if hc.Transport == nil {
			hc.Transport = http.DefaultTransport
		}
		hc.Transport = llm.WrapHTTPTransport(hc.Transport)
		hc.Transport = &normalizeOpenAICompatReasoningRoundTripper{inner: hc.Transport}
		hc.Transport = &compatNativeMediaRoundTripper{inner: hc.Transport}
		if normalized := normalizeOpenAIChatAPIPath(apiPath); normalized != "" && normalized != defaultOpenAIChatCompletionsPath {
			hc.Transport = &rewriteOpenAIChatPathRoundTripper{inner: hc.Transport, apiPath: normalized}
		}
		hc.Transport = &enableThinkingChatRoundTripper{inner: hc.Transport, staticVal: topVal, staticOK: topOK}
		if promptCaching {
			hc.Transport = &openAIPromptCacheKeyRoundTripper{inner: hc.Transport}
		}
		hc.Transport = &llm.CacheUsageTransport{Next: hc.Transport}
		if extra != nil {
			hc.Transport = roundTripperWithBase(extra, hc.Transport)
		}
	}
```

`openAIChatCompletionRequestMerged`（`:812-850`）还先合并任意 `paramsJSON`，规范化 token limit/stream usage、`enable_thinking` 与 nested reasoning effort，再绑定 messages/tools。`compat_llm.go:789-809` 的注释明确说 nested `reasoning.effort` 若只经旧 struct marshal/unmarshal 会丢失。迁移不能只把旧类型名换成官方类型名。

现有 stream 在 `compat_llm.go:1089-1103` 每轮 `CreateChatCompletionStream` 并 `Recv`；unary 在 `:1587` 调 `CreateChatCompletion`。`execute`、`executeStructured`、length-continue 和 reasoning replay 都是本包公开构造函数背后的既有行为，签名不能变。

### 错误与重试边界

`error.go:15-24` 明说两个 SDK 都在此归一化；`:29-50` 先处理旧 SDK `RequestError` 再处理其 `APIError`，避免空 body/非 envelope 响应丢失 HTTP status。官方 error 分支在 `:62-77`，保留 status/code/type/message、raw JSON、`Retry-After` 和 rate limit。注意旧 compat 分支没有从 response header 填 `llm.APIError.RetryAfter`，而官方 Responses 分支会填；换成同一官方 error 类型后仍须在 compat 边界保留这个可观察差异，不能顺手统一重试等待。

Forebrain 自己的重试中间件在 `pkg/llm/retry.go`，不属于任何一个 SDK；本计划不修改它。compat transport 对非 2xx 的读取已有 1 MiB 上限（`compat_llm.go:419-448`，`providerErrorBodyLimit` 在 `:29`），该链不能丢。

### 官方 v1.12.0 能力调查：可以正向收敛，但有五个硬注意点

以下不是猜 API；均已打开本机 `$(go env GOMODCACHE)/github.com/openai/openai-go@v1.12.0/` 指定文件核对：

1. `chatcompletion.go:63` 有 `ChatCompletionService.New`，`:87` 有 `NewStreaming`，所以无需保留旧 SDK 来发 Chat Completions。
2. `option/requestoption.go:94-100` 的 `WithMaxRetries` 注释明确：**默认重试两次，0 才只发一次**。compat 必须显式 `option.WithMaxRetries(0)`，否则一次 provider 失败会变成 SDK 内最多三次请求，再叠上 Forebrain retry，改变延迟、账单和用户可见 retry 行为。
3. 官方 `ChatCompletionMessage` 与 `ChatCompletionChunkChoiceDelta` 没有 typed `ReasoningContent`，但 `chatcompletion.go:659-684` 等响应类型的 `JSON.ExtraFields` 保存未知字段，`packages/respjson/respjson.go:72-75` 的 `Field.Raw()` 返回原始 JSON。由此可读取现有 transport 归一后的 `reasoning_content`，不是功能缺失；missing/null/wrong-type 行为必须先 golden。
4. `option/requestoption.go:167-193` 有 `WithJSONSet`，`:232-246` 有 `WithRequestBody`，可保留任意 provider fields；`:127-134` 有 `WithHeaderDel`。官方默认会加 `User-Agent` 与 `X-Stainless-*`，旧 SDK stream 在旧依赖 `client.go:175-178` 会设 `Accept: text/event-stream`、`Cache-Control: no-cache`、`Connection: keep-alive`。因此必须显式处理请求头并用 golden 验证，不能接受 SDK 默认漂移。
5. 官方 `client.go:40-69` 的 `NewClient` **总是先读 ambient** `OPENAI_BASE_URL`、`OPENAI_API_KEY`、`OPENAI_ORG_ID`、`OPENAI_PROJECT_ID`、`OPENAI_WEBHOOK_SECRET`，再应用显式 opts。旧 SDK `config.go:52-60` 的 `DefaultConfig` 固定 `BaseURL = "https://api.openai.com/v1"`、`OrgID = ""`，不读这些变量。迁移必须总是给官方 client 一个确定的 effective baseURL（构造参数为空时用旧默认 URL），覆盖显式 apiKey，并清除/删除 `OpenAI-Organization`、`OpenAI-Project`；webhook secret 对 chat 无 wire 用途也清空，避免 client 状态随环境变化。

**结论**：采用官方 `openai/openai-go` 单向收敛，版本先固定 v1.12.0，不顺手升级。若实现时发现上述能力在真实 compat 路径无法保留某个字段/事件，STOP 并给出 failing golden；不要静默改用第三套手写 HTTP，也不要擅自反向重写 Responses。

### 既有测试范式与缺口

`compat_llm_test.go:1756-1778` 的 `newTestOpenAICompatLLMWithParams` 直接构造 `openAICompatLLM`，只安装 reasoning/path-rewrite 两个 wrapper；它**绕过** `NewCompatLLMWithPromptCaching`/`NewCompatLLMWithTransport` 的 native media、thinking、prompt-cache、CacheUsage 和 injected transport 全链。基线它有 **34 个调用方**。本计划选择不改变这个共享 helper 及其调用方语义，也**禁止新 golden 复用它**；否则迁移漏掉生产构造链也会假绿。

新 golden 直接走两个公开构造函数：

- `NewCompatLLMWithPromptCaching` 指向本地 `httptest.Server`，分别触发 promptCaching 开/关、native media、thinking 和 usage；
- `NewCompatLLMWithTransport` 传入测试 recording transport。它必须实现既有 `baseTransportSetter` 契约（`responses_llm.go:243-269`）：`SetBase(http.RoundTripper)` 保存构造器传入的完整 base chain 且记录调用次数，`RoundTrip` 委托该 base，最终由本地 server 捕获经过全部 wrapper 的 path/query/body/header。断言 `SetBase` 恰好一次、base 非 nil；不要传入无 `SetBase` 的 capture 后丢掉生产 wrapper。已有 QoQo 无 `SetBase` 路径仍由其既有测试覆盖。

可复用 `openAICompatTestHTTPResponse` 和 response writers，但不另造绕过公开构造的 LLM harness。`:381-458` 已展示 path/query 范式，`:512-565` 已覆盖 raw provider error 与空 502 status；stream usage/tool/reasoning/cancel 也有大量既有测试。

缺口是**跨 SDK 不变的生产路径 golden**：公开构造与完整 transport、完整请求 JSON/header、ambient 环境隔离、固定 SSE 输入事件序列，以及 SDK 内只发一次 HTTP。先在旧 SDK 上把这些测试追加到既有 `compat_llm_test.go` 并全绿，迁移时该 golden 测试块（`// BEGIN SDK GOLDEN` … `// END SDK GOLDEN` 标记内）字节不变。注：`pkg/architecture` 守卫禁止新建三下划线且无配对生产文件的 `compat_sdk_golden_test.go`，故 golden 不建独立文件。

## Approach

### 方向与不变量

- 只保留官方 `github.com/openai/openai-go v1.12.0`；不升级版本、不引入新依赖。`NewCompatLLMWithPromptCaching`、`NewCompatLLMWithTransport` 等公开构造函数签名、返回的 `llm.LLM` 语义保持不变。
- `responses_llm.go` 不重写；它已经是官方 SDK。本计划只让 compat 与它汇合，并保留 Responses 当前行为（包括其现有 client 配置）。
- 新 golden 必须经 `NewCompatLLMWithPromptCaching`/`NewCompatLLMWithTransport` 公开构造，SetBase recording transport 委托完整 base chain；不得调用 `newTestOpenAICompatLLMWithParams` 或手工实例化 `openAICompatLLM`。它先在旧 SDK 上通过，迁移中 `// BEGIN SDK GOLDEN` 到 `// END SDK GOLDEN` 之间的 golden 测试块一个字节都不改。请求 JSON 用解析后的结构比较（对象 key 顺序不是协议语义），path/raw query/**完整 header map** 精确比较；响应使用固定 provider bytes，比较 `llm.Result`、usage、reasoning、tool calls 和 sink 事件序列。若要求改 golden 才能绿，STOP。
- compat 官方 client 的 effective baseURL 必须确定：构造参数非空用它，为空显式用旧 SDK 的 `https://api.openai.com/v1`，因此 ambient `OPENAI_BASE_URL` 永远不能改变请求。显式 `WithAPIKey(apiKey)` 覆盖 ambient key；若 apiKey 为空，再 `WithHeaderDel("Authorization")`，匹配旧 SDK 不发空 Bearer 的行为。清空 organization/project/webhook client 值，并在显式 opts 末尾 `WithHeaderDel("OpenAI-Organization")`、`WithHeaderDel("OpenAI-Project")`，保证 header map 中键也不存在。新增 `t.Setenv` golden 覆盖空/显式 baseURL、空/非空 apiKey 与完整 header 集。
- 保留 `openAIChatCompletionRequestMerged` 所代表的合并规则和 transport 包装顺序。可以用官方 `WithRequestBody` 发送**最终**合并字节，或以 `WithJSONSet` 应用 overlay；不得提前缓存 body 后又在 length-continue/structured 路径修改 `Messages`、`StreamOptions`、`ResponseFormat`，造成 stale request。
- compat 请求使用官方 typed params/response 作为主干，但现有 provider 扩展字段、reasoning alias 和 media 必须经最终 body/response golden 证明不丢。不要新增另一套公开 wire API。

### 迁移映射

| 旧职责/类型 | 官方目标 | 必须保持的约束 |
|---|---|---|
| `*openaiclient.Client`、`DefaultConfig`、`NewClientWithConfig` | `openaigo.Client`、`NewClient`、确定的 `WithBaseURL`/`WithAPIKey`/`WithHTTPClient` | transport 链原顺序；compat 加 `WithMaxRetries(0)`；空 baseURL 显式用旧默认；清除 ambient org/project/webhook 并删除对应 header |
| `ChatCompletionRequest` | `ChatCompletionNewParams` + 每请求 JSON options/final body | params overlay、token limit、stream usage、reasoning hoist 不变 |
| `ChatCompletionMessage`/parts/tools | 官方 message/content/tool param 与 response 类型 | role、text/image/tool result、schema、Strict=false、顺序不变 |
| `CreateChatCompletion` | `client.Chat.Completions.New` | unary path/query、headers、finish/usage 不变 |
| `CreateChatCompletionStream` + `Recv` | `NewStreaming` + `Next`/`Current`/`Err`/`Close` | 固定 SSE 事件序列一致；所有出口关闭 stream，context cancel 可中断 |
| `ReasoningContent` 字段 | response `JSON.ExtraFields["reasoning_content"].Raw()` + JSON decode | missing/null/empty/malformed 行为由 golden 钉住；outbound 仍按 alias replay |
| 旧 `RequestError`/`APIError` | 官方 `openaigo.Error` 与现有 raw-error transport | status/body/code/type/rate-limit/Retry-After 对外归一结果一致；在既有 compat 边界标识协议来源，避免改变 Responses 的 header 语义，也不新增第二个 retry loop |

### 请求头与资源约束

- 用 per-request options 删除官方独有 `User-Agent`/`X-Stainless-*` 标识头（lang、package-version、OS、arch、runtime、runtime-version、retry-count、timeout）以及 ambient `OpenAI-Organization`/`OpenAI-Project`，并恢复旧 unary/stream 的 Accept 与 stream Cache-Control/Connection。以 golden 捕获到的旧 SDK 实际**完整 header map**为准；空字符串键也算漂移。若官方在更内层重新加入无法删除的头，STOP，不用“应该没关系”放行。
- 禁用 compat SDK 内 retry，避免隐藏的重试等待和重复计费；不新增定时器、平台分支或后台 goroutine。
- 保留既有 1 MiB raw-error 限制和 transport body close；官方 stream 必须 `Close`，不能在 error/EOF/cancel 路径泄漏连接。不要为了迁移再对完整 SSE 做额外无界缓冲。

## Files to change

| 文件 | 改动 |
|---|---|
| `pkg/llm/openai/compat_llm.go` | compat client/request/unary/stream/response 类型迁到官方 SDK；固定默认 URL、清除 ambient org/project，保留现有 merge/transport/replay 行为 |
| `pkg/llm/openai/compat_llm_test.go` | **先在文件末尾追加**被 `// BEGIN SDK GOLDEN` / `// END SDK GOLDEN` 标记包住的 SDK-agnostic 生产构造/全 transport/ambient/协议 golden（`TestCompatSDKGolden*`，迁移前后标记块字节不变，不得使用绕过公开构造的共享 helper）；迁移中只把该标记块之外旧 SDK 类型耦合的单测改为官方类型或 HTTP 行为测试 |
| `pkg/llm/openai/error.go` | 删除旧 SDK error 分支与只为旧类型服务的 dead helper；保留官方归一和可观察错误语义 |
| `pkg/llm/openai/error_test.go` | 旧 SDK error 构造改为官方/HTTP-level 等价用例；保持 status/raw body/rate-limit 覆盖 |
| `pkg/architecture/cache_test.go` | 保留 root-only `TestLLMRootDoesNotImportProviderSDKs`；新增递归遍历 `pkg/llm/openai`（含测试）的旧 SDK import 禁止检查 |
| `go.mod` | `go mod tidy` 后只移除 `github.com/sashabaranov/go-openai` 直接依赖；官方版本仍 v1.12.0 |
| `go.sum` | tidy 移除旧 SDK 不再需要的校验行 |

**不改**：`pkg/llm/openai/responses_llm.go`、`responses_llm_test.go`（除非编译所迫；那时 STOP）、`pkg/llm/retry.go`、`stream_failure.go`、公开构造函数签名、现有 root-only `TestLLMRootDoesNotImportProviderSDKs` 的语义、`plugins/subscriptions/qoqo`（只跑其测试）、其它 provider。`pkg/architecture/cache_test.go` 只允许新增上述递归守卫，不能改写/删除 root-only 守卫。内部 `pkg/...` import 图不变，因此不重跑 `scripts/package-graph.sh`。

## Verification

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export PLAN_TMP="$(mktemp -d)"

# 改动前基线与 architecture 4 个预存 FAIL。
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/llm/openai ./pkg/llm ./plugins/subscriptions/qoqo -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 > "$PLAN_TMP/arch.before.out" 2>&1 || true
grep -E '^\s*--- FAIL' "$PLAN_TMP/arch.before.out" | sort > "$PLAN_TMP/arch.before"
wc -l < "$PLAN_TMP/arch.before"    # 期望 4；否则 STOP

# Step 1 golden 在旧 SDK 上必须全绿，然后冻结标记块字节。
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/llm/openai -count=1 -run 'TestCompatSDKGolden' -v
awk '/^\/\/ BEGIN SDK GOLDEN/,/^\/\/ END SDK GOLDEN/' pkg/llm/openai/compat_llm_test.go > "$PLAN_TMP/sdk_golden.before"
test -s "$PLAN_TMP/sdk_golden.before"

# 迁移中与最终都跑同一 golden；不得修改冻结标记块。
awk '/^\/\/ BEGIN SDK GOLDEN/,/^\/\/ END SDK GOLDEN/' pkg/llm/openai/compat_llm_test.go > "$PLAN_TMP/sdk_golden.after"
cmp "$PLAN_TMP/sdk_golden.before" "$PLAN_TMP/sdk_golden.after"   # 必须静默
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/llm/openai -count=1 -run 'TestCompatSDKGolden' -v

# 最终强制门：
gofmt -l cmd pkg third_party plugins        # 必须空
CGO_ENABLED=1 go vet -tags fts5 ./...       # 必须静默
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/llm/openai ./pkg/llm ./plugins/subscriptions/qoqo -count=1
CGO_ENABLED=1 go build -tags fts5 ./...     # 公开构造函数调用方全部编译
go mod tidy -diff                           # 必须空

FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 > "$PLAN_TMP/arch.after.out" 2>&1 || true
grep -E '^\s*--- FAIL' "$PLAN_TMP/arch.after.out" | sort > "$PLAN_TMP/arch.after"
comm -13 "$PLAN_TMP/arch.before" "$PLAN_TMP/arch.after"   # 必须无输出：没有新增 FAIL
```

所有 golden/单测均为本地 RoundTripper 或 `httptest`，不得访问真实 provider、打印凭据或启用 live probe。architecture 的 `|| true` 不允许掩盖编译错误/panic。若 before 测试红，先汇报基线，不得通过修改 golden 制造一致。

## Steps

### Step 1 — 在旧 SDK 上落 SDK-agnostic golden 并冻结

在 `compat_llm_test.go` 末尾追加 golden 测试块（以 `// BEGIN SDK GOLDEN` 开始、`// END SDK GOLDEN` 结束），**不得调用 `newTestOpenAICompatLLMWithParams`**；本步也不改它及其 34 个调用方（Step 2 只允许为 SDK 类型迁移做保持语义的编译适配）。用本地 `httptest.Server` 分别经 `NewCompatLLMWithPromptCaching` 与 `NewCompatLLMWithTransport` 构造。后者使用实现 `SetBase` 的 recording transport：保存并委托构造器给予的完整 base chain，断言 SetBase 一次且非 nil，server 在 wrapper 之后捕获最终请求。默认 baseURL 用例在 recording transport 中先记录逻辑目标 URL，再把 clone 的 scheme/host 指向本地 server 后委托 base，从而不断言前发真实外网请求；显式 baseURL 用例直接指向 server。加入下表六组测试；请求 body 在比较前 `json.Unmarshal` 为结构并做 deep equal，完整 header map（含键缺失）直接比较，SSE 使用固定字节。测试只通过公开 compat 构造函数和 `llm.LLM` 观察行为，不 import 任一 SDK。

| 新测试 | 必须覆盖 |
|---|---|
| `TestCompatSDKGoldenPublicConstructorsAndUnaryWire` | 两个公开构造路径；SetBase 契约与完整 native media/thinking/prompt-cache/CacheUsage/transport 链；非 reasoning 与 reasoning 模型完整 JSON、provider extension、nested reasoning effort、token limit、stream=false、messages；path/query 和完整 headers |
| `TestCompatSDKGoldenEnvironmentAndDefaults` | 对每个环境变量使用 `t.Setenv` 非空哨兵；空 baseURL 最终仍为旧 `https://api.openai.com/v1/chat/completions`，显式 baseURL 走其 URL；空/非空 apiKey 均不被 ambient 改变（空 key 无 Authorization 键）；两种 baseURL 下完整 header map 均无 OpenAI-Organization/OpenAI-Project 键及官方标识头；不发真实外网请求 |
| `TestCompatSDKGoldenStructuredAndToolsWire` | tools 顺序、Strict=false、JSON schema response_format、text/image/tool-result message；最终结构与旧 SDK 相同 |
| `TestCompatSDKGoldenStreamWireAndEvents` | stream options、旧 stream headers；固定 SSE 中 content、reasoning alias、tool-call fragments、usage、finish/[DONE] 对应的结果与 sink 事件序列 |
| `TestCompatSDKGoldenProviderErrors` | envelope、非 envelope JSON、text、空 502；unary/stream 可观察 status/body/code/type/rate-limit/Retry-After 与 `llm.IsRetryableNetworkError` |
| `TestCompatSDKGoldenSingleHTTPAttempt` | 可重试的 500 响应下直接调用 compat `Execute` 恰好 1 个 HTTP request；防止官方默认两次 retry 混入 |

**Verify（先在旧 SDK 上全绿）**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/llm/openai -count=1 -run 'TestCompatSDKGolden' -v
awk '/^\/\/ BEGIN SDK GOLDEN/,/^\/\/ END SDK GOLDEN/' pkg/llm/openai/compat_llm_test.go > "$PLAN_TMP/sdk_golden.before"
test -s "$PLAN_TMP/sdk_golden.before"
```

期望六组及 subtests 全 PASS。此时是 characterization，不要求红→绿；任何 golden 若只能靠修改生产行为才成立，说明现状理解错误，STOP。

### Step 2 — 一次性迁移完整 compat 调用单元，保持 golden 不变

在同一个可编译步骤内完成：官方 client 构造、`WithMaxRetries(0)`、确定的 effective baseURL（空参数显式使用旧默认 URL）、显式 apiKey（空 key 额外删除 Authorization）、清空 ambient org/project/webhook 并删除 org/project headers、request/message/tools/response-format 映射、unary/stream 调用、reasoning ExtraFields accessor、stream Close、其余 header options，以及 compat error 来源在既有归一边界的保留。保留两个公开构造函数与 transport 顺序；旧 SDK 暂时仍在 `error.go`/go.mod 中，等下一步清理。compat/Responses 对 `Retry-After` 的旧有差异必须在这一步就通过 golden，不能留到 Step 3 才暂时红。

适配 `compat_llm_test.go` 中直接引用旧 request/message 类型的测试，但 `// BEGIN SDK GOLDEN` 到 `// END SDK GOLDEN` 的标记块不得改。不要改 `responses_llm.go`。

**Verify**：

```bash
awk '/^\/\/ BEGIN SDK GOLDEN/,/^\/\/ END SDK GOLDEN/' pkg/llm/openai/compat_llm_test.go > "$PLAN_TMP/sdk_golden.after"
cmp "$PLAN_TMP/sdk_golden.before" "$PLAN_TMP/sdk_golden.after"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/llm/openai -count=1 -run 'TestCompatSDKGolden' -v
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/llm/openai -count=1
```

期望 golden 字节相同、全部 PASS。尤其 `SingleHTTPAttempt` 若看到 2/3 次请求，先修 `WithMaxRetries(0)`；若默认 URL 被 ambient 改写、org/project 键出现、SetBase 未收到完整链或任一 wrapper 未生效，修生产构造/options；headers/body/events 差异只能修迁移代码，不能修 golden。

### Step 3 — 收敛错误归一化并跑共享 retry 测试

删除 `error.go` 对 `openaiclient.RequestError`/`APIError` 的分支；保留官方 `openaigo.Error` 分支。`codeString` 若只服务旧 untyped Code 则删除，否则保留实际使用方。把 `error_test.go` 的旧 SDK 构造改为官方 error 或经本地 HTTP 产生的等价错误，不能删除空 body、非 envelope、raw text、Retry-After 覆盖。

运行 `pkg/llm` 的 network/stream retry 测试，确认共享分类层看到相同 `llm.APIError`；不改 retry policy。

**Verify**：

```bash
awk '/^\/\/ BEGIN SDK GOLDEN/,/^\/\/ END SDK GOLDEN/' pkg/llm/openai/compat_llm_test.go > "$PLAN_TMP/sdk_golden.after"
cmp "$PLAN_TMP/sdk_golden.before" "$PLAN_TMP/sdk_golden.after"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/llm/openai -count=1 -run 'TestNormalizeError|TestCompatSDKGoldenProviderErrors|TestOpenAICompatLLM'
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/llm -count=1 -run 'TestNetworkRetry|TestRequestLevelDecision|TestStreamRetry|TestRetry'
```

期望全部 PASS，错误中保留 HTTP status 与 provider body，不出现额外 decoder noise 或新重试次数。

### Step 4 — 加递归防回流守卫并删除旧依赖

确认生产与测试旧 SDK import 都已删除。保留 `pkg/architecture/cache_test.go` 现有 root-only `TestLLMRootDoesNotImportProviderSDKs` 原样，再新增 `TestOpenAIAdapterTreeDoesNotImportLegacySDK`：用 `filepath.WalkDir` 递归遍历 `pkg/llm/openai` 下**所有 `.go`（包括 `_test.go`）**，以现有 `parser.ParseFile(..., parser.ImportsOnly)` 方式检查 import；`github.com/sashabaranov/go-openai` 本身或任何子包都记 violation，`checked == 0` 必须失败以避免空目录假绿。root-only 守卫继续禁止 llm 根包引入两个 SDK，新守卫专门禁止旧 SDK 回流 compat/openai 适配器树，二者职责不同，不能互相替代。

随后运行 `go mod tidy`。检查 go.mod/go.sum diff 只有旧依赖及不再需要的校验项，官方仍 v1.12.0；若 tidy 顺手升级/改动其它依赖，STOP 并恢复无关 diff。

**Verify**：

```bash
! git grep -n 'github.com/sashabaranov/go-openai' -- '*.go' ':(exclude)pkg/architecture/cache_test.go'
grep -c '^func TestLLMRootDoesNotImportProviderSDKs' pkg/architecture/cache_test.go          # 1
grep -c '^func TestOpenAIAdapterTreeDoesNotImportLegacySDK' pkg/architecture/cache_test.go    # 1
grep -c '"github.com/sashabaranov/go-openai"' pkg/architecture/cache_test.go                 # 2：root-only＋递归新守卫
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 -run 'TestLLMRootDoesNotImportProviderSDKs|TestOpenAIAdapterTreeDoesNotImportLegacySDK'
grep -c 'github.com/openai/openai-go v1.12.0' go.mod                                         # 1
grep -c 'github.com/sashabaranov/go-openai' go.mod                                           # 0
go mod tidy -diff                                                                            # 空
go list -m all | grep 'github.com/sashabaranov/go-openai'                                    # 空；若仍有传递依赖，STOP 查来源
```

期望两个架构守卫都 PASS，旧 SDK 只剩这两处 forbidden 字符串，go.mod/go.sum 干净。最后一条 module grep 的“无匹配”是期望结果，不是命令异常。

### Step 5 — 全套验证与索引

运行 Verification 的最终 gofmt、vet、三包测试、全仓 build、tidy-diff、architecture 无新增 FAIL；再次 cmp golden。确认只改 Files to change 后更新索引（若 reviewer 维护则跳过）。

**Verify**：

```bash
gofmt -l cmd pkg third_party plugins
CGO_ENABLED=1 go vet -tags fts5 ./...
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/llm/openai ./pkg/llm ./plugins/subscriptions/qoqo -count=1
CGO_ENABLED=1 go build -tags fts5 ./...
awk '/^\/\/ BEGIN SDK GOLDEN/,/^\/\/ END SDK GOLDEN/' pkg/llm/openai/compat_llm_test.go > "$PLAN_TMP/sdk_golden.after"
cmp "$PLAN_TMP/sdk_golden.before" "$PLAN_TMP/sdk_golden.after"
comm -13 "$PLAN_TMP/arch.before" "$PLAN_TMP/arch.after"
```

期望 gofmt 空、vet 静默、测试/build PASS、golden 不变、无新增 architecture FAIL。

## Test plan

| 测试 | 文件 | 钉住什么 | 红→绿/性质 |
|---|---|---|---|
| 六组 `TestCompatSDKGolden*` | `compat_llm_test.go`（`// BEGIN SDK GOLDEN` 标记块） | 公开构造/SetBase/完整 transport、ambient 默认与 headers、请求结构、SSE 事件、错误归一、单 HTTP attempt | 旧 SDK 上先全绿；迁移前后标记块 cmp 相同，持续全绿 |
| `TestOpenAICompatLLMUsesDefaultChatCompletionsPath`、`...RewritesChatCompletionsPath` | `compat_llm_test.go` | base URL、自定义 apiPath、raw query | 既有回归，迁移后继续 PASS |
| `TestOpenAICompatLLMStreamEnablesIncludeUsage`、usage/tool/reasoning/cancel 系列 | 同上 | stream usage 不重复、tool boundary、reasoning replay、取消/EOF | 既有回归，继续 PASS |
| `TestOpenAICompatLLMPreservesRawProviderErrorBody`、`...RequestErrorKeepsTheHTTPStatus` | 同上 | 非 envelope/空 502 不丢 body/status；测试名可随实现调整但覆盖不可删 | 迁移为官方/HTTP-level 等价测试 |
| `TestNormalizeError*` | `error_test.go` | 官方与 compat 归一后 vendor-neutral error 语义 | 全绿；旧 SDK 专属构造替换，不降低矩阵 |
| `TestNetworkRetry*`、`TestRequestLevelDecision*`、`TestStreamRetry*` | `pkg/llm` | SDK 外重试预算、分类与通知不变化 | 全绿；请求次数不能放大 |
| QoQo subscription 测试（不启用 live probe） | `plugins/subscriptions/qoqo` | 自定义 transport 无 `SetBase` 的公开 compat 路径仍编译/工作 | 全绿、无真实网络 |
| `TestLLMRootDoesNotImportProviderSDKs`＋`TestOpenAIAdapterTreeDoesNotImportLegacySDK` | `pkg/architecture/cache_test.go` | 保留 llm 根 root-only 守卫；递归禁止旧 SDK 回流 `pkg/llm/openai` 生产与测试 | 两个聚焦测试 PASS；基线 4 FAIL 之外无新增 |

没有 live provider 验收，也不以墙钟 benchmark 判定 stream 等价；协议 golden 与请求次数是可重复判据。

## Done criteria

```bash
# 1. 只有一个直接 OpenAI SDK，版本未漂移。
grep -c 'github.com/openai/openai-go v1.12.0' go.mod                    # 1
grep -c 'github.com/sashabaranov/go-openai' go.mod                      # 0
go list -m all | grep 'github.com/sashabaranov/go-openai'               # 空
go mod tidy -diff                                                       # 空

# 2. Go 源码没有旧 SDK import；两处残留字符串分别是 root-only 与 openai-tree 递归守卫。
! git grep -n 'github.com/sashabaranov/go-openai' -- '*.go' ':(exclude)pkg/architecture/cache_test.go'
grep -c '"github.com/sashabaranov/go-openai"' pkg/architecture/cache_test.go # 2
grep -c '"github.com/openai/openai-go"' pkg/architecture/cache_test.go       # 1（root-only 守卫）
grep -c '^func TestLLMRootDoesNotImportProviderSDKs' pkg/architecture/cache_test.go # 1
grep -c '^func TestOpenAIAdapterTreeDoesNotImportLegacySDK' pkg/architecture/cache_test.go # 1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 -run 'TestLLMRootDoesNotImportProviderSDKs|TestOpenAIAdapterTreeDoesNotImportLegacySDK'

# 3. golden 字节未变，完整相关测试通过。
awk '/^\/\/ BEGIN SDK GOLDEN/,/^\/\/ END SDK GOLDEN/' pkg/llm/openai/compat_llm_test.go > "$PLAN_TMP/sdk_golden.after"
cmp "$PLAN_TMP/sdk_golden.before" "$PLAN_TMP/sdk_golden.after"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/llm/openai ./pkg/llm ./plugins/subscriptions/qoqo -count=1

# 4. 全仓编译与格式/vet。
gofmt -l cmd pkg third_party plugins
CGO_ENABLED=1 go vet -tags fts5 ./...
CGO_ENABLED=1 go build -tags fts5 ./...

# 5. 无新增 architecture FAIL，范围只含 Files to change 所列文件。
comm -13 "$PLAN_TMP/arch.before" "$PLAN_TMP/arch.after"
git status --porcelain -- go.mod go.sum pkg/llm/openai pkg/architecture/cache_test.go pkg/llm/retry.go pkg/llm/stream_failure.go plugins/subscriptions/qoqo
```

所有命令满足注释期望值；`pkg/architecture/cache_test.go` 只能新增递归守卫且 root-only 守卫无 diff，`responses_llm.go`、共享 retry 文件和 QoQo 源码不应有 diff。reviewer 还要核对 compat client 明确 `WithMaxRetries(0)`、空 baseURL 使用旧默认、ambient org/project 被清除且 headers 删除、stream 全路径 Close、公开构造函数签名未变。

## STOP conditions

1. drift 锚或 Current state 摘录不符，或工作树有他人未提交的相关改动。
2. before 基线测试失败，六组 golden 无法在旧 SDK 上原样全绿，或 golden 绕过两个公开构造函数/复用 `newTestOpenAICompatLLMWithParams`、没有验证 SetBase 完整 base chain。
3. 官方 v1.12.0 的真实 compat 路径无法表达某个现有 provider 字段、reasoning alias、media、structured output 或 stream 事件；提交 failing golden 后 STOP，不换第三套实现。
4. 为通过迁移需要修改冻结 golden、放宽结构/完整 header map 比较、忽略 ambient 环境/path/query、删除错误矩阵或接受额外 HTTP retry。
5. 官方默认 `User-Agent`/`X-Stainless-*`、ambient `OpenAI-Organization`/`OpenAI-Project` 无法删除，旧 stream headers 无法恢复，或空/显式 baseURL 不能得到旧有最终 URL；空字符串 header 键也算 drift。
6. `WithMaxRetries(0)` 后请求数仍大于旧 SDK，或 Forebrain 共享 retry 需要改 policy 才能通过。
7. 官方 response ExtraFields 无法保留 reasoning 的 missing/null/malformed 语义；不要静默丢 reasoning。
8. 实现需要升级官方 SDK、修改 Responses、公开构造函数、QoQo transport、内部包分层或新增依赖/平台分支/定时器。
9. `go mod tidy` 改动无关依赖，或旧 SDK 仍作为传递模块存在；先查明来源，不强制 hack go.mod。
10. stream/error 路径需要无界读取、无法关闭 body，或 cancellation 不能打断；停止迁移而不是引入资源回归。
11. `pkg/architecture` 出现新增 FAIL，root-only 守卫被删改，或新增递归守卫没有覆盖 `pkg/llm/openai` 全部生产/测试 Go 文件、空目录仍通过。
12. 同一验证两次合理修正仍失败；保留 golden 输出和请求捕获并汇报。

## Maintenance

- `pkg/llm/openai` 是唯一允许接触官方 OpenAI SDK 的适配器；`pkg/llm` 根包继续只读 `llm.APIError`。root-only 守卫与 openai-tree 递归旧 SDK 守卫都要保留，分别防止根包依赖和 compat 适配器回流。
- compat 的官方 client 必须继续显式 `WithMaxRetries(0)`、固定 effective baseURL 并清除 ambient org/project。升级官方 SDK 时先重跑六组 golden，检查默认环境读取、retry/header/body 序列化是否改变；不能把升级与协议修复混在一个提交。
- provider 新字段优先通过现有 params merge/官方 JSON option 扩展，不要为单一 provider 新增平台分支或复制一份 request builder。新增字段必须加入 unary/stream golden。
- reasoning 的 typed 字段仍不是官方 Chat Completions 的完整契约；response ExtraFields accessor 与 outbound alias replay 是一对。修改其中一侧时必须同时跑 unary、stream 和跨 provider replay 测试。
- 所有 stream 分支都要关闭官方 stream 并保留 context cancellation；错误响应继续经过现有限长 transport。网络重试只能由 Forebrain 共享中间件拥有，避免双层预算。
- 本计划刻意不统一 Responses 与 Chat Completions 的高层语义、不改 QoQo 协议、不重排共享 retry；这些超出“一个 OpenAI SDK”目标。

## Implementation Status

**VERDICT: APPROVE**（advisor 只派发与复核，2026-12-19；首轮因 `compat_sdk_golden_test.go` 违反 architecture 命名守卫 STOP，修订为 `compat_llm_test.go` 内标记块后完成）。**已 ff-only 合入 dev `ba01c1b0`，worktree 与同名分支已删除，未 push**。

- **Worktree/分支**: `.worktrees/exec-537-one-openai-sdk`，分支 `exec-537-one-openai-sdk`，基线 `50150184`；已删除。
- **Commit**: `ba01c1b0` refactor(llm): one official OpenAI SDK for chat and responses（7 文件，+2131/−453：`compat_llm.go`、`compat_llm_test.go` 含 `// BEGIN SDK GOLDEN` 标记块、`error.go`、`error_test.go`、`pkg/architecture/cache_test.go` 递归守卫、`go.mod`/`go.sum`）。
- **评审亲跑**: gofmt 空、vet 静默；`pkg/llm/openai`/`pkg/llm`/`plugins/subscriptions/qoqo` ok；architecture 两项 SDK 守卫 PASS；`go mod tidy -diff` 空；`go.mod` 旧 SDK 0 命中、官方 v1.12.0 保留。DoD：只剩官方 openai-go；递归守卫禁止旧 SDK 回流。
- **Follow-up（537 回归，539 full e2e 暴露）**: 官方 SDK 把 `"model"` 序列化在 messages 之后，`pkg/telemetry/exchange.go` `requestModel` 只扫前 4KiB 导致 logs 页 `model=` 为空。已由 `69b3e3d5` fix(telemetry) 改为扫完整 body 并加 `TestExchangeModelAfterLongMessages` 回归（红→绿），合入 dev。
- **Follow-up（2026-12-19 既有问题清理）**: 官方 SDK 要求 SSE 空行分帧，qodercn/qoqo `unwrapQoderSSEStream` 单 `\n` 导致 `stream closed before any event`，由 `0d340e9d` 改为 `\n\n` 并补 qoqo Execute 回归；数组形态 assistant `content` 行为由 `fbe6db69` 恢复为 `MultiContent`→`llm.Message.Parts`（text/image_url）并加回归（golden 块未改）。
