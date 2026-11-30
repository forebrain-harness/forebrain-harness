# Plan 410（方向/spike）: 把 `@Forebrain` 做成 VS Code 原生 Chat 参与者

> **性质**：**设计/spike 计划**，不是全量实现计划。产物＝一份可运行 spike ＋ 一份设计（会话归属、上下文注入、渲染、产品边界、开放问题）。设计定稿后再另立构建计划。
>
> **Drift check（先跑）**：`git status --porcelain -- editors/vscode package.json` 与 `git diff --stat b9554901 -- editors/vscode`。若 `editors/vscode` 有并行会话的未提交改动，避开那些文件并在报告里记一行。

## Status

- **Priority**: P3（方向）
- **Effort**: M 偏 L
- **Risk**: MED（原生 Chat 的会话模型与 Forebrain 的 session/run 模型不同构）
- **Depends on**: none
- **Category**: direction
- **Planned at**: commit `b9554901`，2026-11-30

## Why this matters（产品价值）

插件今天只有一个侧栏面板 + 选区命令。Cursor/Codex 的主入口是 VS Code 原生 Chat 里的 `@` 提及与行内问答；用户在 Chat 视图里无法把当前文件/选区交给 Forebrain。补上参与者等于多一个高频、轻量入口，与侧栏全功能面板并存。

## 证据（仓库内）

- `plans/379-vscode-native-integration.md:788` 明文留白：「后续（不属本计划）：380 原生 Chat 参与者 `@Forebrain`（`vscode.chat.createChatParticipant` 自 `@types/vscode@1.100.0` 起稳定）」。
- API 确实存在：`editors/vscode/node_modules/@types/vscode/index.d.ts:19927` `export function createChatParticipant(id: string, handler: ChatRequestHandler): ChatParticipant`。
- `editors/vscode/src/extension.ts:355-378` 注册了 9 条命令（`registerCommand` 九处），**没有任何 participant**；`package.json` 的 `contributes`（:31 起）里也没有 `chatParticipants`。`engines.vscode` 是 `^1.100.0`（`package.json:8-9`），`@types/vscode` 1.100.0，`createChatParticipant` 在两者里都有。
- 可复用的既有能力：每窗 app-server 子进程、`sessionSocket.startRun`（`sessionSocket.ts:127-140`）、`commands.ts` 的选区/文件提示构造（`promptBuilder.ts`）。

## 这个 spike 要回答的开放问题

1. **会话归属**：Chat 里的一次提问落到哪个 Forebrain 会话？默认＝当前项目最近会话？还是每个 Chat 会话一个 Forebrain 会话？面板能否看到它？
2. **上下文注入**：活动文件、选区、`$` 引用怎么进 prompt？复用 `buildSelectionPrompt`/`buildFilePrompt` 还是另立？
3. **流式渲染**：Chat 的 `ChatRequestHandler` 需要把回答流式画出来；能否复用 webview 的 markdown 流，还是用 Chat 自己的 `ChatResponseMarkdown`？
4. **产品边界**：参与者只做「带上下文问一句」；审批、plan、子代理仍回面板（呼应 owner 裁决「不支持＝无入口」）。哪些语义**不**暴露？
5. **实现成本**：participant 能否直接用 `sessionSocket.startRun` + 轮询事件，还是需要一个后端映射层。

## Steps

### Step 1: spike——最小可用参与者

`createChatParticipant` 只在清单里声明过贡献点时才会出现在 Chat 的 `@` 选择里，所以这一步是两处改动：

- `package.json` 的 `contributes`（:31 起）加 `chatParticipants`：`id: "forebrain.chat"`、`name: "%chatParticipant.name%"`、`description: "%chatParticipant.description%"`（与仓库既有做法一致，用 `%key%` 占位）。
- `package.nls.json` 与 `package.nls.zh-cn.json` 各补这两个键——`src/l10n.test.ts:25-36` 强制清单里每个 `%key%` 在**两份** NLS 里都存在，且两份键集合相同，漏一个测试就红。
- `extension.ts`（或新建 `src/chatParticipant.ts`）注册同一个 id 的 participant，handler 先回一条静态串并验证流式渲染。目的：确认 `ChatResponseStream`/`ChatResponseMarkdown` 的 API 形状。

**Verify**：`cd editors/vscode && npm run typecheck && npm test` → 全绿（含 `l10n.test.ts`）；`bash scripts/build-vscode-forebrain-ext.sh` 打出 VSIX 并安装；在 VS Code Chat 里 `@Forebrain hi` 有回复。

### Step 2: 设计

把 Step 1 的实测形状写成设计，落进 `plans/410-chat-participant-design.md`（或 `plans/WEB_REDESIGN_AND_GATEWAY_ACCESS/` 下的设计文档）：
- 会话归属与可见性；
- 上下文注入规则（复用哪段既有提示构造）；
- 流式渲染方案与失败/取消的呈现；
- 明确**不**暴露的语义清单；
- 与「每窗一个 app-server」生命周期的关系；
- 开放问题与取舍。

**Verify**：设计文档存在，含上述五节；文档里引用的文件/符号在当前树内 grep 得到。

### Step 3: 产出后续构建计划（若设计通过）

若 owner 认可设计，另立一份构建计划（编号递进），本计划不改任何生产行为。

**Verify**：构建计划文件存在，或报告里写明「设计未通过，不立构建计划」。

## Commands

| 用途 | 命令 | 预期 |
|---|---|---|
| 类型检查 | `cd editors/vscode && npm run typecheck` | exit 0 |
| 测试 | `cd editors/vscode && npm test` | 全 pass |
| 打包 | `bash scripts/build-vscode-forebrain-ext.sh` | 产出 VSIX |

## Scope

**In scope**：`editors/vscode/package.json`（`contributes.chatParticipants`）、`package.nls.json`、`package.nls.zh-cn.json`、spike 代码（`editors/vscode/src/extension.ts` 或新建 `src/chatParticipant.ts`）、设计文档。
**Out of scope**：完整实现、webview 侧改动、后端/harness 改动（除非设计结论需要，另立计划）。

## Done criteria

- [ ] spike 在本机 VS Code 的 Chat 视图里可见并可回话
- [ ] 设计文档存在，五节齐全，引用可 grep
- [ ] 不留下未完成的半成品：spike 代码要么删掉、要么明确标注为实验并说明如何关掉
- [ ] `plans/README.md` 本计划状态行更新

## STOP conditions

- 本机 VS Code 版本没有 `createChatParticipant`（API 不可用）→ 记录并停。
- 会话归属在 Step 1 后仍无法给出一个自洽方案 → 停下报告，不要硬写设计。
- spike 需要改 `editors/vscode/webview/**` 或 `pkg/**` 才能跑通 → 停下报告。

## Maintenance notes

- 这是第三个 surface（面板 / Sessions / Chat）。任何「不支持语义不显示入口」的产品边界裁决都适用于它。
- 明确推迟：Chat 内的审批卡、plan dock、子代理抽屉——设计上应明确它们不在 Chat 里出现。
