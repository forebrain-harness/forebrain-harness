# 525 — 退役 one-shot 子代理生命周期：所有子代理一律可续跑（always-on）

- **状态**: TODO
- **类别**: 语义变更 / 契约退役（Bug Fix 动机）
- **优先级**: P1 · **工作量**: M · **风险**: MED
- **基线**: dev `470959b3`（524 已 ff-only 合入，peer 确认；起草二轮修订时 HEAD）。**执行基线 = 派发时 dev HEAD**。
- **依赖**: 无阻塞。524 已落地（`470959b3`，生产落点仅 `subagentRecordContext`），串行约束已满足；本计划在 worktree 从派发时 HEAD 建。

## Owner 裁决（逐字）

1. 「上面是隔壁会话的真实transcript，请修改 plan 类型的subagent的语义，将 one-shot 改成 支持续跑」
2. 「将所有只能 OneShot 的subagent类型全部改为支持续跑，确保 forebrain harness 中所有类型的subagent都可以续跑，不存在 one-shot 的subagent类型」
3. 「删除 one-shot 相关的配置项，所有内置子代理类型和用户自定义子代理都可以续跑，都是continuable，always-on语义，不存在配置项，不支持用户将任何子代理包括自定义创建的子代理改成 one-shot」
4. （user_interaction 2026-12-17）文档站**本期同步**。
5. 「tui端、web端和vscode端的子代理continuable/one-shot配置项也全部删掉，删干净，确保用户不可见，不可配」（重复两遍强调）
6. 「发现的已有问题、同类问题、相邻问题必须本期全部修复」（首轮执行报告后送达，覆盖「已有问题报告一行留下」默认；见 §修订轮 1）

**终态**：one-shot 作为生命周期概念从引擎、配置契约、API、TUI、前端、用户文档全部删除；continuable 是 always-on 语义（先例：P5 退役内建 entry 的 Enabled 开关，「A built-in is always on (P5): the entry's switch is retired」，`pkg/run/subagent_catalog.go` `builtinEnabled` 注释）。任何子代理——内建公开四类、系统两类（plan-reviewer/goal-evaluator）、fork、自定义、共享——都能被 `subagent_continue` 续跑，**包括退役前派发的旧记录**。**三端（TUI/web/VS Code）用户不可见、不可配**：配置项从 schema/抽屉/DTO/config 契约整体消失，任何客户端写入该键无效果（裁决 5）。

## Why / 证据与因果链

隔壁会话真实 transcript：主代理对已结束的 plan 子代理调 `subagent_continue`，引擎回
`subagent_type "plan" is one-shot and cannot continue`，主代理只能另派新评审（丢失上下文）。

因果链（已逐段核实；锚点为符号+内容，行号为 `470959b3` 参考，drift 以内容为准）：

1. `pkg/agent/subagent_defs.go` builtins：`explore`/`plan`/`goal-evaluator`/`plan-reviewer` 均 `OneShot: true, Continuable: false`（general-purpose/verification 为 false/true）。
2. 派发时快照进记录：`pkg/run/subagent.go` `prepareSubagentExecutionResolved`（2228-2242 局部变量 ← `def.OneShot`/`def.Continuable` → 2334-2335 `agent.HistoryEntry{OneShot:, Continuable:}`，2440-2441 又写进 `preparedSubagent{oneShot:, continuable:}`——该 struct 372-373 的两字段**只写无读**，是死字段）；`subagent_run` 工具 resp（490-491）带 `"one_shot"`/`"continuable"` 键。
3. 续跑门禁读快照：`continueSubagentExecution` 中 `if record.OneShot && !record.Continuable { return ... "subagent_type %q is one-shot and cannot continue" }`（3658 附近）。
4. 失败建议镜像同一判断：`subagentFailure.continuable()`（4730）→ `advice()`（4736）返回 `subagentOneShotAdvice`；`subagentFailureForModel`（4764）据此在 `subagentWorkKept`/`subagentChangesKept` 间分支。**外审实证**：注入 plan 失败，基线实际得到 `subagentChangesKept + subagentOneShotAdvice`；既有失败文案测试 `TestSubagentRunTellsTheDispatcherHowItsSubagentFailed`（subagent_test.go 2227）用 general-purpose，基线已是目标文案，**不承重**——T5 必须新增 formerly-one-shot 失败用例。
5. 自定义子代理的 one-shot 来自配置：`pkg/config/agents.go` `AgentDefinition.Continuable *bool` / `SubagentConfig.Continuable *bool` → `SubagentCatalog.customDefinition`（`OneShot: !continuable`）→ 同一门禁。

**根因修复 = 删除概念本身**，不是给 plan 单独翻旗标：翻旗标只救新派发，旧记录快照仍被拒，且留下「某些类型 one-shot」的残余语义，违背裁决 2/3。删除门禁后旧记录（含隔壁会话那个 plan task）自然可续跑，无需迁移。

**兼容策略（零 legacy，先例 plan 521E owner 裁决「单人开发/无真实用户/未上线，按新库设计」「不迁移旧行、读不懂直接丢弃」；外审已逐条核实成立）**：
- 旧账本 JSONL 的 `one_shot`/`continuable` 键：`pkg/agent/subagent_history.go` 读取用 `encoding/json` 宽松解码，忽略未知键，记录照常可读、可续跑。
- 旧配置（YAML 文件 / state DB agents 段 JSON）的 `continuable` 键：`pkg/config` 全部 `yaml.Unmarshal` 无 `KnownFields(true)`；state 配置段解码（config_db.go）亦无 `DisallowUnknownFields` → 读时忽略，下次写该段自然丢弃。**不写迁移、不加 normalize 剥离代码。**
- 写路径：primary-agent 写（`decodePrimaryAgentBody`，agents_api.go 578 附近）既有 `DisallowUnknownFields()` 会直接拒绝带 `continuable` 的请求；subagents_api 写路径（`decodeSubagentBody` 680）对未知键本就静默忽略，维持现状，**不新增探针机制**（前端随二进制同版发布，不再发送该键）。

## 范围（只改下列文件；锚点=符号/内容）

### Go 核心（一次原子改完，见步骤 2）
1. `pkg/agent/subagent_defs.go` — 删 `Definition.OneShot`/`Definition.Continuable` 字段；builtins 六个条目删两行旗标（prompt/Description 不动）。
2. `pkg/agent/subagent_history.go` — 删 `HistoryEntry.OneShot`（`json:"one_shot,omitempty"`）/`Continuable`（`json:"continuable,omitempty"`）。**连带形状变化（外审核实无测试/前端钉这两个键）**：`subagent_continue/status/list/wait` resp 的 `"record": record` 直接 marshal HistoryEntry（subagent.go 4360/4398/4426/4452/4457），gateway 历史端点 `[]agent.HistoryEntry`（api_extra.go `ListSubagentHistory` 处）——两键随之消失，属预期。
3. `pkg/run/subagent.go` —
   - `preparedSubagent` struct：删 `oneShot bool`/`continuable bool` 两字段（372-373，只写无读）及 2440-2441 构造赋值。
   - `subagent_run` 工具闭包：删 `oneShot`/`continuable` 局部变量（462-463）、`oneShot = def.OneShot` 等赋值（473-474）、resp map 的 `"one_shot"`/`"continuable"` 两键（490-491）。
   - `prepareSubagentExecutionResolved`：删局部变量（2228-2229）、def 赋值（2241-2242）、entry 构造 `OneShot:`/`Continuable:` 两行（2334-2335）。
   - `continueSubagentExecution`：删 `if record.OneShot && !record.Continuable {...}` 整块（**门禁本体**）。**保留**其余守卫：custom 的 `refuseGoneCustomSubagent`/disabled 检查、`subagentWorktreeMissing`、running 状态等。
   - 失败文案：删常量 `subagentOneShotAdvice`、`subagentChangesKept`；删 `func (f *subagentFailure) continuable()`；`advice()` 只剩 resetsAt 分支（`subagentContinueAdvice [+ subagentResetAdvice]`）；`subagentFailureForModel` 恒写 `subagentWorkKept`。其余常量（`subagentFailedLead`/`subagentWorkKept`/`subagentContinueAdvice`/`subagentResetAdvice`）**逐字保留**（模型面 byte-stable）。
   - `ContinuePlanReviewSubagent` 注释「The plan-reviewer definition is OneShot and Continuable: false, so the model's own subagent_continue still refuses it — this entry point is the only bypass」→ 改写：该入口仍是审批 overlay 的评审轮入口（带 write scope/approval hook、发 PlanReviewStarted）；模型的 `subagent_continue` 现在也接受 reviewer 记录——它复用记录里的 worktree/scratch brief，**不开新评审轮**（不发 PlanReviewStarted，overlay 的 LastPlanReview 按事件读不受扰）；函数行为不变。
4. `pkg/run/runner.go` — `agentCollaborationPromptSuffix`（1464）中 「subagent_run for bounded one-shot execution」→「subagent_run for bounded independent execution」。注意：该常量当前是死代码（唯一引用是 1276 行被注释掉的 `//desc += ...`），改词只为让退役词汇在代码库归零（Done grep）；删除死常量属相邻清理，留 follow-up，不在本期。
5. `pkg/run/subagent_catalog.go` — `customDefinition` 删 `continuable := entry.Continuable == nil || *entry.Continuable` 与 `OneShot:`/`Continuable:` 字段。
6. `pkg/config/agents.go` + `pkg/config/load.go` — agents.go：删两处 `Continuable *bool` 字段及注释（173-174/206-207）；`ValidateAgentSubagents` 内建拒绝条件（450）删 `entry.Continuable != nil` 子句；`SubagentEntryCarriesBody`（481）删同名子句；**定义→entry 转换（106）删 `Continuable: def.Continuable,`**。load.go：`definitionCarriesSubagentBody`（1006）删 `def.Continuable != nil` 子句及 1038「Continuable is judged here.」注释——**carries-body 镜像共四处**（config agents.go / config load.go / TUI config_panel.go / process subagent_migration.go），必须同步。
7. `pkg/process/subagent_migration.go` — 合并构造（192）删 `Continuable: entry.Continuable,`；shell-空判断（275）删 `def.Continuable == nil &&`。
8. `pkg/gateway/agents_api.go` — `primaryAgentWriteRequest` 删 `Continuable *bool`（562）；`carriesSubagentBody()`（573）删 `req.Continuable != nil` 子句；两处写点删 `if req.Continuable != nil { definition.Continuable = req.Continuable }`（663-664）与 `def.Continuable = req.Continuable`（831）。
9. `pkg/gateway/subagents_api.go` — `subagentRow` 删 `Continuable bool`（129）；`builtinSubagentRow`/`customSubagentRow`/`systemSubagentRow`/`sharedSubagentRow` 删 `Continuable:` 赋值（254/273/304/340）；`subagentEntryFrom`（952）/`sharedSubagentEntry`（1322）删 `Continuable: in.Continuable,`。
10. `pkg/tui/config_panel_schema.go` — 删两行 `{Path: "continuable", Label: "Allow continuation", ...}`（492 agent 模板行 + 537 shared 定义 CustomOnly 行）。
11. `pkg/tui/config_panel.go` — definition-carries-body 判断（2162）删 `entry["continuable"] != nil` 子句；`configSubagentOnlyKeys`（3265）删 `"continuable"`。
12. 注释/措辞清理（仅注释与测试消息，行为不动）：`pkg/architecture/cache_test.go`（1010）「the one bypass of its one-shot definition」→ 改写为审批 overlay 的 review-again 入口（write scope + approval hook）；`pkg/tui/overlays.go`（327）「when a continuable previous review exists」→「when a previous review exists」；`pkg/gateway/api_extra_test.go`（10934/11257）两处 「continuable previous review」→「previous review」；`pkg/turn/approval_test.go`（1980/1985/2024）「must not be continuable」/「newest continuable review」→ 去掉 continuable 限定（语义即「最新的可续跑评审」=「最新评审」）。

### 前端与三端不可见/不可配（owner 裁决 5）
13. `frontend/src/components/subagents/SubagentConfigDrawer.vue` — 删整个「运行方式」字段块（`<div class="sa-field">` 含 Label `subagents.fieldMode`、custom Select 与 builtin readonly Input 两分支，92-119）；form 类型删 `continuable: boolean`（336）、默认值删 `continuable: true`（380）、记录读入删 `form.continuable = record.continuable`（570）、提交 payload 删 `continuable: form.continuable`（665）。
14. `frontend/src/lib/api.ts` — subagent 行类型删 `continuable: boolean`（2581）；写 payload 类型删 `continuable?: boolean`（2629）。
15. `frontend/src/locales/index.ts` — 中英各删 `subagents.fieldMode`/`subagents.contRun`/`subagents.contOneShot` 三键（832-856/3577-3601 区域；已 grep 确认仅该 drawer 使用）。

**VS Code 端（起草时全量核实：无配置面，零源码改动）**：`editors/vscode/src`、`editors/vscode/package.json`（contributes 无子代理生命周期设置）、`editors/vscode/webview/src` 扫 continuable/one-shot/Allow continuation/运行方式/完成即结束/可继续/可续派 **零命中**；webview 设置页只有 Account/Models/ProviderLogin/Suggestion，**无 Subagents 配置页**；App.vue 的子代理抽屉是只读记录展示，不读这两个键；`@` 别名指向 `frontend/src`（vite.config.ts:34），共享 locale/组件——13-15 的删除 + gateway DTO/config 字段删除即覆盖该端。webview dist 未跟踪，**须跑 webview 自己的构建** `(cd frontend && pnpm --filter @forebrain/vscode-webview build)`（独立 vite build，outDir dist + emptyOutDir，webview/package.json:9、vite.config.ts:43-54；根 `pnpm build` 只构建根应用，**不会**再生 webview dist——外审 round6 实证当前 dist 仍含旧文案）后旧文案消失（Done 复查 dist）。**「不可配」的最终保证在契约层**：config 字段已删（任何客户端写入该键无效果），primary 写路径拒绝、subagents 写路径忽略（T4 钉住）。TUI 端由 10/11/25 + 原型 17 覆盖；pkg/tui 其余 "continuation" 命中均为审批/goal 续跑概念（无关，不动）。

### 用户文档站（owner 裁决本期同步；嵌套独立 git 仓库，被父仓库 gitignore）
16. `forebrain-harness.github.io/docs/guide/agent-collaboration-modes.md` — 类型表（96-101）删 `Continuable` 列（explore/plan 的 No 即矛盾源），表后补一句「Every subagent — built-in, custom, shared or fork — can be continued with `subagent_continue`.」（**显式含 fork**，避免被读成排除）；`forebrain-harness.github.io/docs/zh/guide/agent-collaboration-modes.md` — 对应中文表（91-96，表头实为「**可续派**」，explore/plan「否」）同改（删「可续派」列+补「所有子代理（含 fork）均可经 subagent_continue 续跑」）。改前全量扫 `grep -rn "one-shot\|Continuable\|continuable\|可续派\|可续跑" forebrain-harness.github.io/docs --include="*.md"`，其余命中一并处理。**嵌套 repo 检查必须用 `git -C forebrain-harness.github.io`**（父仓库 gitignore 它，父仓 diff 恒空）：记录其 HEAD（起草时 `7fd0a2c`）+ `status --porcelain`；**该 repo 现有无关 WIP（docs/config/agents-and-models.md 及 zh 镜像）必须保留不动**；改后跑既有 `(cd forebrain-harness.github.io && npm run docs:build)`（vitepress，缺 node_modules 先 npm install）验证构建。**只改文件；该 repo 的 commit/push 须 owner 另行指令（常设 no-git-commits 规则）。**

### 冻结原型（owner 重新确认冻结对，见 §维护）
17. `plans/config-tui-prototype.html` — agent 模板（118）与 subagent 模板（123）各删 `F('continuable','Allow continuation','bool','A subagent that cannot continue is one-shot.',...)`；删 `templates.subagent.find(f=>f.key==='continuable').customOnly=true;`（131）；FIXTURE（133）中 `code-reviewer`/`repo-auditor` 条目删 `continuable:true`。`plans/config-tui-prototype.test.cjs` 无该行的字面断言，但 **:99 有 `assert(result.checked > 130)` 访问字段数下限**——删行可能使计数跌破阈值。**预授权（外审加强：不得用下调阈值掩盖误删）**：先跑基线记录实测计数 N0；从 html 的 inventory walk 代码推算被删行（两模板行+customOnly+fixture 键）应减少的访问次数 Δ；改后实测 N1，**必须 N1 == N0 − Δ**，并把 :99 改为 `assert.equal(result.checked, N1)`（N1 为实测且差值可解释的常数）；差值对不上 → STOP（可能误删）。该断言修改随新冻结对交 owner 确认；其余断言不得弱化。

### 测试（重写/删除/夹具清理）
18. `pkg/run/subagent_test.go` —
   - `TestContinueSubagentExecutionRejectsOneShotSubtype`（3911 区域，524 合入后行号有漂移，按名定位）→ **替换**为 `TestContinueSubagentExecutionAcceptsEverySubagentType`（T1，承重红→绿）。
   - `TestSubagentModeMatrixContinuationBoundary` → 重写为 plan 记录续跑**被接受**（改名 `TestSubagentModeMatrixContinuationAccepted`），夹具删旗标。
   - `TestContinuePlanReviewSubagentGuardsItsRecords` — 末尾「model's own continuation tool keeps refusing the one-shot reviewer」断言**翻转**为接受（fixedSubagentExecutor 跑通）；三个守卫断言（missing/not a plan review/still running）保留；注释同步。
   - `TestSubagentRunTellsTheDispatcherHowItsSubagentFailed`（2227）— general-purpose 用例**不动**（基线即目标文案）；**新增独立测试 `TestSubagentRunPlanFailureOffersContinuation`**（T5，承重红→绿）。
   - `TestUserCannotStartAnIdleSubagent` — 夹具删 `OneShot:` 计算行，case 名「one-shot explore」→「explore」，注释「one-shot, reserved internal, or fork」→「typed, reserved internal, or fork」（空闲拒绝语义不变，仍全类型拒绝）。
   - 全部 `Continuable: true` / `OneShot: ...` 夹具行删除（起草时约 50 处，含 plan-review 夹具 8988-8989 区域）。
   - 524 新增的 `TestContinuedSubagentDoesNotSeeSubagentTools`（4051）**无 Continuable 键，无需适配**（已核实，外审 finding 1 属实）。
19. `pkg/run/subagent_catalog_test.go` — `catalogTestConfig()` 等夹具删 `Continuable: subagentCatalogTestBool(false)`（helper 仍被 Enabled 使用，保留）；`TestSubagentCatalogCustomDefinitionFields` 的两处生命周期断言（「without continuable must be continuable」/「continuable: false must make the subagent one-shot」）删除；shared「one-shot lifecycle」断言（538-539）同删。**旧键忽略的派发覆盖改为原始配置文档形状**（删字段后结构体字面量无法携带该键）：新增固定名测试 `TestSubagentCatalogIgnoresRetiredLifecycleKey`（**函数名/subtest 名/失败消息不得含退役标识符**，否则被自己的 Done grep 命中——外审 round5；用 "retired lifecycle key" 措辞）——**经真实 loader** `appcfg.ParseRootYAML([]byte(raw))`（load.go 1091：unmarshal+normalize+validateLoadedRoot，与文件加载同 verdict；外审 round6 实证：直接 unmarshal+ResolvePublic 在旧代码下假绿，真实 parser 才拒内建旧键）得到 Root。**三种 entry 各用独立 raw case（三个 subtest），每个 subtest 内各自 `ParseRootYAML → SubagentCatalogFor → ResolvePublic`**——不得共用一次 parse：内建旧键在基线使 parse 报错，共享 parse 会终止整个测试、自定义/共享 sanity 跑不到（外审 round7）。自定义、共享、内建（如 explore 的 pin entry）各带 `continuable: false`，改后三者加载成功且 `ResolvePublic` 可派发。**内建 case 基线必红**：旧 `ValidateAgentSubagents` 拒绝带 `Continuable` 的内建 entry，ParseRootYAML 报错；删字段+删拒绝子句后加载通过。自定义/共享 case 基线即绿（旧键合法），改后仍绿。该 raw 文档夹具是 Done 白名单⑤。注释同步。
20. `pkg/config/agents_test.go` — YAML 夹具 `continuable: false`（436）改为「带该键仍能加载且被忽略」断言（或删键）；内建拒绝 case `{Name: "goal-evaluator", Continuable: BoolPtr(true)}`（649）删；carries-body case `{"continuable", ...}`（896）删。
21. `pkg/gateway/subagents_api_test.go` — 删 `require.True(custom.Continuable)`/`require.False(builtin.Continuable)`/`require.True(shared.Continuable)`（155/163/980）。`pkg/gateway/agents_api_test.go` — **新增**固定名 `TestPrimaryAgentWriteRefusesRetiredLifecycleKey`（名/消息不含退役标识符），沿用 `TestPrimaryAgentCreateSubagentDefinition`（338）的 `crudServer`/`postJSON` 模式：POST `/api/agents/primary`，**合法子代理定义请求体** `{id: 唯一合法名, primary: false, system_prompt: 非空, continuable: false}`（外审 round7：若用默认 primary，`carriesSubagentBody` 本就 400，会假绿；合法体基线实测 expected 400 / actual 200，红成立），断言 `DisallowUnknownFields` 拒绝（400）；请求体字面量是 Done 白名单②（邻近测试约定：测试落在被测文件同名 _test.go）。
22. `pkg/process/subagent_migration_test.go` — registry 夹具保留 `continuable:false`（证明旧键被忽略），删 `require.NotNil(auditor.Continuable)`/`require.False(*auditor.Continuable)`（67-68）；backup-verbatim 断言保留。
23. `pkg/process/config_defaults_test.go` — `zeroIsTheDefault` 删 `agents.goal_evaluator.continuable`/`agents.plan_reviewer.continuable`/`agents.prompt_suggestion.continuable` 三条（56/70/84；字段已不存在，守卫反射不再走到这些叶子）。
24. `pkg/process/run_executor_test.go`（1036 plan-reviewer 夹具）、`pkg/process/process_exit_test.go`（289/973 夹具）— 删 `OneShot:`/`Continuable:` 键。
25. `pkg/tui/config_panel_test.go` — create-form 测试（`TestConfigPanelCreatesASubagentEntry`）：`formPage` finder 由「Allow continuation」改用「Allowed tools」（注意：共享定义保存页也画该行，「create form 独有」说法不成立；该测试的反向扫描在 create-form 页面集内仍定位到表单页，可行），want 列表（3183）删「Allow continuation」，3163 注释同步改写；两处 gone 列表（2983/5667）删「Allow continuation」项。
26. 前端测试 — `SubagentConfigDrawer.test.ts`：删「运行方式」选择测试（pickOption `subagent-mode` '完成即结束' + payload `continuable: false` 断言，~340-365），夹具（31/230）删 `continuable`；`api.test.ts`（281/292）/`SubagentsView.test.ts`（60/78/98/118）/`GlobalSubagentsGroup.test.ts`（32）夹具删 `continuable`。

## 明确不在范围

- `OneShotOnly`（审批建议一次性语义，pkg/safety/turn/gateway/tui/前端 approvalSuggestions，含 `TestApprovalWSDataRestrictsPromptMCPToOneShot`）——同名不同概念，不动。
- `pkg/turn/schedule*`、`pkg/state/cron.go` 的 one-shot 定时语义；`pkg/llm` 与 `pkg/run/memory_llm.go:229`/`compaction.go:211` 注释的 one-shot（辅助调用/一次性 channel）；`pkg/migrate` 会话 continuable；`docs/integration/batch-tasks.md` 的批执行「续跑」；`pkg/process/cron_service_test.go`/`pkg/gateway/run_control_test.go` 的 one-shot 历史注释——均与子代理生命周期无关。
- `subagentRecordContext`（524 已落地的落点）、`ContinuePlanReviewSubagent` 的**行为**（write scope/approval hook 入口保留）、Enabled 开关、office/batch 提示词、`pkg/state` schema（账本是 pkg/agent JSONL，配置段是 JSON 文本，**无 schema 变更，不需要方言矩阵**）。
- 不新增任何守卫/兜底/迁移/兼容层；不新增 API 探针。
- 嵌套文档 repo 的 git 提交/推送（owner 另行指令）；`agentCollaborationPromptSuffix` 死常量删除（follow-up）；外审 worktree `.worktrees/plan-review-2424752644`（评审产物，留 owner 处置，不在本计划清理）。

## 实施步骤（Go 一次原子改完，避免跨包编译断裂）

0. **环境前置（House rules 硬规则；export 不跨工具调用继承——外审 round4 实证）**：ambient `FOREBRAIN_HOME` 指向真实安装（`/Users/doudou/.forebrain`），`pkg/tui` 的 TestMain 不 pin home，裸跑会迁移真实库、写多 GB 备份并卡写锁。**每个 shell 调用是独立进程**，一次 export 不保护后续步骤。步骤 0 只创建并记录 scratch home 路径：
   ```bash
   mktemp -d > "$TMPDIR/forebrain-525-scratch-home"
   ```
   **ENV 前缀（每个含 go 命令的命令块必须在同一 shell 调用内先跑它，再跑 go 命令）**：
   ```bash
   export FOREBRAIN_HOME="$(cat "$TMPDIR/forebrain-525-scratch-home")"
   [ -n "$FOREBRAIN_HOME" ] && [ "$FOREBRAIN_HOME" != "$HOME/.forebrain" ] || { echo "scratch home invalid"; exit 1; }
   export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
   ```
1. **复现（改任何生产代码前）**：先加 T1、T5 与 T4 新测试（T5 固定名 `TestSubagentRunPlanFailureOffersContinuation`；T4 两名 `TestSubagentCatalogIgnoresRetiredLifecycleKey`/`TestPrimaryAgentWriteRefusesRetiredLifecycleKey`；均不引用被删字段/常量，基线可编译）。**同一命令块 = ENV 前缀 + 锚定正则**（外审实证：非锚定/漏名会只跑旧测试）：
   `CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run '^(TestContinueSubagentExecutionAcceptsEverySubagentType|TestSubagentRunPlanFailureOffersContinuation|TestSubagentRunTellsTheDispatcherHowItsSubagentFailed|TestSubagentCatalogIgnoresRetiredLifecycleKey)$' -count=1 -v`
   `CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run '^TestPrimaryAgentWriteRefusesRetiredLifecycleKey$' -count=1 -v`
   → T1 的 explore/plan/系统类型 case、T5、T4 catalog 内建 case（loader 拒绝）、T4 gateway case（基线接受写入） **必须 FAIL**；既有 general-purpose 失败测试与 T4 自定义/共享 case PASS（sanity）。留输出作证据。若承重 case 基线即 PASS → STOP（因果链与源码不符）。
2. **Go 原子步**：文件 1-12 + 测试 18-25 **同一步改完**（config 字段与其全部消费者同批，否则整树不可编译——外审 finding 2）。检查（**每个命令块同块带 ENV 前缀**，不得依赖步骤 0 的 export）：
   `CGO_ENABLED=1 go build -tags fts5 ./...` → exit 0（跨包编译）；
   `CGO_ENABLED=1 go test -tags fts5 ./pkg/agent ./pkg/config ./pkg/run ./pkg/process ./pkg/gateway ./pkg/tui ./pkg/architecture -count=1` → ok，T1/T4/T5 绿。
3. **前端**：文件 13-15 + 测试 26，`(cd frontend && pnpm typecheck && pnpm test)` → 全绿（子 shell，不污染后续 cwd）；`(cd frontend && pnpm --filter @forebrain/vscode-webview build && pnpm --filter @forebrain/vscode-webview test)` → exit 0 + 全绿（webview 独立构建再生 dist，Done#3 的 dist grep 必须在此之后）；再跑触及的 e2e（见 §验证）。
4. **原型**：文件 17；准备环境后跑回归（§验证命令），按实测计数处理 :99 阈值；记录新 html/test 哈希对，**交 owner 重新确认冻结**。
5. **文档站**：文件 16（owner 已裁决本期同步）；改后复扫归零。
6. **全量门禁 + 真机 + 收尾**：§验证全跑；真机 A/B/C 必须 PASS；更新 `plans/README.md` 525 行状态与顶部执行记录（只改 525 自己的行/条目，524 状态由 peer 维护）。

## 测试计划

- **T1（承重，红→绿）** `TestContinueSubagentExecutionAcceptsEverySubagentType`：表驱动覆盖 general-purpose/explore/plan/verification/plan-reviewer/goal-evaluator（typed）+ fork + custom。
  - **红 case（基线必须 FAIL）**：explore/plan 经 `execGeneralSubagent`（内部 `prepareSubagentExecutionResolved` 把 def 旗标写进 record）真实派发；plan-reviewer/goal-evaluator 是保留名，`execGeneralSubagent` 的 `ResolvePublic` 会拒 unknown subagent_type——须按 `RunPlanReviewSubagent` 的模式走 `dispatchSubagent{subtype: ..., resolve: agent.ResolveSubtype, run: ...}`。派发结束后 `continueSubagentExecution` 基线回 one-shot 拒绝。
  - **回归 case（基线即绿，改后仍绿）**：general-purpose/verification/custom 同路径；fork 用既有 fork 夹具模式（`runForkSubagent` 接线：forkLLM+mainCfg+RunRT+Control+`withForkRuntimeSnapshot`）或种子 fork 记录（DefSource "parent"，基线本就可续跑）。
  - **最小夹具（外审已用真实派发复现验证）**：`Factory{Home: t.TempDir(), Owner: &Runner{Deps: (&Deps{Home: home}).WithConfig(subagentsEnabledConfig()), SubagentExecutor: &fixedSubagentExecutor{output: ...}}}`（`subagentsEnabledConfig`  helper 在本文件 520 行）；`Owner.SessionStore` 为 nil 时 `continueSubagentRecord` 走 legacy stitched-prompt 路径可跑通返回 StatusOK。ctx = `toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), "session-1"), "parent-1")`。
  - 断言：续跑无错误、executor 收到 follow-up 消息（`fixedSubagentExecutor.task`）、final 记录 StatusOK。
- **T2（旧记录解锁）** T1 内子测试：向账本**原始 JSONL** 写一条带 `"one_shot":true,"continuable":false` 的旧 plan 记录（绕过结构体，模拟退役前派发；格式照 `subagent_history.go` 的读写实现），续跑必须被接受——证明隔壁会话场景解锁，且未知键解码安全。
- **T3** plan-reviewer 守卫测试末断言翻转：模型的 `subagent_continue` 接受已结束的 reviewer 记录；引擎入口三守卫不变。
- **T4** 旧键加载/派发（**不声称每类单独续跑**——续跑共同路径由 T1 的 custom+内建类型与 T2 旧记录承重，外审 round5 收窄）：`TestSubagentCatalogIgnoresRetiredLifecycleKey` **三个独立 raw subtest**（自定义/共享/内建各带 `continuable:false`），各自经 **`appcfg.ParseRootYAML` 真实 loader** → `ResolvePublic` 可派发（**内建 case 承重红→绿**：基线 loader 拒绝内建旧键；外审 round6 实证直接 unmarshal 会假绿、round7 实证共享 parse 会吞掉 sanity）；`pkg/config/agents_test.go` YAML 旧键加载忽略；**`pkg/gateway/agents_api_test.go` `TestPrimaryAgentWriteRefusesRetiredLifecycleKey`**（承重红→绿：合法子代理定义体 `{id, primary:false, system_prompt 非空, continuable:false}` 基线被接受 200；删字段后既有 `DisallowUnknownFields` 拒绝 400）。
- **命名约束（全体新增/重写测试）**：函数名、subtest 名、失败消息不得含退役标识符（OneShot/Continuable/oneShot/continuable/one_shot）——Done grep 会命中；唯一例外是白名单内的 wire/配置夹具字面量。
- **T5（承重，红→绿）** 失败文案：**独立新测试 `TestSubagentRunPlanFailureOffersContinuation`**（落在 `TestSubagentRunTellsTheDispatcherHowItsSubagentFailed` 旁，同夹具模式）——`newFailingSubagentTools(t)` + `executor.failNext(...)` + `subagent_run` JSON 带 `"subagent_type":"plan"`（或 explore），断言错误文案含 `subagentWorkKept` + `subagentContinueAdvice`（usage-limit 时附 `subagentResetAdvice`）。基线该文案是 `subagentChangesKept + subagentOneShotAdvice` → **FAIL**；删分支后 → PASS。general-purpose 既有用例不动。模型面其余常量逐字不变。
- 回归：空闲子代理拒绝用户消息全类型仍拒绝；`TestSubagentToolsRefuseInsideSubagentRuns` 与 524 的 `TestContinuedSubagentDoesNotSeeSubagentTools` 不动且仍绿；架构测试（fan-out/runnerFields=28/runnerMethods=48）应零变化——本计划不增删 import 与 Runner 方法；`scripts/package-graph.sh` 产物无变化（无包/ import 增删）。

## 验证（真实命令；除注明外 cwd = 仓库根；**每个含 go 命令的命令块必须在同一 shell 调用内带步骤 0 的 ENV 前缀并断言 scratch home——export 不跨工具调用继承；下列整块若分次执行，每块都要带前缀**）

```bash
export FOREBRAIN_HOME="$(cat "$TMPDIR/forebrain-525-scratch-home")"
[ -n "$FOREBRAIN_HOME" ] && [ "$FOREBRAIN_HOME" != "$HOME/.forebrain" ] || { echo "scratch home invalid"; exit 1; }
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins                      # 必须空
CGO_ENABLED=1 go vet -tags fts5 ./...                     # exit 0
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1   # 全 ok
(cd frontend && pnpm typecheck && pnpm test && pnpm build)                     # 全绿
(cd frontend && pnpm --filter @forebrain/vscode-webview build)                # webview 独立构建，再生 dist（根 build 不覆盖它）
(cd frontend && pnpm --filter @forebrain/vscode-webview test)                   # 全绿；Done#3 的 dist grep 须在 build 之后
FOREBRAIN_E2E_SPEC="e2e/subagent-config.spec.ts e2e/subagent-drawer.spec.ts e2e/subagent-cards.spec.ts e2e/subagent-conversation.spec.ts" scripts/acceptance/web_e2e.sh   # 触及面 e2e（record DTO 形状+抽屉改动可达）
```

**原型回归（外审实测：缺 Chromium 会 exit 1；脚本 :44 `page.goto('http://127.0.0.1:8765/config-tui-prototype.html')`，需先起服务）**：
```bash
(cd frontend && pnpm exec playwright install chromium)    # 补 chromium_headless_shell
python3 -m http.server 8765 --directory plans &           # 服务 plans/（用 process 工具起，跑完 kill）
node plans/config-tui-prototype.test.cjs                  # cwd=仓库根；exit 0
```
阈值处理见 §范围 17（N1 == N0 − Δ 且 `assert.equal(result.checked, N1)`，差值对不上 STOP）。

**文档站构建**：`(cd forebrain-harness.github.io && npm run docs:build)`（vitepress；缺 node_modules 先 `npm install`）→ exit 0。

**真机（owner 标准：真机场景必须真机驱动；外审本轮未跑，执行器必须跑）**：用 `run-forebrain` skill 的 fake-provider harness（隔离 HOME + tmux），证据落 `$TMPDIR/forebrain-525-evidence/`：
- 场景 A：主代理 `subagent_run`（subagent_type=plan）→ 结束后 `subagent_continue` 同 task_id → 第二轮真实跑通返回输出。**先用基线二进制驱一遍**记录 one-shot 拒绝（复现），再用新二进制驱（接受）。
- 场景 B：explore 记录续跑被接受（旧 one-shot 类型）。
- 场景 C（三端不可见，裁决 5）：**web** 子代理抽屉无「运行方式」字段、自定义创建/编辑写库成功（`pnpm build` 产物 + 浏览器截图）；**TUI** `/config` 子代理页（内建 pin 页/自定义创建表单/共享定义页）无「Allow continuation」行（run-forebrain harness 截图）；**VS Code** 无配置面——源码/package.json grep 零命中 + webview 构建产物 grep 零命中 + 既有 webview 测试绿（不存在的 UI 无需真机驱动，证据即 grep+构建+测试）。
**A/B/C 任一 BLOCKED → 计划状态 BLOCKED，不得标 DONE**；如实记录原因与须人工补跑项，不得以单测冒充实机。

## Done 判据（机器可查）

1. 上述门禁全绿；T1/T4/T5 基线红→改后绿证据在案；真机 A/B/C PASS。
2. 归零检查**分生产与测试**（外审 round3：T2/T4/迁移/配置夹具刻意保留 legacy 键，不能要求兼容测试数据消失；`TestSchedulerConsumesAOneShotJob` 是定时概念须排除）：
   - **生产代码零命中**：`grep -rn "OneShot\|Continuable\|oneShot\|continuable\|one_shot" pkg/agent pkg/run pkg/config pkg/gateway pkg/tui pkg/process pkg/turn --include="*.go" | grep -v _test.go | grep -v "OneShotOnly\|one_shot_only"` → 0；
   - **测试命中仅限白名单**（legacy-key 兼容夹具，逐条核对）：`grep -rn "OneShot\|Continuable\|oneShot\|continuable\|one_shot" pkg/agent pkg/run pkg/config pkg/gateway pkg/tui pkg/process pkg/turn --include="*_test.go" | grep -v "OneShotOnly\|one_shot_only\|TestApprovalWSDataRestrictsPromptMCPToOneShot\|scheduler_test.go\|schedule_test.go"` 的命中必须全部落在：①subagent_test.go T2 原始 JSONL 的 `"one_shot":true,"continuable":false`；②agents_api_test.go T4 请求体的 `continuable`；③subagent_migration_test.go registry 夹具的 `"continuable":false`；④agents_test.go YAML 夹具的 `continuable: false`（若保留）；⑤subagent_catalog_test.go `TestSubagentCatalogIgnoresRetiredLifecycleKey` 的原始 YAML/JSON 配置文档键（**仅限该测试的 raw 文档，结构体字面量不允许；函数名本身不含退役标识符，故不入 grep**）。白名单外命中 → 未删净。（`one_shot_only` 必须显式排除：approval_test.go:516 是函数体内的 `raw["one_shot_only"]`，函数名过滤罩不住——外审 round4 实证。）
   - `grep -rn "one-shot" pkg/run pkg/agent pkg/architecture --include="*.go" | grep -v "memory_llm.go\|compaction.go"` → 0；
   - `grep -rn "continuable" pkg/gateway pkg/tui pkg/turn --include="*.go" | grep -v _test.go` → 0（生产注释/措辞已清理；测试措辞清理见 §范围 12，T4 请求体除外）。
3. 三端不可见（裁决 5）+ 文档归零：
   - `grep -rn "continuable\|contOneShot\|contRun\|fieldMode" frontend/src` → 0；
   - `grep -rn "Allow continuation\|continuable" pkg/tui --include="*.go"` → 0；`grep -c continuable plans/config-tui-prototype.html` → 0；`grep -c "Allow continuation" plans/config-tui-prototype.html` → 0；
   - `grep -rni "continuable\|one.shot\|allow continuation\|运行方式\|完成即结束\|可继续\|可续派" editors/vscode/src editors/vscode/webview/src editors/vscode/package.json | grep -v "one_shot_only\|OneShotOnly"` → 0（起草时已零命中，执行后复查）；
   - webview 构建再生后 `grep -rl "完成即结束\|Ends when done\|Can continue the conversation" editors/vscode/webview/dist` → 空；
   - `grep -rn "Continuable\|continuable\|one-shot\|可续派\|可续跑" forebrain-harness.github.io/docs --include="*.md"` → 0（中文表头是「可续派」，外审 round3 实证英文 grep 漏检）。
4. diff 仅 §范围 所列文件（+ 本计划/README）；`pkg/state`、`subagentRecordContext`、OneShotOnly 族零改动。drift 检查（执行开始时）：`git log --oneline -1` 记录基线；`git status --porcelain` 确认工作树干净（他人 WIP 须先协调）；`git diff --name-only <基线>..HEAD -- pkg/agent pkg/run pkg/config pkg/gateway pkg/tui pkg/process pkg/turn frontend/src plans/config-tui-prototype.html` 列出漂移文件，再按 §范围 锚点**内容**核对——内容不符 STOP，纯行号漂移不算。**文档站另查**（父仓库 diff 看不到它）：`git -C forebrain-harness.github.io log --oneline -1` + `git -C forebrain-harness.github.io status --porcelain -- docs/guide/agent-collaboration-modes.md docs/zh/guide/agent-collaboration-modes.md`；该 repo 无关 WIP（docs/config/agents-and-models.md 及 zh 镜像）保留不动。
5. `plans/README.md` 525 行状态与顶部执行记录已更新；原型新冻结对哈希已记录待 owner 确认。

## STOP 条件

- 步骤 1 基线不红（因果链不符）；drift 检查发现 §范围 锚点内容缺失/被他人改写；
- 同一验证修复两轮仍红 → 停下报告，不扩 scope；
- 原型计数差值无法用被删行解释（N1 ≠ N0 − Δ）→ STOP，不得下调阈值掩盖；
- 需要改范围外文件（尤其 `subagentRecordContext`、state schema、OneShotOnly）才能完成 → 停下报告；
- 真机 harness 无法驱动 A/B/C → 状态 BLOCKED 并报告，不降级 Done。

## 非功能核对

- **延迟/资源**：纯删除，无新增热路径开销、等待、锁或泄漏；门禁删除使续跑少一次分支。
- **健壮性**：旧账本/旧配置未知键解码安全（外审核实 yaml 无 KnownFields、config_db 与账本均宽松解码）；失败/取消路径文案常量保留；无新等待。
- **可维护性**：一个概念彻底消失，无死字段/死开关/双语义；测试钉住「全类型可续跑 + 旧记录解锁 + 失败文案恒续跑建议」。
- **UX**：抽屉少一个字段，无静默写失败（primary 写路径拒绝退役键）；模型不再收到 one-shot 建议误导另派；用户文档与产品终态一致。
- **权衡**：subagents_api 写路径对退役键静默忽略（维持该路径既有未知键行为）——前端同版发布，无真实用户面影响；如 owner 要求拒绝，另立 follow-up，不在本期加探针。

## 维护 / 评审注意

- 评审重点：T1/T2/T4/T5 承重性（基线红证据）、失败文案分支删除后模型面常量逐字、plan-reviewer 守卫翻转、**carries-body 四处镜像**同步删子句、定义→entry 转换（agents.go 106）删键、`preparedSubagent` 死字段删净。
- **原型冻结对变更**：`plans/config-tui-prototype.html`/`.test.cjs` 哈希对需 owner 重新确认（沿用 2026-11-22/23 冻结流程）；执行结果附新哈希与 N0/N1 计数。
- **文档站是嵌套独立 repo**：文件改动随本计划交付，commit/push 须 owner 另行指令。
- 后续若有人想恢复「一次性子代理」：那是新语义提案，需 owner 裁决，不得以加回旗标方式悄悄复活。
- **评审记录**：①独立冷读（plan subagent，2026-12-17）approve with changes：load.go 第四镜像、Done grep 排除项、T1 函数名/系统类型派发路径、原型阈值、record-marshal 形状、死常量更正、finder 措辞、reviewer 续跑语义——已核实折入。②owner 指定 qoqo/Kimi-K3.1-Pro 外审 approve with changes（6 条）：524 交接失效（已合入 `470959b3`，新测试无 Continuable 键，交接项删除）、Go 步骤合并防编译断裂、`preparedSubagent` 小写死字段+小写 grep、T5 失败路径承重（外审注入 plan 失败实证基线走 one-shot 分支）+T4 落 agents_api_test.go、验证命令 cwd/8765 服务/Chromium/阈值实测、文档站同步（owner 已裁决本期）——全部亲自核实属实并折入。外审复现产物在 `.worktrees/plan-review-2424752644`（`subagent_one_shot_review_test.go`：真实派发续跑红→删门禁绿、失败注入红），留 owner 处置。外审未跑全量门禁/真机/原型成功运行，留给执行器。③qoqo/Kimi-K3.1-Pro 外审 round3（approve with changes，上轮销号）：scratch HOME 前置（House rules + pkg/tui TestMain 不 pin home，已核实）、Done grep 生产/测试白名单分离（T2/T4/迁移/配置兼容夹具刻意保留 legacy 键；TestSchedulerConsumesAOneShotJob 排除）、T5 固定名 + 锚定三名的 -run（外审实跑旧正则漏 T5）、文档站 git -C 检查 + 保留无关 WIP + docs:build + 中文表头「可续派」+ 英文句含 fork、原型阈值改 assert.equal(N0−Δ)——全部亲自核实属实并折入。无新 owner 裁决项（文档同步已于 round2 后裁决）。④qoqo/Kimi-K3.1-Pro 外审 round4（approve with changes，round3 销号）：export 不跨 shell 调用继承（ambient 实测恢复 `/Users/doudou/.forebrain`）→ ENV 前缀同块重复+断言、前端改子 shell；`one_shot_only` 小写正文行穿过函数名过滤 → 生产/测试 grep 均显式排除；catalog 兼容夹具白名单缺口 → 白名单⑤ + 固定名 raw 配置文档测试（删字段后结构体字面量不可携带该键）——全部亲自核实属实并折入。⑤qoqo/Kimi-K3.1-Pro 外审 round5（approve with changes，round4 销号）：测试函数名 `...RetiredContinuableKey` 自身含退役标识符、被自己的 Done 测试 grep 命中而白名单只许 raw 键 → 改名 `TestSubagentCatalogIgnoresRetiredLifecycleKey`（gateway 新测试同改 `TestPrimaryAgentWriteRefusesRetiredLifecycleKey`）+ 全体新测试命名/消息约束；T4 总述与落点不一致 → raw 文档补内建 entry 带旧键 + T4 收窄为「加载/派发」，续跑由 T1/T2 承重——均为计划自洽性问题，已折入。⑥owner 裁决 5（round5 评审期间送达，重复两遍强调）：三端配置项删干净、用户不可见不可配 → 全量扫 editors/vscode（src/package.json/webview/src）零命中、webview 设置页无 Subagents 页、App.vue 抽屉只读记录不读两键、`@` 别名共享 frontend/src；TUI continuation 命中均为审批/goal 概念。VS Code 端零源码改动，保证来自共享 locale/DTO/config 删除 + 构建再生；Done 增三端 grep + dist 复查，真机 C 扩至 TUI 截图与 VS Code 证据。⑦qoqo/Kimi-K3.1-Pro 外审 round6（approve with changes，round5 销号）：catalog raw 测试直接 unmarshal 绕过真实 loader、旧代码下假绿（外审 go run 实证：ResolvePublic 全绿但 ParseRootYAML 拒内建旧键）→ 改经 `appcfg.ParseRootYAML`，内建 case 成承重红→绿，步骤 1 正则扩至四名 + gateway T4 基线红（基线接受写入）；VS Code dist 不由根 `pnpm build` 再生（webview 独立 vite build + emptyOutDir，当前 dist 实测仍含旧文案）→ 步骤 3/验证增 `pnpm --filter @forebrain/vscode-webview build`，dist grep 置其后——均亲自核实属实并折入。⑧qoqo/Kimi-K3.1-Pro 外审 round7（approve with changes，round6 销号）：catalog 单文档共享 parse 与分 case 基线结果矛盾（内建 parse 红会终止整测试）→ 三独立 raw subtest 各自 parse；gateway T4 须合法子代理定义体（默认 primary 本就 400 会假绿；外审合法体实跑基线 expected 400/actual 200）→ 内联请求形状 + crudServer/postJSON 模式锚点；T4 升承重后 Done/步骤 2/评审重点同步 T1/T4/T5——均亲自核实属实并折入。外审 round7 产物在 `.worktrees/plan-review-2146442099`（gateway T4 测试），留 owner 处置。⑨qoqo/Kimi-K3.1-Pro 外审 round8：**approve，no material problems**——round7 三项销号（catalog 分 case 解析、gateway 合法请求体、T4 收尾判据同步），计划与源码行为及既有测试模式一致，无新发现。评审终态：approve。

## 修订轮 1（owner 裁决 6，2026-12-17；首轮执行 COMPLETE 后评审期间送达）

Owner：「发现的已有问题、同类问题、相邻问题必须本期全部修复」。首轮执行（commit `903fb1e5`）报告的已有问题与评审排查发现的相邻问题全部纳入本期，**不再以「预存在」留下**：

A. **`pkg/process` `TestFailedTypedSubagentKeepsWhatItDid` 挂起**（worker_cli_test.go:430；首轮用 `-skip` 排除）。根因（评审核实）：scripted failure 是永久 HTTP 500（worker_cli_test.go:246，可重试传输错误），`5d6fcee9` 后默认 `DefaultNetworkRetryMax=100`+无上限退避（config/agents.go:293），测试 env 未约束重试预算。**修复层＝测试自身配置**：`envWithScriptedLLM` 已有 `extraCfg ...string` 旋钮（worker_cli_test.go:287），给该测试传 `agents.defaults.network_retry_max: 1`（或等价小值）；不得加产品守卫。同类排查：pkg/process 仅 433 一处 `{fail:true}`；pkg/run 的失败 executor 直接返回错误、不经 HTTP 传输重试层，不受影响；全仓扫其他真实 HTTP 永久失败注入并一并修。**全量套件必须不带 `-skip` 全绿**。
B. **web e2e `subagent-drawer.spec.ts` 失败**（首轮 21 passed/1 failed，声称基线同失败）。机制（评审核实）：`scripts/acceptance/fake_provider.py` `serve_subagent_net` 对子代理请求持续 `close_connection`（无响应字节）直到 human 末条文本为 "continue"；100 次重试无上限退避下子代理卡在重试退避（快照 `Retrying in 15s attempt 42/100`），主回合不结束、Send 按钮超时。**须复现并追踪**：用户 "continue" 插话能否打断退避等待、送达下一次尝试。Owner 常设规则（2026-10-05 note）：网络原因中断的子代理**必须支持用户直接对话续跑**——若插话到不了重试中的执行，修在拥有该行为的层（`pkg/llm/retry.go` `retryConfig.waitFor`:135 的退避等待须可被通道排队输入唤醒/取消，或执行在尝试间投递插话）；**不得用加 spec 超时、改 fake provider 行为或 skip 掩盖产品缺口**。若证据显示插话能送达而失败在别处（如主 composer Send 门控），修那个根因。同类：`subagent-conversation.spec.ts` 用同 marker，须仍绿。前后证据（spec 日志、重试快照）在案。
C. **`pkg/architecture/testdata/graph.json` fixture 基线已过期**（评审在 worktree 实测 `scripts/package-graph.sh` 产生 55+/31-，执行器称 2 包 3 边均非本改动）：再生并提交该 fixture（FOREBRAIN.md「Keep the package graph green」规则）；确认增量与本改动无关。
D. **`scripts/acceptance/fake_provider.py` 缺 subagent-continue 模式**（相邻 harness 缺口；首轮用 `$TMPDIR/forebrain-525-evidence/harness/` 私有副本绕过，仓库文件未改）：把该模式**最小移植**进仓库 fake_provider.py，用仓库 harness 重驱真机 A/B 并刷新证据，使场景可被任何人复现。

修订轮验证增量：全量 `go test -tags fts5 ./... -count=1` **无 -skip** 全 ok；e2e 四 spec 全绿；其余 Done 判据原样重跑。范围增量文件：`pkg/process/worker_cli_test.go`、`pkg/llm/retry.go`（若 B 根因在此）及其测试、`pkg/architecture/testdata/graph.json`、`scripts/acceptance/fake_provider.py`、可能触及的 e2e spec/通道唤醒接线——以证据定位为准，仍禁触 `subagentRecordContext`/state schema/OneShotOnly。

## 修订轮 2（owner 裁决 6 延续；轮 1 全量 e2e 发现的 7 个既有失败）

7 个失败逐 spec 诊断为陈旧期望（产品文案/分组已随 f1304aa6/fe70439e 改变）：approval-families 文案、rules-permissions  tab 定位+夹具唯一根（mkdtempSync）、settings-tabs tab/preset 标签、tenant-shell tab 栏、settings-prototype-parity（plans/WEB_REDESIGN_AND_GATEWAY_ACCESS/config-db-settings-preview.html 落后产品 testdata，补齐至字节一致）。**另发现并源码修复一个真实产品 bug**：全量 e2e 的 logs.spec 失败根因＝`frontend/src/lib/logs.ts` `rfc3339()` 剥掉毫秒，last-hour 范围 `to=now` 截到整秒、漏掉同秒后写入的记录；改为 `toISOString()` 保留毫秒（根因修复，无守卫/超时掩盖），logs.test.ts/LogsTab.test.ts 同步。完成判据升级：**全量 web e2e 0 failed**（既有 real-LLM skip 允许）。

## Implementation Status

**VERDICT: APPROVE**（tech lead 评审，2026-12-18；执行器 minimax-mplan-cn/DeepSeek-Flash@max，两轮修订后批准）。

- **Worktree/分支**: `.worktrees/exec-525-retire-one-shot`，分支同名，基线 `470959b3`。**已按 owner 指令 2026-12-18 ff-only 合入 dev `4ffa0307`，worktree 与同名分支已删除；未 push**。
- **Commits**: `903fb1e5` refactor(run): retire the one-shot subagent lifecycle（核心退役，35 文件）；`35666ec8` fix(run): a steer ends a retry wait and the test env follows（修订轮 1：A 测试配置约束重试 / B 重试退避可被插话中断的产品根因修复 / C graph fixture 再生 / D harness subagent-continue 模式，13 文件）；`4ffa0307` fix(web): follow the new approval wording and keep the log range's milliseconds（修订轮 2：7 陈旧 spec 按产品真相更新 + logs.ts 毫秒根因修复 + web 原型 parity，8 文件）。分支累计 **56 文件**（执行器报告误计 49，实际 diff 56，全部在 §范围+两轮修订增量内）。
- **任务状态**: 步骤 0-6 全部 done；T1/T2/T3/T4/T5 全部 done（承重红→绿证据在案）；修订轮 1 A-D done；修订轮 2 7 spec + logs 根因 done。无未完成项。
- **评审亲跑（不采信报告）**: 全量 `CGO_ENABLED=1 go test -tags fts5 ./... -count=1` 无 -skip → **exit 0，45 ok，0 FAIL**（review-go-full.log）；全量 web e2e → **exit 0，225 passed / 1 skipped（既有 real-LLM）/ 0 failed**（review-e2e-full.log，13.1m）；原型回归亲跑 exit 0、browserErrors []；Done 归零 grep 终 HEAD 实测：生产 0 / 测试恰白名单 7 行 / frontend 词边界 0 / TUI 0 / 原型 0 / VS Code 源码+dist 0 / docs 0；scope diff 56 文件全在册；`pkg/state`/`subagentRecordContext`/`OneShotOnly` 零改动；读 B 的 pkg/llm observer + pkg/run InterruptToSend 边界（防紧环/防过度中断三测试）、logs.ts 根因、spec 断言（钉新真相未弱化）；真机证据核验（基线 one-shot 拒绝 / 新二进制 Continued 1 plan task + ROUND2-PLAN / explore 续跑）。
- **偏差与判断**: ①执行器文件数误计（49→56），以 diff 为准，全在 scope。②Done frontend grep `fieldMode` 前缀误匹配既有 `fieldModel`（计划 grep 缺陷），按词边界判定为 0，意图满足。③Playwright 官方下载过慢→curl chrome-headless-shell 入缓存（环境适配）。④docs 软链在 worktree 显示未跟踪（父仓 gitignore 尾斜杠不匹配软链），未提交，符合计划。⑤评审首轮全量跑曾有一个被 tail 截断未能定位的早段包 FAIL，早段包复跑全绿、终轮全量权威绿（负载型 flake，与改动无关）；执行器轮 1 两次负载 flake（pkg/tool TestProcessWaitDeltasCarryTheActionAndCommand、pkg/skill TestPrimeRemoteHeadProbesOncePerRepository）终轮未复现。⑥B 的行为泛化：任何可插话 turn 的重试退避都可被 steer 中断（复用 Esc InterruptToSend 语义），与 owner「网络中断必须支持用户对话续跑」一致，边界测试钉住正常流式/工具执行期间插话仍等下一边界。
- **待 owner 确认（已确认 2026-12-18）**: ①TUI 冻结对 html `a96758e58ef2675e862df8273dead8170daa801878f949bacee520d004ab967a` / test `bd9d1bc3ccf989cfeb2eeca37c1b2389e988b6c9ada49c1716859ae247b9af38`（N0=161、Δ=1、N1=160，:99 改 assert.equal(160)）——**owner 确认冻结**。②web settings 原型 `plans/WEB_REDESIGN_AND_GATEWAY_ACCESS/config-db-settings-preview.html` sha256 `7f931d85fa8d15721d1e93e39253f504566b3b098c65886226e52fbb6a8c36a9`（与产品 testdata 字节一致）——**owner 确认冻结**。③文档站嵌套 repo 两 guide 文件已改**未提交**（commit/push 须 owner 指令；无关 WIP docs/config/agents-and-models.md+zh 保留）。④合并 worktree 分支到 dev——**已 ff-only 合入 dev `4ffa0307`，worktree 与分支已删**。
- **Follow-up（不在本期）**: `agentCollaborationPromptSuffix` 死常量删除（计划已注明）。