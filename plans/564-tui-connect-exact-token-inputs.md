# Plan 564: TUI `/connect` token limits改为精确输入，并修复 GLM-5.4 超限 `max_tokens`

- **Generated and delivered by**: qoqo/Kimi-K3.1-Pro@max
- **Review rounds**: 0
- **Last review conclusion**: none

## Status

DONE（P1 / M / MED；计划基线 `dev` `332215951af76ec148fc55e3300a744fe83d944e`；实际 worktree 起点 `9401c6563a3296f91f78d5b04e4d7fdf118faaed`）

本计划取代 plan 551 已落地的固定档位选择器部分；551 的 `process.Options`、clear/override 持久化与两页在 keyed/custom 流程中的位置继续复用，不重写保存层。

## Owner 请求与已确认裁决

1. 重新设计 TUI `/connect` 的 **Context window** 与 **Max output**：当前固定 picker 只能选少量档位，不够灵活。
2. 本期一并修复 API key → Z.AI → `glm-5.4` 后的真实错误：`max_tokens参数非法：限制数值范围[1,131072] (HTTP 400 Bad Request)`。
3. owner 已明确选择：**catalog 的 `limit.output` 是硬上限**。行级值仍可突破默认 32000，只有超过厂商上限时按上限发送；不改写数据库，未知模型不受限，home `models.json` 仍可修正上限。
4. **Revision（owner 最新裁决）**：只要 catalog 声明 `limit.output`，Max output 打开时的默认回显必须是该精确值，不能再回显 32000。为避免显示与请求不一致，output>32000 时接受该预填必须保存显式 override；全局 `OutputTokenCap` 的既有默认逻辑不在本次扩大修改。
5. **Revision（owner 追加）**：Context window 与 Max output 都必须默认回显上限；Context 也显示 `Maximum`。两个面板的所有用户可见文案都删除 `Catalog`，不得暴露这一实现名词。已知上限必须同时参与输入校验；未声明的 output 不虚构最大值。

## Baseline / drift gate

执行前记录当前 commit，并核对下列 in-scope 文件与基线的内容；行号漂移不是 STOP，内容漂移是 STOP，先与并行 agent 协调：

```bash
BASE=332215951af76ec148fc55e3300a744fe83d944e
git diff --stat "$BASE" -- \
  pkg/tui/setup.go pkg/tui/setup_test.go pkg/tui/chat_session_test.go \
  pkg/config/llm_models.go pkg/config/llm_models_test.go pkg/run/config_test.go
```

期望：空。计划写入本身只新增本文件并给 `plans/README.md` 加索引行；不得回滚或夹带其它文件的用户改动。

## Reproduction and root cause（已实证）

### 真实事故证据

失败 run：`25bb1515-ec59-4149-bcbe-1b9413f9564f`；请求 blob：`~/.forebrain/logs/2026-12-22/x/51506f-000027.req.gz`。只提取非敏感字段：

```bash
REQ="$HOME/.forebrain/logs/2026-12-22/x/51506f-000027.req.gz"
gzip -dc "$REQ" | python3 -c 'import json,sys; raw=sys.stdin.buffer.read(); data,_=json.JSONDecoder().raw_decode(raw[raw.find(b"{"):].decode()); print(data["model"], data["max_tokens"])'
sqlite3 -readonly "$HOME/.forebrain/state/forebrain.state.sqlite" \
  "SELECT provider,model,cap_max_output FROM fb_llm_models WHERE provider='zhipuai' AND model='glm-5.4' AND base_url='https://open.bigmodel.cn/api/coding/paas/v4';"
```

实际输出：`glm-5.4 256000`；数据库同一行 `cap_max_output=256000`。日志中的响应就是 owner 报告的 `[1,131072]` 400。

### 自动化红测试（基线已运行）

规划阶段用 `/tmp/forebrain-plan564/overlay.json` 给 `pkg/config` 临时加入下述断言，未改仓库：

```go
func TestReproProviderFromModelRowCapsAtCatalogLimit(t *testing.T) {
	configured := int64(256000)
	got := ProviderFromModelRow(LLMModelConfig{
		Provider: "zhipuai", Model: "glm-5.4",
		Caps: LLMModelCaps{MaxOutput: &configured},
	})
	if got.MaxOutputTokens != 131072 {
		t.Fatalf("MaxOutputTokens = %d, want catalog ceiling 131072", got.MaxOutputTokens)
	}
}
```

运行：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
CGO_ENABLED=1 go test -tags fts5 -overlay=/tmp/forebrain-plan564/overlay.json \
  -v ./pkg/config -run '^TestReproProviderFromModelRowCapsAtCatalogLimit$' -count=1
```

基线结果（exit 1）：

```text
MaxOutputTokens = 256000, want catalog ceiling 131072
--- FAIL: TestReproProviderFromModelRowCapsAtCatalogLimit
```

**执行 Step 1 时先把同样断言作为正式测试加入 `pkg/config/llm_models_test.go`，在改生产代码前重跑并确认同样红。**

### 因果链

1. `assets/models.json` 的 `zhipuai/glm-5.4` 声明 `limit.context=1000000`、`limit.output=131072`；`pkg/llm/catalog.go:19-27` 明确定义 Output 为 maximum output。
2. `pkg/tui/setup.go` 的 `capBaseStopsFor` 对 Max output 使用 `max(context,effectiveOutput)` 作为 ceiling，因此该模型得到 `16K / 64K / 131K / 256K / 1M`，主动提供了超过 output 上限的选择。
3. `promptCapLimit` 把非 official 档写为 `CapMaxOutput`；本事故行因此存下 256000。
4. `pkg/config/llm_models.go` 的 `ProviderFromModelRow` 把正的 `row.Caps.MaxOutput` 原样投影为 `MaxOutputTokens`。
5. `pkg/run/config.go` 经 `llmYAMLsFromResolved` 传递该值；`llm.OutputTokenCap` 对 `rowMax>0` 原样返回（其“行优先”仍要保留，用来突破默认 32000）。
6. GLM 走 Chat Completions；`pkg/llm/openai/compat_llm.go` 的 `openAIChatCompletionRequestMerged` 原样写 `max_tokens`，最终 400。

竞争解释已排除：不是 SDK 改字段名（blob 明确是 `max_tokens=256000`），不是 `131072` 本身被拒（实际值是 256000），不是 ZCode context-window 修正（本行 provider 为 `zhipuai` API-key 流），也不是厂商 catalog 没有声明上限。

同病面：所有从 `ProviderFromModelRow` 取得行级 output 的 Chat Completions、Responses、Anthropic、Google/OpenCode、MiniMax 与订阅工厂路径。修复必须覆盖 custom 的 `catalog_provider`，不能只修一个 OpenAI 分支。`paramsJSON.max_tokens/max_completion_tokens/max_output_tokens` 是另一条高级显式参数通道，不是本事故链路，本期不改。

## Design

### A. 两个固定档位页改为两个精确输入页

保留页面常量、`run()` 分派、`withKeyedModelPages()` 顺序、identity 和 Review 位置；订阅流仍然不经过这两页。复用 `SetupSelector.Input` / `rawSelector.input`，**不改 selector 接口，不改 `overlays.go`**。

视觉不引入新颜色、字体、边框或装饰：沿用当前 setup `pickerHead`、输入条和 footer。两页各自的结构为：

```text
Context window
Set the context window for zhipuai/glm-5.4.
Default 1000000. Maximum 1000000. Enter whole tokens or K/M (K=1000, M=1000000).
› 1000000

Max output
Set the per-response token budget for zhipuai/glm-5.4.
Default 131072. Maximum 131072. Enter whole tokens or K/M (K=1000, M=1000000).
› 131072
```

文案可按现有 line wrap 自然换行，不增加说明卡片。输入接受：

- 原始正整数：`131072`；
- 十进制整数倍后缀，大小写不敏感：`128K=128000`、`1M=1000000`；
- 前后空白；后缀前的空白可容忍；
- 空输入 = 接受输入框当前预填值，与 raw/line/fake selector 的既有行为一致；要恢复默认，输入标题中显示的 default 数字；
- 拒绝 0、负数、小数、未知后缀、非数字和乘法/ParseInt 溢出；32-bit 构建 additionally 拒绝超过平台 `int` 的值。

`parseCapTokenCount(raw string, maximum int64)` 是唯一非空文本的解析/校验函数；`maximum<=0` 表示 catalog 未声明上限。`promptCapLimit` 先把空输入替换为当前预填文本，再调用 parser；超限错误所需的 default 文案由页面拼装，不让 parser 猜默认。错误文字必须说原因和修复方式：

- 语法/范围： `Enter a positive whole number, optionally followed by K or M.`
- 超上限： `<value> exceeds the maximum <maximum>. Enter a smaller value, or <default> for the default.`

非法输入不推进、不写 `capPageAnswer`；下一次 `Input` 的标题追加该错误，defaultValue 使用被拒绝的原文，让用户直接编辑。Esc/Ctrl+C 沿用现有返回，不写答案。

### B. 默认值、有效值与保存语义

新增/调整纯函数，明确分离“默认请求预算”与“厂商最大值”：

- Context default/prefill：`catalog.ContextWindow>0` 时取其值，否则 1000000；用户可见 `Maximum` 取同一值。输入不得超过该上限；不增加运行时 context 改写。
- Max output default/prefill（owner 修订后）：声明 `catalog.MaxOutput>0` 时**必须原样取 `catalog.MaxOutput`**，否则取 `llm.DefaultOutputTokenCap`。GLM-5.4 因此预填 131072。
- Max output clear value：为兼容未写 override 时的既有运行默认值，仍是 `min(catalog.MaxOutput, llm.DefaultOutputTokenCap)`（无声明则 32000）。当 output>32000 时它（如 32000）与默认回显（如 131072）是两个不同的合法选择；接受默认回显写显式 override，输入 clear value 才清回旧运行默认。output<=32000 时两者相同，clear 后实际请求也等于 output，语义一致。
- Max output maximum：仅 `catalog.MaxOutput>0` 时存在；未声明时不设 catalog 上限。

输入框初值优先级：

1. 当前 identity 已答的 `previous.value`；
2. 已存 row 的精确 override；超过上限时初值显示封顶值。Max output 继续使用窄 keepStored 保 DB 原值；Context 接受封顶预填可写显式上限 override，使显示与运行一致；
3. 上述 default。

合法回答按以下顺序归类：

1. 当前 identity 已答且本次值与 `previous.value` 相同 → 沿用 previous 的 mode，重复 Enter 不改变语义；
2. Context 值 == default，或 Max output 值 == 上述 clear value（包括空输入接受等于 clear value 的预填）→ `capModeClear`，清除旧 override；
3. **首次回答、已存 Max output 超过已知上限、本次值等于其封顶预填值** → `capModeKeepStored`：Review/log 显示有效上限，但 Options 不写字段，数据库原值不动；
4. 其它合法值 → `capModeOverride`，保存精确 token 数。特别地，catalog output>32000 时默认预填就是 output，不等于 clear value，因此接受它会保存显式 output override，实际请求与回显一致。接受一个合法的已存值只会写回同一个数，不改变行为。

保留 `capPageAnswer.value/mode/answered/identity` 与 `applyCapAnswers` 的 clear/override/keepStored 映射。删除 `stop`；`capModeKeepStored` 不再服务吸附/标签碰撞，只保留上述“超限旧行接受有效预填但不改库”的窄用途。未答仍不写任何 Options 字段。

Review 的 Context window / Max output 改为 `strconv.FormatInt` 的**精确整数值**，不再用会取整的 `64K/131K`。页面日志事件名不变，只记录 model/endpoint/value/mode。

删除失去调用者的固定档机制：`capLadder/capNice`、`capEffectiveOutput`、`capBaseStopsFor/capStopsFor/capVisibleStops`、`capStop/capRestIndex/capStopIndex/capDistance`、`capTokenLabel`。保留并复用 `tokenLimitCatalog`、`catalogTokenCaps`、`capIdentity`、`capStoredValue`。

### C. 在唯一行级投影处实施 output 硬上限

只改 `pkg/config/llm_models.go` 的 `ProviderFromModelRow`：

```go
if row.Caps.MaxOutput != nil && *row.Caps.MaxOutput > 0 {
	value := *row.Caps.MaxOutput
	hit, ok := llm.LookupCatalogFor(
		provider, model, llm.JoinProviderModel(out.CatalogProvider, model),
	)
	if ok && hit.DefaultMaxTokens > 0 && value > hit.DefaultMaxTokens {
		value = hit.DefaultMaxTokens
	}
	out.MaxOutputTokens = value
}
```

要点：

- **必须用 `LookupCatalogFor`，不能用 `Lookup`**：后者叠加了行自身 override，会让 256000 自己被当作上限，修复失效。
- `CatalogProvider` 必须传入，custom 借目录的同类路径才受控。
- `LookupCatalogFor` 已应用 home `models.json`，因此 owner 可修正过期厂商上限；数据库原值不销毁，将来上调上限后原值可重新生效。
- 无 catalog hit 或 output 未声明时保留行值；正值但低于/等于上限时原样保留。
- 不改 `llm.OutputTokenCap`：行级值仍优先于默认 32000；所有生产行级路径在到达它之前已得到安全有效值。
- 不做 state migration，不改 API schema，不改 Web/VS Code picker。

## Files to change

| 文件 | 改动 |
| --- | --- |
| `pkg/tui/setup.go` | 两页 Select → Input；精确解析、默认/上限、错误重问、答案与 Review 精简；删除固定档机制 |
| `pkg/tui/setup_test.go` | 固定档测试替换为 parser/page/navigation/save/review 测试；迁移 keyed/custom/onboarding 脚本 |
| `pkg/tui/chat_session_test.go` | `fakeSelector` 记录 input defaults；`backtrackSelector` 转发 Input 并支持页面回退 |
| `pkg/config/llm_models.go` | `ProviderFromModelRow` 以不含行覆盖的 catalog output 封顶 |
| `pkg/config/llm_models_test.go` | 行值 below/equal/above、unknown、`CatalogProvider`、行覆盖自钳反例、无 output 声明 |
| `pkg/run/config_test.go` | 从真实行投影到 Chat Completions httptest 请求，断言最终 `max_tokens=131072`；保留 unknown custom=1234 |
| `plans/564-tui-connect-exact-token-inputs.md` | 本计划与执行结果 |
| `plans/README.md` | 新计划索引，执行后更新状态 |

明确不改：`pkg/process`、`pkg/state`、`pkg/llm`、`pkg/gateway`、`frontend/`、`editors/`、`assets/models.json`、`pkg/tui/overlays.go`。

## Ordered tasks and verification

### Step 0 — 开工门与 before 证据

1. 跑 drift gate；若内容非空则 STOP 并协调。
2. 用 run-forebrain driver 在独立 home、独立 tmux session/port 下启动当前二进制，进入 `/connect` 的两个现有页面，用 `tmux capture-pane` 保存终端文本到命令输出，确认 before 是固定 picker。不得在共享默认 driver 实例上操作。

### Step 1 — 先红：根因回归与输入契约

1. 在 `pkg/config/llm_models_test.go` 加入 `TestProviderFromModelRowCapsOutputAtCatalogLimit` 及表驱动边界；先只加入 GLM 256000→131072 主用例。
2. 先只在测试夹具中增加输入记录/回退支持：`pkg/tui/chat_session_test.go` 的 `fakeSelector.inputDefaults` 与 `backtrackSelector.Input`，以及 `pkg/tui/setup_test.go` 的 `effortBackSelector.Input`。再于 `pkg/tui/setup_test.go` 加 `TestTUICapTokenInputRejectsAboveCatalogMaximum`：GLM catalog 1000000/131072，Input 依次给 `256000`、`131072`，断言第一次后重问、第二个标题包含超限原因、第二个 default 为 `256000`，最终答案为 131072。此时生产仍是 Select，预期失败/无对应输入，记录原因；测试夹具本身必须编译。
3. 在 `pkg/run/config_test.go` 加 `TestNewLLMFromYAMLCapsRowOutputAtCatalogLimit`，用 `ProviderFromModelRow` 的结果构造 zhipuai/glm-5.4 Chat Completions 客户端，经现有 `captureLLMRequest` 读取真实 body。生产未改时必须看到 256000。
4. 运行并保存三条 before-red 结果；每条必须实际进入测试体，编译错误不算产品红：

```bash
CGO_ENABLED=1 go test -tags fts5 -v ./pkg/config \
  -run '^TestProviderFromModelRowCapsOutputAtCatalogLimit$' -count=1
CGO_ENABLED=1 go test -tags fts5 -v ./pkg/tui \
  -run '^TestTUICapTokenInputRejectsAboveCatalogMaximum$' -count=1
CGO_ENABLED=1 go test -tags fts5 -v ./pkg/run \
  -run '^TestNewLLMFromYAMLCapsRowOutputAtCatalogLimit$' -count=1
```

预期红因分别为：行投影 256000、输入页尚未实现、最终请求 256000；若编译夹具本身出错，先修测试，不能把它当作产品红。

### Step 2 — 修复行级投影与线上请求

1. 按 Design C 修改 `ProviderFromModelRow`。
2. 补全 config 测试：
   - 256000→131072、50000→50000、恰好 131072 不变；
   - 未知名称的 256000 不变；catalog 无 output 时不变；
   - custom + `CatalogProvider` 借目录同样封顶；
   - 用 `llm.SetModelOverrides` 安装一个行级 256000 后仍从 catalog 131072 封顶，证明没有误用 `Lookup`；测试 cleanup 恢复 catalog/overrides。
3. 运行：

```bash
CGO_ENABLED=1 go test -tags fts5 -v ./pkg/config \
  -run 'TestProviderFromModelRowCapsOutputAtCatalogLimit|TestConfiguredLLMsAppliesTheRowsOwnCaps' -count=1
CGO_ENABLED=1 go test -tags fts5 -v ./pkg/run \
  -run 'TestNewLLMFromYAMLCapsRowOutputAtCatalogLimit|TestNewLLMFromYAMLMaxOutputTokens' -count=1
```

期望：具名测试都实际运行并 PASS；最终 body 是 131072，unknown custom 仍是 1234。

### Step 3 — 实施精确输入页

1. 在 `pkg/tui/setup.go` 按 Design A/B 替换 `promptCapLimit` 并删除固定档死代码。
2. 保留页面顺序、keyed/custom/subscription 分流、identity、Esc/back 和 process Options 公共形状。
3. 复核 Step 1 已加的 `fakeSelector.inputDefaults`、`backtrackSelector.Input` 与 `effortBackSelector.Input` 确实让两个 cap 页参与页面记录和 Esc/back。
4. 把 `pkg/tui/setup_test.go` 中 plan 551 的固定档纯函数与吸附/碰撞测试替换为：
   - 原始整数、K/M 大小写、空白、0/负数/小数/非法后缀；
   - 空输入接受当前预填：分别用 raw-preserving `wizardSelector` 与既有 fake/line 语义验证，不声称 fake 能模拟“清空后仍返回空”；
   - `maximum=0` 下分别触发 ParseInt 溢出与 K/M 乘法溢出，避免被 catalog 超限分支抢先；
   - Context 默认 128000 与无 catalog 默认 1000000；
   - Max output 默认回显（owner 修订）：output 131072→预填/Review 131072，output 8192→8192，unknown→32000；GLM 接受预填后写显式 131072 override，实际请求同为 131072；输入 32000 则 clear 到既有运行默认；
   - 两面板只显示 `Maximum`，任何用户可见标题/错误均不含 `Catalog`；Context 标明并接受上限，超出拒绝；未声明 output 时不显示虚构 Maximum；
   - 合法精确 override、Context default/Max clear value 输入时 clear、未答 nil-preserve；
   - 已存任意合法值逐字预填，不发生吸附；
   - 已存超限 256000 的初值为有效 131072；接受初值后 Review 显示 131072、Options 不写、DB 仍为 256000，而运行投影/请求为 131072；
   - 非法草稿可见错误重问、Esc 不写；
   - identity 变化不继承答案；Review 显示精确整数；订阅流仍跳过两页。
5. 更新所有受 Select→Input 影响的 keyed/custom/onboarding 脚本和页面计数。重点核对 `TestOnboardEscGoesBackAPage`、`TestCustomModelFlowAsksForAnOptionalProvider`、`TestConfigureReviewEndpointChangedReasksTheLevelForAModelWithLevels`，不得仅改断言掩盖丢失页面。
6. 聚焦运行：

```bash
CGO_ENABLED=1 go test -tags fts5 -v ./pkg/tui \
  -run 'TestTUI(Cap|KeyedFlow|CustomFlow|ContextWindow|MaxOutput|SubscriptionFlowSkipsTokenCaps)|TestOnboardEscGoesBackAPage|TestCustomModelFlowAsksForAnOptionalProvider|TestConfigureReviewEndpointChangedReasksTheLevelForAModelWithLevels' -count=1
```

期望：所有目标测试有 `--- PASS`，无 `[no tests to run]`；GLM 超限输入被重问而不是保存。

### Step 4 — 真机 TUI A/B 与请求证据

1. 重新 build（driver 不会因 reset 自动重建），用独立 `FOREBRAIN_RUN_WORK/FOREBRAIN_RUN_SESSION/FOREBRAIN_RUN_PORT`。
2. 新二进制进入同样两个 `/connect` 页面：
   - 页面是输入框，不再有固定选项列表；
   - 当前值、default、GLM maximum 文案正确；
   - 输入 `256000` 后出现超限错误且停留本页；改成 `131072` 可继续；
   - 输入 `128K` 后 Review/保存值为 `128000`；Esc 回退不写答案；
   - before/after 使用同一终端尺寸，分别 `tmux capture-pane -e`，布局差异只应是 picker → input 及对应文案；本次无颜色改动，不需要 pixel replay。
3. fake-wire 必须显式 seed、超限、选模，不能沿用 driver 默认的 DeepSeek 行：

```bash
export FOREBRAIN_RUN_WORK="${TMPDIR:-/tmp}/forebrain-plan564-new"
export FOREBRAIN_RUN_SESSION=fb-plan564-new
export FOREBRAIN_RUN_PORT=8766
export FAKE_DUMP_DIR="$FOREBRAIN_RUN_WORK/dump"
D=.forebrain/skills/run-forebrain/driver.sh
$D build   # 每次 Go 改动后显式重建；start 会复用旧 binary
$D serve reply 'ok'   # 先建 home、启动 fake provider，暂不启动 TUI
printf '%s' 'sk-local-fake' | .forebrain/skills/run-forebrain/model_seed.sh \
  "$FOREBRAIN_RUN_WORK/forebrain" "$FOREBRAIN_RUN_WORK/home" \
  zhipuai glm-5.4 "http://127.0.0.1:$FOREBRAIN_RUN_PORT" glm54-over-limit
$D db "UPDATE fb_llm_models SET cap_max_output=256000, api_path='/chat/completions' WHERE id='glm54-over-limit';"
$D start reply 'ok'   # 不 reset；首次 TUI 加载已包含 GLM 行的配置
```

`start` 内会重新 `serve` 并更新默认 DeepSeek 行，但不会删除 GLM 行或重置其 cap；TUI 首次启动发生在 GLM seed/SQL 之后，避免运行中外部写库导致 `/model` 仍读旧内存配置。随后通过真实 `/model` 面板选择刚写入的 `zhipuai/glm-5.4`，先等 `Switched to zhipuai/glm-5.4.` 再 `$D submit 'ping'` 并等回答完成。若再次重跑 `start`/`serve`，不得 `reset` 该 home，并且必须重新检查/选模；默认 seed 的 DeepSeek 行不是证据。读取 dump 时同时断言模型和上限：

```bash
python3 - "$FAKE_DUMP_DIR" <<'PY'
import json, pathlib, sys
rows = []
for path in sorted(pathlib.Path(sys.argv[1]).glob('request-*.json')):
    data = json.loads(path.read_text())
    if data.get('model') == 'glm-5.4':
        rows.append((path.name, data.get('max_tokens')))
assert rows and all(value == 131072 for _, value in rows), rows
print(rows)
PY
```

期望 TUI 回合正常完成、输出中每个 GLM 主请求的 `max_tokens` 都是 131072；不得打印 API key。
4. 若真实 Z.AI 凭据可用，则在另一个隔离 home 用同一存量 256000 行向真实 Coding Plan endpoint 发一条最小对话；期望不再出现该 400。凭据只经 stdin/环境进入，不写计划、日志摘要或交付文件；不可用则明确 NOT RUN，不能用此代替 fake wire 证据。

### Step 5 — 全量门禁与收尾

```bash
gofmt -l pkg/tui/setup.go pkg/tui/setup_test.go pkg/tui/chat_session_test.go \
  pkg/config/llm_models.go pkg/config/llm_models_test.go pkg/run/config_test.go
CGO_ENABLED=1 go test -tags fts5 ./pkg/config ./pkg/run ./pkg/tui ./pkg/architecture -count=1
CGO_ENABLED=1 go vet -tags fts5 ./pkg/config ./pkg/run ./pkg/tui
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1
```

期望：gofmt 空、各测试 exit 0、vet 静默。若全量失败，先对照基线并诊断；他人文件失败先协调，不代修。开工和收尾都用 `git status --porcelain` 记录完整工作区（含 untracked），收尾逐项对照允许路径与开工前既有条目；`git diff --name-only` 只作已跟踪内容的补充，不能漏掉新文件。不得删除或归并他人的条目。确认无新增越界后，更新 README 564 行为 DONE 及真实验证结果。

## Non-functional checks

- **Latency/resources**：新增 catalog 查询是每次行投影的进程内 lookup，无网络/磁盘；Input 重问无 goroutine、timer、retry 或额外线程。全量测试同时检查无泄漏/挂起。
- **Robustness**：非法、空、负数、小数、巨大/溢出输入均有测试；非法输入不污染答案，Esc 不保存。已有超限行在每次投影时安全生效，无需重启后迁移或破坏原值。
- **Maintainability**：删除固定档/吸附/标签碰撞三套特判，parser 与默认值各有表测试；保存协议复用 551，不增加第二套限额状态。
- **Extensibility**：catalog 上新 output 上限自动被 TUI 和 runtime 同时读取；home override 仍是纠偏入口。未来若治理 paramsJSON，应另立计划并覆盖三个协议字段。
- **UX**：精确值不再被取整或吸附；default 与 maximum 不再混淆；错误留在原页并保留草稿；Review 显示实际整数。唯一有意的语义收紧是 owner 已批准的 output 硬上限。

## Done criteria

- API-key/custom 两页均可输入任意合法精确 token 数与 K/M 后缀；不再显示固定 picker；订阅流不变。
- 两面板均默认回显上限，以 `Maximum` 标明；用户可见文案不含 `Catalog`。GLM-5.4 的 Max output 接受预填后保存和实际请求均为 131072；新输入 256000 不被保存，非法输入可见重问，Esc 不写。
- 已存 `cap_max_output=256000` 接受封顶预填后仍不改库，Review 显示 131072，实际请求也为 131072；低于上限的行值、unknown custom 与默认 32000 行为不变。
- custom `CatalogProvider` 同样生效，且测试证明上限不被行自身 override 污染。
- Review/保存/实际请求使用同一精确值；所有聚焦、整包、全量门禁和真机 TUI/fake-wire 验证通过。
- diff 不越界；高级 paramsJSON 通道保持原样并作为明确边界记录。

## STOP conditions

- drift gate 显示 in-scope 内容已被并行修改，或需要改动明确排除的文件。
- 红测试没有因所述根因失败，或真实 blob/源码链与本文不符。
- 为通过测试而删除上限校验、削弱 unknown/custom 断言、跳过真实请求体证据，或把 `[no tests to run]` 当作通过。
- 需要凭据时不得在命令行、计划或截图中泄露；无法满足隔离条件则停止真实厂商调用，仅报告 NOT RUN。

## Maintenance notes

- `limit.output` 现在是行级预算的硬上限；若某端点真实支持更高值，应修正该模型在 home `models.json` 中的数据，而不是绕过上限。
- 行级值仍优先于 `DefaultOutputTokenCap`，不要把本修复误改成“所有模型永远最高 32000”。
- `paramsJSON` 高级参数仍是独立显式通道；本计划不声称它受 catalog 上限约束。

## Implementation Status

- **Verdict**: **APPROVE**（tech lead 阅读完整 diff、审计测试并独立复跑验收）。
- **Final merge / cleanup**: 运行时提交已 cherry-pick 到 dev 为 `1fef685e46832724233c36f2e9a6c2d42e6d1455`；两笔 UI 提交 rebase 后以 ff-only 落 dev，最终尖 `7c9a1621e0cfde8c5ecb6d935fb7d0b057e540b9`。本任务创建的 `exec-564-*` worktree 与分支均已删除。未 push。
- **Executor**: `qoqo/Kimi-K3.2-Flash@xhigh`（owner 最终指定）。
- **Commits**:
  - `42fb8d4b8476800a2a2bada6e34380813245013d` — runtime output ceiling，3 文件；
  - `eccef9b285dd78be313dcd28ffbd1bd74b99eefa` — TUI exact-token Input，3 文件；
  - `3cde5515d7f6627a9bdc08ce53a31a722daaca6b` — owner 修订：两面板默认回显 Maximum、移除用户可见 `Catalog`、Max 默认与保存/请求一致，2 文件；
  - `1fef685e46832724233c36f2e9a6c2d42e6d1455` — 运行时提交 cherry-pick 落 dev（与 `42fb8d4b` 内容相同）；
  - `015099ec` / `7c9a1621e0cfde8c5ecb6d935fb7d0b057e540b9` — 两笔 UI 提交 rebase 后 ff-only 落 dev 的最终 SHA。
- **Scope**: 两笔合计恰为计划六个源码/测试文件；`git diff --check`、gofmt、两笔 commit message/DCO 检查均通过；无 plans、endpoint-picker 或其它并行文件被 executor 纳入提交。
- **Tasks**:
  - Step 0 before picker 证据 — done；
  - Step 1 config/run/UI before-red — done；
  - Step 2 行级封顶及真实请求体回归 — done；
  - Step 3 精确输入、校验、保存、导航、Review 与测试迁移 — done；
  - Step 4 真机 A/B、fake-wire、真实 Z.AI — done；
  - Step 5 全量门禁与 scope — done。
- **Reviewer verification**:
  - 聚焦 config/run 测试全部 PASS；config/run/architecture 整包 PASS，vet 与 commit checker exit 0。
  - 全量 `FOREBRAIN_HOME=<scratch> go test -tags fts5 ./... -count=1` exit 0，46 包 ok；`pkg/tui` 242.831s。日志：state process 654。
  - 真机 `/connect`：Context 预填 1000000；Max output 预填 32000、maximum 131072；256000 显示具体超限错误并保留草稿；改 131072 可继续，Esc 回退保留 previous；128K 在 Review 显示并保存为 128000。
  - UI 后 fake-wire：回合正常回答 `ok`，隔离 DB 原值仍 256000，两个 GLM 请求均 `max_tokens=131072`。
  - **真实 Z.AI PASS**：用现有凭据经管道注入隔离 home，未打印/记录凭据；同一存量 `cap_max_output=256000` 行的真实请求 blob 为 131072，GLM 正常回答「你好」，不再出现该 400。实例已停止，无进程残留。
  - **落 dev 后无 overlay 复验 PASS**：`1fef685e` 上 `TestTUICustomFlowUsesCatalogProviderForTokenCaps` 两子用例、config caps 与 run wire/max_tokens 聚焦均 PASS，commit checker PASS；主树并行 WIP 未被暂存或提交。
- **Parallel integration**:
  - peer 的 endpoint picker / Esc 改动未复制进本分支。以主树最新文件、base `9401c656` 和本分支做三方组合：`setup.go` 与 `chat_session_test.go` 零冲突，`setup_test.go` 两处文本冲突（完整 URL 脚本、重复旧 runtime 断言）。
  - 同一 executor 仅在 `/tmp/forebrain-plan564/merged-by-executor/` 生成组合副本，保留 peer 完整 URL 与本分支更强的 DB-64000/runtime-wire-8192 测试，不改主树或分支。
  - Reviewer 在该 overlay 上亲跑 `pkg/tui`、`pkg/config`、`pkg/run` 整包全部 PASS（235.226s / 2.552s / 60.827s），`COMBINED_OVERLAY_EXIT=0`；日志：state process 655。实际合并时须保留双方并按该组合解决两处测试冲突。
- **Deviations / diagnosed failures**:
  - 实际 worktree 起点是 `9401c656`（计划基线之后一笔无关 commit）；六个目标文件的规则根因漂移检查为空。
  - Runtime 阶段旧 TUI 断言曾按旧语义期待 64000；peer 与 executor 已按新硬上限更新为 DB 不变、runtime/wire 8192，组合测试通过。
  - Executor 遇到的 TempDir 清理竞态分别在旧代码 overlay/隔离重跑中复现或转绿；reviewer 的最终全量无失败。一次磁盘 `errno=28` 通过仅清理无引用临时 build/driver 目录解决，未改产品代码。
  - Reviewer 一次 fake-wire 初次误用 UI 保存的官方地址，未到达 fake；停止并改为隔离本地 URL 后取得上述有效证据，没有把该次空调用当作 PASS。
- **Not done**: 无计划内遗留。真实凭据只用于隔离验收；home 数据库原值和主树并行工作均未改写。

### Owner revision `3cde5515` — verification

- 两面板默认回显各自上限并显示 `Maximum`；标题、帮助与错误文案均无 `Catalog`。Max 未声明 output 时不虚构 Maximum。
- Max 新增 clear value：有 output 时为 `min(output,32000)`、无声明为 32000；GLM 接受默认 131072 会写显式 override，输入 32000 才 clear。Context 对超限旧行接受封顶值时写显式 Maximum override，不套 Max 的 keepStored。
- Reviewer 聚焦测试全 PASS：GLM 默认 Options/DB/wire 131072、32000 clear/runtime/wire、output≤32000、unknown、Max 超限旧行 keepStored、Context 超限拒绝与旧行修复。
- Reviewer 全量 `go test -tags fts5 ./... -count=1` 在磁盘恢复后 exit 0，46 包 ok，vet exit 0；日志 state process 657。初次因 `no space left on device` 的 build failure 仅通过 `go clean -cache` 清理可再生缓存解决，未改产品代码。
- Reviewer 真机 `/connect`：Context `Default/Maximum 1000000`，超上限输入显示无 Catalog 的错误；Max `Default/Maximum 131072`，接受后 DB=131072；本地 fake 回合正常，两个 GLM 请求均 131072。
- 最新主树 `422cb4e3`（含 endpoint 与 runtime）+ 本分支修订的三方组合 overlay 经 reviewer 亲跑 `pkg/tui`/`pkg/config`/`pkg/run` 全绿（243.218s / 4.355s / 68.068s），`REVISION_COMBINED_EXIT=0`；日志 state process 658。两处已知测试文本冲突按上述语义在 `/tmp` 组合，主树与分支未被改写。
- 修订 commit 的 gofmt、vet、DCO/commit message 检查全部通过。
- **最终合并验收**：rebase 保留 endpoint 完整 URL 与 output 封顶语义；聚焦测试 PASS。主树 ff-only 到 `7c9a1621` 后，`go test -p 2 -tags fts5 ./... -count=1` 全量 46 包与 vet 均 exit 0（state process 660）。首次主树全量因链接时磁盘耗尽失败，清理可再生 Go cache 和已停止 driver 产物后重跑通过；代码未因此改变。
- 合并后确认分支为 dev 祖先，删除最终 worktree/branch；另两个本任务早期空 worktree/branch 也一并删除。`exec-564-*` 无残留，未 push。
