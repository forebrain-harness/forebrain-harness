# Plan 497: Let the agent read and change Forebrain Harness's own settings — the settings core moves to the engine, behind two tools

- **Generated and delivered by**: qoqo/Qwen4-Max@xhigh
- **Review rounds**: 0
- **Last review conclusion**: none

> **REJECTED（2026-12-27，owner 硬性要求评审）**：本计划新增 `forebrain_settings` / `forebrain_settings_write` 两个内置工具并把设置核心下沉引擎，违反 owner 本轮硬性要求「必须完全基于 forebrain-guide 技能实现，禁止额外新增任何内置工具」。其用户能力（读/改设置页那 59 个设置项）由重写后的 [495](495-forebrain-guide-skill.md) 承接：网关在线走现有 `GET/PATCH /api/settings`，离线走 `scripts/fbconfig.py` 直接读改写 `fb_config` section（备份＋恢复）。本计划核实的存储事实（配置在 `fb_config`、唯一写入口 `PATCH /api/settings`、`UpdateRootSection` 事务）仍然成立并被 495 复用。不实施。

> **Executor instructions**: Follow this plan step by step. The complete final text
> of every file you create is inlined below — install it **exactly as written**.
> Every edit to an existing file is given as one **Find** block (text that occurs
> exactly once) and one **Replace with** block. Run every verification command and
> confirm the expected result before moving to the next step. If anything in the
> "STOP conditions" section occurs, stop and report — do not improvise. When done,
> update the status row for this plan in `plans/README.md` — unless a reviewer
> dispatched you and told you they maintain the index.
>
> **Drift check (run first)**:
> `git diff --stat 4f3cee6c..HEAD -- pkg/gateway/api_extra.go pkg/gateway/api_extra_test.go pkg/gateway/models_api.go pkg/gateway/variables_api.go pkg/gateway/mcp_write_api.go pkg/process/open.go pkg/process/runner_pool.go pkg/process/config_db.go pkg/run/runner.go pkg/run/permissions.go pkg/run/skills.go pkg/run/skills_test.go pkg/tool/artifacts.go pkg/safety/engine.go pkg/tui/overlays.go pkg/tui/channels.go pkg/tui/overlays_test.go pkg/llm/tool.go pkg/llm/schema.go frontend/src/lib/approvalGates.ts frontend/src/lib/approvalGates.test.ts frontend/src/locales/index.ts editors/vscode/src/approvalText.ts editors/vscode/src/approvalText.test.ts editors/vscode/l10n/bundle.l10n.zh-cn.json`
> If any in-scope file changed since this plan was written, compare the "Current state" excerpts against the live code before proceeding; on a mismatch, treat it as a STOP condition. An edit whose **Find** block does not occur exactly once is the same signal.
>
> **Do not widen this plan**: no new slash command, no change to the wording of an existing approval card, no new surface, no change to what the settings page sends or receives. The gateway's existing `TestSettings*` tests must pass **unedited** (two of them read registry internals and are adapted in Step 4; none of their assertions changes).

## Status

- **Priority**: P1 — 用户两次把需求改成“既咨询也代操作”，这是“代操作”的一半；实体管理那份计划（暂编 499，尚未写就）和 [495](495-forebrain-guide-skill.md) 的修订都压在它上面
- **Effort**: L
- **Risk**: MEDIUM — 搬的是设置页正在跑的那段代码。行为靠网关现有的 `TestSettings*` 测试原样钉住；新增的只有一道确认关卡和三个界面上的措辞
- **Depends on**: none
- **Blocks**: 实体管理工具那份计划（暂编 499，尚未写就；它复用本计划的端口模式和确认模板）、[495](495-forebrain-guide-skill.md) 的修订（技能的“代操作”流程要调用这两个工具）
- **Category**: feature (agent capability) / architecture
- **Planned at**: commit `4f3cee6c`, 2026-12-12
- **Advisor dry run 2026-12-12**（全部在仓库之外：改动的副本用 `go test -overlay` 叠加到 `4f3cee6c` 的构建上，web 和 VS Code 在 `/tmp` 下的副本里跑；主检出零写入）：按本文件逐步回放过一遍。Step 1、2、6、8 的四个文件和 Step 3 的脚本是从**组装后的这份文档**里原样抽出来的，Step 3 的脚本在临时目录里真跑（输出 `moved 569 lines into pkg/process/settings_registry.go`），其后 38 处 Find / Replace 按文档顺序施加，每一处都恰好命中一次；得到的 23 个文件与干跑测试所用的副本逐字节相同。再用 `go test -overlay` 把其中的 17 个 Go 文件叠加到 `4f3cee6c` 的构建上：`./pkg/process`、`./pkg/run`、`./pkg/gateway`、`./pkg/tool`、`./pkg/safety` 五个包**全量**通过；`./pkg/tui` 全量只挂 `TestEveryBuiltInToolHasAnApprovalTitle` 一条——它在运行时读真实的 `approvalGates.ts` 和 `approvalText.ts`，overlay 覆盖不到，报的正是 Step 10、Step 11 要补的那 4 行表项，终端一侧的标题已被它检查通过；`go vet` 对六个包无输出；20 条新测试（引擎侧 7 条、工具侧 13 条）逐条 PASS；网关原有的 `TestSettings*` 在断言一行未改的前提下 PASS。反证成立：把 `settingsWrite` 里的 `if !change.Unchanged {` 改成 `if true {`，`TestSettingsWriteAsksNothingWhenNothingWouldChange` 报 `a change that changes nothing: requires action: …`，改回去后 PASS。web 在 `/tmp` 下的前端副本里跑 `approvalGates.test.ts`，21 条通过（改动前 20 条）；VS Code 扩展在同类副本里 `node --test`，172 条通过、1 条跳过、1 条失败——失败的那一条读的是副本里没有的 `npm/bin/forebrain.js`，与本计划无关。干跑先后抓到并已修掉计划自身的六处缺陷，照原样落地都会出问题：`PlanSettingsPatch` 在写入补丁**之前**就把候选配置拷进了返回值（设置页会“保存成功”却什么都没存）；入参字段的 schema 描述标签用了等号（编译和测试都不报，`go vet` 报）；另外三个网关文件还在用 `settingsSecretValue` 和 `secretLast4`（搬走后编译失败）；网关残留一个没人用的 `reflect` import；终端辅助函数多引了一个 `strconv`；两条测试的预期写错（存储里的组合配置已经带着默认值；完全访问下钩子返回的是“没有待办”）。**没有跑的**：`./...` 全量；`pkg/architecture`——它的守卫在运行时读真实目录，overlay 覆盖不到，由执行者在 Step 7 跑；完整的 `vue-tsc` 类型检查——副本里缺 `ai-elements-vue` 和若干 testdata，125 条报错全落在副本缺失的路径上，本计划改的三个文件零报错；以及 Test plan 一节需要真人的七条

## Why this matters

今天模型对 forebrain 自身的配置只能“说”，不能“做”。配置只存在状态库的 `fb_config` 表里（`pkg/process/config_db.go:41-53`），没有任何命令行入口可以改它；唯一的写入口是网关的 `PATCH /api/settings`。所以用户在会话里说“把自动压缩阈值调到 70%”，模型只能回答“请去设置页自己改”。

本计划给模型两个工具，把这件事收进对话：

- `forebrain_settings`（读）：列出每个设置项的路径、类型、默认值、可填范围，或读出当前值。凭据只报“已设置 / 未设置”，连末四位都不给。
- `forebrain_settings_write`（写）：一次改一组设置。它先把变更算出来（哪一项、从什么值、到什么值），交一张确认卡片，用户当场答“是”才写；拒绝或无人可问就什么都不写。新值下一轮生效。

这两个工具覆盖的是设置页那张登记表里的 59 个设置项（审批预设、沙箱、自动压缩、记忆、子代理默认值、联网搜索与抓取、功能开关、语言服务器、定时任务保留天数等）。模型服务与 API Key、MCP 服务器、钩子、主代理、定时任务、技能这些“实体”不在那张表里，由后续的实体管理计划接（暂编 499，尚未写就）。

## 设计裁定（执行时不要重开）

| 裁定 | 理由 |
| --- | --- |
| 设置页的核心（路径登记表、校验、候选配置的生成）从网关下沉到 `pkg/process`，网关和工具共用同一份 | 两个调用方必须过同一套检查，否则“代理改的”和“页面上改的”会慢慢分叉。落在组合根是因为它只依赖 `config`、`assembly`、`state` 三个包，而 `pkg/process` 本来就引用它们 |
| 工具代码放在 `pkg/run`，通过端口 `Deps.Settings` 拿到读写能力，由 `pkg/process` 注入 | `pkg/run` 不能引用 `pkg/process`（会成环）。`pkg/run` 的扇出预算已经到顶（14，目标 12，不许再涨），所以新文件一行新 import 都不能加——它用到的包 `pkg/run` 全都已经在引用。端口模式照 `Deps.Peers` 的先例 |
| 读工具不问，写工具必问 | 读只回答产品自己的配置（凭据脱敏），和 `list_usable_models` 同类；写改的是用户自己的安装，必须由用户点头。模板是 `skill_publish`（owner 2026-11-30 批准过） |
| 确认卡片上显示的是**引擎算出来的**变更（路径、原值、新值），不是模型的描述 | 模型说“我要把阈值调到 70”不算数；卡片上必须是引擎从库里读出来的前后对比。载荷由工具构造，模型碰不到 |
| 凭据的值永远不进确认载荷；卡片和工具结果里只有“已设置 / 未设置” | 确认载荷会随待办动作入库，还会画在三个界面上。值只在工具自己的参数里走一趟，回到存储 |
| 写工具的入参用“每种类型一个字段”的闭合结构 | 探针实测（见“现状”）：工具 schema 生成器对自由的键值对会给出错误的 schema，对 `any` 和 `json.RawMessage` 直接注册失败 |
| 读工具不返回凭据的末四位 | 末四位是设置页给“刚输入过这个值的人”的提示；对模型没有用，没有理由进入上下文 |
| 写工具只有主代理能用，批量会话两个工具都不注册 | 子代理的审批对象是它的父代理，而父代理给不了用户的批准（`PrimaryOnlyToolName` 的既有规则）。批量会话无人值守，连问都不能问 |
| 完全访问下不问，直接写 | 这是 `skill_publish` 已经适用的规则（owner 2026-11-30）：完全访问这个姿态本身就是答案。操作者写的拒绝规则照旧生效 |
| 值没有变化的变更不提问、不写入 | 不能让用户为“把已经是 70 的阈值改成 70”点一次确认 |
| 网关的行为逐条保持：同样的校验顺序、同样的状态码和中文文案 | 设置页已经上线（plan 191），这次是搬家不是改版。网关现有测试一行断言都不改 |
| 卡片上显示英文路径，不显示中文名（v1） | 中文名在各界面各自维护（web 在 `locales/index.ts` 的 `settings.field.*`，终端的面板本身就是英文界面）。把 59 个中文名再抄进引擎会立刻多一份会漂移的副本。见 Maintenance notes 的后续项 |
| `tokenizers` 这一类的设置项（全表只有 1 个）v1 不通过工具改 | 它的值是一个结构体列表，闭合入参表达不了。登记表自己的校验会拒绝并点名这条路径；指引去设置页 |

## Current state

### 设置页的核心现在在哪

全在 `pkg/gateway/api_extra.go` 一个文件里，三段：

| 行 | 内容 |
| --- | --- |
| `:9421-9861` | 路径登记表本体：`settingsKind` 与五个常量、`settingsField`、`settingsFieldList`（59 项，其中 5 个凭据、1 个 `tokenizers`）、`settingsByPath` / `settingsOrder` 与 `init()`、`resolveSettingsPath`、`checkSettingsKind`、`settingsFieldValue`、`settingsSecretValue`、`secretLast4`、`settingsEffectiveValue`、`zeroSettingsValue`、`settingsFieldTarget`、`settingsAssign`、`settingsPatchError` / `settingsPatchRefusal` / `settingsRefused` / `settingsRangeRefused`、`settingsItem` / `settingsItemLoads` |
| `:9863-10057` | 两个 HTTP 处理函数：`getSettings`（`:9876-9916`）、`patchSettings`（`:9918-10057`） |
| `:10059-10211` | 两个模型路径的规范化（`normalizeMemoryModelPath`、`normalizeSystemModelPath`）及其常量、`settingsCandidateLoads`、`cloneSettingsRoot`、`settingsSectionsOf`、`settingsFirstPathIn`、`mustSettingsJSON` |

`writeSettingsJSON`（`:10214`）是 HTTP 辅助函数，留在网关。

`patchSettings` 现在的顺序，本计划必须原样保住：

1. 解析请求体；失败答 400 `{"message":"请求格式不正确"}`。
2. `values` 和 `secrets` 都为空：直接答 200 `{"saved":true,"applies":"next_turn"}`，**不读配置**。
3. 先查 `values` 里的每个路径：不是登记项答“没有这个配置项”，是凭据答“凭据请通过 secrets 字段提交”；再查 `secrets`：不是登记项答“没有这个配置项”，不是凭据答“这个配置项不是凭据”。**此时还没读配置。**
4. 读已持久化的配置（`s.persistedConfig`），JSON 往返克隆一份候选，把模型表（`LLMModels`，运行时字段）放回去。
5. 按 `settingsOrder` 的顺序逐项写进候选：`secrets` 里空白字符串表示“不改”；`settingsAssign` 用 `DisallowUnknownFields` 解码，失败答“取值格式不正确”；随后跑两个模型路径规范化。
6. 一项都没有：答 200，不写。
7. `settingsCandidateLoads` 跑加载器自己的检查；失败时用 `settingsItemLoads` 逐项定位是哪一项，答“取值不在允许范围内”。
8. `s.Env.WriteRootSections(ctx, sections, candidate)` 一次事务写入；`*configSectionError`、`*state.InvalidSectionError` 各有自己的 400 映射。

### 登记表之外，还有谁在用两个辅助函数

全仓 grep 过（`api_extra.go` 之外）：

- `settingsSecretValue`：`pkg/gateway/mcp_write_api.go:235,239-241`（`mcpSecretFacts`，MCP 条目里凭据的脱敏形状）。
- `secretLast4`：`pkg/gateway/models_api.go:531`、`pkg/gateway/variables_api.go:52`。

所以这两个函数不能随登记表一起消失。本计划把 `secretLast4` 以导出名 `SecretLast4` 搬进引擎（一条脱敏规则只留一处），网关保留 `settingsSecretValue`，改成调用它；两个调用点改成 `process.SecretLast4`。`variables_api.go` 因此多一个 import。

### 钉着这块代码的网关测试

`pkg/gateway/api_extra_test.go`：

- `TestSettingsPathsCoverConfiguration`（`:10452-10490`）直接读 `settingsOrder`、`settingsByPath`、`resolveSettingsPath`、`checkSettingsKind`——**随登记表一起搬进 `pkg/process`**（Step 6 的新文件里有它，只把 `process.RootConfigSections()` 改成同包的 `RootConfigSections()`），并从网关测试文件里删掉（Step 4）。
- `TestSettingsGetMasksCredentials`（`:10338`）的辅助函数 `assemblyDefaultPromptForTest`（`:10366-10369`）读 `settingsByPath["compact.prompt"].def`，改成 `process.SettingsDefault("compact.prompt")`。
- `TestSettingsPatchRefusesOutOfRangeWithPath`（`:10426`）在 `:10432` 把响应体解码进 `settingsPatchError`，改成 `process.SettingsRefusal`（JSON 形状相同）。
- 其余 `TestSettings*` 测试只走 HTTP，不需要动。

### 审批边界与范本

- `toolOwnsApprovalProtocol`（`pkg/run/permissions.go:434-453`）：名字在这个 switch 里的工具自己负责提问，权限中间件不再在它前面多拦一道。现有 `write_file`、`edit_file`、`user_interaction`、`enter_plan_mode`、`exit_plan_mode`、`skill_publish`。
- `skill_publish` 的处理函数（`pkg/run/skills.go:244-388`）是同意模板：先校验再问；问在写之前；没人可问就失败关闭；完全访问下照常进行；批准后的重放带着 `ApprovedActionID`，不再问第二遍。
- `Runner.actionHook`（`pkg/run/runner.go:498`）在完全访问下返回“没有待办动作”（`:593-598`），所以工具侧只要钩子说“没有待办”且不是完全访问，就必须当作“没人批准”。
- `PrimaryOnlyToolName`（`pkg/tool/artifacts.go:483-490`）：在这个 switch 里的工具，子代理既看不到（`dropSubagentManagementTools`，`pkg/run/subagent.go:631-643`）也会在调用时被拒（`GuardTool`，`pkg/tool/permissions.go:830-872`）。
- `approvalFreeTools`（`pkg/safety/engine.go:472-486`）：任何审批预设都不为它提问，操作者的 deny / ask 规则仍然优先匹配。
- 计划模式：`GuardTool` 末尾按 `ToolMeta.ReadOnly` 拦截，写工具的元数据不是只读，所以计划模式下自然被挡住，不需要再加表。

### 工具 schema 的硬限制（2026-12-12 探针实测，`go test -overlay` 加在 `pkg/llm` 上）

`llm.NewTool`（`pkg/llm/tool.go:222-279`）用 `invopop/jsonschema` 生成 schema，再交给 `ensureToolJSONSchema`；后者对任何 `"additionalProperties": true` 的对象直接报错（`pkg/llm/schema.go:141-149`）。

| 入参字段的 Go 类型 | 生成的 schema | 结论 |
| --- | --- | --- |
| `map[string]any` | `{"additionalProperties":false,"type":"object"}` | schema 对模型说“一个键都不许有”，运行时却收得到值。自相矛盾，不能用 |
| `map[string]string` | `{"additionalProperties":{"type":"string"},"type":"object"}` | 可用，但值只能是字符串 |
| 嵌套结构里的 `json.RawMessage` | 注册失败：`expected true to be a map[string]any` | 不能用 |
| 嵌套结构里的 `any` | 注册失败，同上 | 不能用 |
| `*bool`、`*int`、`*string`、`[]string` | 闭合 schema | **采用** |

所以写工具的入参是 `sets: [{path, bool?, number?, text?, strings?}]`，每项恰好填一个值字段。

### 架构守卫（执行后会跑，这里说明为什么不会红）

`pkg/architecture/cache_test.go`：

- `TestFanOutOnlyShrinks`：`run` 现在 14（目标 12，只许降）、`process` 21（无目标，只许不涨）。本计划不给任何包增加新的被引用包：`pkg/run/settings_tools.go` 只用 `event`、`llm`、`tool`；`pkg/process/settings_registry.go` 只用 `assembly`、`config`、`run`；网关反而少了一个标准库 import。
- `TestRunnerOnlyShrinks`：`Runner` 结构体不加字段、不加导出方法；端口字段加在 `Deps` 上。
- `TestTestFilesCorrespondToProductionFiles`：两个新测试文件各对应一个同名的生产文件。
- `TestFileNamesHaveAtMostTwoUnderscores`：`settings_registry.go`、`settings_tools.go`。
- `pkg/process` 没有生产文件数量上限（只有最少两个），现在 37 个。

### 三端的措辞表（新关卡必须逐个登记）

`TestEveryBuiltInToolHasAnApprovalTitle`（`pkg/tui/overlays_test.go:6196-6265`）对每个内建工具名要求三件事：终端有标题（`pkg/tui/overlays.go:2065-2097` 的 `builtinApprovalTitles`，兜底是 `Allow this call?`）；`frontend/src/lib/approvalGates.ts` 里有一行以这个名字开头的表键；`editors/vscode/src/approvalText.ts` 里同样有一行。名单是手维护的 `runRegisteredTools`（`:6179-6189`）。

终端画卡片的四个位置和频道回执各有一个 `skill_publish` 分支，本计划逐个加并列分支：标题 `:560`、面板正文 `:711`、全屏正文 `:963`、省略 Sandbox 行 `:995`；`pkg/tui/channels.go:383`。

web 的 `builtinQuestions`（`approvalGates.ts:308-353`）给每种内建工具一句问法；`familyFacts` 的 `builtin_tool` 分支（`:646-647`）默认只取标量参数，所以要从载荷的 `changes` 另外生成事实行。中英文案在 `frontend/src/locales/index.ts`，`en` 的类型是 `Record<keyof typeof zh, string>`（`:2723`），所以两边必须同时加。

VS Code 扩展的提问在 `editors/vscode/src/approvalText.ts:139` 一带，中文在 `editors/vscode/l10n/bundle.l10n.zh-cn.json`（按键的字母序排列）。

### 可以照抄的测试范本

- `pkg/run/skills_test.go:1280-1317` `TestSkillPublishAsksThenPublishesOnApproval`——断言 `*tool.RequiresActionError`、钩子收到的载荷、批准重放后落盘。Step 8 的测试照这个写。
- `:1398-1420` `TestSkillPublishProceedsUnderFullAccess`——完全访问下钩子返回 `("", false, nil)`。
- `:1504-1535`、`:1537-1556`——批量会话不注册、子代理看不到也调不了。
- 辅助函数直接复用：`toolCollector`（`:343`）、`approvalRaisingHook`（`:1234-1252`）、`modelRowsForTest`、`stringFromTestAny`、`toolNamesForPublishTest`。
- `pkg/gateway/api_extra_test.go:10060-10076` `settingsServer`——用临时 home、临时状态库和 `InstallConfigSectionValidator` 搭一个能读写配置的环境。Step 6 的 `settingsAdminForTest` 照它写。

## Commands you will need

全部在隔离 worktree 里跑，测试一律用一次性 home（`FOREBRAIN.md` 的 House rule）。新 worktree 没有 gitignore 掉的原生依赖和前端依赖，先从主检出复制 `third_party/`，前端与 VS Code 扩展各装一次依赖。

| 用途 | 命令 | 成功时 |
| --- | --- | --- |
| 原生依赖在位 | `ls third_party/libtokenizers third_party/pdfium third_party/silk` | 三个目录都存在 |
| 引擎侧新测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run -count=1 -run 'TestSettingsPathsCoverConfiguration|TestSettingsCatalog|TestReadSettings|TestPlanSettings|TestSettingsAdmin|TestSettingsTool|TestSettingsWrite' -v` | 20 条，全部 `--- PASS` |
| 网关行为保持 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 -run 'Settings' -v` | 全部 PASS |
| 标题关卡 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -run 'TestEveryBuiltInToolHasAnApprovalTitle|TestSettingsChangeApproval' -v` | 2 条 PASS |
| 六个包全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/tool ./pkg/safety -count=1` | 全部 `ok` |
| 架构守卫 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | `ok` |
| 格式 | `gofmt -l pkg/process pkg/run pkg/gateway pkg/tui pkg/tool pkg/safety` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui` | exit 0 |
| web 单测 | `cd frontend && npm run test -- approvalGates` | 全部通过 |
| web 类型检查 | `cd frontend && npm run typecheck` | exit 0 |
| VS Code 扩展 | `cd editors/vscode && npm test && npm run typecheck` | exit 0 |
| 全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1` | 全部 `ok` |
| 范围 | `git status --porcelain` | 只列 Scope 里的路径 |

## Scope

**In scope**（只允许改这些）：

- `pkg/process/settings_registry.go`（新建：本计划内联的头部 + 脚本搬过去的登记表）
- `pkg/process/settings_registry_test.go`（新建）
- `pkg/run/settings_tools.go`（新建）
- `pkg/run/settings_tools_test.go`（新建）
- `pkg/gateway/api_extra.go`（删两段、改两个处理函数、留一个辅助函数、删一个 import）
- `pkg/gateway/api_extra_test.go`（两处小改、删一个随登记表搬走的测试）
- `pkg/gateway/models_api.go`、`pkg/gateway/variables_api.go`（调用点改名，后者加一个 import）
- `pkg/process/open.go`、`pkg/process/runner_pool.go`（各加一行注入）
- `pkg/run/runner.go`、`pkg/run/permissions.go`
- `pkg/tool/artifacts.go`、`pkg/safety/engine.go`
- `pkg/tui/overlays.go`、`pkg/tui/channels.go`、`pkg/tui/overlays_test.go`
- `frontend/src/lib/approvalGates.ts`、`frontend/src/lib/approvalGates.test.ts`、`frontend/src/locales/index.ts`
- `editors/vscode/src/approvalText.ts`、`editors/vscode/src/approvalText.test.ts`、`editors/vscode/l10n/bundle.l10n.zh-cn.json`
- `move_settings_registry.py`（仓库根目录下的临时脚本，Step 2 用完即删）
- `plans/README.md`（状态行）

**Out of scope**（看着相关也不要动）：

- 登记表的内容：不增删设置项，不改任何一项的默认值或 `rule` 文案。要加设置项是另一份计划。
- 模型服务与 API Key、MCP 服务器、钩子、主代理、定时任务、技能——那是另一份计划（实体管理，暂编 499，尚未写就）。
- `forebrain-guide` 技能：[495](495-forebrain-guide-skill.md) 修订时再让它调用这两个工具。
- 既有确认卡片的任何措辞；`skill_publish` 的行为。
- `pkg/gateway/api_extra.go` 里设置页以外的任何东西。
- 文档站、`README.md`、`FOREBRAIN.md`、`CHANGELOG.md`。

## Git workflow

- 在派发者的隔离 worktree 里工作，通常是 `.worktrees/497-settings-tools`，从派发者的 HEAD 创建。
- 第一次改动之前先记下 `BASE="$(git rev-parse HEAD)"`。
- 用 Conventional Commits 提交并带 `git commit -s`（仓库要求 DCO 签名）；不 push、不合并、不碰别的分支。
- 不要 `git stash`，也不要回滚：主检出里有其他 agent 未提交的工作。

## Steps

新文件都给出了**完整最终文本**，在两个 `<!-- BEGIN FILE -->` / `<!-- END FILE -->` 标记之间，从第一行到最后一行逐字节照抄，末尾保留一个换行。例外只有 `pkg/process/settings_registry.go`：Step 1 写入它的头部，其余部分由 Step 2 的脚本从网关文件里原样搬过来——那 569 行是已经在跑的代码，手抄比脚本更容易走样。改现有文件一律用 **Find** / **Replace with**：先确认 **Find** 里的文本在文件里恰好出现一次，再整段替换。不要润色，不要“顺手修正”。

### Step 0: 漂移检查与改动前的基线

```bash
git diff --stat 4f3cee6c..HEAD -- pkg/gateway pkg/process/open.go pkg/process/runner_pool.go pkg/run/runner.go pkg/run/permissions.go pkg/run/skills.go pkg/run/skills_test.go pkg/tool/artifacts.go pkg/safety/engine.go pkg/tui/overlays.go pkg/tui/channels.go pkg/tui/overlays_test.go pkg/llm/tool.go pkg/llm/schema.go frontend/src/lib/approvalGates.ts frontend/src/lib/approvalGates.test.ts frontend/src/locales/index.ts editors/vscode/src/approvalText.ts editors/vscode/src/approvalText.test.ts editors/vscode/l10n/bundle.l10n.zh-cn.json
ls third_party/libtokenizers third_party/pdfium third_party/silk
grep -c '{path: "' pkg/gateway/api_extra.go
grep -rn 'forebrain_settings' pkg frontend/src editors/vscode/src editors/vscode/l10n
ls pkg/process/settings_registry.go pkg/run/settings_tools.go
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 -run 'Settings'
```

**Verify**：

- 第一条输出为空；或输出里的每个文件你都已按“现状”一节逐条比对过，摘录仍然成立。对不上的按 STOP 处理。
- 第二条列出三个目录。缺任何一个，从主检出复制 `third_party/` 进来，不要跑会联网拉取的 make 目标。
- 第三条返回 `59`——登记表的项数。不是 59 说明登记表在计划写就之后变过：按 STOP 处理（Step 3 的脚本会按同一组计数把门）。
- 第四条无输出（退出码 1）——两个工具名还没被占用。
- 第五条两行都是 `No such file or directory`。
- 最后一条 `ok`。这些测试在改动之前是绿的；搬完之后它们还必须是绿的，而且断言一行不改（Step 5）。

### Step 1: 建 `pkg/run/settings_tools.go`

新建，写入：

<!-- BEGIN FILE: pkg/run/settings_tools.go -->
```go
package run

// Forebrain Harness's own settings, read and changed by the model on the user's
// behalf (plan 497). The engine that owns the configuration is the composition
// root, which this package may not import, so the tools reach it through
// SettingsAdmin — a port pkg/process fills in, the same way PeerDirectory is
// filled. This file holds the port's data shapes, the port, and the two tools;
// pkg/process/settings_registry.go holds the registry, the checks and the one
// validated write, shared with the settings page.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// SettingsEntry describes one setting the tools can read and change.
type SettingsEntry struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Secret bool   `json:"secret,omitempty"`
	// Default is the value the setting has when its stored one is unset, when
	// it is short enough to carry.
	Default any    `json:"default,omitempty"`
	Rule    string `json:"rule,omitempty"`
}

// SettingsSnapshot is the catalog and the stored values at one moment.
type SettingsSnapshot struct {
	Entries []SettingsEntry `json:"settings"`
	Values  map[string]any  `json:"values"`
	// Secrets says, per credential path, whether one is stored. A credential's
	// value — and even its last four characters — are the person's to see on
	// the settings page; a tool call learns only this.
	Secrets map[string]bool `json:"secrets"`
}

// SettingsPatch is one group save: the values to store, each as one JSON value
// of its setting's kind, and the credentials to replace as plain text. A
// credential left out keeps its stored value.
type SettingsPatch struct {
	Values  map[string]json.RawMessage
	Secrets map[string]string
}

// SettingsSecretState is one side of a credential's change: whether one is set.
type SettingsSecretState struct {
	Set bool `json:"set"`
}

// SettingsChange is one setting a patch would store: the path, the value it has
// now and the value it would have. A credential's two sides say only whether
// one is set, so the value never reaches an approval or a transcript this way.
type SettingsChange struct {
	Path      string `json:"path"`
	Secret    bool   `json:"secret,omitempty"`
	Before    any    `json:"before"`
	After     any    `json:"after"`
	Unchanged bool   `json:"unchanged,omitempty"`
}

// SettingsAdmin is the part of the composition root the settings tools work
// through: what can be set, what it is now, and the one validated write the
// settings page performs.
type SettingsAdmin interface {
	// Read answers the catalog and the current value of every setting.
	Read(ctx context.Context) (SettingsSnapshot, error)
	// Plan applies a patch in memory and reports what it would store, in
	// registry order. Nothing is written. A refused patch is an error.
	Plan(ctx context.Context, patch SettingsPatch) ([]SettingsChange, error)
	// Apply validates the patch again against what is stored now, then writes
	// every section it touches in one transaction: all of them or none.
	Apply(ctx context.Context, patch SettingsPatch) error
}

const (
	settingsToolName      = "forebrain_settings"
	settingsWriteToolName = "forebrain_settings_write"
)

// settingsToolDescription and settingsWriteToolDescription are compile-time
// constants for the same reason the skill tools' are: this text is part of the
// cached prefix.
const settingsToolDescription = "Read Forebrain Harness's own configuration. " +
	"action list: every setting with its path, kind, default and accepted values. " +
	"action get: their current values. A credential is reported only as set or not set. " +
	"Call it before changing a setting, and to answer a question about how Forebrain Harness is configured."

const settingsWriteToolDescription = "Change Forebrain Harness's own settings for the user. " +
	"Raises an approval that shows every change (setting, before, after) for the user to answer in place; " +
	"nothing is written if they refuse. The new values take effect on the next turn, not this one. " +
	"The paths, and the field each kind of setting takes its value in, come from forebrain_settings."

// settingsEffect is the one fact an answer to the approval turns on, and the
// sentence the tool's result ends with.
const settingsEffect = "It takes effect on the next turn, not this one."

// SettingsReadInput selects what forebrain_settings answers.
type SettingsReadInput struct {
	Action string   `json:"action" jsonschema:"enum=list,enum=get" jsonschema_description:"list: the settings and what each accepts. get: their current values."`
	Paths  []string `json:"paths,omitempty" jsonschema_description:"Only these paths. Leave it out for every setting."`
}

// SettingsSet is one setting to store: its path and its value, in the one field
// the setting's kind takes. A tool's schema is closed, so a value cannot ride a
// free-form field: each kind has its own.
type SettingsSet struct {
	Path    string   `json:"path" jsonschema_description:"A path from forebrain_settings (action list)"`
	Bool    *bool    `json:"bool,omitempty" jsonschema_description:"A bool setting: true or false"`
	Number  *int     `json:"number,omitempty" jsonschema_description:"A num setting: a whole number within the rule's range"`
	Text    *string  `json:"text,omitempty" jsonschema_description:"A text setting"`
	Strings []string `json:"strings,omitempty" jsonschema_description:"A strings setting: the whole list, in order; [] means none"`
}

// SettingsSecretSet is one credential to replace.
type SettingsSecretSet struct {
	Path  string `json:"path" jsonschema_description:"A path from forebrain_settings (action list) whose secret is true"`
	Value string `json:"value" jsonschema_description:"The credential exactly as the user gave it"`
}

// SettingsWriteInput is one group save: every setting it names changes together.
type SettingsWriteInput struct {
	Sets    []SettingsSet       `json:"sets,omitempty" jsonschema_description:"The settings to store, each with its value"`
	Secrets []SettingsSecretSet `json:"secrets,omitempty" jsonschema_description:"The credentials to replace. A credential not named here keeps its stored value"`
}

// RegisterSettingsTools gives the model Forebrain Harness's own settings: a
// read that asks nothing, and a change that is the user's to approve.
//
// The change tool asks and never decides, except under full access: that
// posture never asks anything, so it is itself the answer and the change is
// stored (the publish's rule, owner 2026-11-30). What the approval shows is
// computed by the engine from the stored configuration — never the model's own
// account of it — and a change nobody can ask about is refused, not made.
//
// A nil admin registers nothing: without the composition root there is nothing
// to read or change, and a tool that could only fail is worse than none.
func RegisterSettingsTools(a tool.ToolAdder, st *tool.State, admin SettingsAdmin, fullAccess func(string) bool) error {
	if admin == nil {
		return nil
	}
	read, err := llm.NewTool(settingsToolName, settingsToolDescription, func(ctx context.Context, in SettingsReadInput) (string, error) {
		return settingsRead(ctx, in, admin)
	})
	if err != nil {
		return err
	}
	write, err := llm.NewTool(settingsWriteToolName, settingsWriteToolDescription, func(ctx context.Context, in SettingsWriteInput) (string, error) {
		return settingsWrite(ctx, in, admin, st, fullAccess)
	})
	if err != nil {
		return err
	}
	for _, t := range []*llm.Tool{read, write} {
		if err := st.Register(a, t); err != nil {
			return err
		}
	}
	if st != nil {
		metas := []event.ToolMeta{
			{Name: settingsToolName, Description: settingsToolDescription, Category: "session", ReadOnly: true, ConcurrencySafe: true},
			{Name: settingsWriteToolName, Description: settingsWriteToolDescription, Category: "session"},
		}
		for i, meta := range metas {
			if schema, err := json.Marshal([]*llm.Tool{read, write}[i].InputSchema()); err == nil {
				meta.InputSchema = schema
			}
			st.RegisterToolMeta(meta)
		}
	}
	return nil
}

// settingsRead answers the catalog, the stored values, or both narrowed to the
// paths asked for.
func settingsRead(ctx context.Context, in SettingsReadInput, admin SettingsAdmin) (string, error) {
	snapshot, err := admin.Read(ctx)
	if err != nil {
		return "", err
	}
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "list":
		if len(in.Paths) == 0 {
			return settingsJSON(map[string]any{"settings": snapshot.Entries})
		}
		entries, err := settingsEntries(snapshot.Entries, in.Paths)
		if err != nil {
			return "", err
		}
		return settingsJSON(map[string]any{"settings": entries})
	case "get":
		if len(in.Paths) == 0 {
			return settingsJSON(map[string]any{"values": snapshot.Values, "secrets": snapshot.Secrets})
		}
		known := make(map[string]bool, len(snapshot.Entries))
		for _, entry := range snapshot.Entries {
			known[entry.Path] = true
		}
		values := make(map[string]any, len(in.Paths))
		secrets := make(map[string]bool)
		for _, asked := range in.Paths {
			path := strings.TrimSpace(asked)
			if !known[path] {
				return "", fmt.Errorf("no setting named %q: forebrain_settings with action list has every path", path)
			}
			if value, ok := snapshot.Values[path]; ok {
				values[path] = value
			}
			if set, ok := snapshot.Secrets[path]; ok {
				secrets[path] = set
			}
		}
		return settingsJSON(map[string]any{"values": values, "secrets": secrets})
	default:
		return "", fmt.Errorf("action must be list or get, not %q", in.Action)
	}
}

// settingsEntries narrows the catalog to the paths asked for, in the order they
// were asked for.
func settingsEntries(entries []SettingsEntry, paths []string) ([]SettingsEntry, error) {
	byPath := make(map[string]SettingsEntry, len(entries))
	for _, entry := range entries {
		byPath[entry.Path] = entry
	}
	out := make([]SettingsEntry, 0, len(paths))
	for _, asked := range paths {
		path := strings.TrimSpace(asked)
		entry, ok := byPath[path]
		if !ok {
			return nil, fmt.Errorf("no setting named %q: forebrain_settings with action list has every path", path)
		}
		out = append(out, entry)
	}
	return out, nil
}

// settingsPatchOf turns the tool's arguments into the patch the engine checks:
// one JSON value per setting in its kind's field, and the credentials as text.
func settingsPatchOf(in SettingsWriteInput) (SettingsPatch, error) {
	patch := SettingsPatch{
		Values:  make(map[string]json.RawMessage, len(in.Sets)),
		Secrets: make(map[string]string, len(in.Secrets)),
	}
	for _, set := range in.Sets {
		path := strings.TrimSpace(set.Path)
		if path == "" {
			return patch, fmt.Errorf("every entry of sets needs a path from forebrain_settings (action list)")
		}
		// Exactly one of the four fields carries the value: with two, which one
		// is the value would be this code's pick, and with none there is no
		// value at all.
		given := 0
		for _, present := range []bool{set.Bool != nil, set.Number != nil, set.Text != nil, set.Strings != nil} {
			if present {
				given++
			}
		}
		if given != 1 {
			return patch, fmt.Errorf("path %q: give its value in exactly one of bool, number, text or strings — the kind forebrain_settings lists for it", path)
		}
		var value any
		switch {
		case set.Bool != nil:
			value = *set.Bool
		case set.Number != nil:
			value = *set.Number
		case set.Text != nil:
			value = *set.Text
		default:
			value = set.Strings
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return patch, err
		}
		if _, twice := patch.Values[path]; twice {
			return patch, fmt.Errorf("path %q is named twice in sets", path)
		}
		patch.Values[path] = raw
	}
	for _, secret := range in.Secrets {
		path := strings.TrimSpace(secret.Path)
		if path == "" {
			return patch, fmt.Errorf("every entry of secrets needs a path from forebrain_settings (action list)")
		}
		// The page's rule: an empty credential leaves the stored one alone.
		if strings.TrimSpace(secret.Value) == "" {
			continue
		}
		if _, twice := patch.Secrets[path]; twice {
			return patch, fmt.Errorf("path %q is named twice in secrets", path)
		}
		patch.Secrets[path] = secret.Value
	}
	if len(patch.Values) == 0 && len(patch.Secrets) == 0 {
		return patch, fmt.Errorf("name at least one setting with a value: an empty credential leaves the stored one alone, so it changes nothing")
	}
	return patch, nil
}

// settingsWrite changes Forebrain Harness's settings for the user: the change
// is settled first, then asked about with what it would store, then written.
func settingsWrite(ctx context.Context, in SettingsWriteInput, admin SettingsAdmin, st *tool.State, fullAccess func(string) bool) (string, error) {
	patch, err := settingsPatchOf(in)
	if err != nil {
		return "", err
	}
	// The change is settled before anything is asked: a patch the registry or
	// the loader refuses is this call's error, and no approval is raised for it.
	changes, err := admin.Plan(ctx, patch)
	if err != nil {
		return "", err
	}
	stored := make([]SettingsChange, 0, len(changes))
	for _, change := range changes {
		if !change.Unchanged {
			stored = append(stored, change)
		}
	}
	if len(stored) == 0 {
		return fmt.Sprintf("Nothing to change: %s already hold that value. Nothing was written.",
			strings.Join(settingsChangePaths(changes), ", ")), nil
	}
	payload := map[string]any{
		// What the user is asked to accept: the engine's own account of it,
		// with a credential as set or not set on either side.
		"changes":       stored,
		"justification": settingsEffect,
	}
	if tool.ApprovedActionIDFromContext(ctx) == "" {
		if err := askForSettingsChange(ctx, st, fullAccess, payload); err != nil {
			return "", err
		}
	}
	if err := admin.Apply(ctx, patch); err != nil {
		return "", err
	}
	tool.CaptureToolOutput(ctx, map[string]any{"preview_kind": "forebrain_settings_write", "changed": settingsChangePaths(stored)})
	return fmt.Sprintf("Saved %s. %s", strings.Join(settingsChangePaths(stored), ", "), settingsEffect), nil
}

// askForSettingsChange puts the change to the user and returns the gate a
// pending answer raises. A session with no one to ask gets a refusal, and so
// does one that was asked and got no answer: nothing is written on a question
// nobody answered. Full access never asks anything, so there the change simply
// proceeds — unless a rule denied it, which the hook reports as an error.
func askForSettingsChange(ctx context.Context, st *tool.State, fullAccess func(string) bool, payload map[string]any) error {
	unattended := fullAccess != nil && fullAccess(tool.ConversationSessionIDFromContext(ctx))
	hook := st.ActionHook()
	if hook == nil {
		if !unattended {
			return fmt.Errorf("changing Forebrain Harness's settings needs the user's approval, and this session has no one to ask")
		}
		return nil
	}
	id, pending, err := hook(ctx, settingsWriteToolName, payload)
	if err != nil {
		return err
	}
	if pending && strings.TrimSpace(id) != "" {
		tool.CaptureToolRequiresAction(ctx, id, settingsWriteToolName, payload)
		return &tool.RequiresActionError{
			RunID:        tool.RunIDFromContext(ctx),
			AgentID:      tool.HookAgentIDFromContext(ctx),
			SubagentType: tool.SubagentTypeFromContext(ctx),
			ActionID:     id,
			ActionKind:   settingsWriteToolName,
			ToolName:     settingsWriteToolName,
			ToolInput:    payload,
		}
	}
	if !unattended {
		return fmt.Errorf("changing Forebrain Harness's settings needs the user's approval and none was asked; nothing was written")
	}
	return nil
}

// settingsChangePaths lists the paths of the changes a card or a result names.
func settingsChangePaths(changes []SettingsChange) []string {
	paths := make([]string, 0, len(changes))
	for _, change := range changes {
		paths = append(paths, change.Path)
	}
	return paths
}

// settingsJSON is a tool result: one JSON document.
func settingsJSON(value any) (string, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}
```
<!-- END FILE: pkg/run/settings_tools.go -->


**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go build -tags fts5 ./pkg/run
```

- exit 0。这个文件只引用 `pkg/run` 已经在引用的包（`event`、`llm`、`tool`），扇出预算不变。

### Step 2: 建 `pkg/process/settings_registry.go` 的头部

新建。下面是文件写入时的**完整内容**——只有头部；登记表本体由下一步的脚本追加在它后面，所以最后一行那个分节标记必须原样保留。

<!-- BEGIN FILE: pkg/process/settings_registry.go -->
```go
package process

// ===== Settings: the path registry (plan 191 §3.1; here since plan 497) =====
//
// The settings page's registry of configuration paths lives in the composition
// root because two callers share it: the gateway's GET/PATCH /api/settings, and
// the settings tools the model calls on the user's behalf
// (pkg/run/settings_tools.go). The registry, the checks and the one validated
// write are the same code for both, so a change the agent makes passes exactly
// what a change made on the page passes.
//
// Everything here is pure over a config.Root, except the settingsAdmin methods
// at the end, which read and write the store through the Environment. Nothing
// in this file answers a credential's value to a tool: the page's read keeps its
// last four characters, the tools' read keeps only whether one is set.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/assembly"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
)

// SettingsRefusal is a patch the registry or the loader refused: the path to
// show it under and the reason, in Chinese, the settings page shows under that
// row (plan 191 §3.1, §0.1 — a raw backend message never reaches the screen).
type SettingsRefusal struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

func (e *SettingsRefusal) Error() string { return e.Message }

// SettingsPlan is what PlanSettingsPatch answers.
type SettingsPlan struct {
	// Candidate is the configuration to store.
	Candidate appcfg.Root
	// Sections are the fb_config sections the patch touches, in registry order.
	// Empty means the patch stores nothing.
	Sections []string
	// Changes is what each setting would change from and to, in registry order.
	// A setting whose value would not move is in the list with Unchanged set.
	Changes []run.SettingsChange
	// applied is every item the patch wrote into the candidate, in the order
	// they were written.
	applied []*settingsResolvedField
}

// FirstPathIn names the first applied path of a section, or "" — so a refusal
// the store produced without a path still points at a row.
func (p SettingsPlan) FirstPathIn(section string) string {
	return settingsFirstPathIn(p.applied, section)
}

// SettingsCatalog lists every registered setting in registry order, for a
// caller that has no page to draw one from.
func SettingsCatalog() []run.SettingsEntry {
	out := make([]run.SettingsEntry, 0, len(settingsOrder))
	for _, path := range settingsOrder {
		field := settingsByPath[path]
		out = append(out, run.SettingsEntry{
			Path:    field.path,
			Kind:    string(field.kind),
			Secret:  field.secret,
			Default: settingsCatalogDefault(field.settingsField),
			Rule:    field.rule,
		})
	}
	return out
}

// settingsCatalogLimit caps the default a catalog entry carries: a prompt is a
// default too, and the settings tools would carry its whole text for nothing.
const settingsCatalogLimit = 160

// settingsCatalogDefault is the default a catalog entry shows: the value itself,
// and nothing for text longer than settingsCatalogLimit.
func settingsCatalogDefault(field settingsField) any {
	text, isText := field.def.(string)
	if isText && len([]rune(text)) > settingsCatalogLimit {
		return nil
	}
	return field.def
}

// SettingsDefault is the value a setting has when its stored one is unset —
// what restoring it writes back.
func SettingsDefault(path string) (any, bool) {
	field, ok := settingsFieldFor(path)
	if !ok {
		return nil, false
	}
	return settingsEffectiveValue(field.settingsField, field.typ, nil), true
}

// SettingsSecret is what the settings page learns of a credential.
type SettingsSecret struct {
	Set   bool   `json:"set"`
	Last4 string `json:"last4"`
}

// ReadSettings answers a configuration the way the settings page reads it: a
// value for every registered path, the default standing in for an unset one
// (owner ruling 191 §0.4), and a credential as set plus its last four
// characters — never the value itself (plan 191 §0.20).
func ReadSettings(root appcfg.Root) (values map[string]any, secrets map[string]SettingsSecret) {
	values = make(map[string]any, len(settingsOrder))
	secrets = make(map[string]SettingsSecret)
	for _, path := range settingsOrder {
		field := settingsByPath[path]
		value := field.settingsFieldValue(root)
		if field.secret {
			stored, _ := value.(string)
			secrets[path] = SettingsSecret{Set: stored != "", Last4: SecretLast4(stored)}
			continue
		}
		values[path] = value
	}
	return values, secrets
}

// ValidateSettingsPatch settles what a patch may name, before anything is
// read: every path must be one the page draws, and a credential may only arrive
// through Secrets. The refusal is a *SettingsRefusal.
func ValidateSettingsPatch(patch run.SettingsPatch) error {
	for path := range patch.Values {
		field, ok := settingsFieldFor(path)
		if !ok {
			return &SettingsRefusal{Path: path, Message: "没有这个配置项"}
		}
		if field.secret {
			return &SettingsRefusal{Path: path, Message: "凭据请通过 secrets 字段提交"}
		}
	}
	for path := range patch.Secrets {
		field, ok := settingsFieldFor(path)
		if !ok {
			return &SettingsRefusal{Path: path, Message: "没有这个配置项"}
		}
		if !field.secret {
			return &SettingsRefusal{Path: path, Message: "这个配置项不是凭据"}
		}
	}
	return nil
}

// PlanSettingsPatch applies a patch to a copy of base and runs every check a
// save must pass: the registry's, the two model-path normalizations, and the
// loader's own. Nothing is written. A refused patch answers a *SettingsRefusal
// naming the path; any other error is a failure to read the configuration.
func PlanSettingsPatch(base appcfg.Root, patch run.SettingsPatch) (SettingsPlan, error) {
	if err := ValidateSettingsPatch(patch); err != nil {
		return SettingsPlan{}, err
	}
	candidate, err := cloneSettingsRoot(base)
	if err != nil {
		return SettingsPlan{}, err
	}
	// The clone is a JSON round trip, and the model table rides on the root as a
	// runtime field — so put the rows back: a setting that names a model (the two
	// memory choices) resolves against the table this install actually has.
	candidate.LLMModels = base.LLMModels

	plan := SettingsPlan{}
	items := make([]settingsItem, 0, len(patch.Values)+len(patch.Secrets))
	for _, path := range settingsOrder {
		field := settingsByPath[path]
		raw, ok := patch.Values[path]
		if !ok {
			// An empty secret is "leave it alone" — the page's 更换 box is
			// opened, then left blank (plan 191 §0.20).
			if text, has := patch.Secrets[path]; has && strings.TrimSpace(text) != "" {
				raw, ok = mustSettingsJSON(text), true
			}
		}
		if !ok {
			continue
		}
		before := field.settingsFieldValue(base)
		if err := field.settingsAssign(&candidate, raw); err != nil {
			var refusal *SettingsRefusal
			if errors.As(err, &refusal) {
				return SettingsPlan{}, refusal
			}
			return SettingsPlan{}, &SettingsRefusal{Path: path, Message: "取值格式不正确"}
		}
		// The memory pipeline's two model choices name a configured model or
		// "current" (the conversation's own): a legacy label is translated to
		// the row id it names, and a reference nothing carries is refused here
		// rather than by a memory run much later (plan 265).
		if err := normalizeMemoryModelPath(&candidate, path); err != nil {
			return SettingsPlan{}, &SettingsRefusal{Path: path, Message: err.Error()}
		}
		// The system subagents' model rows are the same kind of choice one step
		// narrower: a configured row and nothing else, because the engine
		// resolves each globally (plans 299, 313, 453).
		if err := normalizeSystemModelPath(&candidate, path); err != nil {
			return SettingsPlan{}, &SettingsRefusal{Path: path, Message: err.Error()}
		}
		items = append(items, settingsItem{field: field, raw: raw})
		after := field.settingsFieldValue(candidate)
		change := run.SettingsChange{
			Path:   path,
			Secret: field.secret,
			Before: settingsChangeValue(field, before),
			After:  settingsChangeValue(field, after),
		}
		if field.secret {
			// A credential's two sides say only whether one is set, so whether
			// it moves is settled here, against the text the patch carries.
			stored, _ := before.(string)
			change.Unchanged = stored == patch.Secrets[path]
		} else {
			change.Unchanged = reflect.DeepEqual(change.Before, change.After)
		}
		plan.Changes = append(plan.Changes, change)
	}
	if len(items) == 0 {
		plan.Candidate = candidate
		return plan, nil
	}
	// The loader's own checks judge the candidate every item was applied to,
	// not each item on its own: a patch is one write, and two items that are
	// only valid together — a cleared row's model and its level — must not be
	// refused halfway on a state that is never stored. A refusal names the
	// item that fails on its own, else the last one written: its Chinese
	// range description is what the page shows (plan 191 §0.1, §0.20).
	if err := settingsCandidateLoads(candidate); err != nil {
		refused := items[len(items)-1].field
		for _, item := range items {
			if !settingsItemLoads(base, item) {
				refused = item.field
				break
			}
		}
		return SettingsPlan{}, settingsRangeRefused(refused)
	}
	for _, item := range items {
		plan.applied = append(plan.applied, item.field)
	}
	plan.Sections = settingsSectionsOf(plan.applied)
	// The candidate is taken once every item is in it: it is a value, so a
	// copy made earlier would be the configuration without the patch.
	plan.Candidate = candidate
	return plan, nil
}

// settingsChangeValue is one side of a change as it is shown: the value itself,
// or for a credential only whether one is set.
func settingsChangeValue(field *settingsResolvedField, value any) any {
	if field.secret {
		stored, _ := value.(string)
		return run.SettingsSecretState{Set: stored != ""}
	}
	return value
}

// settingsAdmin adapts the composition root to the settings tools' port
// (run.SettingsAdmin): the registry above, its checks, and the one validated
// write the settings page performs.
type settingsAdmin struct {
	env *Environment
}

func (a settingsAdmin) Read(ctx context.Context) (run.SettingsSnapshot, error) {
	root, err := a.env.ComposedPersistedConfig(ctx)
	if err != nil {
		return run.SettingsSnapshot{}, err
	}
	values, secrets := ReadSettings(root)
	snapshot := run.SettingsSnapshot{
		Entries: SettingsCatalog(),
		Values:  values,
		Secrets: make(map[string]bool, len(secrets)),
	}
	// The last four characters are the page's hint for the person who typed the
	// credential; a tool call has no use for them, so they stop here.
	for path, secret := range secrets {
		snapshot.Secrets[path] = secret.Set
	}
	return snapshot, nil
}

func (a settingsAdmin) Plan(ctx context.Context, patch run.SettingsPatch) ([]run.SettingsChange, error) {
	root, err := a.env.ComposedPersistedConfig(ctx)
	if err != nil {
		return nil, err
	}
	plan, err := PlanSettingsPatch(root, patch)
	if err != nil {
		return nil, err
	}
	return plan.Changes, nil
}

// Apply validates the patch again against the configuration stored now, then
// writes every section it touches in one transaction: all of them or none.
func (a settingsAdmin) Apply(ctx context.Context, patch run.SettingsPatch) error {
	root, err := a.env.ComposedPersistedConfig(ctx)
	if err != nil {
		return err
	}
	plan, err := PlanSettingsPatch(root, patch)
	if err != nil {
		return err
	}
	if len(plan.Sections) == 0 {
		return nil
	}
	return a.env.WriteRootSections(ctx, plan.Sections, plan.Candidate)
}

// ===== The registry, moved from pkg/gateway/api_extra.go (plan 497) =====
```
<!-- END FILE: pkg/process/settings_registry.go -->


**Verify**：

```bash
tail -n 1 pkg/process/settings_registry.go
grep -c 'plan 497' pkg/process/settings_registry.go
```

- 第一条输出 `// ===== The registry, moved from pkg/gateway/api_extra.go (plan 497) =====`。
- 第二条返回 `2`。
- 此时这个文件还编译不过（它引用的登记表还没搬过来），这是预期的。

### Step 3: 把登记表从网关搬进引擎

在**仓库根目录**写入这个临时脚本：

<!-- BEGIN FILE: move_settings_registry.py -->
```python
#!/usr/bin/env python3
"""Plan 497, Step 2: move the settings registry from the gateway to the engine.

Run once from the repository root, AFTER pkg/process/settings_registry.go holds
the head written in Step 1 (this script appends the moved code to it):

    python3 move_settings_registry.py && rm move_settings_registry.py

It is content-anchored: every marker must be found exactly once, and it refuses
to run on a gateway file that has already given the registry up. It changes two
files and nothing else — pkg/process/settings_registry.go and
pkg/gateway/api_extra.go. It does not format, build or test anything.
"""
import os
import re
import sys

GATEWAY = "pkg/gateway/api_extra.go"
ENGINE = "pkg/process/settings_registry.go"


def read(path):
    with open(path, encoding="utf-8") as handle:
        return handle.read()


def stop(message):
    sys.exit(f"STOP: {message}; nothing was written")


def once(text, old, new, label):
    count = text.count(old)
    if count != 1:
        stop(f"{label}: this text occurs {count} times, want exactly once:\n{old}")
    return text.replace(old, new)


def cut(text, start_marker, end_marker, label):
    """Remove [start_marker, end_marker) from text; both must occur once."""
    if text.count(start_marker) != 1 or text.count(end_marker) != 1:
        stop(f"{label}: a marker of {start_marker!r} / {end_marker!r} does not occur exactly once")
    return text[:text.index(start_marker)] + text[text.index(end_marker):]


gateway = read(GATEWAY)
engine = read(ENGINE)

# ---- guards -----------------------------------------------------------------

for marker in (
    "// ===== Settings page: the path registry (plan 191 §3.1) =====",
    "// ===== Settings page: GET/PATCH /api/settings (plan 191 §3.1) =====",
    "// memoryModelPaths are the two settings that name a configured model instead of",
    "// writeSettingsJSON answers with a JSON body and its status.",
):
    if gateway.count(marker) != 1:
        stop(f"{GATEWAY} does not carry {marker!r} exactly once; run the drift check in Step 0")
if "// ===== The registry, moved from pkg/gateway/api_extra.go (plan 497) =====" not in engine:
    stop(f"{ENGINE} does not end with the marker Step 1 writes; write the head first")
if "settingsOrder" in engine.split("// ===== The registry, moved from pkg/gateway/api_extra.go (plan 497) =====")[-1]:
    stop(f"{ENGINE} already holds the moved code; this script has run before")

# ---- take the two ranges out of the gateway ---------------------------------

registry_marker = "// ===== Settings page: the path registry (plan 191 §3.1) ====="
handlers_marker = "// ===== Settings page: GET/PATCH /api/settings (plan 191 §3.1) ====="
models_marker = "// memoryModelPaths are the two settings that name a configured model instead of"
json_marker = "// writeSettingsJSON answers with a JSON body and its status."

block1 = gateway[gateway.index(registry_marker):gateway.index(handlers_marker)]
block2 = gateway[gateway.index(models_marker):gateway.index(json_marker)]
gateway = (gateway[:gateway.index(registry_marker)]
           + gateway[gateway.index(handlers_marker):gateway.index(models_marker)]
           + gateway[gateway.index(json_marker):])
# The blank line that separated the deleted block from what follows it.

# ---- the moved code: three declarations give way to the head's ----------------

moved = block1.rstrip("\n") + "\n\n" + block2.rstrip("\n") + "\n"
# The registry's own section marker: the head's marker stands for the move.
moved = once(moved, registry_marker + "\n", "", "registry marker")
# settingsSecretValue: ReadSettings answers the page's read now.
moved = cut(moved,
            "// settingsSecretValue is what GET answers for a credential",
            "// secretLast4 is the four characters a masked credential shows",
            "settingsSecretValue")
# settingsPatchError and settingsPatchRefusal: SettingsRefusal replaces both,
# and settingsRefused builds it.
moved = cut(moved,
            "// settingsPatchError is the body a refused save answers with",
            "// settingsRefused builds the refusal for a path.",
            "settingsPatchError")
moved = cut(moved,
            "// settingsPatchRefusal carries a refusal through the write path",
            "// settingsRangeRefused is the refusal for a value the loader's own",
            "settingsPatchRefusal")
moved = once(moved,
             "&settingsPatchRefusal{body: settingsPatchError{Path: path, Message: message}}",
             "&SettingsRefusal{Path: path, Message: message}",
             "settingsRefused")

# ---- renames: exported kinds, and the config package's name in pkg/process ----

for old, new, want in [
    ("settingsKind", "SettingsKind", 11),
    ("settingsBool", "SettingsBool", 16),
    ("settingsNumber", "SettingsNumber", 24),
    ("settingsText", "SettingsText", 24),
    ("settingsStrings", "SettingsStrings", 7),
    ("settingsTokenizers", "SettingsTokenizers", 5),
]:
    moved, count = re.subn(r"\b" + old + r"\b", new, moved)
    if count != want:
        stop(f"rename {old} -> {new}: {count} occurrences, want {want}")
# secretLast4 is the one masking rule three gateway APIs share with the page
# (models, variables, MCP), so it moves under its exported name.
moved, count = re.subn(r"\bsecretLast4\b", "SecretLast4", moved)
if count != 2:
    stop(f"rename secretLast4 -> SecretLast4: {count} occurrences, want 2")
moved, count = re.subn(r"\bconfig\.", "appcfg.", moved)
if count != 32:
    stop(f"config. -> appcfg.: {count} occurrences, want 32")
if re.search(r"\bsettingsPatch|settingsSecretValue\b", moved):
    stop("the moved code still mentions a declaration the head replaces")

# reflect was the registry's alone: nothing left in the gateway file uses it.
gateway = once(gateway, '\n\t"reflect"\n', '\n', "the gateway's reflect import")

# ---- write -------------------------------------------------------------------

with open(ENGINE, "w", encoding="utf-8") as handle:
    handle.write(engine.rstrip("\n") + "\n\n" + moved)
with open(GATEWAY, "w", encoding="utf-8") as handle:
    handle.write(gateway)
print(f"moved {moved.count(chr(10))} lines into {ENGINE}; {GATEWAY} is {gateway.count(chr(10))} lines")
```
<!-- END FILE: move_settings_registry.py -->


然后运行，成功后删掉它：

```bash
python3 move_settings_registry.py && rm move_settings_registry.py
grep -c 'settingsOrder' pkg/gateway/api_extra.go
grep -c '^func PlanSettingsPatch\|^func SecretLast4\|^func ReadSettings\|^func ValidateSettingsPatch\|^func SettingsCatalog' pkg/process/settings_registry.go
grep -c 'config\.' pkg/process/settings_registry.go
gofmt -l pkg/process pkg/gateway
```

**Verify**：

- 脚本输出一行 `moved 569 lines into pkg/process/settings_registry.go; pkg/gateway/api_extra.go is <某个行数> lines`，然后才执行到 `rm`。脚本打印的是 `STOP:` 开头的一行就是它什么都没写：原样上报，不要改脚本里的数字。
- `grep -c 'settingsOrder' pkg/gateway/api_extra.go` 返回 `0`。
- 第三条返回 `5`。
- 第四条返回 `0`（搬过来的代码里 `config.` 已全部改名为 `appcfg.`；登记表里 `def: assembly.DefaultPrompt` 那一项是 `assembly.`，不算）。
- `gofmt -l` 无输出。

脚本做五件事，都是机械的：把 `api_extra.go` 里 `// ===== Settings page: the path registry` 到 `// ===== Settings page: GET/PATCH /api/settings` 之间、以及 `// memoryModelPaths are the two settings` 到 `// writeSettingsJSON answers` 之间的内容原样搬到新文件末尾；删掉三个被头部替代的声明（`settingsSecretValue`、`settingsPatchError`、`settingsPatchRefusal`）并让 `settingsRefused` 构造 `SettingsRefusal`；把六种类型的常量改成导出名、`secretLast4` 改成 `SecretLast4`、`config.` 改成 `appcfg.`；从网关的 import 里删掉只有登记表在用的 `reflect`。每一处都按内容定位，并且要求恰好命中一次或固定次数，对不上就一个字节都不写。

### Step 4: 改 `pkg/gateway/api_extra.go`

四处。先确认编译基线没被上一步弄坏是有意义的，但这个包要到本步改完才能编译，所以验证放在最后。

**(a) 留下凭据脱敏的辅助函数**。脚本把 `settingsSecretValue` 一起搬走了，但 `mcp_write_api.go` 还在用它。在设置页处理函数的分节标记前面放回一个，改成调用引擎的那条规则：

**Find**（恰好出现一次）：

```go
// ===== Settings page: GET/PATCH /api/settings (plan 191 §3.1) =====
```

**Replace with**：

```go
// settingsSecretValue is what an API answers for a credential: whether one is
// set and the last four characters of it — never the value itself (plan 191
// §0.20). The rule itself lives with the registry in the composition root.
func settingsSecretValue(stored any) map[string]any {
	text, _ := stored.(string)
	return map[string]any{"set": text != "", "last4": process.SecretLast4(text)}
}

// ===== Settings page: GET/PATCH /api/settings (plan 191 §3.1) =====
```



**(b) `getSettings` 改为调用引擎**：

**Find**（恰好出现一次）：

```go
	values := make(map[string]any, len(settingsOrder))
	secrets := make(map[string]any)
	for _, path := range settingsOrder {
		field := settingsByPath[path]
		value := field.settingsFieldValue(root)
		if field.secret {
			secrets[path] = settingsSecretValue(value)
			continue
		}
		values[path] = value
	}
```

**Replace with**：

```go
	// The registry lives in the composition root since plan 497; the settings
	// tools read the same values through it.
	values, secrets := process.ReadSettings(root)
```



**(c) 整个 `patchSettings` 函数换掉**。下面的 **Find** 是它现在的全文（从注释行到函数末尾的 `}`）：

**Find**（恰好出现一次）：

```go
// patchSettings applies one group's changes.
func (s *Server) patchSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Values  map[string]json.RawMessage `json:"values"`
		Secrets map[string]string          `json:"secrets"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeSettingsJSON(w, http.StatusBadRequest, settingsPatchError{Message: "请求格式不正确"})
		return
	}
	wrote := map[string]any{"saved": true, "applies": "next_turn"}
	if len(req.Values) == 0 && len(req.Secrets) == 0 {
		writeSettingsJSON(w, http.StatusOK, wrote)
		return
	}
	// Every named path must be one the page draws, and a credential may only
	// arrive through the secrets field: nothing is read or written before that
	// is settled.
	for path := range req.Values {
		field, ok := settingsFieldFor(path)
		if !ok {
			writeSettingsJSON(w, http.StatusBadRequest, settingsPatchError{Path: path, Message: "没有这个配置项"})
			return
		}
		if field.secret {
			writeSettingsJSON(w, http.StatusBadRequest, settingsPatchError{Path: path, Message: "凭据请通过 secrets 字段提交"})
			return
		}
	}
	for path := range req.Secrets {
		field, ok := settingsFieldFor(path)
		if !ok {
			writeSettingsJSON(w, http.StatusBadRequest, settingsPatchError{Path: path, Message: "没有这个配置项"})
			return
		}
		if !field.secret {
			writeSettingsJSON(w, http.StatusBadRequest, settingsPatchError{Path: path, Message: "这个配置项不是凭据"})
			return
		}
	}

	base, err := s.persistedConfig(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	candidate, err := cloneSettingsRoot(base)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// The clone is a JSON round trip, and the model table rides on the root as a
	// runtime field — so put the rows back: a setting that names a model (the two
	// memory choices) resolves against the table this install actually has.
	candidate.LLMModels = base.LLMModels

	items := make([]settingsItem, 0, len(req.Values)+len(req.Secrets))
	for _, path := range settingsOrder {
		field := settingsByPath[path]
		raw, ok := req.Values[path]
		if !ok {
			// An empty secret is "leave it alone" — the page's 更换 box is
			// opened, then left blank (plan 191 §0.20).
			if text, has := req.Secrets[path]; has && strings.TrimSpace(text) != "" {
				raw, ok = mustSettingsJSON(text), true
			}
		}
		if !ok {
			continue
		}
		if err := field.settingsAssign(&candidate, raw); err != nil {
			var refusal *settingsPatchRefusal
			if errors.As(err, &refusal) {
				writeSettingsJSON(w, http.StatusBadRequest, refusal.body)
				return
			}
			writeSettingsJSON(w, http.StatusBadRequest, settingsPatchError{Path: path, Message: "取值格式不正确"})
			return
		}
		// The memory pipeline's two model choices name a configured model or
		// "current" (the conversation's own): a legacy label is translated to
		// the row id it names, and a reference nothing carries is refused here
		// rather than by a memory run much later (plan 265).
		if err := normalizeMemoryModelPath(&candidate, path); err != nil {
			writeSettingsJSON(w, http.StatusBadRequest, settingsPatchError{Path: path, Message: err.Error()})
			return
		}
		// The two system subagents' model rows — the /goal evaluator's and the
		// exit-plan reviewer's — are the same kind of choice one step
		// narrower: a configured row and nothing else, because the engine
		// resolves each globally (plans 299, 313).
		if err := normalizeSystemModelPath(&candidate, path); err != nil {
			writeSettingsJSON(w, http.StatusBadRequest, settingsPatchError{Path: path, Message: err.Error()})
			return
		}
		items = append(items, settingsItem{field: field, raw: raw})
	}
	if len(items) == 0 {
		writeSettingsJSON(w, http.StatusOK, wrote)
		return
	}
	// The loader's own checks judge the candidate every item was applied to,
	// not each item on its own: a patch is one write, and two items that are
	// only valid together — a cleared row's model and its level — must not be
	// refused halfway on a state that is never stored. A refusal names the
	// item that fails on its own, else the last one written: its Chinese
	// range description is what the page shows (plan 191 §0.1, §0.20).
	if err := settingsCandidateLoads(candidate); err != nil {
		refused := items[len(items)-1].field
		for _, item := range items {
			if !settingsItemLoads(base, item) {
				refused = item.field
				break
			}
		}
		writeSettingsJSON(w, http.StatusBadRequest, settingsRangeRefused(refused).(*settingsPatchRefusal).body)
		return
	}
	applied := make([]*settingsResolvedField, len(items))
	for i, item := range items {
		applied[i] = item.field
	}

	sections := settingsSectionsOf(applied)
	if err := s.Env.WriteRootSections(r.Context(), sections, candidate); err != nil {
		var refused *configSectionError
		var invalid *state.InvalidSectionError
		switch {
		case errors.As(err, &refused):
			writeSettingsJSON(w, refused.status, settingsPatchError{Message: refused.msg})
		case errors.As(err, &invalid):
			writeSettingsJSON(w, http.StatusBadRequest,
				settingsPatchError{Path: settingsFirstPathIn(applied, invalid.Section), Message: "这个组里有取值不被接受"})
		default:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}
	writeSettingsJSON(w, http.StatusOK, wrote)
}
```

**Replace with**：

```go
// patchSettings applies one group's changes. The checks and the candidate are
// the composition root's (process.PlanSettingsPatch) — the same ones a change
// the agent makes passes through (plan 497) — so this handler only maps their
// answers onto the wire.
func (s *Server) patchSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Values  map[string]json.RawMessage `json:"values"`
		Secrets map[string]string          `json:"secrets"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeSettingsJSON(w, http.StatusBadRequest, process.SettingsRefusal{Message: "请求格式不正确"})
		return
	}
	wrote := map[string]any{"saved": true, "applies": "next_turn"}
	if len(req.Values) == 0 && len(req.Secrets) == 0 {
		writeSettingsJSON(w, http.StatusOK, wrote)
		return
	}
	patch := run.SettingsPatch{Values: req.Values, Secrets: req.Secrets}
	// Every named path must be one the page draws, and a credential may only
	// arrive through the secrets field: nothing is read or written before that
	// is settled.
	if err := process.ValidateSettingsPatch(patch); err != nil {
		writeSettingsJSON(w, http.StatusBadRequest, err)
		return
	}

	base, err := s.persistedConfig(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	plan, err := process.PlanSettingsPatch(base, patch)
	if err != nil {
		var refusal *process.SettingsRefusal
		if errors.As(err, &refusal) {
			writeSettingsJSON(w, http.StatusBadRequest, refusal)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// A patch that carries only blank credentials stores nothing.
	if len(plan.Sections) == 0 {
		writeSettingsJSON(w, http.StatusOK, wrote)
		return
	}

	if err := s.Env.WriteRootSections(r.Context(), plan.Sections, plan.Candidate); err != nil {
		var refused *configSectionError
		var invalid *state.InvalidSectionError
		switch {
		case errors.As(err, &refused):
			writeSettingsJSON(w, refused.status, process.SettingsRefusal{Message: refused.msg})
		case errors.As(err, &invalid):
			writeSettingsJSON(w, http.StatusBadRequest,
				process.SettingsRefusal{Path: plan.FirstPathIn(invalid.Section), Message: "这个组里有取值不被接受"})
		default:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}
	writeSettingsJSON(w, http.StatusOK, wrote)
}
```



**Verify**：

```bash
gofmt -l pkg/gateway
go build -tags fts5 ./pkg/gateway
```

- 两条都无输出、exit 0。报 `imported and not used` 就说明上一步的脚本没有跑成功——按 STOP 处理，不要手动删 import 来绕过。

### Step 5: 改 `pkg/gateway/api_extra_test.go`、`models_api.go`、`variables_api.go`

`pkg/gateway/api_extra_test.go`，三处：

**Find**（恰好出现一次）：

```go
	return settingsByPath["compact.prompt"].def
```

**Replace with**：

```go
	def, _ := process.SettingsDefault("compact.prompt")
	return def
```



**Find**（恰好出现一次）：

```go
	var refusal settingsPatchError
```

**Replace with**：

```go
	var refusal process.SettingsRefusal
```



下面这个测试读的是登记表的内部标识符，它已经随登记表搬进 `pkg/process`（Step 6 的新文件里有它，断言逐字未改）。从网关的测试文件里删掉：

**Find**（恰好出现一次）：

```go
// TestSettingsPathsCoverConfiguration is the registry's coverage test (plan 191
// §3.1, §7): every path resolves to a field the configuration actually holds,
// its section is one fb_config persists, and every item the page draws answers
// a value — the page has no empty row (owner ruling §0.4).
func TestSettingsPathsCoverConfiguration(t *testing.T) {
	persisted := map[string]bool{}
	for _, name := range process.RootConfigSections() {
		persisted[name] = true
	}
	require.NotEmpty(t, settingsOrder)

	var empty appcfg.Root
	seen := map[string]bool{}
	for _, path := range settingsOrder {
		require.False(t, seen[path], "path %q is registered twice", path)
		seen[path] = true

		index, typ, err := resolveSettingsPath(path)
		require.NoError(t, err, "path %q must resolve in appcfg.Root", path)
		require.NotEmpty(t, index)
		require.NoError(t, checkSettingsKind(path, settingsByPath[path].kind, typ), "path %q", path)

		field := settingsByPath[path]
		require.True(t, persisted[field.section],
			"path %q lives in section %q, which fb_config does not persist", path, field.section)
		value := field.settingsFieldValue(empty)
		require.NotNil(t, value, "path %q answers no value on an empty configuration", path)
		if field.def != nil {
			require.Equal(t, field.def, value,
				"path %q must answer its default on an empty configuration", path)
			continue
		}
		// An item with no default answers its zero value, which is itself a
		// value the page draws (an empty provider is 「不启用」, an empty list
		// is 「没有」) — never a missing row.
		if reflected := reflect.ValueOf(value); reflected.Kind() == reflect.Slice {
			require.Zero(t, reflected.Len(), "path %q", path)
		}
	}
}

```

**Replace with**：什么也不留——把 Find 那一整段删掉。



`pkg/gateway/models_api.go`：

**Find**（恰好出现一次）：

```go
		APIKeyLast4:     secretLast4(row.APIKey),
```

**Replace with**：

```go
		APIKeyLast4:     process.SecretLast4(row.APIKey),
```



`pkg/gateway/variables_api.go`，调用点改名，并补上它此前不需要的 import：

**Find**（恰好出现一次）：

```go
			ValueLast4:  secretLast4(variable.Value),
```

**Replace with**：

```go
			ValueLast4:  process.SecretLast4(variable.Value),
```



**Find**（恰好出现一次）：

```go
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
```

**Replace with**：

```go
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
```



**Verify**：

```bash
gofmt -l pkg/gateway
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 -run 'Settings' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
```

- `gofmt -l` 无输出。
- 第二条全是 `--- PASS`，最后一行 `ok`，并且名单里**没有** `TestSettingsPathsCoverConfiguration`（它已经不在这个包里）。这是本计划最重要的一条验证：设置页的行为靠这些没有改动断言的测试证明还和原来一样。

### Step 6: 建 `pkg/process/settings_registry_test.go`

新建，写入：

<!-- BEGIN FILE: pkg/process/settings_registry_test.go -->
```go
package process

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/stretchr/testify/require"
)

// TestSettingsPathsCoverConfiguration is the registry's coverage test (plan 191
// §3.1, §7): every path resolves to a field the configuration actually holds,
// its section is one fb_config persists, and every item the page draws answers
// a value — the page has no empty row (owner ruling §0.4).
func TestSettingsPathsCoverConfiguration(t *testing.T) {
	persisted := map[string]bool{}
	for _, name := range RootConfigSections() {
		persisted[name] = true
	}
	require.NotEmpty(t, settingsOrder)

	var empty appcfg.Root
	seen := map[string]bool{}
	for _, path := range settingsOrder {
		require.False(t, seen[path], "path %q is registered twice", path)
		seen[path] = true

		index, typ, err := resolveSettingsPath(path)
		require.NoError(t, err, "path %q must resolve in appcfg.Root", path)
		require.NotEmpty(t, index)
		require.NoError(t, checkSettingsKind(path, settingsByPath[path].kind, typ), "path %q", path)

		field := settingsByPath[path]
		require.True(t, persisted[field.section],
			"path %q lives in section %q, which fb_config does not persist", path, field.section)
		value := field.settingsFieldValue(empty)
		require.NotNil(t, value, "path %q answers no value on an empty configuration", path)
		if field.def != nil {
			require.Equal(t, field.def, value,
				"path %q must answer its default on an empty configuration", path)
			continue
		}
		// An item with no default answers its zero value, which is itself a
		// value the page draws (an empty provider is 「不启用」, an empty list
		// is 「没有」) — never a missing row.
		if reflected := reflect.ValueOf(value); reflected.Kind() == reflect.Slice {
			require.Zero(t, reflected.Len(), "path %q", path)
		}
	}
}

// The catalog is the registry as a caller without the page sees it: every path
// once, in registry order, with a kind a tool can answer for and a credential
// marked as one. The one default too long to carry is left out.
func TestSettingsCatalogListsEveryRegisteredPath(t *testing.T) {
	catalog := SettingsCatalog()
	require.Len(t, catalog, len(settingsOrder))
	byPath := map[string]run.SettingsEntry{}
	for i, entry := range catalog {
		require.Equal(t, settingsOrder[i], entry.Path, "the catalog is in registry order")
		byPath[entry.Path] = entry
		switch entry.Kind {
		case string(SettingsBool), string(SettingsNumber), string(SettingsText), string(SettingsStrings), string(SettingsTokenizers):
		default:
			t.Fatalf("path %q has kind %q", entry.Path, entry.Kind)
		}
	}
	require.Equal(t, "num", byPath["compact.auto_compact_percent"].Kind)
	require.Equal(t, true, byPath["sandbox_workspace_write.network_access"].Default)
	require.Equal(t, 5, byPath["memories.search_top_k"].Default)
	require.Equal(t, "1–20 条", byPath["memories.search_top_k"].Rule)
	require.Nil(t, byPath["compact.prompt"].Default, "a prompt is too long to carry as a default")
	prompt, ok := SettingsDefault("compact.prompt")
	require.True(t, ok)
	require.Equal(t, settingsByPath["compact.prompt"].def, prompt)
	_, ok = SettingsDefault("no.such.setting")
	require.False(t, ok)
	for _, path := range []string{
		"agents.defaults.web_search.tavily.api_key",
		"agents.defaults.web_search.brave.api_key",
		"agents.defaults.web_search.baidu.api_key",
		"agents.defaults.web_search.deepseek.api_key",
		"agents.defaults.web_fetch.deepseek.api_key",
	} {
		require.True(t, byPath[path].Secret, "%s is a credential", path)
	}
	require.False(t, byPath["agents.defaults.web_search.provider"].Secret)
}

// The page's read is unchanged by the move: a value for every path, and a
// credential as set plus its last four characters — never the value itself
// (plan 191 §0.20).
func TestReadSettingsAnswersValuesAndCredentialsAsSet(t *testing.T) {
	const key = "tvly-dev-0123456789abcdefY1s8"
	var root appcfg.Root
	field := settingsByPath["agents.defaults.web_search.tavily.api_key"]
	require.NoError(t, field.settingsAssign(&root, json.RawMessage(`"`+key+`"`)))
	require.NoError(t, settingsByPath["compact.auto_compact_percent"].settingsAssign(&root, json.RawMessage(`70`)))

	values, secrets := ReadSettings(root)
	require.Equal(t, 70, values["compact.auto_compact_percent"])
	require.Len(t, values, len(settingsOrder)-5, "every path but the five credentials has a value")
	_, inValues := values["agents.defaults.web_search.tavily.api_key"]
	require.False(t, inValues, "a credential never reaches values")
	require.Equal(t, SettingsSecret{Set: true, Last4: "Y1s8"}, secrets["agents.defaults.web_search.tavily.api_key"])
	require.Equal(t, SettingsSecret{}, secrets["agents.defaults.web_search.brave.api_key"])
	raw, err := json.Marshal(map[string]any{"values": values, "secrets": secrets})
	require.NoError(t, err)
	require.NotContains(t, string(raw), key, "the read must never carry a credential's plaintext")

	// Fewer than four characters is no hint at all.
	require.NoError(t, field.settingsAssign(&root, json.RawMessage(`"ab"`)))
	_, secrets = ReadSettings(root)
	require.Equal(t, SettingsSecret{Set: true}, secrets["agents.defaults.web_search.tavily.api_key"])
}

// A plan says what would change, in registry order: the value now and the value
// after for an ordinary setting, set or not set on either side for a credential,
// and which sections one write would touch.
func TestPlanSettingsPatchReportsWhatWouldChange(t *testing.T) {
	const key = "sk-live-0123456789abcdef"
	plan, err := PlanSettingsPatch(appcfg.Root{}, run.SettingsPatch{
		Values: map[string]json.RawMessage{
			"compact.auto_compact_percent": json.RawMessage(`70`),
			// Already the stored value, so the change says so.
			"peers.claude_code": json.RawMessage(`false`),
		},
		Secrets: map[string]string{"agents.defaults.web_search.tavily.api_key": key},
	})
	require.NoError(t, err)
	require.Equal(t, []string{"peers", "agents", "compact"}, plan.Sections)
	require.Equal(t, "agents.defaults.web_search.tavily.api_key", plan.FirstPathIn("agents"))
	require.Equal(t, "", plan.FirstPathIn("lsp"))
	require.Equal(t, 70, plan.Candidate.Compact.AutoCompactPercent)

	require.Len(t, plan.Changes, 3)
	require.Equal(t, run.SettingsChange{
		Path: "peers.claude_code", Before: false, After: false, Unchanged: true,
	}, plan.Changes[0])
	require.Equal(t, run.SettingsChange{
		Path:   "agents.defaults.web_search.tavily.api_key",
		Secret: true,
		Before: run.SettingsSecretState{Set: false},
		After:  run.SettingsSecretState{Set: true},
	}, plan.Changes[1])
	require.Equal(t, run.SettingsChange{
		Path: "compact.auto_compact_percent", Before: appcfg.DefaultAutoCompactPercent, After: 70,
	}, plan.Changes[2])
	raw, err := json.Marshal(plan.Changes)
	require.NoError(t, err)
	require.NotContains(t, string(raw), key, "a change never carries a credential's value")

	// The same credential again is no change at all.
	plan, err = PlanSettingsPatch(plan.Candidate, run.SettingsPatch{
		Secrets: map[string]string{"agents.defaults.web_search.tavily.api_key": key},
	})
	require.NoError(t, err)
	require.Len(t, plan.Changes, 1)
	require.True(t, plan.Changes[0].Unchanged)
}

// Everything a patch may get wrong is refused by name, and nothing is asked or
// written for it: a path that is not a setting, a credential sent as a value,
// an ordinary setting sent as a credential, a value of the wrong shape, and a
// value the loader's own validation turns down.
func TestPlanSettingsPatchRefusesByName(t *testing.T) {
	base := appcfg.Root{}
	const secret = "agents.defaults.web_search.tavily.api_key"
	for name, tc := range map[string]struct {
		patch run.SettingsPatch
		path  string
	}{
		"an unknown path in values": {
			patch: run.SettingsPatch{Values: map[string]json.RawMessage{"no.such.setting": json.RawMessage(`true`)}},
			path:  "no.such.setting",
		},
		"a credential through values": {
			patch: run.SettingsPatch{Values: map[string]json.RawMessage{secret: json.RawMessage(`"x"`)}},
			path:  secret,
		},
		"an unknown path in secrets": {
			patch: run.SettingsPatch{Secrets: map[string]string{"no.such.setting": "x"}},
			path:  "no.such.setting",
		},
		"an ordinary setting through secrets": {
			patch: run.SettingsPatch{Secrets: map[string]string{"compact.auto_compact_percent": "70"}},
			path:  "compact.auto_compact_percent",
		},
	} {
		_, err := PlanSettingsPatch(base, tc.patch)
		var refusal *SettingsRefusal
		require.ErrorAs(t, err, &refusal, name)
		require.Equal(t, tc.path, refusal.Path, name)
		require.Equal(t, refusal.Message, err.Error(), "the refusal's text is its message")
	}

	_, err := PlanSettingsPatch(base, run.SettingsPatch{
		Values: map[string]json.RawMessage{"compact.auto_compact_percent": json.RawMessage(`"seventy"`)},
	})
	var refusal *SettingsRefusal
	require.ErrorAs(t, err, &refusal)
	require.Equal(t, "compact.auto_compact_percent", refusal.Path)
	require.Contains(t, refusal.Message, "取值格式不正确")

	// 30 seconds is neither "never exit" (0) nor inside 60–86400.
	_, err = PlanSettingsPatch(base, run.SettingsPatch{
		Values: map[string]json.RawMessage{"lsp.idle_timeout": json.RawMessage(`30`)},
	})
	require.ErrorAs(t, err, &refusal)
	require.Equal(t, "lsp.idle_timeout", refusal.Path)
	require.Contains(t, refusal.Message, "取值不在允许范围内")
}

// A credential left blank leaves the stored one alone (plan 191 §0.20): the
// plan touches no section, so nothing is written.
func TestPlanSettingsPatchStoresNothingForABlankCredential(t *testing.T) {
	plan, err := PlanSettingsPatch(appcfg.Root{}, run.SettingsPatch{
		Secrets: map[string]string{"agents.defaults.web_search.tavily.api_key": "  "},
	})
	require.NoError(t, err)
	require.Empty(t, plan.Sections)
	require.Empty(t, plan.Changes)
}

// settingsAdminForTest is the port over a store in a temporary home, built the
// way the gateway's settings tests build theirs.
func settingsAdminForTest(t *testing.T) settingsAdmin {
	t.Helper()
	home := t.TempDir()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	cfgPath := filepath.Join(home, "forebrain.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte("gateway:\n  http_addr: 127.0.0.1:6060\n"), 0o600))
	InstallConfigSectionValidator(cfgPath, db)
	t.Cleanup(func() { state.SetSectionValidator(nil) })
	env := (&Environment{Root: home, ConfigPath: cfgPath, SQL: db, Deps: &run.Deps{Home: home}}).WithDepsConfig(&appcfg.Root{})
	return settingsAdmin{env: env}
}

// The port the tools use is the store: a read answers the catalog and the
// stored values with a credential only as set or not set — not even its last
// four characters — and a write lands in fb_config for the next read.
func TestSettingsAdminReadsAndWritesThroughTheStore(t *testing.T) {
	ctx := context.Background()
	admin := settingsAdminForTest(t)

	snapshot, err := admin.Read(ctx)
	require.NoError(t, err)
	require.Len(t, snapshot.Entries, len(settingsOrder))
	// The composed configuration already carries the defaults the loader
	// applies, so the test reads the starting value instead of assuming one.
	before := snapshot.Values["compact.auto_compact_percent"]
	raw, err := json.Marshal(snapshot)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "last4", "a tool's read learns only whether a credential is set")

	patch := run.SettingsPatch{
		Values: map[string]json.RawMessage{"compact.auto_compact_percent": json.RawMessage(`70`)},
	}
	changes, err := admin.Plan(ctx, patch)
	require.NoError(t, err)
	require.Equal(t, []run.SettingsChange{{Path: "compact.auto_compact_percent", Before: before, After: 70}}, changes)
	require.Equal(t, before, snapshot.Values["compact.auto_compact_percent"], "planning wrote nothing")

	require.NoError(t, admin.Apply(ctx, patch))
	snapshot, err = admin.Read(ctx)
	require.NoError(t, err)
	require.Equal(t, 70, snapshot.Values["compact.auto_compact_percent"])

	// The refused patch is an error on every side of the port, and the stored
	// value is the one the last good write left.
	refused := run.SettingsPatch{
		Values: map[string]json.RawMessage{"lsp.idle_timeout": json.RawMessage(`30`)},
	}
	_, err = admin.Plan(ctx, refused)
	var refusal *SettingsRefusal
	require.ErrorAs(t, err, &refusal)
	require.ErrorAs(t, admin.Apply(ctx, refused), &refusal)
	snapshot, err = admin.Read(ctx)
	require.NoError(t, err)
	require.Equal(t, 70, snapshot.Values["compact.auto_compact_percent"])
}
```
<!-- END FILE: pkg/process/settings_registry_test.go -->


**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestSettingsPathsCoverConfiguration$|TestSettingsCatalog|TestReadSettings|TestPlanSettings|TestSettingsAdmin' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
```

- 7 条 `--- PASS`，最后一行 `ok`。其中 `TestSettingsPathsCoverConfiguration` 是从网关搬过来的那一条。

### Step 7: 把工具接进会话，并立好边界

`pkg/run/runner.go`，两处——`Deps` 加端口字段，`Load` 里注册工具：

**Find**（恰好出现一次）：

```go
	Peers PeerDirectory
```

**Replace with**：

```go
	Peers PeerDirectory
	// Settings is this runtime's port onto Forebrain Harness's own settings
	// (plan 497): what can be set, what it is now, and the validated write.
	// The composition root fills it; pkg/run may not import it.
	Settings SettingsAdmin
```



**Find**（恰好出现一次）：

```go
	a.SetTracer(pickUserTracer(r.userTracer))
```

**Replace with**：

```go
	// The model reads and changes Forebrain Harness's own settings through a
	// port the composition root fills (plan 497). The change asks the user,
	// so an unattended batch conversation is offered neither tool: the same
	// gate the publish has, decided by the project type.
	if r.ProjectType() != state.ProjectTypeBatch {
		_ = RegisterSettingsTools(a, r.tools, r.Deps.Settings, r.fullAccessEnabled)
	}
	a.SetTracer(pickUserTracer(r.userTracer))
```



`pkg/run/permissions.go`——写工具自己负责提问：

**Find**（恰好出现一次）：

```go
		// effect next session. A prompt raised here would carry the call's raw
		// arguments instead, without any of them.
		return true
	default:
		return false
	}
}
```

**Replace with**：

```go
		// effect next session. A prompt raised here would carry the call's raw
		// arguments instead, without any of them.
		return true
	case "forebrain_settings_write":
		// A settings change asks with what the engine computed it would store
		// (settings_tools.go): the change itself, and when it takes effect. A
		// prompt raised here would carry the call's raw arguments instead.
		return true
	default:
		return false
	}
}
```



`pkg/tool/artifacts.go`——写工具只有主代理能用：

**Find**（恰好出现一次）：

```go
// own skill tree, and the approval it needs is the user's — a subagent's
// approval surface is its parent agent, which cannot give one.
func PrimaryOnlyToolName(name string) bool {
	switch strings.TrimSpace(name) {
	case presentFilesToolName, "skill_publish":
```

**Replace with**：

```go
// own skill tree, and the approval it needs is the user's — a subagent's
// approval surface is its parent agent, which cannot give one. Changing
// Forebrain Harness's settings is the user's own write, asked the same way.
func PrimaryOnlyToolName(name string) bool {
	switch strings.TrimSpace(name) {
	case presentFilesToolName, "skill_publish", "forebrain_settings_write":
```



`pkg/safety/engine.go`——读工具在任何预设下都不提问：

**Find**（恰好出现一次）：

```go
// command (pkg/run/capture.go): that question is the sandbox's, not a preset's.
var approvalFreeTools = map[string]struct{}{
	"capture":            {},
	"list_usable_models": {},
```

**Replace with**：

```go
// command (pkg/run/capture.go): that question is the sandbox's, not a preset's.
// The settings read belongs here too (plan 497): it answers the same model
// table and the rest of the install's own configuration, a credential only as
// set or not set.
var approvalFreeTools = map[string]struct{}{
	"capture":            {},
	"forebrain_settings": {},
	"list_usable_models": {},
```



`pkg/process/open.go`——主运行时的注入。项目运行时那份在下一步的文件里，两处都要有，否则项目会话里读不到设置：

**Find**（恰好出现一次）：

```go
	env.deps().Peers = env.peerDirectory()
```

**Replace with**：

```go
	env.deps().Peers = env.peerDirectory()
	// The settings tools' port (plan 497): the registry, the store and the one
	// validated write, all of which the Environment already owns.
	env.deps().Settings = settingsAdmin{env}
```



`pkg/process/runner_pool.go`——每个项目运行时都从基础运行时那里拿同一个端口：

**Find**（恰好出现一次）：

```go
	deps.Peers = baseDeps.Peers
```

**Replace with**：

```go
	deps.Peers = baseDeps.Peers
	deps.Settings = baseDeps.Settings
```



**Verify**：

```bash
gofmt -l pkg/run pkg/tool pkg/safety pkg/process
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1
```

- `gofmt -l` 无输出。
- 第二条 `ok`。它红了说明撞上了架构守卫：原样上报是哪一条，不要为了让它过而去改守卫测试。

### Step 8: 建 `pkg/run/settings_tools_test.go`

新建，写入：

<!-- BEGIN FILE: pkg/run/settings_tools_test.go -->
```go
package run

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// The three settings the fake port knows: a number, a switch, and a credential.
const (
	settingsFakeNumber = "compact.auto_compact_percent"
	settingsFakeBool   = "agents.defaults.enable_subagent"
	settingsFakeSecret = "agents.defaults.web_search.tavily.api_key"
	// settingsFakeStoredKey is what the fake has stored; a test asserts it
	// never reaches an approval.
	settingsFakeStoredKey = "tvly-stored-0123456789"
)

// settingsAdminFake is the port with none of the engine behind it: a catalog, a
// Plan that reads a patch the way the registry would, and a count of the
// writes. The registry's own checks are pkg/process's to test
// (settings_registry_test.go).
type settingsAdminFake struct {
	// refusePath makes a patch that names it refused, as the loader would.
	refusePath string
	applied    []SettingsPatch
}

func (f *settingsAdminFake) Read(context.Context) (SettingsSnapshot, error) {
	return SettingsSnapshot{
		Entries: []SettingsEntry{
			{Path: settingsFakeNumber, Kind: "num", Default: 90, Rule: "50 到 90"},
			{Path: settingsFakeBool, Kind: "bool", Default: false},
			{Path: settingsFakeSecret, Kind: "text", Secret: true},
		},
		Values:  map[string]any{settingsFakeNumber: 90, settingsFakeBool: true},
		Secrets: map[string]bool{settingsFakeSecret: true},
	}, nil
}

func (f *settingsAdminFake) Plan(_ context.Context, patch SettingsPatch) ([]SettingsChange, error) {
	if _, named := patch.Values[f.refusePath]; named {
		return nil, errors.New("path " + f.refusePath + ": 取值不在允许范围内")
	}
	stored := map[string]any{settingsFakeNumber: float64(90), settingsFakeBool: true}
	var changes []SettingsChange
	for _, path := range []string{settingsFakeNumber, settingsFakeBool} {
		raw, named := patch.Values[path]
		if !named {
			continue
		}
		var after any
		if err := json.Unmarshal(raw, &after); err != nil {
			return nil, err
		}
		before, afterText := stored[path], strings.TrimSpace(string(raw))
		beforeText, _ := json.Marshal(before)
		changes = append(changes, SettingsChange{
			Path: path, Before: before, After: after, Unchanged: string(beforeText) == afterText,
		})
	}
	if text, named := patch.Secrets[settingsFakeSecret]; named {
		changes = append(changes, SettingsChange{
			Path: settingsFakeSecret, Secret: true,
			Before: SettingsSecretState{Set: true}, After: SettingsSecretState{Set: true},
			Unchanged: text == settingsFakeStoredKey,
		})
	}
	return changes, nil
}

func (f *settingsAdminFake) Apply(_ context.Context, patch SettingsPatch) error {
	f.applied = append(f.applied, patch)
	return nil
}

// registerSettingsToolsForTest registers both tools over the fake port, with
// the hook and the full-access predicate a test chooses.
func registerSettingsToolsForTest(t *testing.T, admin SettingsAdmin, hook func(ctx context.Context, kind string, payload any) (string, bool, error), fullAccess func(string) bool) (*llm.Tool, *llm.Tool, *tool.State) {
	t.Helper()
	st := tool.NewState()
	if hook != nil {
		st.SetActionHook(hook)
	}
	collector := &toolCollector{}
	if err := RegisterSettingsTools(collector, st, admin, fullAccess); err != nil {
		t.Fatalf("RegisterSettingsTools: %v", err)
	}
	read, write := collector.byName(settingsToolName), collector.byName(settingsWriteToolName)
	if read == nil || write == nil {
		t.Fatalf("the settings tools were not registered: %v", toolNamesForPublishTest(collector.tools))
	}
	return read, write, st
}

// settingsAnsweredHook is a hook that came back with no pending action: the
// question was answered in place, and not with a yes.
type settingsAnsweredHook struct{ asked int }

func (h *settingsAnsweredHook) hook(context.Context, string, any) (string, bool, error) {
	h.asked++
	return "", false, nil
}

// settingsDenyingHook is an operator rule that denied the call.
type settingsDenyingHook struct{}

func (settingsDenyingHook) hook(context.Context, string, any) (string, bool, error) {
	return "", false, errors.New("denied by rule")
}

// The read is the model's map of the configuration: every setting with what it
// accepts, and the stored values — with a credential as set or not set and
// nothing more.
func TestSettingsToolReadsTheCatalogAndTheValues(t *testing.T) {
	read, _, _ := registerSettingsToolsForTest(t, &settingsAdminFake{}, nil, nil)

	exec, err := read.Execute(context.Background(), `{"action":"list","paths":["compact.auto_compact_percent"]}`)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	var listed struct {
		Settings []SettingsEntry `json:"settings"`
	}
	if err := json.Unmarshal([]byte(exec.Result.(string)), &listed); err != nil {
		t.Fatalf("list result is not JSON: %s", exec.Result)
	}
	if len(listed.Settings) != 1 || listed.Settings[0].Path != settingsFakeNumber ||
		listed.Settings[0].Kind != "num" || listed.Settings[0].Rule != "50 到 90" {
		t.Fatalf("list = %+v, want the one setting asked for with its kind and rule", listed.Settings)
	}

	exec, err = read.Execute(context.Background(), `{"action":"get"}`)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	body := exec.Result.(string)
	for _, unwanted := range []string{"last4", settingsFakeStoredKey} {
		if strings.Contains(body, unwanted) {
			t.Fatalf("the read carries %q:\n%s", unwanted, body)
		}
	}
	var got struct {
		Values  map[string]any  `json:"values"`
		Secrets map[string]bool `json:"secrets"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatalf("get result is not JSON: %s", body)
	}
	if got.Values[settingsFakeNumber] != float64(90) || got.Values[settingsFakeBool] != true {
		t.Fatalf("values = %v, want the stored ones", got.Values)
	}
	if !got.Secrets[settingsFakeSecret] {
		t.Fatalf("secrets = %v, want the credential reported as set and nothing else", got.Secrets)
	}

	if _, err := read.Execute(context.Background(), `{"action":"get","paths":["no.such.setting"]}`); err == nil ||
		!strings.Contains(err.Error(), "no setting named") {
		t.Fatalf("a path that is not a setting must be refused by name, got %v", err)
	}
}

// The registration is the two tools and their metadata: the read is read-only
// and safe to run beside others, the change is neither, and neither schema is
// open.
func TestSettingsToolsRegisterWithTheirMeta(t *testing.T) {
	_, _, st := registerSettingsToolsForTest(t, &settingsAdminFake{}, nil, nil)

	readMeta, ok := st.ToolMetaByName(settingsToolName)
	if !ok || !readMeta.ReadOnly || !readMeta.ConcurrencySafe || readMeta.Category != "session" {
		t.Fatalf("read meta = %+v, want a read-only session tool", readMeta)
	}
	writeMeta, ok := st.ToolMetaByName(settingsWriteToolName)
	if !ok || writeMeta.ReadOnly || writeMeta.ConcurrencySafe {
		t.Fatalf("write meta = %+v, want a tool that changes state", writeMeta)
	}
	properties := writeMeta.InputSchema
	if !strings.Contains(string(properties), `"sets"`) || !strings.Contains(string(properties), `"secrets"`) ||
		strings.Contains(string(properties), `"additionalProperties":true`) {
		t.Fatalf("the change's schema is not the closed one the tool needs:\n%s", properties)
	}
}

// The approval is the tool's substance: it lists what would change, computed
// from the stored configuration, and says when the change takes effect.
// Approving it stores exactly that, and the result says when it applies.
func TestSettingsWriteAsksThenStoresOnApproval(t *testing.T) {
	admin := &settingsAdminFake{}
	hook := &approvalRaisingHook{}
	_, write, _ := registerSettingsToolsForTest(t, admin, hook.hook, nil)
	arguments := `{"sets":[{"path":"compact.auto_compact_percent","number":70}]}`

	_, err := write.Execute(context.Background(), arguments)
	var rae *tool.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("err = %v, want the approval gate", err)
	}
	if rae.ActionKind != settingsWriteToolName || rae.ToolName != settingsWriteToolName || rae.ActionID != hook.action {
		t.Fatalf("gate = %+v, want one forebrain_settings_write gate carrying %q", rae, hook.action)
	}
	if hook.kind != settingsWriteToolName {
		t.Fatalf("hook kind = %q, want %s", hook.kind, settingsWriteToolName)
	}
	changes, _ := hook.last["changes"].([]SettingsChange)
	if len(changes) != 1 || changes[0].Path != settingsFakeNumber ||
		changes[0].Before != float64(90) || changes[0].After != float64(70) || changes[0].Unchanged {
		t.Fatalf("the approval lists %+v, want the threshold moving from 90 to 70", changes)
	}
	if !strings.Contains(stringFromTestAny(hook.last["justification"]), "next turn") {
		t.Fatalf("the question does not say when the change takes effect: %v", hook.last["justification"])
	}
	if len(admin.applied) != 0 {
		t.Fatalf("asking stored something: %+v", admin.applied)
	}

	// The approved replay is the same call, answered.
	exec, err := write.Execute(tool.WithApprovedActionID(context.Background(), rae.ActionID), arguments)
	if err != nil {
		t.Fatalf("approved replay: %v", err)
	}
	out := exec.Result.(string)
	if !strings.Contains(out, "Saved "+settingsFakeNumber) || !strings.Contains(out, "next turn") {
		t.Fatalf("result does not name what it saved and when it applies:\n%s", out)
	}
	if hook.called() != 1 {
		t.Fatalf("the hook was asked %d times; the replay must not ask again", hook.called())
	}
	if len(admin.applied) != 1 || string(admin.applied[0].Values[settingsFakeNumber]) != "70" {
		t.Fatalf("stored = %+v, want the threshold set to 70 and nothing else", admin.applied)
	}
}

// A credential reaches the approval as set or not set and nothing else: the
// approval is stored with the pending action and drawn on every surface, so
// its value travels only in the tool's own arguments, back to the store.
func TestSettingsWriteKeepsACredentialOutOfItsApproval(t *testing.T) {
	admin := &settingsAdminFake{}
	hook := &approvalRaisingHook{}
	_, write, _ := registerSettingsToolsForTest(t, admin, hook.hook, nil)
	const key = "sk-live-0123456789abcdef"
	arguments := `{"secrets":[{"path":"` + settingsFakeSecret + `","value":"` + key + `"}]}`

	_, err := write.Execute(context.Background(), arguments)
	var rae *tool.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("err = %v, want the approval gate", err)
	}
	payload, _ := json.Marshal(hook.last)
	for _, secret := range []string{key, settingsFakeStoredKey} {
		if strings.Contains(string(payload), secret) {
			t.Fatalf("the approval carries a credential's value:\n%s", payload)
		}
	}
	changes, _ := hook.last["changes"].([]SettingsChange)
	if len(changes) != 1 || !changes[0].Secret || changes[0].Before != (SettingsSecretState{Set: true}) ||
		changes[0].After != (SettingsSecretState{Set: true}) {
		t.Fatalf("the approval lists %+v, want the credential as set on both sides", changes)
	}

	if _, err := write.Execute(tool.WithApprovedActionID(context.Background(), rae.ActionID), arguments); err != nil {
		t.Fatalf("approved replay: %v", err)
	}
	if len(admin.applied) != 1 || admin.applied[0].Secrets[settingsFakeSecret] != key {
		t.Fatalf("stored = %+v, want the credential the user gave", admin.applied)
	}
}

// A patch the engine refuses is the call's error, and nobody is asked about a
// change that cannot be stored.
func TestSettingsWriteRefusesARefusedPatchBeforeAsking(t *testing.T) {
	admin := &settingsAdminFake{refusePath: settingsFakeNumber}
	hook := &approvalRaisingHook{}
	_, write, _ := registerSettingsToolsForTest(t, admin, hook.hook, nil)

	_, err := write.Execute(context.Background(), `{"sets":[{"path":"compact.auto_compact_percent","number":20}]}`)
	if err == nil || !strings.Contains(err.Error(), settingsFakeNumber) {
		t.Fatalf("a refused value must come back as the error naming the setting, got %v", err)
	}
	if hook.called() != 0 {
		t.Fatalf("the hook was asked %d times; a refused change is never asked about", hook.called())
	}
	if len(admin.applied) != 0 {
		t.Fatalf("a refused change stored something: %+v", admin.applied)
	}
}

// A change nobody approved is not made: no hook at all, a hook that came back
// without a pending action, and a rule that denied the call each end the call
// with nothing written.
func TestSettingsWriteWritesNothingWithoutAnApproval(t *testing.T) {
	arguments := `{"sets":[{"path":"agents.defaults.enable_subagent","bool":false}]}`

	// A session with no one to ask.
	noHook := &settingsAdminFake{}
	_, write, _ := registerSettingsToolsForTest(t, noHook, nil, nil)
	if _, err := write.Execute(context.Background(), arguments); err == nil || !strings.Contains(err.Error(), "approval") {
		t.Fatalf("a session with no one to ask must refuse, got %v", err)
	}
	if len(noHook.applied) != 0 {
		t.Fatalf("stored without anyone to ask: %+v", noHook.applied)
	}

	// A question that was answered, and not with a yes.
	answered := &settingsAnsweredHook{}
	withoutAnswer := &settingsAdminFake{}
	_, write, _ = registerSettingsToolsForTest(t, withoutAnswer, answered.hook, nil)
	if _, err := write.Execute(context.Background(), arguments); err == nil || !strings.Contains(err.Error(), "none was asked") {
		t.Fatalf("a question that was not answered must refuse, got %v", err)
	}
	if answered.asked != 1 || len(withoutAnswer.applied) != 0 {
		t.Fatalf("asked %d times, stored %+v; want one question and no write", answered.asked, withoutAnswer.applied)
	}

	// A rule that denied the call.
	denied := &settingsAdminFake{}
	_, write, _ = registerSettingsToolsForTest(t, denied, settingsDenyingHook{}.hook, nil)
	if _, err := write.Execute(context.Background(), arguments); err == nil || !strings.Contains(err.Error(), "denied by rule") {
		t.Fatalf("a denied call must come back as denied, got %v", err)
	}
	if len(denied.applied) != 0 {
		t.Fatalf("a denied call stored something: %+v", denied.applied)
	}
}

// Full access never asks anything: that posture is itself the answer, so the
// change is stored without a question — and a rule that denies it still holds.
func TestSettingsWriteProceedsUnderFullAccess(t *testing.T) {
	fullAccess := func(string) bool { return true }
	arguments := `{"sets":[{"path":"agents.defaults.enable_subagent","bool":false}]}`

	admin := &settingsAdminFake{}
	asked := 0
	proceed := func(context.Context, string, any) (string, bool, error) {
		asked++
		return "", false, nil // what actionHook answers under full access
	}
	_, write, _ := registerSettingsToolsForTest(t, admin, proceed, fullAccess)
	exec, err := write.Execute(context.Background(), arguments)
	if err != nil {
		t.Fatalf("full access: %v", err)
	}
	if asked != 1 {
		t.Fatalf("hook consulted %d times, want 1: a deny rule must still be heard", asked)
	}
	if len(admin.applied) != 1 || !strings.Contains(exec.Result.(string), "Saved") {
		t.Fatalf("full access stored %+v, want the one change", admin.applied)
	}

	// With no action service at all, there is nothing to consult.
	withoutHook := &settingsAdminFake{}
	_, write, _ = registerSettingsToolsForTest(t, withoutHook, nil, fullAccess)
	if _, err := write.Execute(context.Background(), arguments); err != nil {
		t.Fatalf("full access with no action service: %v", err)
	}
	if len(withoutHook.applied) != 1 {
		t.Fatalf("stored %+v, want the change made", withoutHook.applied)
	}

	// A rule's denial still holds.
	denied := &settingsAdminFake{}
	_, write, _ = registerSettingsToolsForTest(t, denied, settingsDenyingHook{}.hook, fullAccess)
	if _, err := write.Execute(context.Background(), arguments); err == nil {
		t.Fatal("full access must still honour a rule that denies the call")
	}
	if len(denied.applied) != 0 {
		t.Fatalf("a denied call stored something: %+v", denied.applied)
	}
}

// A change that would change nothing asks nothing and writes nothing: the user
// is not asked to approve the configuration they already have.
func TestSettingsWriteAsksNothingWhenNothingWouldChange(t *testing.T) {
	admin := &settingsAdminFake{}
	hook := &approvalRaisingHook{}
	_, write, _ := registerSettingsToolsForTest(t, admin, hook.hook, nil)

	exec, err := write.Execute(context.Background(), `{"sets":[{"path":"compact.auto_compact_percent","number":90}]}`)
	if err != nil {
		t.Fatalf("a change that changes nothing: %v", err)
	}
	if !strings.Contains(exec.Result.(string), "Nothing to change") {
		t.Fatalf("result does not say nothing changed:\n%s", exec.Result)
	}
	if hook.called() != 0 || len(admin.applied) != 0 {
		t.Fatalf("asked %d times, stored %+v; want neither", hook.called(), admin.applied)
	}
}

// Arguments that name no change are the call's error: two values for one
// setting, no value at all, a credential left empty, and nothing named.
func TestSettingsWriteRefusesArgumentsThatNameNoChange(t *testing.T) {
	admin := &settingsAdminFake{}
	hook := &approvalRaisingHook{}
	_, write, _ := registerSettingsToolsForTest(t, admin, hook.hook, nil)
	for name, arguments := range map[string]string{
		"two values for one setting": `{"sets":[{"path":"compact.auto_compact_percent","number":70,"text":"70"}]}`,
		"no value":                   `{"sets":[{"path":"compact.auto_compact_percent"}]}`,
		"no path":                    `{"sets":[{"number":70}]}`,
		"the same path twice":        `{"sets":[{"path":"compact.auto_compact_percent","number":70},{"path":"compact.auto_compact_percent","number":80}]}`,
		"an empty credential":        `{"secrets":[{"path":"agents.defaults.web_search.tavily.api_key","value":"  "}]}`,
		"nothing named":              `{}`,
	} {
		if _, err := write.Execute(context.Background(), arguments); err == nil {
			t.Fatalf("%s: the call must be refused", name)
		}
	}
	if hook.called() != 0 || len(admin.applied) != 0 {
		t.Fatalf("asked %d times, stored %+v; an argument error is settled before either", hook.called(), admin.applied)
	}
}

// The tool's arguments reach the engine as the patch the settings page sends:
// each value as JSON of its kind, a whole list for a strings setting, and a
// credential left out keeping its stored value.
func TestSettingsWriteArgumentsBecomeThePagesPatch(t *testing.T) {
	patch, err := settingsPatchOf(SettingsWriteInput{Sets: []SettingsSet{
		{Path: " compact.auto_compact_percent ", Number: intPtrForSettingsTest(70)},
		{Path: "agents.defaults.enable_subagent", Bool: boolPtrForSettingsTest(false)},
		{Path: "memories.dedup_enabled", Text: strPtrForSettingsTest("")},
		{Path: "sandbox_workspace_write.writable_roots", Strings: []string{}},
		{Path: "sandbox_workspace_write.network_access", Strings: []string{"/a", "/b"}},
	}})
	if err != nil {
		t.Fatalf("settingsPatchOf: %v", err)
	}
	want := map[string]string{
		"compact.auto_compact_percent":           "70",
		"agents.defaults.enable_subagent":        "false",
		"memories.dedup_enabled":                 `""`,
		"sandbox_workspace_write.writable_roots": "[]",
		"sandbox_workspace_write.network_access": `["/a","/b"]`,
	}
	if len(patch.Values) != len(want) {
		t.Fatalf("patch = %v, want %d values", patch.Values, len(want))
	}
	for path, raw := range want {
		if got := string(patch.Values[path]); got != raw {
			t.Fatalf("%s = %s, want %s", path, got, raw)
		}
	}
	if len(patch.Secrets) != 0 {
		t.Fatalf("secrets = %v, want none", patch.Secrets)
	}
}

// An unattended batch conversation is never offered the tool that asks, or the
// read beside it: same gate as the publish, one that a project type decides.
func TestSettingsToolsAreNotRegisteredForABatchConversation(t *testing.T) {
	cfg := &appcfg.Root{
		LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
			Provider: "openai", Model: "qwen-test", APIKey: "test-key", BaseURL: "http://127.0.0.1:9/v1",
		}),
		Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
			"main": {DefaultModel: "llm-1"},
		}},
	}
	loaded := func(projectType string) map[string]bool {
		deps := &Deps{Home: t.TempDir(), AgentName: "main", ProjectType: projectType, Settings: &settingsAdminFake{}}
		r := &Runner{Deps: deps.WithConfig(cfg)}
		if err := r.Load(); err != nil {
			t.Fatalf("Load(%s): %v", projectType, err)
		}
		names := map[string]bool{}
		for _, entry := range r.LoadedTools() {
			if entry != nil {
				names[entry.Name()] = true
			}
		}
		return names
	}
	if coding := loaded(state.ProjectTypeCoding); !coding[settingsToolName] || !coding[settingsWriteToolName] {
		t.Fatalf("a coding conversation must offer both settings tools; it has %v", coding)
	}
	if batch := loaded(state.ProjectTypeBatch); batch[settingsToolName] || batch[settingsWriteToolName] {
		t.Fatalf("a batch conversation must offer neither settings tool; it has %v", batch)
	}
}

// A subagent never sees the change tool and is refused if it calls it anyway:
// the approval a change needs belongs to the user, and a subagent's approval
// surface is the parent agent.
func TestSettingsWriteIsWithheldFromSubagents(t *testing.T) {
	_, write, st := registerSettingsToolsForTest(t, &settingsAdminFake{}, nil, nil)

	plain, err := llm.NewTool("read_only_probe", "reads", func(context.Context, *struct{}) (string, error) { return "ok", nil })
	if err != nil {
		t.Fatal(err)
	}
	subCtx := tool.WithSubagentRun(context.Background(), true)
	kept := dropSubagentManagementTools(subCtx, []*llm.Tool{write, plain})
	if len(kept) != 1 || kept[0].Name() != "read_only_probe" {
		t.Fatalf("a subagent's tool set kept %v, want only the ordinary tool", toolNamesForPublishTest(kept))
	}
	if err := st.GuardTool(subCtx, settingsWriteToolName); err == nil {
		t.Fatal("GuardTool must refuse a primary-only tool inside a subagent")
	}
}

// The permission middleware leaves the change to the tool's own approval: a
// second gate in front of it would ask a question with nothing in it.
func TestSettingsWriteOwnsItsApprovalProtocol(t *testing.T) {
	if !toolOwnsApprovalProtocol(settingsWriteToolName) {
		t.Fatal("forebrain_settings_write must own its approval protocol")
	}
	if toolOwnsApprovalProtocol(settingsToolName) {
		t.Fatal("the read asks nothing and must not own an approval protocol")
	}
}

func intPtrForSettingsTest(v int) *int       { return &v }
func boolPtrForSettingsTest(v bool) *bool    { return &v }
func strPtrForSettingsTest(v string) *string { return &v }
```
<!-- END FILE: pkg/run/settings_tools_test.go -->


**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1 -run 'TestSettingsTool|TestSettingsWrite' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
```

- 13 条 `--- PASS`，最后一行 `ok`。名单里必须包括 `TestSettingsToolsAreNotRegisteredForABatchConversation` 和 `TestSettingsWriteIsWithheldFromSubagents`——它们靠上一步的接线才跑得通，少一个就是接线漏了。

### Step 9: 终端上的确认卡片

`pkg/tui/overlays.go`，七处。前两处是标题关卡要求的标题：

**Find**（恰好出现一次）：

```go
	"capture":                  captureApprovalTitle,
```

**Replace with**：

```go
	"capture":                  captureApprovalTitle,
	"forebrain_settings":       fixed("Read Forebrain Harness's settings?"),
```



**Find**（恰好出现一次）：

```go
	"list_usable_models":       fixed("List the configured models?"),
```

**Replace with**：

```go
	"forebrain_settings_write": fixed("Change these Forebrain Harness settings?"),
	"list_usable_models":       fixed("List the configured models?"),
```



接下来三处是卡片的标题和正文，每一处都紧挨着已有的 `skill_publish` 分支：

**Find**（恰好出现一次）：

```go
	case isSkillPublishApproval(o.req):
		writeLine("\x1b[1mPublish skill\x1b[0m")
```

**Replace with**：

```go
	case isSkillPublishApproval(o.req):
		writeLine("\x1b[1mPublish skill\x1b[0m")
	case isSettingsChangeApproval(o.req):
		writeLine("\x1b[1mSettings change\x1b[0m")
```



**Find**（恰好出现一次）：

```go
	} else if isSkillPublishApproval(o.req) {
		// The question is about the skill's next version and the note the user
```

**Replace with**：

```go
	} else if isSettingsChangeApproval(o.req) {
		// The question is about what would change, and only the engine's own
		// list of changes says it: the tool's name and its JSON do not.
		for _, line := range approvalSettingsChangeLines(o.req) {
			writeLine("%s", line)
		}
	} else if isSkillPublishApproval(o.req) {
		// The question is about the skill's next version and the note the user
```



**Find**（恰好出现一次）：

```go
		} else if isSkillPublishApproval(o.req) {
			// The same two lines the panel states, then the one fact the
```

**Replace with**：

```go
		} else if isSettingsChangeApproval(o.req) {
			// The changes, then the one fact the reader has to know before
			// answering: the new values are the next turn's, not this one's.
			for _, line := range approvalSettingsChangeLines(o.req) {
				writeLine("%s", line)
			}
			writeLine("It takes effect on the next turn, not this one.")
		} else if isSkillPublishApproval(o.req) {
			// The same two lines the panel states, then the one fact the
```



发布和改设置都不碰 shell、文件和沙箱，卡片上那一行 `Sandbox:` 对它们没有意义：

**Find**（恰好出现一次）：

```go
		// A publish touches no shell, no file and no sandbox: the line would
		// print "n/a (n/a)" under a question that has nothing to do with it.
		if !isSkillPublishApproval(o.req) {
```

**Replace with**：

```go
		// A publish and a settings change touch no shell, no file and no
		// sandbox: the line would print "n/a (n/a)" under a question that has
		// nothing to do with it.
		if !isSkillPublishApproval(o.req) && !isSettingsChangeApproval(o.req) {
```



最后是两个辅助函数，放在 `approvalSkillPublishInput` 后面、`approvalMemoryNoteInput` 前面：

**Find**（恰好出现一次）：

```go
func approvalMemoryNoteInput(req turn.ToolApprovalRequest) (filename, note string, ok bool) {
```

**Replace with**：

```go
// isSettingsChangeApproval reports the gate a settings change rides: the panel
// then lists what would change, never the tool or its arguments.
func isSettingsChangeApproval(req turn.ToolApprovalRequest) bool {
	return strings.EqualFold(strings.TrimSpace(approvalToolName(req)), "forebrain_settings_write")
}

// approvalSettingsChangeLines is what a settings change would store, one line
// per setting: its path, the value now and the value after. A credential is
// set or not set on either side — the payload never carries its value.
func approvalSettingsChangeLines(req turn.ToolApprovalRequest) []string {
	raw := strings.TrimSpace(req.ToolInputJSON)
	if raw == "" {
		return nil
	}
	var input struct {
		Changes []struct {
			Path   string `json:"path"`
			Before any    `json:"before"`
			After  any    `json:"after"`
		} `json:"changes"`
	}
	if err := json.Unmarshal([]byte(raw), &input); err != nil {
		return nil
	}
	lines := make([]string, 0, len(input.Changes))
	for _, change := range input.Changes {
		lines = append(lines, fmt.Sprintf("%s: %s → %s", change.Path,
			approvalSettingsValue(change.Before), approvalSettingsValue(change.After)))
	}
	return lines
}

// approvalSettingsValue draws one side of a change. A credential's side is an
// object saying whether one is set; anything else is the value itself, with a
// long text cut to its first 120 characters.
func approvalSettingsValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return "(unset)"
	case map[string]any:
		if set, ok := typed["set"].(bool); ok {
			if set {
				return "set"
			}
			return "not set"
		}
	case string:
		runes := []rune(typed)
		if len(runes) > 120 {
			return string(runes[:120]) + "…"
		}
		return typed
	case bool:
		return fmt.Sprintf("%t", typed)
	case float64:
		return fmt.Sprintf("%v", typed)
	case []any:
		parts := make([]string, 0, len(typed))
		for _, item := range typed {
			parts = append(parts, approvalSettingsValue(item))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	return fmt.Sprint(value)
}

func approvalMemoryNoteInput(req turn.ToolApprovalRequest) (filename, note string, ok bool) {
```



`pkg/tui/channels.go`——回答之后频道里的一句回执：

**Find**（恰好出现一次）：

```go
	// A publish's gate names the skill and its next version; the generic tail
```

**Replace with**：

```go
	// A settings change's gate lists what would change; the generic tail below
	// would answer with "run <input>" and print the tool's JSON back.
	if isSettingsChangeApproval(req) {
		switch {
		case decision.Approved:
			return "You approved the settings change", true
		case decision.Denied:
			return "You did not approve the settings change", false
		case decision.Cancelled:
			return "You canceled the settings change", false
		}
	}
	// A publish's gate names the skill and its next version; the generic tail
```



`pkg/tui/overlays_test.go`，三处——手维护的名单加两个名字，再加一个测试：

**Find**（恰好出现一次）：

```go
// set (pkg/run: RegisterCaptureTool, RegisterSkillTool,
// RegisterSkillPublishTool, RegisterSubagentTool, registerPeerTools), plus
```

**Replace with**：

```go
// set (pkg/run: RegisterCaptureTool, RegisterSkillTool,
// RegisterSkillPublishTool, RegisterSettingsTools, RegisterSubagentTool,
// registerPeerTools), plus
```



**Find**（恰好出现一次）：

```go
	"lsp", "capture", "skill", "skill_publish",
```

**Replace with**：

```go
	"lsp", "capture", "skill", "skill_publish",
	"forebrain_settings", "forebrain_settings_write",
```



**Find**（恰好出现一次）：

```go
// Every tool the engine registers can park a call on an approval — by
```

**Replace with**：

```go
// A settings change's card lists what would change, a credential as set or not
// set, and nothing of the tool's JSON (plan 497).
func TestSettingsChangeApprovalListsTheChanges(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName: "forebrain_settings_write", PermissionToolName: "forebrain_settings_write",
		ToolInputJSON: `{"changes":[{"path":"compact.auto_compact_percent","before":90,"after":70},` +
			`{"path":"agents.defaults.web_search.tavily.api_key","secret":true,"before":{"set":false},"after":{"set":true}},` +
			`{"path":"sandbox_workspace_write.writable_roots","before":[],"after":["/a","/b"]}],` +
			`"justification":"It takes effect on the next turn, not this one."}`,
	}
	if !isSettingsChangeApproval(req) {
		t.Fatal("the gate is not recognised as a settings change")
	}
	want := []string{
		"compact.auto_compact_percent: 90 → 70",
		"agents.defaults.web_search.tavily.api_key: not set → set",
		"sandbox_workspace_write.writable_roots: [] → [/a, /b]",
	}
	if got := approvalSettingsChangeLines(req); !slices.Equal(got, want) {
		t.Fatalf("lines = %q, want %q", got, want)
	}
	if got := approvalTitle(req); got != "Change these Forebrain Harness settings?" {
		t.Fatalf("title = %q", got)
	}
}

// Every tool the engine registers can park a call on an approval — by
```



**Verify**：

```bash
gofmt -l pkg/tui
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -run 'TestSettingsChangeApproval' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
```

- `gofmt -l` 无输出；第二条 1 条 `--- PASS`。
- `TestEveryBuiltInToolHasAnApprovalTitle` 此时会报 4 条错，全是 `approvalGates.ts words no approval` 和 `approvalText.ts words no approval`——那是下一步和再下一步要补的表。这是预期的，不要去改这个测试。

### Step 10: web 上的确认卡片

`frontend/src/lib/approvalGates.ts`，三处：

**Find**（恰好出现一次）：

```ts
  'skill_publish': (payload) => t('chat.approvalSkillPublishQuestion', { name: argText(payload, 'name') }),
```

**Replace with**：

```ts
  'skill_publish': (payload) => t('chat.approvalSkillPublishQuestion', { name: argText(payload, 'name') }),
  // The settings tools (plan 497): the change's card lists what would move,
  // which the facts below draw from the engine's own list of changes.
  'forebrain_settings': () => t('chat.approvalSettingsQuestion'),
  'forebrain_settings_write': () => t('chat.approvalSettingsWriteQuestion'),
```



**Find**（恰好出现一次）：

```ts
/** A payload key as a label: snake_case and camelCase read as lowercase
```

**Replace with**：

```ts
/** What a settings change would store, one line per setting: the path, the
 *  value now and the value after. A credential is set or not set on either
 *  side — the payload never carries its value (pkg/run/settings_tools.go). */
function settingsChangeFacts(payload: Record<string, unknown>): string[] {
  const changes = Array.isArray(payload.changes) ? payload.changes : []
  const facts: string[] = []
  for (const change of changes) {
    if (!change || typeof change !== 'object') continue
    const { path, before, after } = change as Record<string, unknown>
    facts.push(`${String(path ?? '')}: ${settingsChangeValue(before)} → ${settingsChangeValue(after)}`)
  }
  return facts
}

/** One side of a change: set or not set for a credential, a list with its
 *  items, a text in quotes, and any other value as it is. */
function settingsChangeValue(value: unknown): string {
  if (value === null || value === undefined) return t('chat.approvalSettingsValueUnset')
  if (typeof value === 'object' && !Array.isArray(value)) {
    return (value as Record<string, unknown>).set === true
      ? t('chat.approvalSettingsValueSet')
      : t('chat.approvalSettingsValueNotSet')
  }
  if (Array.isArray(value)) return `[${value.map(settingsChangeValue).join(', ')}]`
  if (typeof value === 'string') return JSON.stringify(value.length > 120 ? `${value.slice(0, 120)}…` : value)
  return String(value)
}

/** A payload key as a label: snake_case and camelCase read as lowercase
```



**Find**（恰好出现一次）：

```ts
    case 'builtin_tool':
      return { family, facts: argumentFacts(payload, agentId) }
```

**Replace with**：

```ts
    case 'builtin_tool': {
      // A settings change carries what it would store, one line per setting
      // (pkg/run/settings_tools.go): the payload's own facts, not its arguments.
      const changes = settingsChangeFacts(payload)
      return { family, facts: changes.length > 0 ? changes : argumentFacts(payload, agentId) }
    }
```



`frontend/src/lib/approvalGates.test.ts`，两处：

**Find**（恰好出现一次）：

```ts
    'subagent_continue', 'subagent_close', 'subagent_wait', 'subagent_status', 'subagent_list', 'apply_patch',
```

**Replace with**：

```ts
    'subagent_continue', 'subagent_close', 'subagent_wait', 'subagent_status', 'subagent_list', 'apply_patch',
    'forebrain_settings', 'forebrain_settings_write',
```



**Find**（恰好出现一次）：

```ts
  it('shows the protected read\'s path and the engine\'s reason, for any reading tool', () => {
```

**Replace with**：

```ts
  it('lists what a settings change would store, a credential as set or not set', () => {
    // The read asks nothing of its own; a rule that makes it ask gets the
    // built-in card with its own question.
    expect(approvalFamily('forebrain_settings', {})).toBe('builtin_tool')
    expect(approvalFamily('forebrain_settings_write', {})).toBe('builtin_tool')
    expect(approvalQuestion('builtin_tool', 'forebrain_settings', {})).toBe('要读取 Forebrain Harness 的设置吗？')
    expect(approvalQuestion('builtin_tool', 'forebrain_settings_write', {})).toBe('要按这些改动修改 Forebrain Harness 的设置吗？')
    // The engine's effect sentence leads, then one line per change — the path,
    // the value now and the value after, a credential as set or not set.
    const facts = approvalFacts('builtin_tool', {
      changes: [
        { path: 'compact.auto_compact_percent', before: 90, after: 70 },
        { path: 'agents.defaults.web_search.tavily.api_key', secret: true, before: { set: false }, after: { set: true } },
        { path: 'lsp.diagnostics.min_severity', before: 'warning', after: 'error' },
        { path: 'sandbox_workspace_write.writable_roots', before: [], after: ['/a', '/b'] },
      ],
      justification: 'It takes effect on the next turn, not this one.',
    })
    expect(facts.facts).toEqual([
      'It takes effect on the next turn, not this one.',
      'compact.auto_compact_percent: 90 → 70',
      'agents.defaults.web_search.tavily.api_key: 未设置 → 已设置',
      'lsp.diagnostics.min_severity: "warning" → "error"',
      'sandbox_workspace_write.writable_roots: [] → ["/a", "/b"]',
    ])
    // A built-in tool with no list of changes keeps its argument facts.
    expect(approvalFacts('builtin_tool', { action: 'list' }).facts.length).toBeGreaterThan(0)
  })

  it('shows the protected read\'s path and the engine\'s reason, for any reading tool', () => {
```



`frontend/src/locales/index.ts`，两处——中文块和英文块必须同时加，英文块的类型是 `Record<keyof typeof zh, string>`：

**Find**（恰好出现一次）：

```ts
  'chat.approvalSkillPublishDecline': '不发布',
```

**Replace with**：

```ts
  'chat.approvalSkillPublishDecline': '不发布',
  'chat.approvalSettingsQuestion': '要读取 Forebrain Harness 的设置吗？',
  'chat.approvalSettingsWriteQuestion': '要按这些改动修改 Forebrain Harness 的设置吗？',
  'chat.approvalSettingsValueSet': '已设置',
  'chat.approvalSettingsValueNotSet': '未设置',
  'chat.approvalSettingsValueUnset': '（空）',
```



**Find**（恰好出现一次）：

```ts
  'chat.approvalSkillPublishDecline': 'Don\'t publish',
```

**Replace with**：

```ts
  'chat.approvalSkillPublishDecline': 'Don\'t publish',
  'chat.approvalSettingsQuestion': 'Read Forebrain Harness\'s settings?',
  'chat.approvalSettingsWriteQuestion': 'Change Forebrain Harness\'s settings as listed?',
  'chat.approvalSettingsValueSet': 'set',
  'chat.approvalSettingsValueNotSet': 'not set',
  'chat.approvalSettingsValueUnset': '(empty)',
```



**Verify**：

```bash
cd frontend && npm run test -- approvalGates && npm run typecheck
```

- 单测全部通过，比改动前多 1 条；类型检查 exit 0。类型检查若报 `src/locales/index.ts` 里缺键，只允许的修法是让两个块的键一致。

### Step 11: VS Code 扩展上的提问

`editors/vscode/src/approvalText.ts`：

**Find**（恰好出现一次）：

```ts
  skill_publish: (payload, l10n) => l10n.t('Forebrain wants to publish {0} as its next version', argText(payload, 'name')),
```

**Replace with**：

```ts
  skill_publish: (payload, l10n) => l10n.t('Forebrain wants to publish {0} as its next version', argText(payload, 'name')),
  forebrain_settings: (_payload, l10n) => l10n.t('Forebrain wants to read its own settings'),
  forebrain_settings_write: (_payload, l10n) => l10n.t('Forebrain wants to change its own settings'),
```



`editors/vscode/src/approvalText.test.ts`：

**Find**（恰好出现一次）：

```ts
    'subagent_continue', 'subagent_close', 'subagent_wait', 'subagent_status', 'subagent_list', 'apply_patch',
```

**Replace with**：

```ts
    'subagent_continue', 'subagent_close', 'subagent_wait', 'subagent_status', 'subagent_list', 'apply_patch',
    'forebrain_settings', 'forebrain_settings_write',
```



`editors/vscode/l10n/bundle.l10n.zh-cn.json`，两处——文件按键的字母序排列，各放在它该在的位置：

**Find**（恰好出现一次）：

```json
  "Forebrain wants to check on that subagent": "Forebrain 要查看那个子智能体的状态",
```

**Replace with**：

```json
  "Forebrain wants to change its own settings": "Forebrain 要修改它自己的设置",
  "Forebrain wants to check on that subagent": "Forebrain 要查看那个子智能体的状态",
```



**Find**（恰好出现一次）：

```json
  "Forebrain wants to read saved output": "Forebrain 要读取已保存的输出",
```

**Replace with**：

```json
  "Forebrain wants to read its own settings": "Forebrain 要读取它自己的设置",
  "Forebrain wants to read saved output": "Forebrain 要读取已保存的输出",
```



**Verify**：

```bash
cd editors/vscode && npm test && npm run typecheck
```

- 两个命令都 exit 0。

### Step 12: 收尾验证

```bash
gofmt -l pkg/process pkg/run pkg/gateway pkg/tui pkg/tool pkg/safety
CGO_ENABLED=1 go vet -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -run 'TestEveryBuiltInToolHasAnApprovalTitle|TestSettingsChangeApproval' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/tool ./pkg/safety ./pkg/architecture -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1
git status --porcelain
ls move_settings_registry.py 2>&1
```

- 第一条无输出；第二条 exit 0。
- 第三条恰好 2 条 `--- PASS`（Step 9 里预期的那 4 条错到这里必须消失）。
- 第四、五条全部 `ok`。
- `git status --porcelain` 只列 Scope 里的路径。
- 最后一条报 `No such file or directory`（脚本已经删掉）。

再做一次反证，确认新测试真的会红：在 `pkg/run/settings_tools.go` 的 `settingsWrite` 里把 `if !change.Unchanged {` 临时改成 `if true {`，跑

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1 -run 'TestSettingsWriteAsksNothingWhenNothingWouldChange'
```

应当 `FAIL`，失败信息以 `a change that changes nothing:` 开头（一个不会改动任何值的变更去要批准了）；改回去之后 `ok`。把两次结果记进 Implementation Status。

## Test plan

自动化之外，这些需要一个人在真实会话里看（本计划干跑没有覆盖，执行者完成后由评审者做）：

1. 编码会话里说“把自动压缩阈值调到 70%”。模型先调 `forebrain_settings`（`action: list`）拿到路径，再调 `forebrain_settings_write`；卡片上是 `compact.auto_compact_percent: 90 → 70` 和一句生效时机。选“是”之后结果说已保存、下一轮生效；下一轮里 `/config` 显示 70。
2. 同一件事选“否”：什么都没写，模型如实转述。
3. 已经是 70 时再说一遍：模型回答“无需修改”，没有卡片。
4. “把 Tavily 的 key 换成 tvly-…”：卡片上是 `agents.defaults.web_search.tavily.api_key: not set → set`（中文界面是“未设置 → 已设置”），整段对话和待办动作里都搜不到这个 key 的明文。
5. 让一个子代理去改设置：它的工具表里没有 `forebrain_settings_write`。
6. 完全访问的会话里改：没有卡片，改动直接生效。
7. web 界面和 VS Code 扩展里各看一次同一张卡片的问法。

## Done criteria

全部必须成立。

- [ ] `grep -c 'settingsOrder' pkg/gateway/api_extra.go` 返回 `0`
- [ ] `grep -c '^func PlanSettingsPatch' pkg/process/settings_registry.go` 返回 `1`；`grep -c '^func SecretLast4 ' pkg/process/settings_registry.go` 返回 `1`
- [ ] `grep -c 'config\.' pkg/process/settings_registry.go` 返回 `0`
- [ ] `wc -l pkg/process/settings_registry_test.go pkg/run/settings_tools.go pkg/run/settings_tools_test.go` 依次是 289、400、519（逐字节照抄所以是精确值）；`pkg/process/settings_registry.go` 是头部 319 行加脚本搬来的 569 行再加分隔的一个空行
- [ ] `grep -c '"forebrain_settings_write"' pkg/run/permissions.go` 返回 `1`；对 `pkg/tool/artifacts.go` 同样返回 `1`
- [ ] `grep -c '"forebrain_settings":' pkg/safety/engine.go pkg/tui/overlays.go frontend/src/lib/approvalGates.ts` 三行都是 `1`
- [ ] Step 5 的网关 `TestSettings*` 全部 PASS，且这些测试的断言没有一行被改（`git diff pkg/gateway/api_extra_test.go` 只有 Step 5 的三处）
- [ ] Step 6 的 7 条、Step 8 的 13 条新测试全部 PASS
- [ ] Step 12 的反证做过：改坏后红，恢复后绿
- [ ] `gofmt -l pkg/process pkg/run pkg/gateway pkg/tui pkg/tool pkg/safety` 无输出
- [ ] `CGO_ENABLED=1 go vet -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui` exit 0
- [ ] `TestEveryBuiltInToolHasAnApprovalTitle` PASS
- [ ] 六个包加 `pkg/architecture` 的全量测试 exit 0；`./...` 全量 exit 0
- [ ] `cd frontend && npm run test -- approvalGates && npm run typecheck` exit 0
- [ ] `cd editors/vscode && npm test && npm run typecheck` exit 0
- [ ] `git status --porcelain` 只列 Scope 里的路径，`move_settings_registry.py` 不在其中
- [ ] `plans/README.md` 的状态行已更新

## STOP conditions

以下任何一条出现，停下并上报，不要自行绕过：

- 漂移检查显示 in-scope 文件在 `4f3cee6c` 之后有改动，而且“现状”一节的摘录、行号或 `patchSettings` 的八个步骤对不上。报告差异；不要按新代码改写内联文本。
- 某个 **Find** 块在文件里出现的次数不是恰好一次。用 `grep -n -F` 确认后原样上报，不要凭印象手工合并。
- Step 3 的脚本打印 `STOP:`。它报告的计数与脚本里写死的期望值不一致，说明登记表在计划写就之后变过——这是需要重新计划的信号，不是把数字改成新值的信号。
- Step 5 之后任何一条网关 `TestSettings*` 失败。设置页的行为没有被保住；**不要修改这些测试**来让它过，上报失败的那一条和它的输出。
- `pkg/architecture` 报任何一条。原样上报是哪条守卫、报了什么。
- `go build ./pkg/gateway` 报 `imported and not used` 之外的编译错误，或 Step 1、2 之后 `pkg/run`、`pkg/process` 之外的包编译失败。
- web 类型检查报 `src/locales/index.ts` 之外地方的错，或者仓库里出现了第三个语言块。
- VS Code 扩展的测试里有比“名字不在表里”更复杂的检查失败（比如要求翻译包与源码逐条对应）。
- 你想改任何一张已有确认卡片的措辞，或在 web 上新增一个 family。
- 你想让子代理或批量会话也能调用写工具，或者想让读工具返回凭据的末四位、让写工具的确认载荷带上凭据的值。这四件事都是本计划明确否决过的。
- 你想动登记表的内容，或顺手把模型服务、MCP、钩子这些也接进来。那是 499。
- 某一步的验证在合理修正一次之后第二次仍然失败。

## Maintenance notes

给落地之后拥有这块代码的人：

- **新增一个内建工具的固定动作现在有四处名单**（本次走完一遍）：`pkg/tui/overlays_test.go` 的 `runRegisteredTools`、`frontend/src/lib/approvalGates.test.ts` 的 `builtIn`、`editors/vscode/src/approvalText.test.ts` 的 `builtIn`，以及三端各自的措辞表。少任何一处，`TestEveryBuiltInToolHasAnApprovalTitle` 或对应的单测会红——它们就是为了拦住“加了一个读作 Allow this call? 的工具”。
- **终端卡片正文有五个按工具名分支的位置**（标题、面板正文、全屏正文、Sandbox 行、频道回执）。再添一种自带正文的关卡时五处都要走一遍，`isSettingsChangeApproval` 可以当模板。
- **载荷的契约是三端共用的**：`changes` 数组里每项的 `path`、`secret`、`before`、`after`。改了字段名不会有编译错误，卡片只是悄悄变成空白——改之前同时看 `approvalSettingsChangeLines`、`settingsChangeFacts` 和 `settingsWrite` 三处。
- **确认载荷会入库**。待办动作连同 `ToolInputJSON` 存在状态库里，所以任何放进 `payload` 的东西都要当作会被持久化、会被画出来对待。凭据的值不进去是靠 `settingsChangeValue` 那一层，不是靠调用方自觉。
- **缓存前缀**：工具表多两项，缓存前缀随之变一次，和每次二进制发布一样，属于预期。
- **改动何时生效**：写入的是 `fb_config`，会话在下一轮开始时通过 `SyncConfigFromDB` 取到新值。已经跑起来的这一轮看到的还是旧值，卡片和工具结果里都说了这一点。
- **和 plan 191 裁定的关系**：设置页那一侧一条都没动。“界面上不出现英文配置键”那条裁定管的是设置页；本计划的确认卡片显示的是英文路径，因为终端面板本身就是英文界面，而 web 的中文名在各界面各自维护。这是已知的一处取舍，见下面第 1 项。
- **明确推迟的后续项**（都不在本仓库的这次改动里）：
  1. 确认卡片上给每个设置项配中文名。可行的做法是让登记表带一列 `label`，从 web 的 `settings.field.*` 抄一份并加一个覆盖率测试；代价是 59 个标签多一份副本。要不要做由 owner 定。
  2. `tokenizers` 那一类设置项（`agents.defaults.token_estimate.tokenizers`）通过工具改。它的值是结构体列表，闭合入参目前表达不了，登记表会拒绝并点名。
  3. “恢复默认”这个动作。`process.SettingsDefault` 已经把每个设置项的默认值暴露出来了，加一个 `reset` 字段就能做。
  4. 模型什么时候该主动调用写工具。工作流程写在技能里（[495](495-forebrain-guide-skill.md) 修订版），系统提示里没有专门的一句话。

## Implementation Status

（执行者完成后填写：提交哈希、Step 5 网关测试的名单、Step 12 反证的两次结果、六个包加 `pkg/architecture` 的结果、`./...` 全量的结果、web 与 VS Code 两条命令的结果。）
