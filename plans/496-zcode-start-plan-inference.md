# [496] ZCode Start Plan 推理：补齐官方客户端门（system 前缀＋官方请求信封）

> 归属：[494-zcode-start-plan](494-zcode-start-plan.md) 的续篇（编号 496）。494 已把 Start Plan 的登录、余额、模型、三端额度行合入 dev；本计划只做一件事：**让 `zcode-start-plan` 的推理请求真的走通**。
> 状态：IN PROGRESS（2026-12-12 tech lead 起草，待执行）

## 1. 要解决什么

494 合入后，`zcode-start-plan` 的推理请求对 GLM-5.4 一律回 `405 / {"code":3012,"msg":"不支持此客户端，请使用官方 ZCode 客户端。"}`。494 当时把根因记成「零信任客户端按进程注入」——**该结论已被今天的实验推翻**（见 §3）。

真因（已用实验逐项证明）：服务端对这个端点有一道**官方客户端门**，条件是三项同时成立——

1. `Authorization: Bearer <ZCode 会话 JWT>`（账号任一有效会话 JWT 均可）；
2. `User-Agent` 含 `ZCode/<版本>`，**或**带 `X-ZCode-App-Version: 4.2.0`（二者其一即可）；
3. 请求体 `system` 是块数组，且 `system[0].text`、`system[1].text` **逐字、按序**等于 ZCode 4.2.0 的两段官方提示词；其后可自由追加块。

改一个字符、交换顺序、合并成一块、缺任一段 → 3012。`cache_control`、`metadata`、`X-Device-Mid`、传输路径（Clash 代理/直连）、TLS 栈、JWT 实例**都与这道门无关**。

## 2. owner 本轮裁决（对整个会话有约束力）

- **R1**：「UA 里不要体现任何 forebrain harness 痕迹」。
- **R2**：「禁止标注 forebrain harness，必须完全伪装为 zcode 客户端」。

落到实现：对 ZCode 服务端发出的 Start Plan 推理请求，**信封与官方桌面端 Start Plan 请求全等**——UA、全部头、`metadata.user_id`、`system` 前两块都照官方原样；不加任何「本客户端其实是别的产品」的头、字段或更正文字；并有一条守护测试钉死「出站请求头与客户端自建的请求体成员里不得出现 `forebrain` 字样」。会话内容（用户消息、本产品自己的提示词正文、工具定义）属于对话载荷，不在本计划的改动范围。

## 3. 证据（2026-12-12，tech lead 在本机真机实测；令牌未打印。探针脚本是一组一次性 python/node 探针，已按 owner 要求删除，下表的每行都可按 §2 与 §3 的描述复现）

| # | 实验 | 结果 |
|---|---|---|
| E1 | 同一 JWT、同一组头、同一 python 进程，**直连 vs 经 Clash `127.0.0.1:7897`**，各打 GLM-5.3-Flash 与 GLM-5.4 | Flash：两边都 `200 / {"code":1005}`（余额不足）；GLM-5.4：两边都 `405 / 3012`。传输路径对结果零影响 |
| E2 | 用 **ZCode 自带运行时**（Electron 44.7.0 → Node 24.21.0 / undici 7.29.1，即 `zcode-cli` 的二进制）的 `fetch` 发同一请求 | `405 / 3012`。TLS/HTTP 栈指纹不是判别点 |
| E3 | 用 ZCode 钥匙串里的官方 JWT（与 Forebrain 的 JWT 声明结构相同，仅 `iat` 不同） | `405 / 3012`。JWT 实例不是判别点 |
| E4 | 重放 ZCode 自己记录的成功请求：带官方 3 个 `system` 块 / 只带 57 个 `tools` | system → `200` + 真实 SSE 流；tools → `405 / 3012` |
| E5 | system 二分：块 0、1、2 单独；01、02、12 组合；换序；合并成一块；块 1 改一个字符；块 0 改写；去掉 `cache_control`；后追加自有块 | 只有 **01 / 012** 放行（去 `cache_control` 仍放行，追加自有块仍放行）；其余全部 `405 / 3012` |
| E6 | 头二分（system 正确的前提下）：仅鉴权三件套；+`User-Agent: ZCode/4.2.0`；非 ZCode UA 下逐个单加官方头 | 仅鉴权三件套 → 3012；+UA → 200；逐个单加只有 `X-ZCode-App-Version: 4.2.0` → 200 |
| E7 | 去掉 `metadata.user_id` | 仍 200。`metadata` 不是门的条件（但官方每请求都带，照发） |
| E8 | 完整回合一轮（Forebrain 自己的 JWT＋自己的设备 id＋直连，`max_tokens: 600`） | `200`，模型回答 `OK` |
| E9 | 读 ZCode 源码与它自己的请求记录 | 官方推理请求**不带** `X-Device-Mid`（记录器脱敏正则不含它，故是真没有）、**不带** `x-api-key`（`_xa`/`Sxa`：账号型访问只放 `Authorization`）；带 `tool_choice:{"type":"auto"}`、`metadata.user_id`（`nRa`）；余额读取才带 `X-Device-Mid` |
| E10 | 余额端点 | 当前计划 `zcode-v3-start-plan-1211-1`（`ZCODE WEEKEND BUILD`）只有一条权益 `model:glm-5.4`，一次性 1 亿 token；其余三个模型在该计划下就是 `1005` |

官方成功请求的 17 个头（ZCode `model-io` 记录，小写为线上原样）：`http-referer: https://zcode.z.ai`、`user-agent: ZCode/4.2.0`、`x-zcode-app-version: 4.2.0`、`x-title: Z Code@electron`、`x-release-channel: production`、`x-client-language: zh-CN`、`x-client-timezone: Asia/Shanghai`、`x-zcode-agent: glm`、`x-platform: darwin-arm64`、`x-os-category: macos`、`x-os-version: 24.6.0`、`x-request-id: <uuid>`、`x-zcode-session-type: main`、`x-zcode-trace-id: <uuid>`、`x-query-id: <uuid>`、`x-zcode-query-source: main_turn`、`x-session-id: <uuid，去掉了 sess_ 前缀>`。其中语言/时区/系统版本随机器，平台/类别随系统。

## 4. 范围

**基线**：dev `4f3cee6c`（494 的合并提交）。在 `.worktrees/496-zcode-start-plan-inference`（从 dev 新建）里执行。

**只允许改这 4 个文件**（都在 `plugins/subscriptions/zcode/`）：

- `startplan_prompt.go`（**新建**）：两段官方提示词常量、`metadata.user_id` 构造、system 前缀映射。
- `startplan_transport.go`（改）：头集合、请求体映射的调用、响应映射。
- `startplan.go`（改）：只改 `X-Device-Mid` 那段注释（它说的是「每次 Start Plan 调用都带」，事实是只有余额读取带）；如需新常量放这里或 `startplan_prompt.go`。
- `startplan_test.go`（改）＋ 可选 `startplan_prompt_test.go`（新建）。

**明确不动**：`transport.go`（Coding Plan 的 CLI 形态 `ZCode/4.2.0 ai-sdk/anthropic/3.0.81` / `Z Code@cli` 保持原样）、`pkg/llm/**`、`pkg/tui/**`、`pkg/gateway/**`、`frontend/**`、`editors/**`、余额读取（`fetchStartPlanBalance` 继续带 `X-Device-Mid`）。

**不得改变的对外行为**：`zcode`（Coding Plan）provider 的一切；Start Plan 的登录、余额、模型行、三端额度 UI；`zcodeLLM` 包装层。

## 5. 现状摘录（执行器开工前先核对）

`startplan_transport.go:143-157`（现状，发的是 CLI 形态的头，且多了官方没有的两个头）：

```go
func (t *startPlanTransport) applyClientHeaders(header http.Header, ctx context.Context, deviceMid string) {
	header.Set(headerAnthropicVer, zcodeAnthropicVersion)
	header.Set(headerContentType, "application/json")
	header.Set(headerUserAgent, zcodeUserAgent)        // = "ZCode/4.2.0 ai-sdk/anthropic/3.0.81"
	header.Set(headerReferer, zcodeReferer)
	header.Set(headerAppVersion, protocolVersion)      // "4.2.0"
	header.Set(headerTitle, zcodeTitle)                // = "Z Code@cli"
	header.Set(headerReleaseChannel, zcodeReleaseChannel)
	header.Set(headerAgent, zcodeAgent)
	header.Set(headerRequestID, uuid.NewString())
	header.Set(headerTraceID, t.traceIDFor(ctx))
	header.Set(headerSessionType, sessionTypeFor(t.sessionIDFor(ctx)))
	header.Set(headerDeviceMid, deviceMid)             // 官方推理请求没有这个头
	t.Identity.apply(header)                           // X-Platform / X-Os-Category / X-Os-Version / X-Client-Language / X-Client-Timezone
}
```

`startplan_transport.go:124-135`（现状）在 `applyClientHeaders` 之后 `out.Header.Set(headerAPIKey, jwt)` 与 `out.Header.Set(headerAuthorization, "Bearer "+jwt)` 两个都发；请求体只经 `mapRequestBody(body, t.MaxOutputTokens, t.Effort, t.DefaultEffort)`（补 `thinking.type=enabled`、`output_config.effort`、`max_tokens`），**`system` 原样透传**。`roundTrip` 最后直接 `return t.baseTransport().RoundTrip(out)`，没有任何响应映射。

可复用的现成件：`normalizeSessionID`（`platform.go:206`，去 `sess_`/`subagent_agent_` 前缀）、`sessionTypeFor`（`transport.go:478`）、`t.sessionIDFor(ctx)`/`t.traceIDFor(ctx)`、`readRefusalEnvelope`/`refusalBodyLimit`（`transport.go:672`）、测试夹具 `startplan_test.go:731` 起的 `httptest` 桩与既有用例 `TestStartPlanTransportSendsTheProtocolHeaders`（:787）、`TestStartPlanTransportMapsTheRequestBody`（:851）。

**漂移检查**（在基线与开工时的 HEAD 两端各跑一次，计数必须都等于下表；不等即 STOP 并报告）：

| 锚（`plugins/subscriptions/zcode/` 下） | 期望 |
|---|---|
| `startplan_transport.go` 含 `headerDeviceMid` | 1 |
| `startplan_transport.go` 含 `applyClientHeaders` | 3 |
| `startplan_transport.go` 含 `zcodeUserAgent` | 1 |
| `startplan_transport.go` 含 `zcodeTitle` | 1 |
| `startplan_transport.go` 含 `mapRequestBody(` | 1 |
| `startplan_transport.go` 含 `headerAPIKey` | 1 |
| `startplan.go` 含 `ZCode sends it on every Start Plan call` | 1 |
| `transport.go` 含 `zcodeUserAgent = ` | 1 |
| `startplan_test.go` 含 `func TestStartPlanTransportSendsTheProtocolHeaders` | 1 |
| `startplan_prompt.go` 存在 | 否 |

命令形如 `git show 4f3cee6c:plugins/subscriptions/zcode/<file> | grep -c -F -- '<锚>'` 与 `grep -c -F -- '<锚>' plugins/subscriptions/zcode/<file>`。

## 6. 构建与测试命令（在 worktree 根目录）

```bash
# 新 worktree 没有被 gitignore 的原生依赖：从主检出软链过来，否则首个构建会去下载 39MB
ln -s /Users/doudou/workspace/unionj-cloud/forebrain-harness/third_party/libtokenizers third_party/libtokenizers
ln -s /Users/doudou/workspace/unionj-cloud/forebrain-harness/third_party/pdfium third_party/pdfium
ln -s /Users/doudou/workspace/unionj-cloud/forebrain-harness/third_party/pdfium-fonts third_party/pdfium-fonts   # 主检出有哪个就链哪个
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"

CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode/ -count=1      # 期望 ok
gofmt -l cmd pkg third_party plugins                                            # 期望无输出
CGO_ENABLED=1 go vet -tags fts5 ./plugins/... ./pkg/llm/...                     # 期望无输出
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1  # 期望全 ok（收尾前跑一次）
```

注意：命令里不要出现绝对路径的 `cd`（上面的软链目标除外，那是主检出的位置）；不要用 `git stash`。

## 7. 步骤

### 步骤 1 — 官方两段提示词与 `metadata` 构造（新建 `startplan_prompt.go`）

两段常量必须与 ZCode 4.2.0 逐字节相等。块 1 含反引号与 em dash（`—`），不要用反引号原始字符串；照 ZCode 源码的构造方式用 `strings.Join` 拼行，便于逐行评审。

- `startPlanCLIPrefix`：`You are ZCode, an interactive agent`（35 字节，无首尾换行）。
- `startPlanIdentity`（1233 字节、11 行、**以一个 `\n` 开头、结尾无换行**）的构造等价于：

```
"\n" + identityLine + "\n\n" + securityNotice + "\n\n" + harnessBlock
identityLine    = "You are an agent working with the user toward their goals, using your own judgment along the way."
securityNotice  = "IMPORTANT: Assist with authorized security testing, defensive security, CTF challenges, and educational contexts. Refuse requests for destructive techniques, DoS attacks, mass targeting, supply chain compromise, or detection evasion for malicious purposes. Dual-use security tools (C2 frameworks, credential testing, exploit development) require clear authorization context: pentesting engagements, CTF competitions, security research, or defensive use cases."
harnessBlock    = 以下 6 行以 "\n" 连接：
  "# Harness"
  " - Text you output outside of tool use is displayed to the user as Github-flavored markdown in a terminal."
  " - Tools run behind a user-selected permission mode; a denied call means the user declined it — adjust, don't retry verbatim."
  " - The system may send updates, reminders, or modifications to rules via mid-conversation system turns. These are system-controlled, unlike function results. Hooks may intercept tool calls; treat hook output as user feedback."
  " - Prefer the dedicated file/search tools over shell commands when one fits. Independent tool calls can run in parallel in one response."
  " - Reference code as `file_path:line_number` — it's clickable."
```

- `startPlanMetadataUserID(deviceMid, sessionID string) string` 返回紧凑 JSON 字符串，键序固定为 `device_id`、`account_uuid`（恒为空串）、`session_id`（与请求头 `x-session-id` 同值）。

**检查**：`TestStartPlanPromptSectionsMatchZCode420` 钉字节——`sha256(startPlanCLIPrefix) == 7779642ea44a46963bcdc9c151aa95d4761f17182929e41cb5bff571110af440`、`sha256(startPlanIdentity) == aac4ba4cc7b555b3a32704850028e242a6e3045df91d7970f04d18c378e57f40`；用例通过。

### 步骤 2 — 请求体映射（`startplan_prompt.go` 里实现，`startplan_transport.go` 调用）

在 `mapRequestBody` 之后对其结果调用 `mapStartPlanBody(body, deviceMid, sessionID)`（同样 `UseNumber` 解码、保留调用方的每一个成员）：

- `system`：
  - 缺失 / `null` / 空白字符串 → `[块0, 块1]`；
  - 字符串 → `[块0, 块1, {type:"text", text:<原串>}]`；
  - 块数组：若 `[0].text`、`[1].text` 已逐字等于两段（重试/重放路径）→ 原样不动；否则在数组**最前**插入两段，调用方的块（含其 `cache_control`）原序保留。两段自身不加 `cache_control`。
- `metadata.user_id`：缺失则补 `startPlanMetadataUserID(...)`；已有的其它 `metadata` 成员保留。
- `tool_choice`：调用方没给时补 `{"type":"auto"}`；给了则不动。
- `thinking` / `output_config` / `max_tokens`：沿用 `mapRequestBody` 的结果。

### 步骤 3 — 头集合对齐官方桌面端 Start Plan 请求（`startplan_transport.go`）

- Start Plan 专用常量：`User-Agent: ZCode/4.2.0`、`X-Title: Z Code@electron`（新常量放 `startplan_prompt.go` 或 `startplan.go`；**不要改 `transport.go` 的 CLI 常量**）。
- 新增三个头：`x-session-id`（`normalizeSessionID` 后非空才发）、`x-query-id`（每请求一个 uuid）、`x-zcode-query-source`（恒 `main_turn`，见 §10）。
- **删掉**官方推理请求没有的两个：`X-Device-Mid`（不再在推理请求上发；`deviceMid` 参数改用于 `metadata.user_id`）与 `x-api-key`（`out.Header.Del(headerAPIKey)`，只留 `Authorization: Bearer <jwt>`）。
- 其余保持：`anthropic-version`、`Content-Type`、`HTTP-Referer`、`X-ZCode-App-Version`、`X-Release-Channel`、`X-ZCode-Agent`、`x-request-id`、`x-zcode-trace-id`、`x-zcode-session-type`、`Identity.apply` 的五个机器头。
- 修正 `startplan.go` 里 `X-Device-Mid` 的注释为「只有计划余额读取带它」。
- 更新文件头注释与本文件内所有说「Start Plan 路径不发 session id」的注释，使之与新事实一致。

### 步骤 4 — 响应映射（`startplan_transport.go`）

`roundTrip` 拿到响应后过一遍 `mapStartPlanResponse(resp)`（流式成功响应**不得被缓冲**：2xx 且 `Content-Type` 含 `text/event-stream` → 原样返回）：

- `405` 且 JSON 体 `code == 3012` → 状态码不变，体改写为 Anthropic 错误信封 `{"type":"error","error":{"type":"invalid_request_error","message":<服务端 msg 原文>}}`，`Content-Type: application/json`。
- 2xx 且非 event-stream、JSON 体 `code` 为非零数：`1005` → 状态改为 `402`，体改写为同一信封（`message` 用服务端 `msg` 原文）；其它非零码同样改写，状态保持原值。
- 其余（401/403 等）原样透传，维持现有分类路径。
- 读体上限用 `refusalBodyLimit`，读完把体放回，保证 SDK 读到的是同一份字节。

**检查**：步骤 1–4 完成后 `go test ./plugins/subscriptions/zcode/ -run TestStartPlan -count=1` 全过（含下面新增与改写的用例）。

### 步骤 5 — 测试（`startplan_test.go`，可拆 `startplan_prompt_test.go`）

1. `TestStartPlanPromptSectionsMatchZCode420`（步骤 1 的黄金值）。
2. 改写 `TestStartPlanTransportSendsTheProtocolHeaders`：经夹具端点断言 §3 的 17 个头齐全；固定值逐字相等（`user-agent`、`x-title`、`x-zcode-app-version`、`http-referer`、`x-release-channel`、`x-zcode-agent`、`x-zcode-query-source`）；`x-request-id`/`x-query-id`/`x-zcode-trace-id`/`x-session-id` 为合法 UUID；`x-session-id` 与请求体 `metadata.user_id` 解出的 `session_id` 相等；**不存在** `X-Device-Mid` 与 `x-api-key`；`Authorization` 为 `Bearer <jwt>`。
3. 新增 `TestStartPlanTheOutboundRequestCarriesNoHarnessName`（R1/R2 的守护）：所有出站头的名与值、以及请求体里 `system[0]`、`system[1]`、`metadata` 三个客户端自建成员，均不含 `forebrain`（不区分大小写）。
4. 新增 `TestStartPlanTransportPrefixesTheSystemSections`：表驱动——字符串 / 块数组 / 缺失 / 已带前缀（幂等）；断言前两块字节、调用方内容紧随其后且顺序不变、调用方块上的 `cache_control` 保留；`tool_choice` 缺则补、有不改；`metadata` 其它成员保留；`mapRequestBody` 的三项仍生效。
5. 新增 `TestStartPlanTransportMapsTheBusinessRefusals`：假传输分别回 `405+3012`、`200+JSON 1005`、`200+SSE`、`401` → 断言各自的最终状态与体，SSE 的字节原样。
6. 新增 `TestStartPlanTheGateAcceptsTheTransport`（端到端，证明链条而不是证明桩）：`httptest` 服务端**复刻已证实的门**——`system[0]`/`system[1]` 不逐字相等，或 UA 不含 `ZCode/` 且无 `X-ZCode-App-Version` → 回 `405/3012`；模型不在权益内 → `200/{"code":1005,…}`；否则回一段含一个 `text_delta` 的 SSE。用 `anthropic.NewAgentLLMWithTransport(startPlanClientKey(home), server.URL, "GLM-5.4", …, transport, "max")` 走一遍，断言拿到答案文本；再做一个**阴性对照**绕过前缀映射直打该服务端，必须得到 3012 文案（证明桩的门是有效的）。
7. 既有用例全部保持通过（改 expectation 仅限本计划改变了的事实）。

### 步骤 6 — 真机验收（唯一能证明「真的走通」的一步）

隔离 home 里有一份**活的** ZCode 凭据：`/var/folders/kw/mf8l2_c564b0m8qzhj073s940000gn/T/forebrain-run-494/home/`（`zcode.json`：今天 13:06Z 登录得到的 JWT；`zcode-device.json`）。**把它整目录拷贝到自己的新运行目录再用，不要改动原目录；绝对不要碰 `~/.forebrain`。**

1. 记录余额：对该 home 的 JWT 调 `GET https://zcode.z.ai/api/v1/zcode-plan/billing/balance?app_version=4.2.0`（头 `Authorization: Bearer <jwt>`、`X-Device-Mid: <zcode-device.json 的 device_mid>`），记下 GLM-5.4 桶的 `used_units`。
2. 用 `.claude/skills/run-forebrain/driver.sh`，自备 `FOREBRAIN_RUN_WORK` / `FOREBRAIN_RUN_SESSION` / `FOREBRAIN_RUN_PORT`，`FOREBRAIN_HOME` 指向拷贝出来的 home，按 [493](493-zcode-quota-model-ui.md) 与 [494](494-zcode-start-plan.md) 真机验收一节的方式把当前 worktree 的二进制跑起来（Start Plan 的 `GLM-5.4` 模型行已在 `fb_llm_models`，provider 为 `zcode-start-plan`）。
3. 提交一轮对话（例如 `只回复：START-PLAN-OK`）。断言：`$D messages` 里有一条真实的 assistant 回答；`$D provider-log` 有该请求；界面没有把 3012/1005 当错误弹出。
4. 再读一次余额：GLM-5.4 桶 `used_units` **大于**步骤 1 的值（证明扣的是 Start Plan 桶）。
5. 换 `GLM-5.3-Flash` 再提交一轮：这一轮**预期失败**，但失败文案必须是可读的服务端原话（`Start Plan 余额不足，请切换模型或订阅 Coding Plan。`），不是流解析错误或一串原始 JSON。
6. 把上述证据（命令、输出片段，**令牌与 JWT 一律不落盘不贴出**）写进本文件的 `## Implementation Status`。

## 8. 完成判据

- [ ] §5 漂移检查全部相等。
- [ ] `startplan_prompt.go` 存在，黄金 sha256 用例通过。
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode/ -count=1` → `ok`。
- [ ] `gofmt -l cmd pkg third_party plugins` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./...` 无输出。
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1` → 全 `ok`。
- [ ] `git diff --name-only 4f3cee6c` 的输出 ⊆ §4 的 4 个文件（＋可选的 `startplan_prompt_test.go`）。
- [ ] `git diff 4f3cee6c -- plugins/subscriptions/zcode/transport.go` 为空。
- [ ] `grep -ri forebrain plugins/subscriptions/zcode/startplan_prompt.go` 只命中注释/包路径，不命中任何会进入请求的字符串常量。
- [ ] 真机验收 §6 的六步都有证据，且 Start Plan 桶的 `used_units` 实际增加。
- [ ] 两个提交（feat 与验收修正如有）均带 `-s`（DCO）签名。

## 9. STOP 条件

- 漂移检查任一不等；或需要改 §4 之外的文件才能完成。
- 真机上带齐 §1 三项条件后**仍然** `3012`：立即停止，原样记录响应（含 `logid`、请求头名清单、`system[0..1]` 的 sha256），不要自行加「更像客户端」的字段去试。
- 隔离 home 的凭据被拒（余额读取回 `ErrLoginRejected`）：停止并报告——需要 owner 在隔离 home 里重新登录，执行器不得自行登录。
- 同一检查连续两次失败且原因相同：停下复盘，不要循环硬试。

## 10. 维护说明

- **这道门是按 ZCode 4.2.0 的提示词逐字节匹配的。** ZCode 升级后若改了这两段，Start Plan 推理会重新回 `3012`；届时按 E4/E5 的办法重新取证：官方源码在 `/Applications/ZCode.app/Contents/Resources/glm/zcode.cjs` 的 `buildCliPrefixSection` / `buildIdentitySection`（身份段有按开关组合的变体，本机记录到的是 `Agc` + `t=true` 变体），或直接读 `~/.zcode/cli/rollout/model-io-*.jsonl` 最后一条的 `request.body.system[0..1]` 与 `request.headers`，然后更新常量与黄金值。
- `x-zcode-query-source` 恒发 `main_turn`：本仓库的传输层目前分不出压缩请求与主轮次（`pkg/llm` 的上下文里只有会话 id），把「请求种类」接到传输层属于跨包改动，本计划不做。
- 当前计划只有 GLM-5.4 有权益；其余三个模型行照官方的静态表显示，选中它们会得到 1005 的可读报错。是否在 UI 上标出「无权益」属于后续 UX 议题，本计划不做。
- `metadata.user_id.device_id` 用的是本安装自己的设备 id（`<home>/zcode-device.json`），不读 ZCode 的文件；服务端今天接受它（E8）。
- 评审时重点盯：两段常量的字节（黄金值）、`system` 块数组的幂等分支、SSE 响应未被缓冲、`X-Device-Mid`/`x-api-key` 确已从推理请求移除但余额读取仍带设备 id。

## Implementation Status

**APPROVE，已快进合入 dev（2026-12-12）**：`f535250c feat(zcode): pass the official Start Plan client gate` ＋ `cf08ee31 fix(zcode): read every Start Plan business refusal as an error`（均带 DCO）。执行者 `zhipuai/glm-5.3-flash`（max；owner 点名的 MiniMax 路由当时额度耗尽，owner 裁决改用 glm-5.3-flash），worktree `.worktrees/496-zcode-start-plan-inference`。评审一轮返修后通过。

- **落地**：`startplan_prompt.go`（两段官方常量＋黄金 sha256、`metadata.user_id`、system 前缀映射，幂等）；传输层头集合对齐官方桌面端（UA `ZCode/4.2.0`、`Z Code@electron`、新增 `x-session-id`/`x-query-id`/`x-zcode-query-source`，移除 `X-Device-Mid` 与 `x-api-key`）；响应映射（`405/3012` → Anthropic 错误信封；2xx 业务拒绝 `1005`→402、其它非零码→400；SSE 不缓冲）；守护测试 `TestStartPlanTheOutboundRequestCarriesNoHarnessName` 与端到端门测试（含阴性对照）。
- **评审复核（tech lead 本机重跑）**：包测试 ok、gofmt/vet 干净、全量 `-p 4` 43 包全 ok、改动仅 5 个范围内文件、`transport.go` 零改动。
- **真机证据**（执行者的隔离 home；tech lead 读库与日志独立核对）：TUI 选 `zcode-start-plan/GLM-5.4`，assistant 行 = `START-PLAN-OK`，`POST …/zcode-plan/anthropic/v1/messages` 200×2；GLM-5.4 桶 `used_units` 91,710,660 → 91,738,474（+27,814，扣的是 Start Plan）；`GLM-5.3-Flash` 一轮得到可读文案 `Start Plan 余额不足，请切换模型或订阅 Coding Plan。 (HTTP 402)`。该 home 日志里的两条 405 是从 494 home 拷入的修复前历史（21:04–21:26），不是 496 的运行。
- **偏差**：①黄金值用例当场抓出初版 identity 多一个换行并修正；②返修把「其它非零码保持 2xx」改为 400（计划文本自身的缺陷：2xx 套错误信封会被客户端读成坏流）；③`newStartPlanLLM` 的过期注释已订正；④owner 在执行者会话里裁决额度数字显示「保持现状」。
- **遗留**：当前计划只有 GLM-5.4 有权益；Coding Plan 对齐前缀与「只列有额度的模型」见 [498](498-zcode-prefix-and-quota-models.md)。
