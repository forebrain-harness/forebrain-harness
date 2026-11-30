# Plan 412（方向/spike）: 每轮自动附带当前选区上下文（editor → agent 注入钩子）

> **性质**：设计/spike 计划，跨 surface（插件侧 + harness 侧）。
>
> **Drift check（先跑）**：`git status --porcelain -- pkg editors/vscode`；有并行会话未提交改动时避让并记一行。

## Status

- **Priority**: P3（方向）
- **Effort**: M
- **Risk**: MED（上下文膨胀与「注入噪声」；钩子落点选错会污染所有 surface）
- **Depends on**: none（与 plans/411 的 editor bridge 可能合并）
- **Category**: direction
- **Planned at**: commit `b9554901`，2026-11-30

## Why this matters（产品价值）

Cursor 式「选中一段 → 直接问」的前提是代理每轮都知道用户此刻在看哪几行。今天选区只在显式命令里发送（`Ctrl+Cmd+K`/右键），且换会话/切文件后上下文丢失。自动注入让面板内的对话也具备「当前关注点」。

## 证据（仓库内）

- `plans/379-vscode-native-integration.md:789` 明文留白：「『每轮自动附带选区上下文』（需 harness 侧上下文注入钩子）」。
- 今天选区只在显式命令里发送：`editors/vscode/src/commands.ts:61-84`（`askAboutSelection` 仅由命令/键位触发）。
- harness 侧无任何编辑器选区钩子：`pkg/run`、`pkg/turn` 里 `selection` 只出现在模型选择（`PrimaryModelSelection` 等），`pkg/assembly`（上下文装配）里没有外部注入点。（`pkg/assembly/engine.go:159` 的 `contextPressureForInjectedContext` 只是给「已经注入的 system prompt」算压力值，不是外部注入的接缝——名字像，别被带走。）
- 上下文装配的既有落点：`pkg/assembly`（canonical payload / planner / rules）。

## 开放问题

1. **注入时机**：每轮开始？还是仅当会话由编辑器命令发起、或最近一次命令带选区？
2. **作用域**：仅 vscode surface，还是所有 surface（TUI/web 无选区概念）？
3. **开关与默认值**：是否需要 `forebrain.*` 设置；默认开还是关。
4. **上下文预算**：每轮注入会占 context，接近压缩阈值时的行为（`plans/403` 刚统一了占用口径）。
5. **与 DIRECTION-02 的关系**：是否合并成一个 editor bridge 设计。

## Steps

### Step 1: 定位 harness 侧的注入点

读 `pkg/assembly` 的 payload 装配与 `pkg/turn` 的回合入口，找出「每轮可附加一段外部上下文」的最小接缝。

**Verify**：报告里写下确切文件/符号与接缝形状（可 grep）。

### Step 2: 设计

落进 `plans/412-selection-injection-design.md`：注入时机、作用域、开关与默认值、与 context budget 的交互、插件侧要推什么数据、开放问题。

**Verify**：文档存在，引用可 grep。

### Step 3: spike（可选）

若 Step 1 的接缝便宜，做一个最小 spike：插件把当前选区推给 harness，代理在回答里引用了该选区。目的：验证延迟与体积。

**Verify**：真机证据留报告。

## Commands

| 用途 | 命令 | 预期 |
|---|---|---|
| 核心测试 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/assembly/... ./pkg/turn/... -count=1` | 全 pass |
| 插件类型检查 | `cd editors/vscode && npm run typecheck` | exit 0 |

## Scope

**In scope**：调研、设计文档、（可选）spike。
**Out of scope**：完整实现；未经 owner 批准的跨 surface 行为改动。

## Done criteria

- [ ] harness 侧注入点已定位并记录
- [ ] 设计文档存在
- [ ] `plans/README.md` 本计划状态行更新

## STOP conditions

- 接缝落点会污染 TUI/web（无法限定 vscode surface）→ 停下报告。
- 需要改上下文装配的核心契约 → 停下报告。

## Maintenance notes

- 与 plans/411 合并考虑；落地前先由 owner 决定「editor bridge」是否统一。
- 明确推迟：行内 quick-fix、hover 等更重的 IDE 集成。
