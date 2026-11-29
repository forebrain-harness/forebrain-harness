# 394 — 活动折叠：一轮的过程收成一行（web + VS Code + 子代理视图）

- **Type**: Feature / UI（会话流版式）
- **Priority**: P1
- **Status**: DONE（未提交，owner 手动提交）
- **Owner 裁决**: 2026-11-28「web端和vscode插件必须都要改，web端的活动线UI/UX效果必须按最新的要求设计和改造」；折叠粒度选 **B 整轮折叠**；「原型稿已确认，继续下一步」；「运行中 4 步后面的『写入文件』…是否是冗余信息？是否可以删除」→ 删。

## 0. 设计契约（已确认，1:1 还原）

`docs/plan/WEB_REDESIGN_AND_GATEWAY_ACCESS/activity-fold-preview.html`
回归 `activity-fold-preview.test.cjs`：**92 断言绿、browserErrors []**。

跑法：

```bash
python3 -m http.server 8766 --bind 127.0.0.1 \
  --directory docs/plan/WEB_REDESIGN_AND_GATEWAY_ACCESS   # 后台
PROTOTYPE_SHOTS=1 node docs/plan/WEB_REDESIGN_AND_GATEWAY_ACCESS/activity-fold-preview.test.cjs
# 期望 {"passed":92,"browserErrors":[]}
```

契约要点（逐条对应原型场景）：

1. 一轮 = **折叠头 + 回答**。折叠头就是今天轮尾那条 worked line，搬到轮首当把手；轮尾不再重复画。
2. 头部顺序：20px 印章 → worked 段（label / firstToken / plan / time）→ 步数 → [失败数] → chevron → flex 发丝线。
3. 展开 = 今天的活动线原样：1.5px 竖线、20px 节点、卡片左缩进 32px、gap 10px。竖线从印章中心（x=10）起。
4. 回答 = 本轮**最后一个 assistant 块**，脱离活动线，落左边界满栏宽（web 15px / webview 13.5px 由各自现有排版决定）。
5. 运行中默认展开；收尾自动收起；**读者本轮手动展开过则不自动收起**。
6. 失败数、等待态上浮到折叠头；**活跃审批卡永远在折叠之外**（现有 `blockOnActivityLine` 已保证 live gate 不上线）。
7. 无过程的一轮不画折叠头。
8. 抬头**不写当前工具名**（竖线上转圈那行已经说了，且带路径）。

## 1. Baseline 与 drift check

- BASE：dev `4a9b2a30`（`git log --oneline -1`）。
- **工作区不干净且属他人**：ViewMode 移除（`ViewModeChip.vue`/`useViewMode*`/`lib/viewMode*` 已删，`ThreadView.vue`/`ChatView.vue`/`locales/index.ts` 已改）。本计划**基于当前工作区**实施，保留那些行不动。
- 已 `peer_send` 通知 main / main-2 / 7897 / b087 / 2b22（均 idle，消息被对端 hold）。
- drift check（内容判据，行号漂移不 STOP）：

```bash
grep -c "export function groupActivityRuns" frontend/src/lib/activityRuns.ts        # 1
grep -c "blockOnActivityLine" frontend/src/views/ChatView.vue                        # >=2
grep -c "RunWorkedLine" editors/vscode/webview/src/components/ThreadView.vue         # >=2
```

## 2. Scope

**In**

- `frontend/src/lib/activityRuns.ts`（新增分段函数，旧导出语义不变）
- `frontend/src/lib/activityRuns.test.ts`
- `frontend/src/components/chat/RunWorkedLine.vue`（加 `as` prop + `lead`/`tail` 插槽；默认行为逐字不变）
- `frontend/src/components/chat/ActivityFold.vue`（新建）+ `ActivityFold.test.ts`
- `frontend/src/views/ChatView.vue`（消息块循环接线、轮尾 worked line 吸收）
- `editors/vscode/webview/src/components/ThreadView.vue`（同上）
- `frontend/src/components/chat/SubagentConversation.vue`（同上；`worked` 块吸收进抬头）
- `frontend/src/locales/index.ts`（zh + en 新键）
- 上述三处的 `*.test.ts`

**Out（明确不动）**

- `WorkshopView.vue`：不画活动线，另一套消息渲染。
- `ActivityLine.vue` / `ActivityStep.vue` / `ThinkingCard.vue` / `ToolCallCard.vue`：展开态逐字复用，不改。
- 引擎、网关、`pkg/**`：零改动（纯前端版式）。
- 他人的 ViewMode 移除改动。

## 3. Steps

每步结束后项目仍可用；每步以检查收尾。

1. **分段函数**：`activityRuns.ts` 加 `foldTurnSegments(blocks, onLine)`，返回 `Array<{kind:'fold',runs,steps,failed} | {kind:'answer',block} | {kind:'card',run}>`。末个 assistant 块摘出为 answer；其余在线块按极大连续段合成 fold；离线卡原位保留并切断 fold。
   检查：`pnpm vitest run src/lib/activityRuns.test.ts` 绿。
2. **RunWorkedLine 可当把手**：加 `as`（默认 `div`）与 `lead`/`tail` 插槽；有 `lead` 时不画前导 3px 短横。
   检查：既有 `RunWorkedLine` 相关断言全绿（默认渲染逐字不变）。
3. **ActivityFold.vue**：shadcn `Collapsible`/`CollapsibleTrigger as-child`/`CollapsibleContent`，trigger 用 `RunWorkedLine as="button"`，`#lead`=BrandMark 20px，`#tail`=步数/失败数/ChevronRight。
   检查：`ActivityFold.test.ts` 绿（默认收起、点击展开、aria、失败数、运行态、读者覆盖）。
4. **文案**：`chat.processSteps`、`chat.processFailed`、`chat.processRunning`、`chat.processAwaiting`（zh/en）。
   检查：`pnpm typecheck` 绿。
5. **ChatView 接线**：`activityRunsOf` → `turnSegmentsOf`；fold 包住既有 `ActivityLine` 模板；answer 用 `MessageResponse`；删 `:404` 轮尾 RunWorkedLine。
   检查：`pnpm vitest run src/views/ChatView.test.ts` 绿。
6. **ThreadView 接线**：同 5。
   检查：webview `pnpm vitest run src/components/ThreadView.test.ts` 绿。
7. **SubagentConversation 接线**：同 5，`worked` 块不再单独画线，其数据供抬头。
   检查：`pnpm vitest run src/components/chat/SubagentConversation.test.ts` 绿。
8. **门禁**：`cd frontend && pnpm typecheck && pnpm test`；`cd editors/vscode/webview && pnpm typecheck && pnpm test`。

## 4. 非功能

- **延迟**：分段是 O(blocks) 纯函数，放在 `computed` 里，随现有 `drawnBlocks` 一起缓存；不新增定时器（运行态时钟复用既有 `subagentNow`/runtime 秒tick）。
- **资源**：折叠用 Collapsible 的挂载/卸载，收起时不渲染卡片 DOM，长会话 DOM 反而变小；不新增监听器。
- **鲁棒**：无 assistant 块 / 无在线块 / 空 blocks / 只有离线卡 → 不画折叠头，走原路径；`workedLine.label` 为空时抬头回落步数，绝不渲染空按钮。
- **可维护**：一处视觉（RunWorkedLine）、一处分组（activityRuns）、三处接线；不新造第二套 worked line。
- **可扩展**：分段函数与 `onLine` 谓词解耦，子代理视图的 `letter` 仍按自己的谓词传入。
- **体验**：收起/展开 180ms，`prefers-reduced-motion` 下禁用；键盘可达（原生 button + 焦点环）；读者手动展开优先于自动收起。

## 5. Done criteria

- 三处surface默认态：一轮只有一行折叠头 + 一段回答；轮尾无重复 worked line。
- 展开态与今天逐项一致（竖线/节点/缩进/卡片）。
- 活跃审批卡在折叠外；失败数在抬头。
- 前端与 webview `typecheck` + `test` 全绿。
- 原型回归 92 绿。
- 零 `pkg/**` 改动；零 commit（owner 手动提交）。

## 6. STOP

- 既有测试因**他人未提交改动**而红 → 问对应 agent，不代修。
- 需要改 `ActivityLine`/`ActivityStep`/引擎才能达成 → 停下报告。
- `RunWorkedLine` 默认渲染发生任何可见变化 → 回退该步重做。

## 7. Implementation Status

**2026-11-29 落地完成，零 commit。** 基线 dev `4a9b2a30`，在共享主树实施（他人未提交改动原样保留）。

### 改动文件（12 改 + 2 新建）

- `frontend/src/lib/activityRuns.ts` / `.test.ts`：新增 `foldTurnSegments` + `TurnSegment`/`TurnFoldRules`，旧导出语义逐字不变。
- `frontend/src/components/chat/ActivityFold.vue` / `.test.ts`（新建）：shadcn `Collapsible` + `CollapsibleTrigger as-child` + `CollapsibleContent force-mount`，把手复用 `RunWorkedLine`。
- `frontend/src/components/chat/RunWorkedLine.vue`：加 `as`/`ariaLabel`/`testId` prop 与 `lead`/`tail` 插槽；默认渲染逐字不变（有 `lead` 时不画前导短横）。
- `frontend/src/components/chat/ActivityStep.vue` / `ActivityLine.vue`：节点 20→16px、字形 12→10px、卡片缩进 32→28px、竖线中心 x=10→8。
- `frontend/src/views/ChatView.vue` / `.test.ts`、`editors/vscode/webview/src/components/ThreadView.vue` / `.test.ts`、`frontend/src/components/chat/SubagentConversation.vue` / `.test.ts`：三处接线。
- `frontend/src/locales/index.ts`：`chat.processStepOne` / `chat.processSteps`（zh + en）。
- `frontend/e2e/message-cards.spec.ts`：`headers` 收窄到 `.tool-card` 内，新增 `openTurnFold` 并在读卡的 6 处调用。

### 执行中确立的三条补充裁决

1. **没有过程的一轮保留轮尾 worked line**（`firstFoldIndexOf < 0` / `!hasFoldOf` / stretch 为空）——否则纯内容轮与只有 prompt+worked 的子代理执行会整条丢掉耗时。真机 e2e 与既有单测各抓到一次。
2. **等待批准的轮次必须展开**：`isLive = running || awaiting`。真机 e2e 抓到真缺陷——工具卡上的 `pending-decision-accept` 被收起的折叠挡住，Playwright 判「visible」但点击被折叠头拦截。修后 8/8 绿。
3. **折叠内容 force-mount 常驻**（与设计稿的 `grid-template-rows: 0fr` 一致）：收起是把线收回去，不是把本轮工作丢掉；find-in-page 与重载看到同一份转录。

### owner 中途裁决（已落原型与代码）

- 删「运行中」抬头的当前工具名（竖线上转圈那行已说，且带路径）。
- 删「N 步失败」文案（失败由折叠内的 danger 节点表达）；连带删掉 `isFailed`/`failed` 与两个文案键。
- 活动线图标统一并改小：节点 16px、字形 10px、印章 16px（此前原型里印章被字形规则压成 12px，与 20px 圆节点不齐）。

### 验收证据（全部亲跑）

- `cd frontend && pnpm typecheck` 绿；`pnpm test` **199 files / 1664 tests 全绿**。
- `cd editors/vscode/webview && pnpm typecheck` 绿；`pnpm test` **6 files / 62 tests 全绿**。
- 设计稿回归 **95 断言绿、browserErrors []**（含两主题 WCAG AA、节点列同尺寸、抬头不重复工具名/失败数）。
- **真 gateway e2e**：`FOREBRAIN_E2E_SPEC=e2e/message-cards.spec.ts scripts/acceptance/web_e2e.sh` → **8 passed**。截图 `docs/plan/WEB_REDESIGN_AND_GATEWAY_ACCESS/activity-fold-real-folded.png`（收起）与 `-real-open.png`（展开）。

### 环境备注

首次真机跑因数据卷 100%（剩 947Mi）`go build` 链接失败。按 owner 选择执行 `go clean -cache`（`macos-disk-reclaim` 第 4 步的可再生项），947Mi → 17Gi 后重跑通。未碰 Docker、会话库、workspace。

### 未做

- VS Code 扩展宿主侧真机验收（需装机 VSIX）；webview 组件测试与 typecheck 已绿。
- 未提交、未 push（owner 手动提交）。
