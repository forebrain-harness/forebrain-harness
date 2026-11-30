# Plan 414（方向→小实现）: 状态栏显示上下文占用（auto-compact 临近的信号）

> **Drift check（先跑）**：`git status --porcelain -- editors/vscode/src`；有并行会话未提交改动时避让并记一行。

## Status

- **Priority**: P2
- **Effort**: S
- **Risk**: LOW（只读展示）
- **Depends on**: none
- **Category**: direction / feature
- **Planned at**: commit `b9554901`，2026-11-30

## Why this matters（产品价值）

auto-compact 临近是用户需要知道的信号（`plans/403` 刚统一了口径）。面板里能看到（`ContextRing`），离开面板就看不到。状态栏已有「清单 3/7」这类计数，加一个占用百分比是自然的邻居。事件已经在流里，插件却把它丢了。

## 证据（仓库内）

- 事件：`pkg/event/compact_events.go:9` `CompactEventBudgetUpdated = "token_budget_updated"`；负载 `TokenBudgetUpdatedPayload`（`:43-55`）含 `percent_left`/`token_usage`/`context_window`/`auto_compact_threshold`/`agent_id`。
- 发布：`pkg/run/config.go:3108`（回合末主代理）、`pkg/run/subagent.go:1504/3242`（子代理）。
- 面板已有环：`frontend/src/components/chat/ContextRing.vue`（≥80% 变警告色）。
- 插件把事件丢了：`editors/vscode/src/sessionState.ts:121-152` 的 `reduceRunEvent` switch **没有** `token_budget_updated` 分支，走 default 忽略。
- 状态栏只画 runActive/清单/审批：`editors/vscode/src/statusBar.ts:20-42`。

## 设计要点

- `SessionState` 加一个字段（如 `contextBudget: { percentLeft: number; tokenUsage: number; contextWindow: number; autoCompactThreshold: number } | null`），`reduceRunEvent` 消费 `token_budget_updated`。
- 主代理（`agent_id` 空）的预算才展示；子代理的忽略（与面板环同口径）。
- 状态栏：默认只进 tooltip；`percentLeft <= 20`（即已用 ≥80%）时在文本里追加一个占用标记。阈值与措辞由实现者按 `ContextRing` 的 80% 口径对齐。
- 数字口径与面板环一致（同一事件、同一 `percent_left`），避免两处不一致。

## Steps

### Step 1: sessionState 消费事件

- `sessionState.ts`：加字段与 `EMPTY_SESSION_STATE` 默认值（`:65-73`）；`reduceRunEvent`（:121-152）加

  ```ts
  case 'token_budget_updated': {
    const payload = asObject(data.payload);          // 与 plan_updated 同一位置：data.payload
    if (str(payload.agent_id) !== '') return state;  // 子代理的预算各自独立，主字段只听主代理
    return { ...state, contextBudget: {
      percentLeft: num(payload.percent_left),
      tokenUsage: num(payload.token_usage),
      contextWindow: num(payload.context_window),
      autoCompactThreshold: num(payload.auto_compact_threshold),
    } };
  }
  ```

  字段名是 JSON 的 snake_case（`pkg/event/compact_events.go:43-55` 的 tag），`num()`（:89-92）/`str()`（:85-87）已经把「缺字段 → 默认值、绝不抛」这块接好了，照该文件既有约定写。
- `src/sessionState.test.ts`：加用例——事件到达后字段更新；`agent_id` 非空的子代理事件不改主字段；缺字段不抛。

**Verify**：`cd editors/vscode && npm run typecheck && npm test` → 全绿。

### Step 2: 状态栏展示

- `statusBar.ts`：`update` 里按阈值把占用画进 `item.text`（形如 `$(pie)` 或百分比），并把完整数放进 tooltip。文案用 `vscode.l10n.t` 并同步 `l10n/bundle.l10n.zh-cn.json`（`l10n.test.ts` 强制）。

**Verify**：`cd editors/vscode && npm run typecheck && npm test` → 全绿。

### Step 3: 真机验收

面板里把上下文推到 ≥80%（或注入一个大的 `token_budget_updated`），看状态栏出现占用；离开面板仍在。

**Verify**：真机现象写进报告。

## Commands

| 用途 | 命令 | 预期 |
|---|---|---|
| 类型检查 | `cd editors/vscode && npm run typecheck` | exit 0 |
| 测试 | `cd editors/vscode && npm test` | 全 pass |

## Scope

**In scope**：`editors/vscode/src/sessionState.ts`、`src/sessionState.test.ts`、`src/statusBar.ts`、`l10n/bundle.l10n.zh-cn.json`。
**Out of scope**：面板环本身、引擎侧发布逻辑、阈值配置项（先硬编码 80% 口径，除非 owner 要设置）。

## Done criteria

- [ ] `sessionState` 有 `token_budget_updated` 用例（含子代理忽略、缺字段不抛）
- [ ] `npm run typecheck && npm test` 全绿
- [ ] 真机 ≥80% 时状态栏出现占用
- [ ] `plans/README.md` 本计划状态行更新

## STOP conditions

- 事件负载字段与 `ContextRing` 的口径不一致（无法对齐）→ 停下报告。
- 需要改引擎侧发布逻辑 → 停下报告。

## Maintenance notes

- 阈值若将来变成设置项，与 `ContextRing` 共用同一个键。
- 明确推迟：状态栏点击看上下文明细（现在点状态栏是聚焦面板）。
