# 519 — 进程退出专属卡（web + VS Code + subagent，live/history 一致）

> **Executor instructions**：严格按步骤和 STOP 条件执行。518 未落地不得开始。不得只验证 history 或 running-steer 而漏掉 idle live。完成后由 reviewer 更新索引。

## Status

- **Priority**: P1 · **Effort**: M · **Risk**: MED
- **Planned at**: dev `669681ee`，2026-12-16
- **Depends on**: 518（origin、两类 delivered payload、history 字段、`process_exit_fired`）
- **Worktree**: `.worktrees/exec-519-process-exit-card`，从 518 合并后的 dev tip 创建。

## Why

origin `process` 若进入现有默认 user 分支，会把 `<system-reminder>` 当成用户原文。518 同时提供：

- history：`processExitBody/Failed/Code/Signal`；
- running primary：`input_delivered`；
- running subagent：`subagent_input_delivered`；
- idle 会话新 turn：`process_exit_fired`。

本计划只负责共享 UI 与前端投影，不再改引擎字段。

## 已核实的现状与复用点

- web 与 VS Code 共用 `frontend/src/composables/useChatStream.ts`；VS Code `ThreadView.vue` 可直接 import frontend 的共享卡，仿 `PeerMessageCard`。
- `ChatMessageRecord` 在 `frontend/src/lib/api.ts`；实际线程使用的 `ChatMessage` 在 `useChatStream.ts`，两者都必须加字段。
- 当前 history user 拷贝在 `useChatStream.ts` 的 peer 字段组；session live 在 `case 'input_delivered'`；subagent live/replay 在 `case 'subagent_input_delivered'`。
- `turn_started` 不插入 prompt；因此 idle live 必须消费 518 的 `process_exit_fired`，仿 `applyHeartbeatFiredEvent` 的 high-water/rememberObservedEvent 去重。
- `SubagentConversation.vue` 只把 `letter` 和 `blockOnActivityLine` 纳入 activity run；新 kind 若不在 on-line 或 off-line 分支显式处理，会完全消失。

## Design

### 一张共享卡

新增 `frontend/src/components/chat/ProcessExitCard.vue`，web 与 VS Code 都 import：

- props：`body:string`、`failed:boolean`、`exitCode?:number`、`exitSignal?:number`；
- 标题与状态色只读这些结构化字段，不解析 body；
- 卡壳、间距、颜色沿用 `PeerMessageCard` 与 `--forebrain-*` token；
- 文案进入 frontend locales；非零退出码或信号为 danger，其余为 neutral/success；
- 不改 PeerMessageCard/PeerDeliveryCard 的形状。

### 四条输入路径

1. **history**：`ChatMessageRecord` 与 `ChatMessage` 加四个可选字段；user-row 投影完整拷贝；`ChatView.vue` 与 `ThreadView.vue` 的 origin 链优先渲染 ProcessExitCard。
2. **primary running live**：`input_delivered` 读取并拷贝四字段；插入的 ChatMessage origin=process 走同一卡。
3. **subagent live/replay**：`subagent_input_delivered` 对 origin=process 生成 `TimelineBlock{kind:'process-exit', body, failed, exitCode, exitSignal}`；不再落 user block。
4. **idle live**：消费 `process_exit_fired`，按 heartbeat 先例追加一条 origin=process 的 ProcessExitCard 消息；historical 或不高于 observerHighWater 的事件不重复绘制。

### subagent 分组

二选一并在计划中固定为：**把 `process-exit` 加入 `SubagentConversation.vue` 的 on-line predicate，仿 letter**，并在 run.items 中渲染 ProcessExitCard。不要同时新增 off-line 分支形成第二套语义。若分组后测试证明不合适，STOP，而不是偷偷换另一套布局。

## Scope

- `frontend/src/components/chat/ProcessExitCard.vue`（新）及 `ProcessExitCard.test.ts`（新）。
- `frontend/src/lib/api.ts`。
- `frontend/src/composables/useChatStream.ts` 与 `useChatStream.test.ts`。
- `frontend/src/views/ChatView.vue` 及测试。
- `frontend/src/components/chat/SubagentConversation.vue` 及测试。
- `frontend/src/locales/*`。
- `editors/vscode/webview/src/components/ThreadView.vue` 及 `ThreadView.test.ts`。
- `plans/README.md`（仅 reviewer）。

不改：518 的引擎/网关、520 面板、522 离屏语义、共享 alias 接线、既有 TimelineBlock kind 的字段含义。

## Commands

```bash
cd frontend
corepack pnpm install --frozen-lockfile
pnpm typecheck
pnpm test
corepack pnpm --filter @forebrain/vscode-webview typecheck
corepack pnpm --filter @forebrain/vscode-webview test
```

focused 测试可用 `pnpm test -- ProcessExitCard ChatView SubagentConversation useChatStream`；最终必须跑上表完整门禁。

## Steps

1. **依赖与 drift**：确认 518 已落，grep `MessageOriginProcess`、`ProcessExitBody`、`process_exit_fired` 均存在；从该 dev tip 建 worktree。核对 scope 内容，不匹配 STOP。
2. **先写四个红测**：history、primary running、subagent、idle live。idle live 必须断言不刷新页面也出现卡，并在 history+announcement 重叠时只出现一次。当前实现应全部 FAIL。
3. **类型与共享卡**：完成四字段类型、新卡与 locales；跑组件测试和 typecheck。
4. **history/primary/subagent 投影**：完成字段拷贝、block 与模板分支、on-line 分组；四个红测转绿，peer/peer_status 既有测试保持绿。
5. **idle announcement**：实现 heartbeat 式消费与去重；覆盖 announcement 早于/晚于 turn_started 两种顺序。
6. **VS Code**：ThreadView import 同一组件并补用例；两端 typecheck/test。
7. **红/绿反证**：去掉 history 字段拷贝、subagent on-line predicate、idle announcement 中任一项，对应测试必须红；恢复后全绿。
8. **真机**：用 518 场景分别在 web、VS Code 验 idle wake 卡、running steer 卡、刷新后的 history 卡；打开 subagent 视图验 process 卡不是 user 气泡。截图。

## Done criteria

- [ ] Commands 全部 exit 0，四组新用例均由红转绿。
- [ ] 两个消息类型、四类事件路径、两个线程组件与 subagent 分组字段完全一致。
- [ ] idle live 不依赖刷新；live/history 不重复；subagent 卡实际出现。
- [ ] 前端不解析 system-reminder，不根据 body 猜测失败；状态色只读结构化字段。
- [ ] diff 仅 scope；web、VS Code、subagent 截图齐全。

## STOP / Maintenance

- 518 字段缺失或需要改网关/引擎 → STOP 归 518。
- 新 block 未进入目标 activity run → 修分组，不得只放宽组件测试。
- 与现有前端 WIP 同文件冲突 → 先协调/rebase，不覆盖他人改动。
- 未来改 process 卡只改共享组件；新增字段必须同时跑四条路径和双端门禁。

## Implementation Status

- **Verdict**：**APPROVE**（2026-12-16；首轮真机因 518 侧缺陷 STOP，518 follow-up `39b23c49` 合入后 rebase 复验通过；零代码修订轮，另有一笔测试隔离修复 `60b7e960`）。
- **Worktree**：`.worktrees/exec-519-process-exit-card`，分支 `exec-519-process-exit-card`，最终提交 `74744aa6`（12 文件 +905/−6，含 rebase 到 dev `e07e7755` 后的 519 全部实现）与 `60b7e960`（新测试 `stream.dispose()` 隔离修复），**未 push**。
- **范围**：仅 12 个计划 scope 文件：`ProcessExitCard.vue`（新）+ 测试、`lib/api.ts`（四字段）、`useChatStream.ts`/测试、`ChatView.vue`/测试、`SubagentConversation.vue`/测试、`locales/index.ts`（zh/en chat.processExit*）、`ThreadView.vue`/测试；`git status --porcelain` 空（node_modules/构建产物 gitignored）。
- **首轮 STOP 与解决**：真实 gateway 验收发现子 agent 的 `subagent_input_delivered` 事件只有 `origin:"process"` + `text`、缺 `process_exit_body/failed/code/signal`，根因是 `RunnerPool.buildEntryLocked` 漏拷 `PeerDisplay`（518 侧，`pkg/run/factory.go:220` `Factory.peerDisplay()` 对 pooled project runner 为 nil）。按 STOP 归 518 → 独立 worktree 修复并合入 dev `39b23c49`（见 518 Implementation Status Follow-up），519 分支 rebase 后复验通过（与 520 在 `api.ts`/`locales/index.ts` 的改动无冲突，双方内容核对都在）。
- **评审方复跑的 done 判据（worktree 内，HEAD `60b7e960`）**：
  - `corepack pnpm typecheck` exit 0；`corepack pnpm test` 213 files / 1852 tests passed。
  - `corepack pnpm --filter @forebrain/vscode-webview typecheck` exit 0；`... test` 13 files / 190 tests passed。
  - 新增四组用例审计：history 四字段完整拷贝（含 `exitCode:0`/`failed:false` 保留、非 process 行不带字段）；primary `input_delivered` live 拷贝四字段进 origin=process 消息；subagent `subagent_input_delivered` 的 replay 与 live 都生成 `TimelineBlock{kind:'process-exit', body, failed, exitCode, exitSignal}`（不落 user block）；idle `process_exit_fired` 仿 heartbeat high-water/rememberObservedEvent 去重，覆盖 announcement 早/晚于 `turn_started` 两种顺序及 history+announcement 重叠只画一次；`ProcessExitCard` 状态色只读 failed/exitCode/exitSignal（不解析 body，0 码显式退出码）；`SubagentConversation` on-line predicate 为 `letter || process-exit || blockOnActivityLine`（无 off-line 分支）；`ThreadView` 复用同一 `ProcessExitCard`。
  - 反证（executor 记录）：去掉 history 拷贝 / on-line predicate / idle 分支，对应用例分别变红，恢复后全绿；首轮完整 `pnpm test` 出现既有 fake-timer flake，定位为新增测试未 dispose stream 互相影响，`60b7e960` 在新测试 finally 补 `stream.dispose()` 后连续 3 次全绿。
- **真机证据（fake provider，不连真实模型；`$TMPDIR/forebrain-519-evidence/`）**：web（真实 gateway + 构建 UI + Playwright）——idle wake 无刷新即出卡（danger）+回答（`web-idle-wake-live.png`、`web-idle-wake-answered.png`）、刷新后单卡 history（`web-history-after-reload.png`）、running-steer 在 Working turn 内出卡并刷新单卡（`web-running-steer-live.png`）、subagent 视图活动行完整卡（`web-subagent-process-card.png`、修复后含 body/exit code 7/Failed/danger，无 user 气泡无 system-reminder；`web-subagent-process-card-reload.png` 为 durable event 重建同卡）；`fb_session_events` 的 `subagent_input_delivered` 行已带 `process_exit_body/failed/code`。VS Code——仓库自带 `editors/vscode` `test:integration` harness 真 extension host，临时 seed（已还原）打开含 process 行的会话，`screencapture -R` 得 `vscode-process-exit-card.png`（zh「后台进程退出 · 退出码 7 · 失败」+ 完整 body + log 路径）；VS Code webview 无 subagent drawer，其 519 scope 仅 `ThreadView.vue`。
- **合并**：rebase 到 dev `e07e7755` 后 `git merge --ff-only exec-519-process-exit-card` 落 dev `60b7e960`（12 文件 +905/−6）；worktree 与同名分支删除，未 push。
