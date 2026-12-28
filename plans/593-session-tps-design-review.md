# 593 当前会话输出速率（tok/s）：三端原型评审与统一定义

- **Generated and delivered by**: qoqo/Kimi-K3.2-Flash@xhigh
- **Review rounds**: 0
- **Last review conclusion**: none

- 基线：`5a43e2ca`（2026-12-27，分支 `dev`）
- 评审对象（三份原型已由 owner 确认）：
  - `plans/593-session-tps-tui-prototype.html`
  - `plans/593-session-tps-web-prototype.html`
  - `plans/593-session-tps-vscode-prototype.html`
- 性质：**设计评审与口径记录，不是交给执行器的实施步骤**。可执行计划见 `plans/594`–`597`（映射与顺序见 §6）；执行者以那些计划文件为准。
- 设计基线：前端设计技能 **Quiet workspace**（克制、无容器、读数即元信息）；三份原型复用各端真实界面结构与 `--forebrain-*` token，并覆盖浅色 / 深色两套主题（2026-12-27 按该基线重做）。
- 结论：原型方向成立。速率由引擎按**一个定义**算一次，作为**可回放的持久事件**下发；三端只渲染，不各自掐表、不各自取整。TUI / Web / VS Code 三端共享同一个数字。

---

## 1. 总结论

三份原型共享的三个边界是对的，应当保留：

1. **引擎算一次，表面只显示**：分子、分母、取整都只在引擎层一处完成；三端拿到的是同一个已取整的读数，UI 不重算、不二次取整。
2. **未算出就不显示**：`llm_ms <= 0` 或 `completion_tokens <= 0` 时没有读数，三端都不显示 `0.0`、不放占位符；窄宽度下让位给 footer 现有内容。
3. **只是读数，不是按钮**：三端都是纯展示文本，不新增点击区域、开关或菜单项。

三端位置已在原型确认：

| 端 | 位置 | 形态 |
|---|---|---|
| TUI | composer footer 右侧，token 预算之前 | `18.4 tok/s  94%/1M`（同一行 dim footer，两个空格分隔，不可点） |
| Web | composer 右侧控件行，`ContextRing` 之前 | `18.4 tok/s`，11.5px、weight 500、`--forebrain-text-2`、tabular-nums、无固定高度、不可点，**无 tooltip / 无提示说明** |
| VS Code | ① webview composer 右侧控件行（同 Web 组件，在 `ContextRing` 之前）；② 原生状态栏 `Forebrain` 项内、`$(pie-chart)` 上下文告警之前 | ① 同 Web（无 tooltip）；② `$(pulse) 18.4 tok/s`，**tooltip 不增行、不改原文案** |

> **2026-12-28 owner 追加裁决（覆盖下文旧 tooltip 表述）**：「用户知道 tok/s 表示什么意思，UI不需要加任何说明文案或提示说明」。故 Web/VS Code webview 读数**去掉 `v-tip` 与「本会话的输出速率」气泡**（不新增 `chat.sessionRateTitle` locale key），VS Code 原生状态栏 **tooltip 不增「输出速率」行**（不改 `bundle.l10n.zh-cn.json`）；唯一展示文案就是 `N.N tok/s`。596/597 与本评审 §3/§5 已同步，原型也已去掉对应 tooltip 片段。

---

## 2. 统一定义（唯一口径）

**当前会话输出速率 = 该会话 run 树（主代理 + 其子代理）中 `LLMMs > 0` 的 run 的 completion tokens 之和 ÷ 这些 run 的模型调用耗时之和，保留一位小数。**

- 公式与取整：`math.Round(float64(completionTokens)*1000/float64(llmMs)*10) / 10`。
- 分子、分母必须来自同一批 run：只有 `LLMMs > 0` 的 run 才计入分子（否则“花了 token 没记时长”的失败 run 会拉高/拉低速率）。该规则已在 `pkg/state/runrt.go:1111-1134` 的 `SessionOutputRate` 中实现，新投影必须复用它背后的同一份 `sessionUsageByRun` 合并，不另写 SQL、不另做分母口径。
- 取整只有一处：`pkg/turn/model.go:1034-1042` 的 `OutputTokensPerSecond`。新 `pkg/state.OutputTokensPerSecond` 成为唯一实现，`turn.OutputTokensPerSecond` 改为委托（`/status`、Web 工作台「输出速率」卡片继续经它得到同一个数字）。
- 覆盖范围：会话 run 树（`sessionUsageByRun` 的递归 CTE 已包含主 run 与所有子 run），所以“主代理 + 子代理的输出合在一起算”。`/status` 与 Web 概览卡已经是这个口径；本次只把它做成**当前会话**的实时读数，不发明第二套公式。
- 无读数条件：`llmMs <= 0 || completionTokens <= 0` → 不得出读数（返回 `ok=false`），三端不显示。取整后恰为 `0.0` 的极小值同样不显示（显示规则见 §5）。
- 刷新时机：每次模型调用落账（attempt ledger 写入一行）后，以及每轮结束（`PublishContextBudget` 同位置）各算一次；按“会话 + 已取整速率”去重，值不变就不重复发事件。**生成过程中显示的是上一次调用结算后的读数**，不按流式增量估算。
- 持久化与回放：新事件 `session_rate_updated` 是**持久事件**（不在 `IsPushOnlyStreamEvent` 名单里），因此随会话事件日志留存；页面刷新、TUI 重开/回放、VS Code 重连都能从最后一条持久事件或 store 投影恢复同一个读数。
- 旧会话：owner 已裁决「旧会话不考虑，按新库设计，不做旧会话迁移、回填、兼容展示」。新事件只由新代码写；没有该事件的旧会话自然没有读数（不显示），不为它们补发或重算展示。

源码证据（现状，均已亲读）：

- `pkg/turn/model.go:1034-1042`：`OutputTokensPerSecond` 现有唯一公式与取整；`:1011` `BuildStatusReport` 与 `:1200-1201` `%.1f tok/s` 已用它。
- `pkg/state/runrt.go:1027-1088`：`sessionUsageByRun` 递归 run 树并优先 attempt 账本；`:1111-1134` `SessionOutputRate` 只累加 `u.LLMMs > 0` 的 run。
- `pkg/run/attempt_ledger.go:201-210`：每次物理模型请求终态落账的唯一写路径；`pkg/run/runner.go:1050-1053` 会话链与压缩摘要链共用同一个 ledger。
- `pkg/gateway/wsevents.go:664-691`：非 push-only 事件自动 `AppendSessionEvent` 后广播，无需改网关；`pkg/gateway/server.go:983-992` 通用 `runEventToWSMessage` 已透传未知类型。
- Web 工作台 `frontend/src/components/workbench/OverviewTab.vue:139-140` 展示 `outputTokensPerSecond.toFixed(1)`；TUI `/status` 走 `turn.BuildStatusReport`。两端与新 footer 读数共享同一公式。

---

## 3. 逐稿结论

| 原型 | 保留 | 落地时的约束 |
|---|---|---|
| `593-session-tps-tui-prototype.html` | 四态（空闲 / 生成中 / 无读数 / 子代理）；21px 行网格终端；footer 右侧 `rate + 两空格 + 预算`、生成中显示上次结算值、无读数时完全留白、子代理视图不显示 | 只在会话视图（`activeView == ""`）显示；有通知 clip 占据右侧时不显示；宽度不足时速率先让位，不得挤掉原有左半/右半内容 |
| `593-session-tps-web-prototype.html` | 真实侧栏与 composer 控件行（`ContextRing` / `ModelChip` / `EffortChip` / 发送）；`SessionRateReadout` 在 `ContextRing` 之前；浅色与深色；三态（空闲 / 生成中 / 新会话） | 数据来自 `useChatStream` 的 `sessionOutputRate`（live 事件与历史回放都写它）；无读数返回 `null` 不渲染 |
| `593-session-tps-vscode-prototype.html` | 工作台（编辑器 + Forebrain 面板 + 24px 原生状态栏）；webview 与 Web 同组件同位置；原生状态栏 `$(pulse)` 读数在上下文 `$(pie-chart)` 之前；状态栏 tooltip 不含速率行；深色与浅色；三态（空闲 / 运行中 / 新会话） | 原生状态由 host 的 `sessionState` 折叠原始 snake_case 事件；会话重置回到空状态；不改 `l10n`（无新 `l10n.t` 字符串） |

为落实已确认原型，在执行计划中固化这些细则（原型本身已遵守）：

- 文案只用 `%.1f tok/s`（2026-12-28 owner 裁决：用户知道 tok/s 含义，UI 不加任何说明文案或提示说明——无 tooltip、无 hint、无解释句）；不出现公式、token 总数、子代理个数、更新频率等实现细节。
- 不使用中点 `·` 分隔；TUI footer 两段之间用两个空格（现有 footer 约定）。
- 不可点击：Web/VS Code webview 用 `<span>`（不是 `<button>`），TUI 不注册点击区域/回车键。

### 视觉与文案定稿（Quiet workspace）

- **读数即元信息**：不加胶囊、底色、描边或 hover 变色；沿用各端已有文字层级。Web / VS Code webview 共用同一组件样式——`font-size: 11.5px`、`font-weight: 500`、`color: var(--forebrain-text-2)`（浅色 `#475467` / 深色 `#B4BCC7`）、`line-height: 1`、`font-variant-numeric: tabular-nums`、`padding: 0 2px`，**不设固定高度**（Web 的 28px 控件行与 VS Code webview 的 26px chip 行高度都不被撑高）。
- **hover 提示**：**无**（原「本会话的输出速率」tooltip 已于 2026-12-28 被 owner 撤销；不加 `v-tip`、`title` 或任何气泡）。
- **TUI**：读数与上下文预算沿用现有 footer 的 dim 样式，无新配色；`18.4 tok/s` 与 `94%/1M` 之间两个空格；左侧各段仍按 `joinFooterSegments` 单空格连接。
- **VS Code 原生状态栏**：文本顺序 `Forebrain → 待办 → 等待审批 → $(pulse) 18.4 tok/s → $(pie-chart) N%`；tooltip 保持原有各行不变（**不增输出速率行**）。
- **视觉复核（headless Chrome，1280×1200）**：TUI 空闲与生成中、Web 浅色与深色空闲、VS Code 深色空闲 / 浅色空闲 / 深色运行中均已截图复核；复核中把 VS Code 面板从 400px 调到 440px，避免 composer 控件行折行。真实 TUI / 浏览器 / VS Code 界面须在 595/596/597 落地后各自再走查。
- 小数只有一位、只在引擎取整；UI 只做 `toFixed(1)` 显示格式化（对已取整的引擎值等价）。

---

## 4. 被否方案（不要在执行时重新引入）

1. **各端自己按流式 token 计时**：三端会算出三个不同的实时数，且与 `/status`、Web 概览卡不一致；已否。引擎只在引擎侧按已结算的 attempt 计算。
2. **把事件标为 push-only**：页面刷新/重开就没有读数，与“TUI 重开或回放看到同一个数字”的原型说明冲突；已否（必须持久）。
3. **TUI 子代理视图里也显示会话速率**：子代理视图 footer 回答的是该子代理自己的上下文与模型，混入整会话读数会误导归属；原型明确不显示；已否。
4. **无读数时显示 `0.0 tok/s` 或占位符**：会被理解成“模型停住了”，原型明确留白；已否。
5. **把读数做成可点按钮/带菜单**（如点开用量页）：本期只是读数，不新增交互与点击热区；已否。
6. **新增第二套“会话速率”SQL/公式给 footer 用**：必须复用 `sessionUsageByRun` 与唯一取整函数，防止与 `/status` 漂移；已否。
7. **为旧会话回填、重算或补发事件**：owner 明确不考虑旧会话；已否。

---

## 5. 三端展示规则（执行计划必须逐条落实）

### TUI（plan 595）

- 右半 = `rate` 存在且 > 0 时 `18.4 tok/s  94%/1M`（两个空格），否则保持现有 `94%/1M`（或空）。
- 仅在会话视图（`activeView == ""`）且没有通知 clip 时参与；子代理视图、Ctrl+C 退出提示、通知 clip 都不显示速率。
- 适配判定：把 `rate` 拼到 right 前时，只有当 `left 宽 + 3 + 拼接后 right 宽 <= footerMaxWidth`（或 left 为空）才采用；否则完全退回原有 right，保持与无速率时相同的截断行为。
- 数据来源：live 由 `publishRunEvent` 收到 `session_rate_updated` 持久事件经消息→reducer→`EventResult` 更新 Renderer；启动/切换会话/回放结束用 store 的 `SessionRate` 投影重新播种（无条件写入，读取失败时清 0，避免残留上一个会话的读数）。
- 样式：沿用现有 footer 的 dim 样式，不新增颜色、图标或分隔符；`rate` 与预算之间恰为两个空格。

### Web（plan 596）

- `forebrainGatewayRuntime.ts` 的联合类型加 `'session_rate_updated'`；WS 帧与 REST `sessionEvents` 的 payload 都会 camelCase 为 `outputTokensPerSecond`。
- `useChatStream` 暴露 `sessionOutputRate`（`number | null`）；`handleRunEvent` 开头（在子代理路由与 switch 之前）处理该事件：取 `payload.outputTokensPerSecond`，有限且 > 0 才写入，否则忽略；历史回放（`applyObservedEvent(evt, true)`）同样经过 `handleRunEvent`，因此重开页面自然恢复最后一条事件的值；`applySessionReset` 清为 `null`。
- `SessionRateReadout.vue` 在 `ChatView.vue` 与 VS Code webview `ComposerBar.vue` 中均放在 `ContextRing` 之前；无读数不渲染；不可点击；**无 tooltip**。
- 样式按 §3 定稿：`11.5px`、`font-weight: 500`、`color: var(--forebrain-text-2)`、`tabular-nums`、`line-height: 1`、`padding: 0 2px`，不设固定高度；不带 `v-tip`、`title` 或任何说明文案。

### VS Code（plan 597）

- webview 复用 Web 的 `SessionRateReadout` 与 `useChatStream`（`@` 别名指向 `frontend/src`），只加 prop 透传与组件挂载。
- 原生状态栏由 host 的 `sessionState` 折叠原始 snake_case：新增 `sessionOutputRate: number | null`，`reduceRunEvent` 的 `'session_rate_updated'` 读 `payload.output_tokens_per_second`（> 0 才写）；`contextBudgetMarker` 之前插入 `$(pulse) 18.4 tok/s`；**tooltip 不增行、`bundle.l10n.zh-cn.json` 不改**（2026-12-28 owner 裁决）。会话重置（`EMPTY_SESSION_STATE`）回到无读数。
- 状态栏文本顺序与 §3 一致（待办、审批之后，上下文告警之前）；tooltip 各行与现状完全一致；不新增状态栏项，不改其他段。

---

## 6. 计划映射与顺序

| 计划 | 内容 | 依赖 |
|---|---|---|
| `plans/594-engine-session-tps-projection-and-event.md` | `pkg/state` 统一投影与取整；`pkg/event` 持久事件；attempt ledger 落账后与轮末发布（去重） | 无 |
| `plans/595-tui-session-tps-footer.md` | TUI footer 读数、事件映射、启动/切换/回放播种、测试 | 594 |
| `plans/596-web-session-tps-footer.md` | Web `useChatStream` + `SessionRateReadout`（无 tooltip）+ `ChatView` + VS Code webview composer 挂载（复用既有 value 文案 key，无新 i18n） | 594 |
| `plans/597-vscode-session-tps-status-bar.md` | VS Code host `sessionState` + `statusBar` `$(pulse)` 读数（无 tooltip 改动、无 l10n 改动）+ 测试 | 594 |

建议顺序：594 →（595 ∥ 596 ∥ 597）。595/596/597 各自用 `go test` / `pnpm vitest` / `pnpm typecheck` 收口，互不依赖。

---

## 7. 不在本次范围

- `/status`、TUI Overview/usage 页、Web 工作台概览卡、网关 `session-cost` 的既有速率展示（继续经 `turn.OutputTokensPerSecond`，行为不变，只换底层实现）。
- 会话成本 API、配额/计费、导出、历史会话回填。
- 子代理视图内的单独速率、按模型分维度速率、实时流式估算。
- TUI/Web/VS Code 的其他 footer 项与交互（点击区域、键盘绑定、其他 chip 顺序不变）。
