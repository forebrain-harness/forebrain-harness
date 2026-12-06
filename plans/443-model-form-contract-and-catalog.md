# 443：模型表单契约收口（原型稿补「自定义协议」与「关闭」规则、目录图片来源、全局「关闭」文案）

> **执行者须知**：按步骤执行，每一步跑完验证命令并确认预期结果后再进入下一步。遇到「STOP 条件」里任意一条就停下报告，不要自行发挥。
>
> **Drift check（开工第一步）**：基线 dev `60d0445a`，工作树干净。先跑：
>
> ```bash
> git rev-parse --short=8 HEAD            # 60d0445a 或其后代
> git status --porcelain -- plans/434-vscode-add-model-redesign-prototype.html plans/440-prototype-model-catalog-echo.test.cjs pkg/llm/catalog.go pkg/llm/modelinfo/modelinfo.go pkg/process/config_db.go pkg/gateway/models_api.go pkg/turn/models.go frontend/src/locales/index.ts frontend/src/lib/effortLabel.ts
> ```
>
> 上面路径任一有未提交改动即 STOP。再核对三处承重摘录（见 Current state），对不上即 STOP。

## Status

- **Priority**: P0
- **Effort**: M
- **Risk**: MED（网关两处语义：回显与各处「支持图片」标记改读输入模态；自定义行保存放宽到任意以 `/` 开头的路径。运行时发图闸门与请求客户端不改）
- **Depends on**: 440、442（原型稿现状，已在 dev）
- **Category**: feature（契约层）
- **Planned at**: dev `60d0445a`，2026-12-05
- **Status**: DONE（2026-12-06 execute＋评审 APPROVE，0 轮修订；提交 `b74534e2` 在 `.worktrees/443-model-form-contract-and-catalog`，基点 `584a910d`，经 owner 授权 ff-only 落 dev `b74534e2`，未 push；详见文末 Implementation Status）
- **后续**: 444（前端表单两面）与 445（终端 `/connect`）都以本计划落地后的原型稿和 `supports_image` 为前提。

## Why this matters

原型稿 `plans/434-vscode-add-model-redesign-prototype.html` 是生产表单 1:1 还原的合同（计划 438 的约定）。它和生产、运行时之间还有三处对不上，必须在改生产表单之前收口：

1. 自定义服务商的协议列表，原型稿只有三种协议加手输路径；生产表单另有第四项「自定义协议」（直接请求接口地址、不拼接路径）。
2. 原型稿在目录未命中时让「关闭」无条件排在默认档位下拉第一项；生产里下拉选了「关闭」而档位没勾它，运行时不认为该模型能关闭思考，这个默认值会被忽略。
3. 原型稿的「图片」取目录的 `modalities.input`，生产表单取 `attachment`。
4. 网关保存模型时拒绝三种协议之外的路径，手输的请求路径从 Web/VS Code 存不进去；运行时其实已经支持（OpenAI 兼容客户端会把请求路径改写成存的路径）。
5. 模型列表、会话模型选项里的「支持图片」标记也读 `attachment`，与表单回显不一致。

另外 owner 要求「关闭思考」这个档位文案全局改成「关闭」。

## Owner 裁决（逐字，2026-12-05）

1. 「自定义服务商的接口协议要改成既可以手动输入，也可以从三种协议中选择」「自定义服务商的接口协议可能是自定义的接口路径，必须支持用户可以手动输入，最后的llm接口地址就是接口地址拼接自定义接口路径的地址」
2. 「「自定义协议」保持生产表单的现状，不改，只根据生产表单改原型稿」
3. 范围问答：图片来源「生产改成 modalities.input」；「关闭」文案「全局改成「关闭」」。
4. 问答「目录没有命中、需要手动勾选档位时，默认思考强度下拉里的「关闭」怎么出现？」答：「勾了才进下拉」。
5. 评审后两问：网关校验「在 443 里放宽网关校验」；图片标记「列表也改成输入模态」。
6. 再两问：终端「Supported inputs」默认值「也改输入模态」（见 445）；订阅登录写进行里的图片能力「也改输入模态」。

## Current state

### 原型稿（`plans/434-vscode-add-model-redesign-prototype.html`，dev `60d0445a`）

自定义协议的组合框列表只有三项（`PROTOCOLS` 常量与其后的 `renderProtocolOptions`）：

```js
  const PROTOCOLS = [
    { path: '/chat/completions', name: 'OpenAI Chat Completions' },
    { path: '/v1/messages', name: 'Anthropic Messages' },
    { path: '/responses', name: 'OpenAI Responses' },
  ];
```

目录未命中时「关闭」无条件排第一：

```js
  const effortOptions = () => {
    const named = sourceEfforts();
    return state.catalogModel
      ? named
      : EFFORT_LEVELS.filter((level) => level === 'none' || named.includes(level));
  };
```

说明文案第二条含「目录未命中时把『关闭』作为回退第一项」，倒数第三条是「自定义服务商的接口协议可选可输：从三种协议里选一个，或输入自己的接口路径；请求地址是接口地址拼上这个路径。」

验收脚本 `plans/440-prototype-model-catalog-echo.test.cjs` 末行动态输出用例数，现为 `PASS: 26 checks + 1 load smoke`；用例 `V` 覆盖自定义协议组合框。

### 生产的「自定义协议」（保持现状，仅作对照）

`frontend/src/components/models/ProtocolPicker.vue:129-157`：三种协议之后追加第四项 `value: '@verbatim'`、名称 `models.customProtocol`（「自定义协议」）、说明 `models.customProtocolDesc`（「直接请求接口地址，不拼接路径」），带分隔线，只对自定义服务商出现；选中它时 `verbatim` 置真、请求地址即接口地址（`:187-192`）。

### 目录的图片字段（`pkg/llm/catalog.go`）

- `Hit`（`:41-66`）与 `Model`（`:69-93`）只有 `SupportsAttachments`（`:269` 取 `e.Attachment`）和来自 `modalities.input` 的 `SupportsPDF/Video/Audio`（`:258`、`:270-272`）；没有图片模态字段，`inputModalities["image"]` 全文件无人读取。
- 网关 `llmModelCatalogCaps`（`pkg/gateway/models_api.go:350-378`）：`images, reasoning := hit.SupportsAttachments, hit.CanReason`。
- 内置表（`pkg/process/config_db.go:253-271`）只带 `SupportsAttachments: m.Images`，没有模态。
- 运行时发图闸门 `pkg/run/image_input.go:247` 读 `hit.SupportsAttachments`，本计划不动。
- `assets/models.json` 889 条里 `attachment:true` 但输入模态不含 `image` 的有 15 条（如 `mistral/mistral-large`）。
- 读 `SupportsAttachments` 的其他出口（都要改成读图片模态）：`pkg/turn/models.go:177`（目录命中覆盖 `ModelRecord.SupportsAttachments`）、`:706`（`modelRecordFromCatalog`）、`:862`（`ModelChoices` 的 `choice.SupportsImages`，模型选择器标记）；`pkg/llm/modelinfo/modelinfo.go:323`（目录命中写 `info.Images`，供 `process.ModelCatalogCaps` 与模型行列表的 `catalog_caps`）；`pkg/gateway/api_extra.go:1919` 的 `sessionModelSupportsImages` 读 `ModelRecord.SupportsAttachments`（会话模型选项的 `supports_images`），本身不改。`:166`（OpenCode 列表自带的元数据）与 `:406`（ChatGPT 的 `info.SupportsAttachments()`，本身就读列表的输入模态）不动。

### 网关对自定义路径的校验（`pkg/gateway/models_api.go`）

```go
// :1184-1189 的注释：A custom model otherwise names one of the three
// protocols; a built-in provider's path may be any path it serves.
// :1197-1205
if custom && !verbatim && strings.TrimSpace(apiPath) == "" {
	return row, llmRefuse(r, http.StatusBadRequest, "请选择接口协议", "choose the API protocol")
}
provider, model, baseURL, apiPath = config.NormalizeLLMModelIdentity(provider, model, baseURL, apiPath)
if custom && !verbatim && !isLLMProtocolPath(apiPath) {
	return row, llmRefuse(r, http.StatusBadRequest, "请选择接口协议", "choose the API protocol")
}
// :1312-1319
func isLLMProtocolPath(apiPath string) bool { /* 只有三个常量 */ }
```

钉住它的测试：`pkg/gateway/models_api_test.go:170-178` `TestLLMModelsAPICustomNeedsAProtocol`（没有协议 → 400）。运行时对自定义行早已支持任意路径：`pkg/run/config.go:368-381` 只要求自定义行有协议、且「自定义协议」只配 `/chat/completions`；`pkg/llm/openai/compat_llm.go:185-205` 的 `rewriteOpenAIChatPathRoundTripper` 把 OpenAI 兼容请求的路径改写成存的 `apiPath`，按 Chat Completions 发往「接口地址 + 路径」。`config.NormalizeLLMModelIdentity`（`pkg/config/llm_models.go:62-64`）会给缺斜杠的路径补上 `/`。终端路径（`pkg/process/llm_models.go:595`）没有这道三常量限制。

### 「关闭思考」文案

- `frontend/src/locales/index.ts:2200` `'chat.effortNone': '关闭思考'`（英文 `:4885` 为 `'none'`，不改）。`effortLevelLabel`（`frontend/src/lib/effortLabel.ts:15`）经它出标签，用于模型表单、会话级思考强度（`EffortChip`、`ComposerBar`、`PlanApprovalDock`）与子代理配置。
- 钉住该字面量的既有测试：`frontend/src/lib/effortLabel.test.ts:36`、`frontend/src/components/chat/ComposerBar.test.ts:164-171`、`frontend/src/components/chat/PlanApprovalDock.test.ts:387`、`frontend/src/components/models/ModelFormDrawer.test.ts:359-445`（`OFF_LABEL` 常量与其用例）。

## Approach

1. 原型稿的自定义协议列表补第四项「自定义协议」，行为照生产：选中即「直接请求接口地址、不拼接路径」，输入框显示「自定义协议」；手输路径或改选三种协议之一即回到「接口地址 + 路径」。
2. 原型稿目录未命中时，下拉只提供勾过的档（「关闭」是可勾选的第一档）。
3. `pkg/llm` 的目录命中结果新增 `SupportsImage`（`modalities.input` 含 `image`）；表单回显、模型行列表的 `catalog_caps`、模型选择器与会话模型选项的「支持图片」标记都改读它；`SupportsAttachments` 只留给运行时发图闸门；内置表模型沿用其 `Images`。
4. 网关保存自定义行时不再把协议限制在三种常量上：以 `/` 开头的请求路径照存，运行时按 Chat Completions 发往「接口地址 + 路径」。
5. `chat.effortNone` 中文改「关闭」。

## Files to change

1. `plans/434-vscode-add-model-redesign-prototype.html`
2. `plans/440-prototype-model-catalog-echo.test.cjs`
3. `pkg/llm/catalog.go`、`pkg/llm/modelinfo/modelinfo.go`（`:323` 一行）
4. `pkg/process/config_db.go`（`installBuiltinModelTables` 一行）
5. `pkg/gateway/models_api.go`（`llmModelCatalogCaps` 一行；自定义行的协议校验）
6. `pkg/turn/models.go`（`:177`、`:706`、`:862` 三处来源）
7. 测试：`pkg/llm/catalog_test.go`、`pkg/llm/modelinfo/modelinfo_test.go`、`pkg/gateway/models_api_test.go`、`pkg/process/config_db_test.go`、`pkg/turn/models_test.go`（如需）
8. `frontend/src/locales/index.ts`、`frontend/src/lib/effortLabel.ts`（仅注释）
9. 上文列出的钉字面量测试：`effortLabel.test.ts`、`ComposerBar.test.ts`、`PlanApprovalDock.test.ts`、`ModelFormDrawer.test.ts`
10. 本计划文件（执行后追加 Implementation Status）与 `plans/README.md` 的本计划行

不在范围内：生产表单组件（444）、终端 `/connect`（445）、运行时发图闸门 `pkg/run/image_input.go`、`applyModelOverride`、英文文案、TUI 英文标签 `none`。

## Tasks

### Step 1：原型稿补「自定义协议」第四项

1. 把列表项统一成一个数组，放在 `PROTOCOLS` 之后：

```js
  // 「自定义协议」 is the fourth choice and only for a custom service: the
  // request goes to the base URL exactly as typed, with no path appended.
  const PROTOCOL_VERBATIM = { name: '自定义协议', detail: '直接请求接口地址，不拼接路径' };
  const PROTOCOL_CHOICES = [...PROTOCOLS.map((protocol) => ({ ...protocol })), { ...PROTOCOL_VERBATIM, verbatim: true }];
```

2. `state` 初值与 `resetForm` 的 `Object.assign` 都加 `protocolVerbatim: false`。
3. `renderProtocolOptions()` 改为遍历 `PROTOCOL_CHOICES`：第四项前插入 `<li class="protocol-divider" aria-hidden="true"></li>`；第四项按钮类名加 `protocol-verbatim`，内容为 `<span>自定义协议</span><code>直接请求接口地址，不拼接路径</code>`；`aria-selected` 第四项取 `state.protocolVerbatim`，其余取路径全等。CSS 追加 `.protocol-divider { height: 1px; margin: 4px 8px; background: var(--line); }` 与 `.protocol-verbatim code { color: var(--muted); font: 12px var(--ui); }`。
4. 选择函数改为 `chooseProtocol(index)`：`verbatim` 项设 `state.protocolVerbatim = true`、输入框值写「自定义协议」并去掉 `mono` 类；协议项设 `state.protocolVerbatim = false`、写路径并加回 `mono` 类。两者都清协议错误、`markDirty()`、`closeProtocols(true)`。鼠标点击与键盘回车都按索引走它。
5. `openProtocols()` 的初始标记：`state.protocolVerbatim` 为真时取第四项索引，否则取当前路径的索引（找不到为 0）。
6. 输入框两个监听：`focus` 时若 `state.protocolVerbatim` 为真则 `select()`（一打字就整体替换）；`input` 时若为真则置假并加回 `mono` 类（页面级 `input` 监听已负责标脏与清错）。
7. `pageProblems()`：`protocol: isCustomProvider() && !state.protocolVerbatim && !protocol`，`protocolPath: isCustomProvider() && !state.protocolVerbatim && Boolean(protocol) && !protocol.startsWith('/')`（`protocol` 仍取输入框的值）。
8. `chooseProvider` 切到自定义时的清理加 `state.protocolVerbatim = false`，并把输入框的 `mono` 类加回。
9. 说明文案倒数第三条末尾追加：「；「自定义协议」直接请求接口地址、不拼接路径。」

### Step 2：原型稿目录未命中时「勾了才进下拉」

`effortOptions()` 改为：

```js
  // The dropdown's own options: a catalog answer is taken as it stands, so
  // 「关闭」 appears only where the catalog declares it; a model the catalog
  // does not know offers the levels ticked by hand, 「关闭」 among them once
  // it is ticked.
  const effortOptions = () => {
    const named = sourceEfforts();
    return EFFORT_LEVELS.filter((level) => named.includes(level));
  };
```

`state.catalogModel` 为真时 `sourceEfforts()` 本就返回目录档位，所以两支合一。说明文案第二条的「目录未命中时把『关闭』作为回退第一项」改为「目录未命中时『关闭』是可勾选的第一档，勾了才排在下拉第一项」。

### Step 3：原型稿验收脚本

`plans/440-prototype-model-catalog-echo.test.cjs`：

1. 用例 `V` 在「手输 `/my/own/path`」之前插入：清空输入框后按 `ArrowDown` 打开列表，断言列表四项、第四项名称「自定义协议」、说明「直接请求接口地址，不拼接路径」、其前有 `.protocol-divider`；连按三次 `ArrowDown` 后 `aria-activedescendant` 为 `protocol-option-3`，回车后输入框值为「自定义协议」、无 `mono` 类、列表关闭；点保存后 `protocol-error` 不出现（其他字段的错误可以有）；输入框 `focus` 后敲 `x`，值为 `x` 且保存提示「接口协议必须是以 / 开头的路径。」。
2. 新增用例 `W a catalog miss offers 关闭 in the dropdown only once it is ticked`：空白场景选自定义，模型名填 `prototype-manual-levels`，先勾 `high`、再勾 `low`（顺序有讲究：下拉第一次出现时默认落在当时唯一的档 `high`，之后勾别的档默认保持不变）：下拉选项 `['low','high']`、默认「高」；再勾 `none`：选项 `['none','low','high']`、默认仍「高」；把默认改成「关闭」后取消勾选 `none`：选项回到 `['low','high']`，默认变回「高」。用例 `V` 里「列表打开」一步的三个名称断言随之改成四项（第四项「自定义协议」）。

检查：`node --check plans/440-prototype-model-catalog-echo.test.cjs`；`! grep -nE '[[:blank:]]+$' plans/440-prototype-model-catalog-echo.test.cjs`。

### Step 4：目录图片字段、各处回显与网关校验

1. `pkg/llm/catalog.go`：
   - 常量区（`:1178-1183` 的 `mediaKindPDF` 旁）加 `mediaKindImage = "image"`。
   - `Hit` 与 `Model` 各加 `SupportsImage bool`，JSON 标签 `supports_image,omitempty`；`Hit` 上的注释写明：它是目录的 `modalities.input` 含 `image`，是表单回显与各处「支持图片」标记的答案；`SupportsAttachments` 仍是运行时发图闸门。
   - `buildCatalog`：`SupportsImage: inputModalities[mediaKindImage]`，紧跟 `SupportsAttachments` 之后；`hitFromModel` 加一行透传。`applyModelOverride` 不动（它服务的 `Lookup` 调用方只读 `SupportsAttachments`）。
2. `pkg/process/config_db.go` `installBuiltinModelTables`：`SupportsImage: m.Images`（内置表没有模态，注册表的 `Images` 是唯一来源，答案与今天一致）。
3. 回显与标记的来源逐处改成 `SupportsImage`，字段名都不改：
   - `pkg/gateway/models_api.go` `llmModelCatalogCaps`：`images, reasoning := hit.SupportsImage, hit.CanReason`；函数注释补一句图片来源。
   - `pkg/llm/modelinfo/modelinfo.go:323`：目录命中写 `info.Images` 的那一行读 `hit.SupportsImage`（模型行列表的 `catalog_caps` 与表单回显同一个答案）。
   - `pkg/turn/models.go:177`、`:706`、`:862`：目录命中的三处来源读 `SupportsImage`。`pkg/gateway/api_extra.go:1919` 的 `sessionModelSupportsImages` 经 `ModelRecord` 自然跟随，不改。`:177` 的记录还喂给订阅登录，登录时它的 `SupportsImages` 写成行的 `CapImages`，再经 `applyModelOverride` 进入运行时发图闸门；这是 owner 的选择（「订阅登录也改输入模态」）。今天 15 个「只有 attachment」的模型（google/mistral/openai/stepfun/xai/nvidia）没有一个由订阅提供，所以现在没有行为变化；将来出现时，这样的订阅模型登录后会被当作不支持图片。
4. 网关保存校验（`pkg/gateway/models_api.go:1197-1205`）：保留「自定义行没有协议 → 400」；删除 `custom && !verbatim && !isLLMProtocolPath(apiPath)` 这道拒绝，`isLLMProtocolPath` 若再无调用方就删掉；`:1184-1189` 的注释改为：自定义行写一个请求路径，三种协议之一，或它自己的路径，由 Chat Completions 客户端拼在接口地址后面。`NormalizeLLMModelIdentity` 已给缺斜杠的路径补 `/`，所以不需要再比较。
5. 测试（下面前两条是会被本计划改红的既有测试，按所述修好，不是 STOP）：
   - `pkg/gateway/models_api_test.go` `TestLLMModelsAPICatalogCaps`（`:435`）：既有子测的夹具是手工构造的 `llm.Model{SupportsAttachments: true}` 再 `SetBuiltinModels`（`:437-445`），不经安装器；给它加 `SupportsImage: true`，`:454` 的 `require.True(t, *body.Images)` 才成立。再加两条子测：同一夹具只带 `SupportsAttachments: true` 时 `body.Images` 为假；真实目录条目 `attachment:true` 且输入模态不含 `image` 时 `body.Images` 为假、`body.PDF` 按模态。
   - `pkg/llm/modelinfo/modelinfo_test.go`：夹具 `opencode-go/step-5-preview` 与 `openai/gpt-4o`（`:21-29`）只有 `attachment:true`、没有 `modalities`；给两条夹具补 `modalities.input:["text","image"]`，`:179` 与 `:249` 关于 `info.Images` 的断言保持不变。
   - `pkg/process/config_db_test.go`：加一条钉住安装器的用例，调用 `installBuiltinModelTables()` 后用 `llm.LookupCatalog` 查注册表里一个 `Images` 为真的内置模型（volcengine 的任一模型），断言 `hit.SupportsImage` 与 `hit.SupportsAttachments` 同为真。
   - `pkg/llm/catalog_test.go` 新增 `TestCatalogImageModalityIsItsOwnField`：两条原始条目，一条 `attachment:true`、`modalities.input:["text","pdf"]`（`SupportsAttachments` 真、`SupportsImage` 假、`SupportsPDF` 真），一条 `attachment:true`、`modalities.input:["text","image"]`（两者都真）。
   - `pkg/gateway/models_api_test.go` 新增 `TestLLMModelsAPICustomTypedPathIsStored`：`provider:"custom"`、`api_path:"/v1/run"` → 201，行里 `api_path` 为 `/v1/run`、`url_verbatim` 为假；`api_path:"v1/run"` 归一成 `/v1/run`。`TestLLMModelsAPICustomNeedsAProtocol`（`:170-178`）不动。
   - `pkg/turn/models_test.go`：找到钉 `SupportsImages`/`SupportsAttachments` 来自目录命中 `attachment` 的用例，夹具改成带输入模态的条目并改期望；没有可区分的夹具就加一条（`attachment:true`、输入模态不含 `image` → `ModelChoice.SupportsImages` 为假）。

### Step 5：全局「关闭」文案

1. `frontend/src/locales/index.ts:2200` 改为 `'chat.effortNone': '关闭'`。英文不动。
2. `frontend/src/lib/effortLabel.ts:7` 注释里的「关闭思考」改「关闭」。
3. 既有测试只改期望值与用例名里的字面量：`effortLabel.test.ts:36`、`ComposerBar.test.ts:164-171`、`PlanApprovalDock.test.ts:387`、`ModelFormDrawer.test.ts` 的 `OFF_LABEL`（`:359`）及引用它的断言。不新增用例（owner：文案类修改不写单元测试）。
4. 复核命令（必须无输出）：`rg -n '关闭思考' frontend/src editors/vscode/webview/src docs | rg -v 'ModelFormDrawer.test.ts:389'`。`ModelFormDrawer.test.ts:389` 是用例名里的「允许关闭思考」，留给 444 改语义时一并处理。

### Step 6：验证

```bash
export FOREBRAIN_HOME="$(mktemp -d)"
gofmt -l pkg/llm pkg/gateway pkg/process pkg/turn                  # 必须为空
CGO_ENABLED=1 go vet -tags fts5 ./pkg/llm ./pkg/llm/modelinfo ./pkg/gateway ./pkg/process ./pkg/turn
CGO_ENABLED=1 go test -tags fts5 ./pkg/llm ./pkg/llm/modelinfo ./pkg/gateway ./pkg/process ./pkg/turn -count=1
cd frontend && pnpm typecheck && pnpm test && cd ..
node plans/440-model-catalog-snapshot.cjs --check             # 889 models
sed -n '/^<script>$/,/^<\/script>$/p' plans/434-vscode-add-model-redesign-prototype.html | sed '1d;$d' | node --check
node plans/440-prototype-model-catalog-echo.test.cjs           # PASS: 27 checks + 1 load smoke
```

`pkg/architecture` 相对基线无新增失败（基线失败数以开工时实跑为准）。本机 Chrome 打开原型稿，截「自定义协议」列表展开态与选中后的输入框各一张，放会话 state 目录。

### Step 7：收尾

- 在本计划末尾追加 `## Implementation Status`；`plans/README.md` 本计划行改为 DONE。
- 提交、合并按派发时的约定；不要 push。

## Verification

- Go：五个包 `gofmt`、`vet`、`test` 全过，新增的图片模态测试与自定义路径保存测试先红后绿。
- 前端：`pnpm typecheck` 与 `pnpm test` 全绿，改的只是既有断言的字面量。
- 原型稿：验收 27 项加加载冒烟，目检两张截图。

## Done criteria

- [ ] 原型稿自定义协议列表四项，第四项「自定义协议」选中后直接请求接口地址，手输即回到「接口地址 + 路径」。
- [ ] 原型稿目录未命中时下拉只提供勾过的档，「关闭」勾了才排第一。
- [ ] `Hit`/`Model` 新增 `SupportsImage`；表单回显、模型行列表的 `catalog_caps`、模型选择器与会话模型选项的「支持图片」标记都读它；运行时发图闸门与 `SupportsAttachments` 不动；内置表答案不变。
- [ ] 自定义行以 `/` 开头的请求路径能经网关保存，归一化补斜杠照旧；没有协议仍被拒。
- [ ] 中文界面里该档位显示「关闭」，英文不变。
- [ ] 验收脚本 `PASS: 27 checks + 1 load smoke`，Go 与前端门禁全过。
- [ ] 只改 Files to change 列出的文件。

## STOP conditions

- Drift check 不符，或工作树里出现别人的未提交改动落在 in-scope 路径上。
- 需要改运行时发图闸门、`applyModelOverride`、英文文案或生产表单组件才能完成。
- 发现 `Hit` 的 JSON 被某个接口原样下发并有 golden 钉死 `supports_attachments` 的形状（停下报告是哪个接口）。
- `isLLMProtocolPath` 在网关以外还有调用方，或删除它会让某个非自定义路径的校验失效（停下报告调用方）。
- 五个 Go 包出现与本计划无关的既有红灯：记录基线失败清单后继续，但新增失败即 STOP。`models_api_test.go:435` 的内置表子测与 `modelinfo_test.go:179,249` 变红与本计划有关，按 Step 4.5 修好，不算 STOP。

## Maintenance notes

- 原型稿是合同：改生产表单前先改它。444 与 445 以本计划落地后的原型稿为准。
- 网关把目录的 0 当作无数据（`hit.ContextWindow > 0` 才下发），原型稿对 16 条显式 0 的非对话模型按 `0K` 回显；这是已知差异，不改网关。
- 「支持图片」现在有两个来源：界面与写入行的默认值（表单回显、模型行列表、选择器、会话模型选项、终端的输入页默认值、订阅登录的 `CapImages`）读输入模态；运行时发图闸门对没有覆盖值的行仍读 `attachment`。`models.json` 里 `attachment:true` 但输入模态无 `image` 的 15 个模型：界面显示不支持图片；经终端或订阅登录配置后行里存「不支持图片」，运行时随之拒收；只靠目录的行运行时仍放行。owner 已知并选择如此。
- 自定义行的请求路径由 Chat Completions 客户端拼接发送（`rewriteOpenAIChatPathRoundTripper`）；Anthropic 与 Responses 两种协议仍由路径常量识别。

## Implementation Status

**Verdict**: APPROVE（执行评审，0 轮修订；2026-12-06）
**Executor**: `zhipuai/glm-5.3-flash`（model id `llm-legacy-2b142de00d7808ed`，reasoning max），独立执行子代理
**Worktree**: `.worktrees/443-model-form-contract-and-catalog`，分支 `443-model-form-contract-and-catalog`，基点 `584a910d`（dev 上的本计划集基线提交）。2026-12-06 经 owner 授权在主树 ff-only 落 dev `b74534e2`，未 push；2026-12-06 按 owner 指令删除 worktree 与同名分支（提交都在 dev 上）。
**Commits**: `b74534e2` feat(models): image modality, custom paths, 关闭 label（18 文件 +305/−69）

### 任务完成情况

| Step | 状态 | 结果 |
|---|---|---|
| Drift check | 完成 | 基点 `584a910d` 是 `60d0445a` 的后代，九个 in-scope 路径无未提交改动，三处承重摘录对上 |
| 1 原型稿补「自定义协议」第四项 | 完成 | `PROTOCOL_VERBATIM`/`PROTOCOL_CHOICES`、`state.protocolVerbatim`、`chooseProtocol(index)`、分隔线、`focus` 全选与 `input` 回路径、`pageProblems` 两条件、`chooseProvider` 清理、说明文案；用例 `V` 覆盖键盘三次 `ArrowDown` 到第四项、回车、保存无协议错误、敲 `x` 得路径提示 |
| 2 目录未命中「勾了才进下拉」 | 完成 | `effortOptions()` 两支合一；说明文案第二条改写；用例 `W` 覆盖 `['high']`→`['low','high']`→`['none','low','high']`→取消勾选回 `['low','high']`，默认保持「高」 |
| 3 验收脚本 | 完成 | 用例 `V` 扩四项断言与分隔线位置，新增用例 `W`；`node --check` 通过、行尾空白 0 |
| 4 目录图片字段、回显与网关校验 | 完成 | `Hit`/`Model` 加 `SupportsImage`、`mediaKindImage`、`buildCatalog`/`hitFromModel` 透传；安装器 `SupportsImage: m.Images`；`llmModelCatalogCaps`、`modelinfo.go:323`、`turn/models.go` 三处改读 `SupportsImage`；网关删三常量拒绝与 `isLLMProtocolPath`（全仓无其他调用方），保留「没有协议 → 400」；五处测试按 Step 4.5 落地 |
| 5 全局「关闭」文案 | 完成 | `chat.effortNone` 改「关闭」，`effortLabel.ts` 注释；四个钉字面量测试只改期望值与用例名，未新增用例 |
| 6 验证 | 完成 | 见下「评审方亲自复跑的结果」 |
| 7 收尾 | 评审方完成 | 本节与 README 行由评审方更新 |

### 评审方亲自复跑的结果（2026-12-06，全部在 worktree 内）

- 范围：`git diff --stat 584a910d..HEAD` 恰 18 文件，逐一对照 Files to change 第 1–9 条，无一遗漏、无一多余；`git status --porcelain` 为空；执行者从主树拷入的 `third_party/libtokenizers/` 在 `.gitignore` 内，未进提交。
- Go：`gofmt -l` 空；`go vet -tags fts5` 五包通过；`go test -tags fts5 ./pkg/llm ./pkg/llm/modelinfo ./pkg/gateway ./pkg/process ./pkg/turn -count=1` 五包 `ok`。`pkg/architecture` 失败集与主树基线逐条对照：相同的 4 个既有 FAIL，worktree 多出的 `TestWebBuildLoadsNoExternalAsset` 是新 worktree 没有 `pkg/gateway/dist` 构建产物（报「no documents were read… the guard would pass on anything」），与本计划改动无关，失败明细里没有任何 in-scope 文件。
- 先红后绿（评审方复现）：把 `pkg/gateway/models_api.go` 临时换回基点版本，`TestLLMModelsAPICustomTypedPathIsStored`（`createModel` 得 400）与 `TestLLMModelsAPICatalogCaps` 两条新子测变红；换回后恢复，`models_api.go` 与 HEAD 字节一致。
- 前端：`pnpm typecheck` 通过；`pnpm test` 204 文件 / 1737 测试全绿。
- 原型稿：`node plans/440-model-catalog-snapshot.cjs --check` 输出 `889 models`；主脚本与验收脚本 `node --check` 通过；本机 headed Chrome `node plans/440-prototype-model-catalog-echo.test.cjs` 输出 `PASS: 27 checks + 1 load smoke`。目检 `443-protocol-list-open.png`（列表四项，分隔线后「自定义协议 / 直接请求接口地址，不拼接路径」）与 `443-verbatim-selected.png`（输入框显示「自定义协议」、界面字体），两张在会话 state 目录 `capture/`。
- 运行时闸门与覆盖：`pkg/run/image_input.go:247` 仍读 `hit.SupportsAttachments`；`applyModelOverride`（`catalog.go:896`）未动；`pkg/tui/setup.go:2851` 仍读 `SupportsAttachments`（445 范围）；`isLLMProtocolPath` 全仓 0 命中。

### 偏差与判断

1. Step 5.4 复核命令不为空，剩 3 处「关闭思考」：`locales/index.ts:2546`（`models.capsReasoningOff`「允许关闭思考」能力项文案，444 删除该控件时一并处理）、`effortLabel.ts:35`（描述该能力项的注释）、`frontend/src/lib/testdata/config-db-settings-preview.html:659`（测试夹具，不在 Files to change）。三处都不是档位标签，档位标签本身已全仓清零。接受。
2. 计划的「`body.PDF` 按模态」子测无法落地：`llmModelCatalogCaps` 从不下发 `PDF`。改为断言 `Images:false` 与 `CatalogID` 命中，模态本身由 `pkg/llm` 的 `TestCatalogImageModalityIsItsOwnField` 钉住。接受。
3. 用例 `V`「列表打开」一步的 `marked` 数组随第四项扩成 4 个。接受。
4. `resetForm` 在 `modelForm.reset()` 后补一行把输入框的 `mono` 类加回（`protocolVerbatim` 选中后重置表单，否则字体不还原）。计划外一行，服务于 Step 1.8 的意图。接受。
5. `Model.SupportsImage` 的 JSON 标签是 `supports_image`（无 `omitempty`），与同结构体的 `supports_attachments`/`supports_pdf` 一致；计划原文写的是 `supports_image,omitempty`。按结构体既有惯例，接受。
6. 新 worktree 的 libtokenizers 下载停滞，执行者从主树只读拷贝 `third_party/`（gitignored），随后跑取数脚本确认钉住的版本一致。接受。

### 未做与遗留

- 「允许关闭思考」控件与 `models.capsReasoningOff` 文案留给 444；终端 `/connect` 的输入页默认值与档位页留给 445。
- `frontend/src/lib/testdata/config-db-settings-preview.html:659` 夹具里的 `关闭思考 none` 标签未改（不在任何计划的 Files to change）。
