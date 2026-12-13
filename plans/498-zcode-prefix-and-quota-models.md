# [498] ZCode 两条对齐：Coding Plan 请求也带官方 system 前缀；Start Plan 只列出有额度的模型

> 归属：[496](496-zcode-start-plan-inference.md) 的续篇。496 已让 Start Plan 推理走通并合入 dev（`cf08ee31`）。本计划落实 owner 在同一会话里的两条裁决。
> 状态：IN PROGRESS（2026-12-12 tech lead 起草，待执行）

## 1. 要做什么（owner 原话）

- **A**：「使用 glm coding plan 订阅的 llm 请求也必须加上 start plan 订阅要求带上的 system prompt，与 start plan 对齐」。
- **B**：「start plan 里没有额度可用的模型就不要列出来，只列出有额度的模型供用户选择」。

A = `zcode`（GLM Coding Plan）传输发出的每个推理请求，`system` 也以 496 的两段官方前缀开头（`system[0]`、`system[1]` 逐字、按序；调用方自己的 system 紧随其后）。Coding Plan 的其它信封（CLI 形态的 UA `ZCode/4.2.0 ai-sdk/anthropic/3.0.81`、`Z Code@cli`、V4 签名头）**不动**——它们今天真机可用，裁决只点名 system prompt。

B = `zcode-start-plan` 提供给用户选择的模型（登录向导的模型页、web/VS Code 的「添加模型」列表——三端都经 `Subscription.Offers`）只含「当前计划里有可用额度」的模型。

## 2. 事实（tech lead 已核实）

- 两段前缀与映射已在 dev：`plugins/subscriptions/zcode/startplan_prompt.go`（`startPlanCLIPrefix`、`startPlanIdentity`、`startPlanSystem`，黄金 sha256 用例钉字节）。官方 CLI（就是打 Coding Plan 端点的那端）的请求同样由 `buildCliPrefixSection` / `buildIdentitySection` 构造这两段（ZCode 源码 `zcode.cjs`）。
- `mapRequestBody(body, maxOutputTokens, effort, defaultEffort)`（`transport.go:537`）是 **两条路径共用**的请求体映射：Coding Plan 在 `transport.go:223` 调它，Start Plan 在 `startplan_transport.go` 调它之后再调 `mapStartPlanBody`。今天它不碰 `system`。
- 三端的可选模型都来自 `startPlanSubscription.Offers`（`startplan.go`，`models := EffectiveStartPlanModels(ctx, env)` → 全部 4 个：GLM-5.4 / 5.3-Flash / 5.2 / 5-Turbo）：TUI `pkg/tui/setup.go:2691 fetchOffersOnce → sub.Offers`，web `pkg/gateway/subscriptions_api.go`（经 `pkg/subscription/registry.go`）。选中后经 `startplan.go:310 Provision → subscription.ProvisionRows(…, startPlanProviderID)` 落成 `fb_llm_models` 行。
- 余额：`startPlanBucket`（`startplan.go:378`）有 `ShowName`、`Capabilities`（形如 `model:glm-5.4`）、`AvailableUnits`/`RemainingUnits`/`UsedUnits`（指针）。本机真机：计划 `zcode-v3-start-plan-1211-1` 只有一条桶 `GLM-5.4`（capability `model:glm-5.4`）；其余三个模型请求回 `1005`。
- 余额只在 `Usage()` 里被缓存进凭据快照（`cacheStartPlanSnapshot`，`startplan.go:567`）；`Probe`（`:167`）与 `Start` 的「复用已存凭据」分支（`:188`）也读余额但把结果丢了。快照 `zcodeStartPlanSnapshot`（`auth.go:111`）现在只有 `Name`/`ExpiresAt`/`SeenAt`。登录向导的顺序是：登录 → `Probe` → `Offers`。
- `Offers` 现在在 `len(models) == 0` 时返回错误「the Start Plan's models could not be read; sign in again」。
- **已落库的旧模型行**（用户此前已添加的 Start Plan 行）没有「隐藏」标志（`fb_llm_models` 只有 `source`/`source_plan`），删除走 `process.DeleteLLMModel`，它靠调用方持有的生效配置拒绝「被 agent 默认模型或子代理定义钉住的行」（plan 345）。插件层拿不到生效配置（`subscription.Env` 只有 `Home`/`DB`），所以**本计划不下架已落库的行**——见 §9。

## 3. 范围

**基线**：dev `cf08ee31`。在 `.worktrees/498-zcode-prefix-and-quota-models` 里执行。

**只允许改这些文件**：

- A：`plugins/subscriptions/zcode/transport.go`、`startplan_prompt.go`（仅注释）、`transport_test.go`、`startplan_test.go` / `startplan_prompt_test.go`（仅当 A 的改动要求调整）。
- B：`plugins/subscriptions/zcode/startplan.go`、`auth.go`、`startplan_test.go`。

**明确不动**：`startplan_transport.go`、Coding Plan 的头与签名（`applyClientHeaders`/签名层）、`pkg/**`、`frontend/**`、`editors/**`、余额端点与三端额度行 UI。

## 4. 漂移检查（基线与开工 HEAD 两端计数都须等于下表；不等即 STOP）

目录 `plugins/subscriptions/zcode/`；命令形如 `git show cf08ee31:<path> | grep -c -F -- '<锚>'` 与 `grep -c -F -- '<锚>' <path>`。

| 文件 :: 锚 | 期望 |
|---|---|
| `transport.go` :: `mapped, err := mapRequestBody(` | 1 |
| `startplan_transport.go` :: `mapStartPlanBody(mapped, mid, t.sessionIDFor(ctx))` | 1 |
| `startplan_prompt.go` :: `func mapStartPlanBody(` | 1 |
| `startplan_prompt.go` :: `func startPlanSystem(` | 1 |
| `auth.go` :: `type zcodeStartPlanSnapshot struct` | 1 |
| `startplan.go` :: `models := EffectiveStartPlanModels(ctx, env)` | 1 |
| `startplan.go` :: `func (startPlanSubscription) Offers(` | 1 |
| `startplan.go` :: `_, err = fetchStartPlanBalance(ctx, env.Home, creds.JWT)` | 1 |
| `startplan.go` :: `if _, err := fetchStartPlanBalance(ctx, env.Home, creds.JWT); err == nil` | 1 |
| `startplan.go` :: `cacheStartPlanSnapshot(ctx, env, creds, balance)` | 1 |
| `transport_test.go` :: `func TestTransportMapsTheRequestBody(` | 1 |
| `startplan.go` :: `type startPlanBucket struct` | 1 |

## 5. 构建与测试命令（worktree 根目录）

```bash
# 新 worktree 缺被 gitignore 的原生依赖：从主检出软链（只读使用）
mkdir -p third_party && for d in libtokenizers pdfium; do ln -s /Users/doudou/workspace/unionj-cloud/forebrain-harness/third_party/$d third_party/$d; done
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode/ -count=1      # 期望 ok
gofmt -l cmd pkg third_party plugins                                            # 期望无输出
CGO_ENABLED=1 go vet -tags fts5 ./plugins/... ./pkg/llm/...                     # 期望无输出
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -p 4 ./... -count=1   # 收尾前跑一次，期望全 ok
```

全量测试需要 `pkg/gateway/dist`（architecture 守卫）：worktree 里没有就先 `cd frontend && pnpm install && pnpm build`。不要 `git stash`；不要 `git add -A`（按路径暂存）。

## 6. 步骤

### A1 — 两条路径共用一处前缀（`transport.go` + 注释）

在 `mapRequestBody` 里（`mapRequestBody` 已经解码了整个请求体，**不要**再为 Coding Plan 路径加第二次解码/编码——那是每个 LLM 请求的热路径）补一行，位置在 output budget 之后、编码之前：

```go
	// The system opens with the vendor's two official sections on both
	// paths: the endpoint's client gate matches them byte for byte.
	payload["system"] = startPlanSystem(payload["system"])
```

- `mapStartPlanBody` 里对 `system` 的那次调用变成重复：若没有测试直接调用 `mapStartPlanBody` 并期望它补前缀，就删掉那次调用（只留 `metadata`/`tool_choice`）；若有测试依赖，保留亦可（`startPlanSystem` 的幂等分支保证不重复添加），并在 NOTES 里说明选了哪种。
- 更新 `startplan_prompt.go` 的文件头注释与 `startPlanSystem` 的 doc 注释：这两段现在服务于两条路径，不只是 Start Plan。函数名不改（避免无谓 churn）。
- Coding Plan 的头集合、签名、`sanitizeSignatureHeaders` 等一律不动。

**检查**：`CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode/ -count=1` → ok。

### A2 — 测试（`transport_test.go`，必要时 `startplan_*_test.go`）

扩展既有的 `TestTransportMapsTheRequestBody`（`transport_test.go:247`）或在其旁新增表驱动用例，经 **Coding Plan 传输**（`Transport`，不是 `startPlanTransport`）打到夹具端点，断言端点收到的请求体：

- 调用方 `system` 是字符串 → `system` 变成 3 块：`[0]`==`startPlanCLIPrefix`、`[1]`==`startPlanIdentity`、`[2]`==`{type:"text", text:<原串>}`；
- 调用方 `system` 是块数组（其中一块带 `cache_control`）→ 前两块是官方两段，调用方的块原序保留且 `cache_control` 仍在；
- 请求体没有 `system` → 恰好两块；
- 已带前缀的请求体 → 不重复添加；
- `thinking`/`output_config`/`max_tokens` 的既有断言不变。

Start Plan 侧既有用例（`TestStartPlanTransportPrefixesTheSystemSections` 等）必须原样通过。

### A3 — 真机验收（Coding Plan）

隔离 home 里有一份**活的** ZCode 凭据：`/var/folders/kw/mf8l2_c564b0m8qzhj073s940000gn/T/forebrain-run-494/home/`。**整目录拷贝到自己的新运行目录再用，不改原目录，绝不碰 `~/.forebrain`，绝不登录，绝不打印/落盘 JWT 与设备 id。**

1. 记录两个数：Coding Plan 的额度（按 `usage.go` 读 Coding Plan 额度的同一端点与头，记下 5 小时窗口的已用百分比）与 Start Plan GLM-5.4 桶的 `used_units`（`GET https://zcode.z.ai/api/v1/zcode-plan/billing/balance?app_version=4.2.0`，头 `Authorization: Bearer <jwt>`、`X-Device-Mid: <zcode-device.json 的 device_mid>`）。
2. 用 `.forebrain/skills/.versions/run-forebrain/v2/driver.sh`（在主检出，只读；读它的 SKILL.md），自备 `FOREBRAIN_RUN_WORK`/`FOREBRAIN_RUN_SESSION`/`FOREBRAIN_RUN_PORT`，`FOREBRAIN_HOME` 指向拷贝的 home，跑本 worktree 构建的二进制；`/model` 选 **`zcode/GLM-5.4`（Coding Plan，不是 start-plan）**，提交一轮（例如 `只回复：CODING-PLAN-OK`）。
3. 断言：`$D messages` 有真实 assistant 回答；home 的 TUI 日志里该请求 `POST https://open.bigmodel.cn/api/anthropic/v1/messages` 状态 200；Coding Plan 的已用百分比**上升**；Start Plan GLM-5.4 桶 `used_units` **不变**（证明走的是 Coding Plan 且前缀没把请求打坏）。

### B1 — 快照记住「有额度的模型」（`auth.go`、`startplan.go`）

- `zcodeStartPlanSnapshot` 增一字段（JSON 向后兼容，旧记录没有即零值）：

```go
	// Models are the plan's buckets, one per model the plan meters, as
	// the last balance read saw them.
	Models []zcodeStartPlanModel `json:"models,omitempty"`
```

```go
// zcodeStartPlanModel is one model's bucket as the snapshot keeps it.
type zcodeStartPlanModel struct {
	// Model is the vendor's own display name of the bucket.
	Model string `json:"model"`
	// Capability is what the bucket meters, as the vendor spells it
	// ("model:glm-5.4").
	Capability string `json:"capability,omitempty"`
	// Available is what the account may still spend: available_units,
	// or remaining_units when the vendor stated no available one; 0 when
	// it stated neither.
	Available int64 `json:"available"`
}
```

- `cacheStartPlanSnapshot`：从 `balance` 的桶填 `Models`（按供应商顺序，不筛选、不排序）。「没变化就不写」的早退条件扩成：名称、到期时间、以及**「有额度的模型集合」**（`Available > 0` 的 `Model` 名集合）三者都没变才早退——单纯的数字涨落不触发一次凭据写入。
- 每次成功的余额读取都缓存：`Probe`（`_, err = fetchStartPlanBalance` → 接住 `balance` 并 `cacheStartPlanSnapshot`）、`Start` 的已存凭据分支同理、`Usage`（已做）。`!balance.HasPlan` 时缓存函数本来就不写，保持。

### B2 — `Offers` 只列有额度的模型（`startplan.go`）

在 `models := EffectiveStartPlanModels(ctx, env)` 之后：

- 读凭据；**没有快照**（`creds.StartPlan == nil`）→ 保持今天的全量列表（无从判断，文档化的回退；登录向导在 `Offers` 之前必经 `Probe`，正常情况下快照已存在）。
- **有快照** → 只保留满足「快照里有同名桶且 `Available > 0`」的模型；同名 = `strings.EqualFold(model.ID, m.Model)` 或 `m.Capability == "model:"+strings.ToLower(model.ID)`。
- 「文档解析失败 → 静态表」的既有回退不变（`EffectiveStartPlanModels` 内部）。
- 过滤后为空 → **返回空切片、nil error**（不是今天那句「could not be read; sign in again」——那句只留给未过滤列表本身读不出来的情况）。TUI 向导对空列表会显示它既有的一句话（`%s offers no models this build can run`）——**不要改 `pkg/tui/setup.go`**，在 NOTES 里记下这句文案不够准确即可。

### B3 — 测试（`startplan_test.go`）

1. 快照填充：一份含 3 个桶（GLM-5.4 有额度、GLM-5.3-Flash 可用额 0、GLM-5.2 无 available/remaining 指针）的余额 → `Models` 顺序与值正确（Flash 的 `Available` 为 0，5.2 为 0）。
2. 变更检测：只有数字变化 → 不重写凭据；某模型从有额度变成 0 → 重写；名称/到期变化 → 重写。
3. `Offers` 表驱动：无快照 → 4 个全列；快照仅 GLM-5.4 有额度 → 只列 `GLM-5.4`；大小写不同的桶名也算同名；快照存在但全部 0 额度 → 空切片且 err == nil；旧凭据记录（无 `models` 字段）能读回且视为全量。
4. `Probe` 成功后 `Offers` 即被过滤（证明 Probe 缓存了快照）；`Start` 的已存凭据分支同理。
5. 凭据 JSON 往返：新字段写出/读回；`TestStartPlanTheCredentialFileCarriesThePlanSnapshot` 之类既有用例按新字段更新 expectation。

### B4 — 真机验收（可选模型列表）

同一份拷贝的 home（B1 之后重启 TUI）：

1. 先读余额，记下当前有额度的模型集合（今天是 `GLM-5.4`，约 800 万 token 余量且 owner 正在用——**验收时可能已耗尽**，两种结果都要如实记录）。
2. TUI 里 `/connect` → 选 Start Plan（已存凭据会被复用，不会发起登录）→ 走到模型选择页，`$D screen` 截屏。
3. 断言：列表里出现的 Start Plan 模型 **恰好等于**步骤 1 的集合（有额度 → 只有 `GLM-5.4`，不得出现 `GLM-5.3-Flash`/`GLM-5.2`/`GLM-5-Turbo`；若已耗尽 → 列表为空并显示向导既有的空列表文案）。此步**不提交任何推理请求**。
4. 证据写进报告 NOTES（命令与输出片段，不含令牌/设备 id）。

## 7. 完成判据

- [ ] §4 漂移检查全部相等。
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode/ -count=1` → `ok`；`gofmt -l cmd pkg third_party plugins` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./...` 无输出。
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -p 4 ./... -count=1` → 全 ok（已知两个负载型 flake：pkg/mcp 子进程超时、pkg/run TempDir 清理竞态，单跑绿即记入 NOTES）。
- [ ] `git diff --name-only cf08ee31` ⊆ §3 的文件；`git diff cf08ee31 -- plugins/subscriptions/zcode/startplan_transport.go` 为空。
- [ ] Coding Plan 的头/签名零改动：`git diff cf08ee31 -- plugins/subscriptions/zcode/transport.go` 只含 `mapRequestBody` 内的那一处与其注释。
- [ ] `TestStartPlanPromptSectionsMatchZCode420` 原样通过（两段常量未动）。
- [ ] 真机 A3 的三个断言、B4 的截图断言都有证据。
- [ ] 提交带 `-s`（DCO）；建议两条提交：`feat(zcode): open every request with the official system sections`、`feat(zcode): offer only the Start Plan models that still have quota`。

## 8. STOP 条件

- 漂移检查任一不等；或必须改 §3 之外的文件才能完成。
- A3 里 Coding Plan 请求回 401/403/`VERIFY_SIGNATURE_INVALID`（说明前缀影响了签名或被拒）：停止，原样记录状态与响应体（脱敏），不要去改签名层。
- 隔离 home 的凭据被拒（`ErrLoginRejected`）：停止并报告，不得自行登录。
- 同一检查连续两次同因失败：停下复盘。

## 9. 维护说明与已知边界

- **已落库的旧 Start Plan 模型行不会被本计划下架。** `fb_llm_models` 没有隐藏标志；删除必须经 `process.DeleteLLMModel`，它靠 surface 持有的生效配置拒绝「被 agent 默认模型/子代理定义钉住的行」，而插件层（`subscription.Env` 只有 `Home`/`DB`）拿不到生效配置。无守卫地删会复现 plan 345 那类「配置失效、后续每一轮都失败」。影响：此前已添加的 Start Plan 行若额度归零，仍会出现在 `/model` 里，选中后得到 496 的可读 402 文案；重新走一次添加模型只会添加有额度的。要做「额度归零即从选择列表消失」需要框架层给一个带守卫的下架入口（或行上的隐藏状态），单独立项。
- TUI 向导对空 offers 的既有文案是 `%s offers no models this build can run`（`pkg/tui/setup.go:2397`），对「计划额度耗尽」不够准确；属 UX 文案议题，未改。
- Coding Plan 路径只对齐了 system 前缀；`metadata.user_id`、`tool_choice` 仍按 Coding Plan 自己的形态（owner 裁决只点名 system prompt）。
- 评审重点：`mapRequestBody` 只解码一次；Coding Plan 的签名输入没有因 body 变化而出错（A3）；快照早退条件不会漏掉「额度归零」这种集合变化；无快照时的回退是全量而不是空。

## Implementation Status

**APPROVE，已快进合入 dev（2026-12-13）**：`435e9fa0 feat(zcode): open every request with the official system sections` ＋ `71c032cb feat(zcode): offer only the Start Plan models that still have quota`（均带 DCO）。执行者 `zhipuai/glm-5.3-flash`（max，owner 指定），worktree `.worktrees/498-zcode-prefix-and-quota-models`，无返修。

- **A 落地**：`mapRequestBody` 在已解码的请求体上补一行 `payload["system"] = startPlanSystem(payload["system"])`——两条路径共用、不增加第二次解码；`mapStartPlanBody` 去掉重复调用，只留 `metadata`/`tool_choice`。Coding Plan 的头与签名零改动（`transport.go` 的 diff 只有这一行与注释）。
- **B 落地**：快照新增 `models[]`（桶的显示名、capability、可用量）；`Probe`、`Start` 的已存凭据分支、`Usage` 三处成功读取都缓存；「没变化不写」的早退只看名称/到期/有额度模型集合；`Offers` 据此过滤，无快照或旧记录（无 `models`）回退全量，全部额度归零返回空列表且无错误。
- **评审复核（tech lead 本机重跑）**：全量 `-p 4` 43 包全 ok（`EXIT=0`）、范围 6 个文件、`startplan_transport.go` 零改动、DCO 齐全。
- **真机证据**（执行者隔离 home；tech lead 读库与日志独立核对）：A——`/model` 选 `zcode/GLM-5.4`（Coding Plan），回答 `CODING-PLAN-OK`，`POST https://open.bigmodel.cn/api/anthropic/v1/messages` 200×2 且有 `zcode.client_signing` 事件、`VERIFY_SIGNATURE_INVALID` 为 0；Start Plan 桶 `used_units` 91,738,474 前后不变（花的是 Coding Plan）。供应商的 5 小时窗口是整数百分比（7%→7%），这一轮 12,302 输入 token 低于 1%，涨幅在供应商粒度上不可见——如实记录。B——`/connect` → Start Plan（复用已存凭据，未登录）→ 模型页恰好一行 `GLM-5.4`，`GLM-5.3-Flash`/`GLM-5.2`/`GLM-5-Turbo` 出现 0 次；凭据记录写入 `start_plan.models`。
- **偏差**：①执行者未用 `driver.sh`（其 build/serve 面向主检出与假 provider），在自己的 tmux 会话里逐字复刻了启动与读取；②回退条件从「无快照」扩成「无快照或 `models` 为空」——旧记录与「尚无所知」同义；③拷贝 home 里的 Coding Plan PAT 已过期，用产品自身的 `EnsureFreshCredentials` 在拷贝上刷新（未登录）。
- **遗留（未做，带原因）**：已落库的旧 Start Plan 模型行不会因额度归零而消失——删除必须经 `process.DeleteLLMModel` 的引用守卫，它依赖 surface 持有的生效配置，插件层拿不到（见 §9）；需要框架层给带守卫的下架入口或行上的隐藏状态。TUI 向导的空列表文案 `%s offers no models this build can run` 对「额度耗尽」不准确，未改。
