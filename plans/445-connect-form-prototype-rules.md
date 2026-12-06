# 445：终端 `/connect` 与 onboarding 的自定义模型表单跟上原型稿规则

> **执行者须知**：按步骤执行，每一步跑完验证命令并确认预期结果后再进入下一步。遇到「STOP 条件」里任意一条就停下报告，不要自行发挥。
>
> **Drift check（开工第一步）**：前置计划 443 必须已落 dev（444 不依赖）。先跑：
>
> ```bash
> git rev-parse --short=8 HEAD                                   # 记下来，写进实施记录
> git status --porcelain -- pkg/tui pkg/llm/catalog.go
> rg -n 'SupportsImage' pkg/llm/catalog.go                       # 有命中
> ```
>
> `pkg/tui` 下有未提交改动，或后一条无命中即 STOP。再核对 Current state 的承重摘录（行号为计划时，内容对不上即 STOP）。

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED（终端是另一套表单实现；保存语义从「nil 保留」出发重算）
- **Depends on**: 443（`SupportsImage`）
- **Category**: feature
- **Planned at**: 443 落地后的 dev，2026-12-05
- **Status**: DONE（2026-12-06 execute＋评审 APPROVE，1 轮修订；提交 `bfc196a0`＋`1a23a1ee` 在 `.worktrees/445-connect-form-prototype-rules`，基点 `7c988dcc`，经 owner 授权 ff-only 落 dev `1a23a1ee`，未 push；详见文末 Implementation Status）

## Why this matters

owner 裁决范围是「连终端 /connect 一起改」。`/connect` 与首次运行的 onboarding 共用 `pkg/tui/setup.go` 的 `llmSetup`，其自定义模型表单与原型稿规则有四处差异：

1. 「能否关闭思考」是档位页末尾单独的一项，`none` 不进档位。
2. 目录命中的模型若没有档位，仍然让用户手选档位（行覆盖值在运行时生效）。
3. 自定义服务商的协议只能从三种加「Custom protocol」里选，不能输入请求路径。
4. 「Supported inputs」的默认值按目录的 `attachment` 勾图片。

owner 裁决（2026-12-05，逐字）：「连终端 /connect 一起改」；「自定义服务商的接口协议可能是自定义的接口路径，必须支持用户可以手动输入，最后的llm接口地址就是接口地址拼接自定义接口路径的地址」；「「自定义协议」保持生产表单的现状，不改」；「生产改成 modalities.input」；存量覆盖值「保存时按新规则重算」；未命中时「关闭」「勾了才进下拉」；图片默认值「终端默认值也改输入模态」。终端是英文界面，档位 `none` 显示字面 `none`（owner 2026-12-02「必须全小写」），不改。

## Current state（摘录，`pkg/tui/setup.go`，行号为计划时）

```go
// :1276-1282
var customThinkingLevels = []string{"minimal", "low", "medium", "high", "xhigh", "max"}
const customThinkingOff = "none"
// :1289-1299
func (s *llmSetup) asksThinkingLevels() bool {
	if !s.choice.Custom || s.model == "" { return false }
	hit, ok := llm.LookupCatalog(...)
	if !ok { return true }
	levels, _ := hit.ReasoningEfforts()
	return len(levels) == 0
}
```

`customThinkingLevels()`（`:1304-1350`）标题 `"Thinking levels this model supports\nNo official levels found for this model, so tick the ones it takes. Leave empty to skip."`，六档之后追加 `customThinkingOff` 一项排最后（`:1330`），选到它时 `off = true`（`:1344-1345`），结尾 `s.efforts, s.offDeclared, s.thinkingAnswered = efforts, off, true`（`:1348`）；`none` 永不进 `s.efforts`。

`effortLevelsFor`（`:2572-2645`）：目录 `discrete, catalogOff := splitEffortOff(catalogLevels)`；行分支在 `len(discrete) == 0 || LoginBackedProvider(...)` 时取 `CapEfforts`，`CapReasoningOff` 取 `rowOff`；表单分支 `if s.thinkingAnswered && t.Provider == appcfg.CustomProvider { formLevels = s.efforts; formOff = s.offDeclared }`；`off` 为真时 `none` 前置；再经 `turn.SetupReasoningEfforts` 按协议过滤。`effortPageChoices`（`:2677-2691`）在 `offered.Off` 时把 `turn.EffortEnglishLabel("none")` 放首位。

保存 `options()` 自定义分支（`:781-807`）：`CapEfforts: s.efforts`（`:789`）、`if s.thinkingAnswered { off := s.offDeclared; opts.CapReasoningOff = &off }`（`:801-806`）。下游 `pkg/process/llm_models.go:652-658` 更新时 `CapEfforts`/`CapReasoningOff` 为 nil 则保留库里的旧值。

协议页 `customProtocols`（`:1184-1194`）四项：Anthropic Messages、OpenAI Chat Completions、OpenAI Responses、`{"Custom protocol", "Send to the URL as is", APIPathChatCompletions, true}`；`customProtocol`（`:1198-1214`）`SelectRich` 选一项后 `s.apiPath, s.urlVerbatim = customProtocols[idx].APIPath, customProtocols[idx].Verbatim`。

`inputsDefault`（`:2845-2883`）目录命中时 `if hit.SupportsAttachments { kinds = append(kinds, inputKindImages) }`（`:2851-2852`）。

内置服务商没有协议页：协议来自 `registryEndpointAPIPath`（`:2466-2478`，地址全等才取线路的 `APIPath`），手改地址经 review 的「Change endpoint…」只在 `choice.SupportsAPIPath` 时问一个自由文本路径（`:3209-3211`）。这已符合「已登记线路决定协议」，不动。

测试（`pkg/tui/setup_test.go`）：`TestCustomModelCustomProtocolSendsToTheURLAsIs` `:1868`（写法范本，用 `withCustomAnswers(cfg, customAnswers{…})`）；`TestCustomModelKnownLevelsSkipTheQuestion` `:1901`；`TestCustomModelFlowSkipsTheLevelsPageWhenTheCatalogKnowsTheModel` `:2004`；`TestConfigureEffortPageSkipsWhenTheModelWithNoLevels` `:4388`；`TestConnectDefaultEffortDefaultSelection` `:4175`（子测 `:4278` 「picking the off switch records none」）；`TestConnectDefaultEffortAllGroups` `:4585`（子测 `:4646` 勾 `{0,1,6}`，6 是 off）；`TestConnectDefaultEffortNavigation` `:4749`（`:4722` 的 off switch 表）；`TestConnectDefaultEffortOffSplit` `:5087`（`:5093`、`:5122` 的 `{1,2,6}`、`:5164`、`:5180`）；`TestInputsPageOpensOnTheModelData` `:5733`（钉死 attachment：`attachment:true, input:[text,pdf]` 得 `{0,1}`）。

## Approach

与 444 同一套规则，按终端形态翻译：

- R1/R2 档位页第一项是 `none`；目录命中的模型不问档位页（有没有档位都不问），档位完全按目录；目录未命中才手选。
- R5 协议页加最后一项「Enter a request path」，输入以 `/` 开头的路径；「Custom protocol」原样不动。
- R6 图片默认值读 `hit.SupportsImage`。
- R8 保存自定义行时总是写出档位与 off 开关：目录命中取目录的（空档位、按目录是否含 `none`），未命中取手选的（不含 `none`，勾了 `none` 才为真）。终端路径的 nil 是「保留旧值」，所以必须显式写出才能清掉存量覆盖值。

## Files to change

1. `pkg/tui/setup.go`
2. `pkg/tui/setup_test.go`
3. 本计划文件（执行后追加 Implementation Status）与 `plans/README.md` 的本计划行

不在范围内：内置服务商与订阅的流程（协议已由线路决定）、Web 与 VS Code（444）、`pkg/turn` 的英文标签、网关与存储层。

## Tasks

### Step 1：档位页

1. 表改为七项、`none` 在首：
```go
// customThinkingLevels are the levels a person ticks by hand, 「none」 first:
// a model that can run with thinking off says so by ticking it (owner
// 2026-12-05); it is a level here, not a switch of its own.
var customThinkingLevels = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}
```
   删除 `customThinkingOff`。`customThinkingLevels()`：标题改为 `"Thinking levels this model supports\nNo official levels found for this model, so tick the ones it takes. Tick none when it can run with thinking off. Leave empty to skip."`；选项直接遍历新表（标签 `turn.EffortEnglishLabel(level)`，`none` 显示 `none`），不再追加末项；读存量行时选中集合是 `row.CapEfforts` 加上 `row.CapReasoningOff` 为真时的 `none`；收尾：
```go
	s.offDeclared = slices.Contains(efforts, "none")
	s.efforts = slices.DeleteFunc(slices.Clone(efforts), func(level string) bool { return level == "none" })
	s.thinkingAnswered = true
```
2. `asksThinkingLevels()`：
```go
// asksThinkingLevels: a model the catalog knows carries its own levels, or
// none at all — either way the form has nothing to ask. Only a model it does
// not know has its levels ticked by hand (owner 2026-12-05).
func (s *llmSetup) asksThinkingLevels() bool {
	if !s.choice.Custom || s.model == "" {
		return false
	}
	_, ok := llm.LookupCatalog(s.catalogLookupProvider(), s.model)
	return !ok
}
```
3. `effortLevelsFor` 的行分支：加上「目录未命中」这个条件，即目录命中的模型不再读行里的 `CapEfforts` 与 `CapReasoningOff`（订阅行与目录未命中的行照旧）。表单分支与 `off` 前置不变。

### Step 2：保存重算

`options()` 自定义分支把 `:789` 与 `:801-806` 换成：

```go
	// The levels are the catalog's when it knows the model and the boxes' when
	// it does not; 「none」 is the off switch either way. Both are always stated:
	// a nil field would keep whatever the row stored before (owner 2026-12-05).
	efforts, off := slices.DeleteFunc(slices.Clone(s.efforts), func(level string) bool { return level == "none" }), s.offDeclared
	if efforts == nil {
		efforts = []string{}
	}
	if hit, ok := llm.LookupCatalog(s.catalogLookupProvider(), s.model); ok {
		efforts, off = []string{}, false
		if levels, known := hit.ReasoningEfforts(); known && slices.Contains(levels, "none") {
			off = true
		}
	}
	opts.CapEfforts = efforts
	opts.CapReasoningOff = &off
```

（`process.Options.CapEfforts` 是 `[]string`（`pkg/process/setup.go:38`），在 `pkg/process/setup.go:153-155` 转成 `LLMModelInput.CapEfforts *[]string`：非 nil 的空切片到下游就是「把档位清空」。）

### Step 3：协议页加「Enter a request path」

1. `customProtocols` 末尾加第五项 `{"Enter a request path", "Type the path the client appends to the base URL", appcfg.APIPathChatCompletions, false}`（只作列表项，不被 `protocolLabel()` 当成已知协议）。
2. `customProtocol` 标题改为 `"Custom model Protocol\nRequired. Pick a protocol, enter the request path the client appends to the base URL, or send to the URL as is."`；选到第五项时用输入页问 `"Request path\nThe path the client appends to the base URL, like /chat/completions. It must start with /."`，空或不是以 `/` 开头就重问；得到路径后 `s.apiPath, s.urlVerbatim = path, false`。其余四项照旧。
3. review 的 Protocol 一行：`protocolLabel()`（`:3172-3178`）按 `APIPath` 加 `Verbatim` 对照 `customProtocols`，所以经第五项手输的路径若恰好是三种协议之一（如 `/chat/completions`），显示的是该协议的名称「OpenAI Chat Completions」；其余路径显示为路径本身（用例用的 `/v1/run` 即是）。确认即可，不改函数。
4. 这样保存的行拿到 Web/VS Code 表单里再编辑保存时，网关已由 443 放宽对自定义路径的校验，不会被拒。

### Step 4：图片默认值

`inputsDefault`（`:2851-2852`）改读 `hit.SupportsImage`。这一页的答案是直接写进行里的（`options()` 的 `CapImages`），所以经终端配置的模型，行里的图片能力从此按输入模态：目录里 `attachment:true` 但输入模态不含 `image` 的 15 个模型（如 `mistral/mistral-large`）会以「不支持图片」保存，运行时随之拒收图片；没有覆盖值的行仍按 `attachment`。owner 已知并选择如此（2026-12-05：「终端默认值也改输入模态」）。注释照此写明。

### Step 5：测试

既有用例按新规则改（删掉的语义不补测试）：

- `TestConnectDefaultEffortAllGroups` `:4646`、`TestConnectDefaultEffortOffSplit` `:5087-5180`、`TestConnectDefaultEffortDefaultSelection` `:4175-4338`、`TestConnectDefaultEffortNavigation` `:4749`、`TestConfigureEffortPageSkipsWhenTheModelWithNoLevels` `:4388`：勾选索引与「off switch」表格改成 `none` 在首位（原 6 号改 0 号），断言里的选项顺序不变（`none` 本就在前）。
- `TestCustomModelFlowSkipsTheLevelsPageWhenTheCatalogKnowsTheModel` `:2004`：加一个子测「目录命中但没有档位」也不问档位页。
- `TestInputsPageOpensOnTheModelData` `:5733`：`attachment:true, input:[text,pdf]` 的期望从 `{0,1}` 改为 `{1}`；`attachment:false, input:[text,video,audio]` 的 `{2,3}` 不变。

新增（先红后绿）：

- `TestCustomModelLevelsPageLeadsWithNoneAndSavesTheOffSwitch`：目录未命中，勾 `{0,1}`（`none`、`minimal`）→ `opts.CapReasoningOff` 为真、`opts.CapEfforts` 为 `["minimal"]`。
- `TestCustomModelKnownModelSavesTheCatalogsLevels`：目录命中且档位含 `none` → `CapEfforts` 为空、`CapReasoningOff` 为真；命中但不含 `none` → 为假；两种情况下存量行的 `CapEfforts`/`CapReasoningOff` 都被改写。
- `TestCustomModelTypedRequestPathIsAppendedToTheBaseURL`：协议选「Enter a request path」、输入 `/v1/run` → `opts.APIPath == "/v1/run"`、`opts.URLVerbatim` 为假，review 的 Protocol 为 `/v1/run`；再输入 `v1/run` 被重问一次。
- `TestCustomModelKnownModelWithoutLevelsSkipsTheLevelsPage`（若 `:2004` 的子测不便容纳就单立）。

`customAnswers` 测试辅助加 `protocolPath string`，由选择器替身按输入页回答。

### Step 6：验证

```bash
gofmt -l pkg/tui                                    # 必须为空
CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestCustomModel|TestConnectDefaultEffort|TestConfigureEffortPage|TestInputsPage|TestOnboard' -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1
```

真机：按 `.forebrain/skills/run-forebrain` 在 tmux 里起一个隔离 home 的 TUI，走 `/connect` → Custom provider → 协议页选「Enter a request path」输入 `/v1/run` → 模型名填一个目录里没有的 ID → 档位页第一项是 `none` → review 里 Protocol 是 `/v1/run`。`capture-pane -p` 三张存会话 state 目录。

### Step 7：收尾

- 在本计划末尾追加 `## Implementation Status`；`plans/README.md` 本计划行改为 DONE。提交与合并按派发时的约定，不要 push。

## Verification

- `pkg/tui` 的 `gofmt`、`vet`、聚焦测试与整包测试全过；四条新用例先红后绿。
- 真机三张文本截图：协议页、档位页、review。

## Done criteria

- [ ] 档位页第一项是 `none`，末尾不再有单独的 off 项；`s.offDeclared` 由是否勾了 `none` 推出。
- [ ] 目录命中的模型不问档位页，也不读行里的档位覆盖值。
- [ ] 保存自定义行时档位与 off 开关总是写出：命中取目录的（空档位），未命中取手选的。
- [ ] 协议页可以输入以 `/` 开头的请求路径，「Custom protocol」行为不变。
- [ ] 「Supported inputs」的图片默认值取目录的输入模态。
- [ ] 只改 Files to change 列出的文件。

## STOP conditions

- 443 未落 dev，或 Drift check 不符。
- 需要改 `pkg/turn`、`pkg/process`、网关、Web 或 VS Code 才能完成。
- `pkg/tui` 出现与本计划无关的红灯：记录后继续；新增失败即 STOP。

## Implementation Status

**Verdict**: APPROVE（执行评审，1 轮修订后通过；2026-12-06）
**Executor**: `zhipuai/glm-5.3-flash`（model id `llm-legacy-2b142de00d7808ed`，reasoning max），独立执行子代理
**Worktree**: `.worktrees/445-connect-form-prototype-rules`，分支 `445-connect-form-prototype-rules`，基点 `7c988dcc`（dev，含 443、444 的合并与计划记录）。2026-12-06 经 owner 授权在主树 ff-only 落 dev `1a23a1ee`，未 push；2026-12-06 按 owner 指令删除 worktree 与同名分支（两个提交都在 dev 上）。
**Commits**: `bfc196a0` feat(tui): custom model form per prototype rules（2 文件 +319/−84）；`1a23a1ee` fix(tui): a catalog-known model reads no row levels（2 文件 +99/−17）。合计 2 文件 +406/−89。

### 任务完成情况

| Step | 状态 | 结果 |
|---|---|---|
| Drift check | 完成 | HEAD `7c988dcc`；`pkg/tui` 与 `pkg/llm/catalog.go` 无未提交改动；`SupportsImage` 命中；Current state 承重摘录逐段核对 |
| 1 档位页 | 完成 | 七项表 `none` 在首，`customThinkingOff` 删除，标题更新，选项直接遍历表（`turn.EffortEnglishLabel`），存量行的选中集合含 `CapReasoningOff` 为真时的 `none`，收尾按计划；`asksThinkingLevels` 改 `return !ok`；`effortLevelsFor` 行分支按评审裁决改写（见偏差 1） |
| 2 保存重算 | 完成 | `options()` 自定义分支按计划片段：`CapEfforts` 非 nil 总写出，命中取 `[]` 与目录是否含 `none`，未命中取手选 |
| 3 协议页 | 完成 | 第五项「Enter a request path」，`typedRequestPath()` 空 or 非 `/` 开头重问，`s.apiPath, s.urlVerbatim = path, false`；新标题；预选跳过第五项（见偏差 2） |
| 4 图片默认值 | 完成 | `inputsDefault` 读 `hit.SupportsImage`，注释写明 owner 裁决 |
| 5 测试 | 完成 | 计划列出的既有用例改写与四条新用例落地，先红后绿；修订轮按裁决改写两条钉旧优先级的子测并补三条订阅/命中对照 |
| 6 验证 | 完成 | 见下 |
| 7 收尾 | 评审方完成 | 本节与 README 行由评审方更新 |

### 评审方亲自复跑的结果（2026-12-06，最终提交 `1a23a1ee`，全部在 worktree 内）

- 范围：`git diff --stat 7c988dcc..HEAD` 恰 2 文件（`pkg/tui/setup.go`、`pkg/tui/setup_test.go`），均在 Files to change；`git status --porcelain` 为空。
- `gofmt -l pkg/tui` 空；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` 退出码 0。
- 聚焦 `go test -tags fts5 ./pkg/tui -run 'TestCustomModel|TestConnectDefaultEffort|TestConfigureEffortPage|TestInputsPage|TestOnboard' -count=1`：`ok 12.185s`，29 个顶层用例、51 个子测全 PASS，含四条新用例与修订轮的五条子测。
- 整包 `go test -tags fts5 ./pkg/tui -count=1`：`ok 230.251s`，0 个 `--- FAIL`。
- 真机：执行者按 run-forebrain 的 driver 在 tmux 走 `/connect` → Custom model → 协议页 → 「Enter a request path」输入 `/v1/run` → 模型名 `gpt-4o-vendor`（目录未命中）→ 档位页 → review → 保存。评审方复读三张 `capture-pane -p`：协议页五行、新标题；档位页 `none` 排第一、共七项、末尾无单独 off 项；review `Protocol: /v1/run`、`Endpoint: https://api.example.com/v1/v1/run`、`Default reasoning effort: none`；执行者另查库：保存行 `api_path=/v1/run | url_verbatim=0 | cap_efforts_json=[] | cap_reasoning_off=1`。修订轮未动 `customProtocol`/`customThinkingLevels`/`options()`（diff 核对 0 处），三张截图仍对最终提交有效。

### 偏差与判断

1. 评审裁决（第 1 轮）：`effortLevelsFor` 行分支。执行者只给 `CapEfforts` 加了条件、保留行里 `CapReasoningOff` 的旧优先级，并把条件写成 `!catalogKnown && (… || LoginBacked)`（`catalogKnown` 是 `ReasoningEfforts().known`）。评审裁定按 Step 1.3 原文两头都改：「目录命中」以 `llm.LookupCatalog` 是否命中为准（命中但未声明档位也算命中），非订阅行命中后既不读 `CapEfforts` 也不读 `CapReasoningOff`；订阅（login-backed）行照旧两者都读——原写法让命中模型的订阅行不再读 `CapEfforts`，违背「订阅行照旧」。最终：`catalogHit` 取自 `LookupCatalog`，`loginBacked := llm.LoginBackedProvider(t.Provider)`，`row.CapEfforts != nil && (loginBacked || !catalogHit)`，`row.CapReasoningOff != nil && (loginBacked || !catalogHit)`。
2. 协议页第五项与「OpenAI Chat Completions」同路径同 `Verbatim=false`，`customProtocol` 的预选循环跳过末项，否则已配 chat-completions 的模型会被预选到「Enter a request path」。计划外两行，服务于「只作列表项」。接受。
3. 测试：Step 5 写「断言里的选项顺序不变」，但 `TestConnectDefaultEffortDefaultSelection`「a row that says the model cannot turn thinking off hides the off switch」与 `TestConnectDefaultEffortOffSplit`「an explicit no wins over the catalog's none」钉的正是 Step 1.3 要退役的规则（内置行 `CapReasoningOff=false` 压过目录的 `none`）。评审裁定两条改期望为目录的 `none` 保留（`["none","low","medium"]`）并改名；另补三条对照：订阅行 `CapReasoningOff=false` 仍隐藏 `none`、订阅行 `CapEfforts` 仍压过目录档位、目录命中但无档位（`openai/quiet-model`，无 `reasoning_options`）不读行的手选档位而无档位页、目录未命中照旧读行。
4. 测试夹具：`registerQoderCNLoginBacked` 用 `llm.RegisterProviderFactory("qodercn", …)` 让行算作 login-backed（`llm.LoginBackedProvider` 查的是 provider factory，不是 appcfg 插件），照 `pkg/turn/models_test.go` 的先例不做注销；本文件其余 `qodercn` 用例本就按 login-backed 写。全局注册无清理是既有的测试隔离瑕疵，记录不扩。
5. `third_party` 下载停滞，从主树只读拷贝（gitignored，未进提交）；数据卷一度只剩 503MiB 导致链接失败，执行者按 owner 的 macos-disk-reclaim 技能 `go clean -cache` 回收 13G（Docker 未运行、未动数据），此后约 10Gi 可用。
6. 真机二进制在提交前构建，版本串显示基点 `7c988dcc`，但页面内容（五行协议页、新标题、`none` 在首）证明编译进的是 worktree 的新代码。

### 未做与遗留

- review 行「Supported thinking levels: , none」：只勾 `none` 时 `thinkingLabel` 把空档位列表与 off 拼成「, none」，旧代码同样输出，属既有的外观问题，不在本计划范围。
- 过渡期不一致（owner 已选「保存时按新规则重算」）：目录命中但无档位的模型若行里留着旧的手选档位，终端与 Web 表单都不再显示它们，运行时 `applyModelOverride` 与网关行读路径仍按「目录无档位则读行」把旧覆盖值当真，直到该行经任一面重新保存被清成空档位。运行时不在本计划范围。
- worktree 与同名分支已按 owner 指令删除（合并由 owner 授权评审方 ff-only 执行）。

## Maintenance notes

- 终端路径的 nil 是「保留旧值」，与网关更新的整体替换相反：这里要清存量就必须显式写空。
- 终端是英文界面，`none` 的标签与 2026-12-02「全小写」裁决一致，不随中文「关闭」改。
- 内置服务商的协议继续由线路决定，手改地址只在 `SupportsAPIPath` 时问自由文本路径，本计划不动。
