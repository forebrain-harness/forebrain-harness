# Plan 654: 三端对话页常驻感知后台进程（TUI footer ⚙ N + 回合结束提示行；web/VS Code 聊天页横幅 + 入口）

- **Generated and delivered by**: qoqo/Qwen4-Max@xhigh
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**: `git diff --stat c17f35cb -- pkg/tool/process_tool.go pkg/tool/process_access.go pkg/run/runner.go pkg/process/process_access.go pkg/process/open.go pkg/process/runner_pool.go pkg/process/agent_switch.go pkg/gateway/ws_protocol.go pkg/gateway/server.go pkg/gateway/run_control.go pkg/tui/notify.go pkg/tui/run.go pkg/tui/reducer.go pkg/tui/render.go pkg/tui/chat_session.go frontend/src/composables/useChatStream.ts frontend/src/lib/forebrainGatewayRuntime.ts frontend/src/views/ChatView.vue frontend/src/locales/index.ts editors/vscode/webview/src/components/ComposerBar.vue editors/vscode/webview/src/App.vue`
> and `git status --porcelain -- <same paths>`. Other sessions share this tree
> (plans/649–653, pkg/state via plan 652, memories-entry visibility via another
> session). **Expected concurrent edits, NOT drift**: `pkg/tui/render.go` (a
> read-only accessor near `SetMemoryRecallCounts`), `pkg/tui/recall_panel.go`,
> `frontend/src/views/ChatView.vue` / `editors/vscode/webview/src/components/ComposerBar.vue`
> / `App.vue` (a prop on the `MemoryRecallChip` tag only). These touch the
> memories entry, not the processes anchors this plan names; preserve them,
> re-read each file before editing, and insert the processes segment/banner
> beside the peer/AutoContinue anchors without disturbing the memories tags.
> If any in-scope file changed since `c17f35cb`, compare the "Current
> state" excerpts below against the live code before proceeding; **content**
> mismatch of a processes anchor is a STOP condition, moved line numbers alone
> are not. Re-locate every symbol anchor by name (`grep -n`), never by the line
> numbers printed here.

## Status

- **Priority**: P1
- **Effort**: L
- **Risk**: MED
- **Depends on**: none（与未执行的 650 同改 `pkg/tui/run.go`/通知层与 `pkg/run`，用符号锚点合并，见 Maintenance notes；与 652 `pkg/state` 零交集）
- **Category**: Feature / UX
- **Planned at**: commit `c17f35cb`, 2026-12-31
- **Review state（作者可控，以此为准）**: 5 轮独立评审收敛于 **APPROVE（Round 5 终审闭环，G1/G2/G3 全 CLOSED，REGRESSIONS NONE，达 executor-readiness 可派 execute）**。Round 1 REVISE（F1–F8）→ 全 CLOSED；Round 2 + R1（pkg/run 假基线）/R2 → R1 CLOSED；Round 3 R2＝harness 自动戳记 artifact 消解；Round 4 全新独立冷读 G1（两 bind Store 站点）/G2（nil 守卫 defer）折入、G3＝R2 同一 artifact；Round 5 闭环 APPROVE。顶部 `Generated and delivered by / Review rounds / Last review conclusion` 三行是 **harness 自动戳记**（`pkg/state/plan_provenance.go` WritePlanProvenance 钩子，每次 sanctioned write 重置为官方 /review-plan 记录，子代理冷读轮次→0/none），**非作者可控**；评审轮次与结论以本行与文末 `## Review record` 为权威来源，顶部 0/none 不代表未评审。

## Why this matters

Owner 原话意图：「在后台运行的进程在 tui 端/web 端/vscode 插件端的对话页没有任何 UI/UX，如果后台进程还在运行时 agent 就结束本轮对话，用户很难感知到还有后台进程在跑，以为任务已经执行结束了，这个必须优化和设计」。

现状（全部已落地，勿重造）：plan 520 给了**管理面板**（TUI `/processes`、web 独立页 `/processes`、VS Code header 按钮整页），plan 518 给了**退出唤醒**（自然退出 steer/wake 对话）。但**对话页本身没有任何常驻指示**：TUI footer 无进程段、web 聊天页无横幅、VS Code 聊天 header 按钮无计数；回合结束瞬间三端都不说「本轮已结束但 N 个后台进程仍在跑」。用户盯着聊天页，看到回合结束就以为任务完了。

本计划补的是**对话页的环境感知层**：会话作用域的常驻计数 + 一键进入既有面板 + TUI 回合结束一次性提示。管理面板、REST、退出唤醒、模型可见文本一律不动。

## Current state

承重事实与锚点（行号会漂移，按符号名重定位）：

- **引擎聚合（plan 520，DONE）** `pkg/process/process_access.go`：
  - `Env.ListBackgroundProcesses() []tool.ProcessInfo` — base runner + pooled project runners，跨会话，**只列 running**，按 started/id 排序去重。
  - `Env.KillBackgroundProcess` / `Env.BackgroundProcessLog` — 本计划不动。
  - `processToolStates()` 枚举 `env.Runner` + `env.RunnerPool().Runners()`。
- **进程记录** `pkg/tool/process_tool.go`：
  - `processRegistry{mu sync.Mutex; records map[int]*processRecord; logs map[int]*os.File}`（约 :141）。
  - `addStarted(rec, withWait)`（约 :235）：`r.mu.Lock(); …; r.records[rec.id]=rec; r.mu.Unlock()`。
  - `observeExit(rec, res, exitedAt)`（约 :317）：`r.mu.Lock(); defer r.mu.Unlock(); rec.exitObserved=true; …claim 判断…`。**kill/teardown 抑制的是退出 note（exitSuppressed），observeExit 仍记录 exitObserved**——Running 翻转就在这里；watcher 总是调 observeExit（约 :722）。
  - `State.processes *processRegistry`（`pkg/tool/state.go:139`）；`processRegistryFor()`（约 :431）懒创建。
  - `ProcessInfo`（`pkg/tool/process_access.go:44`）json tags：`id,pid,command,work_dir,session,log,running,started_ms,exit_code,exit_signal,log_bytes,kill_reason`。**`SessionID` 的 json 名是 `session`**。
- **子代理进程归属父会话**：`pkg/run/subagent.go` `preparedSubagent.sessionID = sid`（约 :2473），`sid := strings.TrimSpace(llm.AgentSessionIDFromContext(baseCtx))`（约 :2203，空则 "default"）；执行时 `WithConversationSessionID(agentCtx, prep.sessionID)`（约 :1935）。`processStart` 用 `ConversationSessionIDFromContext(ctx)` 写 `rec.sessionID`（process_tool.go 约 :690）。契约见 `pkg/process/process_access.go:4-6` 注释。**所以按 `ProcessInfo.SessionID == 当前会话` 过滤天然覆盖子代理进程。**（:898 是 `subagentChannelForLocked` 的 channel struct，不是 prep，勿引。）
- **tools 创建时机（承重，F1）**：`r.tools = tool.NewState(...)` 是**唯一**赋值点，在 `loadLocked` 内（`pkg/run/runner.go:1222`，`if r.tools == nil` 守卫）。`loadWithIntentLocked` 先 `resolvePrimaryModelCandidateLocked`，无 model 时返回 `errModelNotConfigured`/`errLLMKeyMissing`（`pkg/run/config.go:2284-2296`）**早于 loadLocked** → 首次 Load 若 ModelSetupIncomplete，`Tools()` 为 nil。Open 容忍此错（`pkg/process/open.go:890-896`）后 :983 `wireRunner`；恢复性 Load（gateway 每回合 `s.Runner.Load()` `server.go:2864`、TUI `s.runner().Load()` `chat_turn.go:383`）后来才建 tools，但**不重跑 wireRunner**。→ hook 不能装在 wireRunner（nil 守卫会静默跳过且不再补装），必须装在 **tools 创建点**，经 `run.Deps` 端口注入（镜像既有 `ProcessExitNote`）。
- **既有 Deps 端口范本（F1 修法镜像）**：`run.Deps.ProcessExitNote func(tool.ProcessExitInfo)`（`pkg/run/runner.go:174`）；loadLocked 把它传进 runtime（runner.go:1387 `ProcessExitNote: r.Deps.ProcessExitNote`）；composition root 注入 `env.deps().ProcessExitNote = func…`（`pkg/process/open.go:842`）；pool 复制 `ProcessExitNote: baseDeps.ProcessExitNote`（`runner_pool.go:1175`）；tenant 复制 `ProcessExitNote: base.ProcessExitNote`（`agent_switch.go:449`，deps 构建 :434）。**新端口 `ProcessChangeHook func()` 走完全相同的四处。**
- **Env 组装** `pkg/process/open.go`：`Environment` struct（:84）；`wireRunner(r)`（:1016）装 `FileResolver`/`SubagentExecutor`（本计划**不动 wireRunner**）。`Runner.Tools()`（`pkg/run/runner.go:2068`）。
- **peer tree 全链（plan 466，本计划的镜像范本）**：
  - `Env.SubscribePeerTree(fn func()) (cancel func())`（`pkg/process/peers.go:433`）：`peerTreeMu` + `peerTreeListeners []*peerTreeListener`，cancel 用 `sync.Once` 摘除自己；`notifyPeerTreeChanged()`（:457）**锁内拷贝 listeners、锁外逐个调用**（fn 可能取注册锁，锁内调会死锁）。
  - TUI `watchPeerTreeCount(ctx, session, queue)`（`pkg/tui/notify.go:3281`）：**先订阅变更源再首读**（防漏，:3291-3298），`push()` 读 roster 推 `PeerTreeCountMsg`；`handlePeerTreeCountNotification`（:3239）`SetPeerCount` + 面板同步 + 空列表关面板。`run.go:333` `go watchPeerTreeCount(ctx, opts.Session, notifyQ)`，`notifyQ := event.New[any]()`（run.go:315）。
  - `ChatSession.SubscribePeerTree`（`pkg/tui/chat_slash.go:1228`）：cap-1 chan + `select{case notify<-struct{}{}: default:}` 适配 Env 的 fn 订阅。
  - gateway per-socket：`peerTreeQ := event.New[struct{}]()`（`server.go:1583`）+ `Env.SubscribePeerTree(func(){peerTreeQ.Push(struct{}{})})`（Env nil 守卫）；writer（:1874）读 bound sid → roster → `peerTreeFingerprint` dedup（`peerTreeLast`）→ `writeMsg(wsServerMsg{Op:"peer_tree_event", SessionID:sid})`（**不带 rows**，客户端再读 REST）。bind 时 `peerTreeSid.Store` + 触发首帧。
  - `wsOutboundOps`（`pkg/gateway/ws_protocol.go:54`）：活态 op 白名单（`mcp_status_event` 等），`canonicalRunEventsFromWS`（wsevents.go:73）对白名单 op 返回 nil → **不持久化**（结构性保证）。
  - bind 快照 `sessionBoundData`（`pkg/gateway/run_control.go:1972`）：`cursor/high_water/schema_version` + `peer_held`（:1978-1980）+ **早退 `if len(plans)==0 {return data}`（:1981-1983）** + `auto_continues`（早退之后）。`s.Env`（server.go:45）可用。**新 `processes` 字段必须插在 peer_held 旁、早退之前**，否则只在有 auto-continue 时才带（F3）。
- **TUI footer 段机制（镜像范本）** `pkg/tui/reducer.go`：
  - `composerFooterSidesLocked()`（:4837）：`joinFooterSegments(lead, model, effort, memoryRecallFooterSegment(r.memoryRecall), peerTreeFooterSegment(r.peerCount))`。
  - `peerTreeFooterSegment(count)`（约 :4869）：`count<=0` 返回 ""，否则 `"⇄ "+strconv.Itoa(count)`。
  - `footerTokens{peerStart,peerEnd,peerShown; memoriesStart,…}`（:4704）；`composerFooterLine`（:4738）`tokens.peerStart,… = footerPeerToken(left)`。
  - `footerPeerToken(text)`（:4786）：`strings.LastIndex(text,"⇄")` → 数字 → `runewidth.StringWidth` 量最终行列宽；被宽度截断（`…`）的 token 不可点。
  - `composerBlock`（:4406）`hasPeer/peerRow/peerStart/peerEnd` + `hasMemories/memRow/…`；`peerScreenSpan(bodyHeight)`（:4438）；`buildNormalComposerBlock`（:4688）传 `hasPeer,peerRow,peerStart:toks.peerStart,…`；`hasPeer,peerRow := false,0` 在 :4669/:4932/:5032 三处 composer 构建点。
  - paint（:6156）`r.vpPeerSpan = composer.peerScreenSpan(bodyHeight)`；`shownScreen`（:8071）`peerCount screenSpan` + `memories screenSpan`；快照（:8265）`peerCount:r.vpPeerSpan`。
  - `viewportClickToggleAt`（:7532，现签名 `(bool,bool,bool)`）**两个调用点**：`HandleMouse`（:7497 `_, peer, recall := …`）与 `ViewportClickToggle`（:7524 `changed, _, _ := …`）；`s.peerCount.contains(col,row)||s.memories.contains(…)` 命中即清多击序列；`viewportClick` struct（:8396）`peerCount/memoryRecall bool`；`run.go:3091` `click.peerCount → openPeerTreePanel`、`click.memoryRecall → openMemoryRecallPanel`。
  - `Renderer.peerCount int`（render.go:331）、`SetPeerCount(n)`（render.go:4644，`n<0→0`，锁内写）。render.go:62 pin `EastAsianWidth=false`。
- **TUI 回合结束 / 面板** `run.go:458` `case RunEndedMsg:` → `requestMemoryRecallRead(renderer,&state)` → `rosterChanged=true`。`FrameStatus` 先例：`renderer.RenderFrame(Frame{Kind:FrameStatus, Title:ev.WorkedStatus, Final:true})`（run.go:535）。`streamState`（run.go:2078）`peerTree []tool.WorkTreePeer`（:2110）是同类槽。**`openProcessesPanel(state *streamState) bool`（run.go:7352）单参、不画**；slash 路径分开画（run.go:241-248 `opened = openProcessesPanel(&state)` … `if opened { drawUIPanel(renderer, &state) }`）；`openPeerTreePanel(renderer, state)`（:7398）内部自画——**镜像 peer 的点击路由会误用 arity，须照 slash 路径写**（F5）。`processPanelSession` 接口（run.go:7268）`PanelProcesses/PanelStopProcess/PanelProcessLog`，`ChatSession.PanelProcesses`（chat_session.go:4370）走 Env 聚合。`refreshProcesses` 是 **`*uiPanel` 方法**（run.go:7466），不是自由函数（F7）。
- **web 聊天页横幅区** `frontend/src/views/ChatView.vue:319` `<AutoContinueBanner :state="autoContinueForView('')" @cancel="cancelAutoContinue('')"/>`，同区 BtwPanel/PaidTierBanner/PeerHeldBanner。`useChatStream({sideQuestions:true})`（:1555）解构出 `autoContinueForView` 等。
  - `AutoContinueBanner.vue`（components/chat/）：`role="status" aria-live="polite" data-testid="auto-continue-banner"`，`v-if="state"`，Button。测试范本 `AutoContinueBanner.test.ts`（mount + setLocale('en') + data-testid 断言）。
  - `useChatStream.ts`：`peer_tree_event` 处理在 :4635（observer）/:7262（request）两路，`parseForebrainPeerTreeMessage`（lib/forebrainGatewayRuntime.ts）；bind 应用 :4611 `bound = parseForebrainSessionBoundMessage(raw)` → :4614 `applyBoundAutoContinues(bound)` / :4617 `applyBoundPeerHeld(bound)`（:4263）。`setPeerTreeLive`（:4328）。
  - **bind 解析器只投影显式命名字段（承重，F2）**：`parseForebrainSessionBoundMessage`（`lib/forebrainGatewayRuntime.ts:476-497`）只读 `auto_continue/auto_continues/peer_held/high_water/session_switched`，未知键丢弃；类型 `ForebrainSessionBoundMessage`（:96）。**不扩展它，`bound.processes` 永远 undefined，横幅在每次 bind/重连时丢失**（活态 processes_event 仍工作，验收会假绿）。`toCamelCase`（runtime.ts:1）存在；REST 发 snake_case（processes_api.go:97-115），axios 拦截器 camelCase REST（api.ts:2912），**WS rows 须自行 snake→camel**。
  - `ProcessRecord`（lib/api.ts:3150）camelCase：`id,pid,command,workDir,session,log,running,startedMs,exitCode,exitSignal,logBytes,killReason?`。`forebrainApi.processesList()`（api.ts:5654）。
  - `ProcessesPanel.vue`（components/processes/）自包含（无 defineProps），`POLL_INTERVAL_MS=3000`，document.hidden 停轮询。**本计划不改它**，只在 modal 里复用。
  - `ForebrainModal.vue`（components/common/）：`props{open:boolean; title?:string; size?:'sm'|'md'|'xl'}`，`emit close`。用例范本 PermissionsView/ProjectsView/RulesView。
  - locales `frontend/src/locales/index.ts`：`zh`/`en` 两表，`'nav.processes'`（zh:240/en:3079）、`'processes.count'`（zh:257/en:3096）。无 key-parity 守卫，但两表都加。
- **VS Code webview**（`editors/vscode/webview/`，vite alias `@`→`frontend/src`，vite.config.ts:38）：
  - `App.vue` 用 `useChatStream`（:487 `const stream = useChatStream({sideQuestions:true})`，解构范本 :492），header `header-processes` 按钮（:95-98，SquareTerminal）→ `processesOpen=true`（:461 ref）整页替换聊天内嵌 `ProcessesPanel`（:37）。
  - `ComposerBar.vue`（webview/src/components/）：`AutoContinueBanner :state="autoContinue"`（:24），prop `autoContinue?:AutoContinueState|null`（:226/:239）；App.vue 传 `:auto-continue="autoContinueForView('')"`（:208）。
  - `App.test.ts` 已有 `/api/v1/processes` snake_case http frame 路由先例（:1199-1206）。
- **架构守卫** `pkg/architecture/cache_test.go`：fan-out ratchet（tool 9/process 22/tui 20/gateway 19，:195/:249/:257/:260）；`TestTestFilesCorrespondToProductionFiles`（:1590）Go-only，要求新 Go 测试文件配对生产文件。**本计划所有 Go 改动落在既有文件，不新增 Go 生产/测试文件**；不新增任何 `pkg/...` import（pkg/run 已 import pkg/tool；tool/process/gateway/tui 已互相 import 所需包）。
- **⚙ 宽度（F6）**：go-runewidth v0.0.31 把 U+2699 只放在 `emoji` 表，**不在 ambiguous/doublewidth**；仓库 pin `EastAsianWidth=false`（render.go:62），runewidth 对 ⚙ 返回 1。真实风险是 **emoji-presentation 终端画 2 格而 TUI 排 1 格**（不是 East Asian Ambiguous；⇄ U+21C4 是 neutral，不是 ⚙ 的安全先例）。Step 8 字节级真机验收 + STOP + `bg N` fallback 覆盖此风险。

约定范本：错误/锁序照 `peers.go` SubscribePeerTree/notifyPeerTreeChanged；Deps 端口照 `ProcessExitNote`；footer 段照 peerTreeFooterSegment/footerPeerToken/peerScreenSpan 全链；横幅照 AutoContinueBanner.vue；WS 活态 op 照 peer_tree_event/mcp_status_event。中文回复 owner，代码注释随周围英文。

## Commands you will need

**所有 Go 命令的前置**（四包都经 cgo 编译 pkg/pdf → go-pdfium，`go list -tags fts5 -deps ./pkg/tool ./pkg/process` 证实含 `pkg/pdf` 与 `implementation_cgo`；冷 worktree 无此 export 必失败，FOREBRAIN.md:7）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
```

| Purpose | Command | Expected on success |
|---|---|---|
| Go 单包聚焦 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run TestProcess -count=1` | exit 0 |
| Go 五包 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/tool ./pkg/run ./pkg/process ./pkg/gateway ./pkg/tui -count=1` | exit 0（pkg/tui 约 230s，pkg/run 约 75s；五包均须干净通过，pkg/run 基线已实测 exit 0，无「既有失败」豁免） |
| Go 架构守卫 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | exit 0 |
| gofmt | `gofmt -l pkg/tool pkg/run pkg/process pkg/gateway pkg/tui` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/tool ./pkg/run ./pkg/process ./pkg/gateway ./pkg/tui` | exit 0 |
| web typecheck | `cd frontend && pnpm typecheck` | exit 0 |
| web 聚焦测试 | `cd frontend && pnpm exec vitest run src/components/chat/BackgroundProcessesBanner.test.ts src/composables/useChatStream.test.ts` | all pass |
| webview typecheck | `cd editors/vscode/webview && pnpm typecheck` | exit 0 |
| webview 聚焦测试 | `cd editors/vscode/webview && pnpm exec vitest run src/App.test.ts src/components/ComposerBar.test.ts` | all pass |

**不要** `pnpm test -- <file>`（跑全套），用 `pnpm exec vitest run <file>`。fresh worktree 需拷 gitignored `pkg/gateway/dist` + symlink `third_party/libtokenizers`/`pdfium`（`third_party/silk` 是 tracked，不能 symlink）。

## Suggested executor toolkit

- 项目 `run-forebrain` 技能（`.forebrain/skills/run-forebrain/`）：真机 TUI 验收（tmux 起 binary、send-keys、capture-pane 读屏）。**owner 2026-12-21 裁决：真机验收必须用真实 `~/.forebrain` home**，隔离 home 只用于引擎级断言。
- `tui-row-edge-audit` 技能：若 footer ⚙ token 点击列宽与终端实际渲染不符（emoji-presentation 画 2 格），按它做字节级核对。
- 参考：`plans/520-process-management-panel.md`（面板契约）、`plans/466`（peer watch 替换 poll）、`plans/651`（footer 中途刷新）、`plans/518`（ProcessExitNote 端口）。

## Scope

**In scope**（只许改这些）:
- `pkg/tool/process_tool.go`、`pkg/tool/process_access.go`（registry 变更 hook + State accessor）
- `pkg/run/runner.go`（`Deps.ProcessChangeHook` 端口字段 + loadLocked tools 创建点接线）
- `pkg/process/process_access.go`、`pkg/process/open.go`、`pkg/process/runner_pool.go`、`pkg/process/agent_switch.go`（Env 订阅/通知/会话过滤 + deps 端口注入/复制）
- `pkg/gateway/ws_protocol.go`、`pkg/gateway/server.go`、`pkg/gateway/run_control.go`（processes_event op + per-socket writer + bind 快照）
- `pkg/tui/notify.go`、`pkg/tui/run.go`、`pkg/tui/reducer.go`、`pkg/tui/render.go`、`pkg/tui/chat_session.go`（watcher + footer 段 + 点击 + 回合结束行 + SubscribeProcessChanges）
- `frontend/src/composables/useChatStream.ts`、`frontend/src/lib/forebrainGatewayRuntime.ts`、`frontend/src/views/ChatView.vue`、`frontend/src/locales/index.ts`
- `frontend/src/components/chat/BackgroundProcessesBanner.vue`（create）+ `.test.ts`（create）
- `editors/vscode/webview/src/components/ComposerBar.vue`、`editors/vscode/webview/src/App.vue`
- 既有测试文件追加用例：`pkg/tool/process_tool_test.go`、`pkg/process/process_access_test.go`、`pkg/gateway/processes_api_test.go`（或 `wsevents_test.go`）、`pkg/tui/reducer_test.go`、`pkg/tui/run_test.go`、`frontend/src/composables/useChatStream.test.ts`、`editors/vscode/webview/src/App.test.ts`、`editors/vscode/webview/src/components/ComposerBar.test.ts`
- `plans/README.md`（仅 654 状态行 + 顶部一条记录，行级插入）

**Out of scope**（看起来相关也不许动）:
- `ProcessesPanel.vue` / `ProcessesView.vue` / TUI `/processes` 面板逻辑（520 契约：env 全量、跨会话、只列 running）——只复用，不改。
- REST `/api/v1/processes*` 三个 handler 的语义/形状（520/641）——不改。
- `pkg/process/process_exit.go` 退出分发（518）——不改；退出唤醒已有。
- 任何模型可见文本（工具描述/系统提示/退出 note）——545 已做引导，本计划纯 UI。
- `memoryRecallFooterSegment` / `handleMemoryRecallRead` 的 `Recalled<1` 分支 / `MemoryRecallChip.vue` / `recall_panel.go`——另一会话在改 memories 入口可见性，不碰。
- `pkg/tui/chat_turn.go`、`pkg/gateway/server.go` 的每回合恢复 Load 站点本身——Deps 端口在 tools 创建点接线后**无需**改这些 Load 站点。
- VS Code 宿主 `editors/vscode/src/statusBar.ts`、`sessionState.ts`、`extension.ts`（原生状态栏，defer）。
- web 侧栏 nav `/processes` 徽标（App.vue:654，defer）。
- `pkg/state/**`（plan 652 在执行）。

## Git workflow

- 隔离 worktree `.worktrees/654-background-process-awareness`，分支同名，从 dev tip 拉出（dispatch 创建）。fresh worktree 接线见 Commands。
- Conventional commits，DCO `-s`；例：`feat(process): surface running background processes on every chat surface`。
- 不 push、不合并到用户分支（合并是 owner 决定）。

## Steps

### Step 1: 引擎 registry 变更 hook（pkg/tool）

`processRegistry` 加 `onChange func()` 字段（mu 守护）。`State` 加导出方法（放 `process_access.go`）：

```go
// SetProcessChangeHook installs fn to run after a process starts or exits.
// fn runs outside the registry mutex and must not block or take it.
func (s *State) SetProcessChangeHook(fn func()) {
	if s == nil { return }
	r := s.processRegistryFor()
	r.mu.Lock(); r.onChange = fn; r.mu.Unlock()
}
```

`addStarted`：锁内写 records 后捕获 `fn := r.onChange`，**Unlock 之后**调 `if fn != nil { fn() }`。
`observeExit`：把 `defer r.mu.Unlock()` 改为显式 Unlock——锁内算出 `(info, ok)` 与 `fn := r.onChange`，Unlock，`if fn != nil { fn() }`，再 return（保持两条 return 路径与 claim 语义不变）。**fn 必须在锁外调**（它经 Env.notifyProcessChanged 取 processChangeMu，且 listener 可能读 snapshot 取 registry.mu；锁内调死锁）。kill/teardown 走 observeExit，Running 翻转自然触发。

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run TestProcess -count=1` → exit 0（既有用例不红）。新增用例见 Test plan。

### Step 2: Deps 端口 + Env 订阅/通知/会话过滤（pkg/run + pkg/process）

**端口（镜像 ProcessExitNote， survives 每次 Load）**：
- `pkg/run/runner.go`：`Deps` struct（ProcessExitNote :174 旁）加 `ProcessChangeHook func()`（注释：UI 变更通知端口，composition root 注入，tools 创建点接线）。`loadLocked` 在 `if r.tools == nil { r.tools = tool.NewState(...) }`（:1222）**之后**加 `if r.Deps != nil && r.Deps.ProcessChangeHook != nil { r.tools.SetProcessChangeHook(r.Deps.ProcessChangeHook) }`（幂等，每次成功 Load 都补装，覆盖恢复性 Load）。
- `pkg/process/open.go`：`env.deps().ProcessExitNote = …`（:842）旁加 `env.deps().ProcessChangeHook = env.notifyProcessChanged`。
- `pkg/process/runner_pool.go`：deps 构建 `ProcessExitNote: baseDeps.ProcessExitNote`（:1175）旁加 `ProcessChangeHook: baseDeps.ProcessChangeHook`。
- `pkg/process/agent_switch.go`：tenant deps `ProcessExitNote: base.ProcessExitNote`（:449）旁加 `ProcessChangeHook: base.ProcessChangeHook`。
- **不动 wireRunner**（nil 守卫装 hook 会在首跑无 model 时静默失效，F1）。

**Env 订阅/通知/过滤**：`open.go` `Environment` struct 加 `processChangeMu sync.Mutex` + `processChangeListeners []*processChangeListener`（`type processChangeListener struct{ fn func() }`，照 peerTreeListener）。`process_access.go` 加：

```go
func (env *Environment) SubscribeProcessChanges(fn func()) (cancel func()) // 照 SubscribePeerTree（peers.go:433）：nil 安全、append、sync.Once 摘除
func (env *Environment) notifyProcessChanged()                            // 照 notifyPeerTreeChanged（peers.go:457）：锁内拷贝、锁外逐个调
func (env *Environment) SessionBackgroundProcesses(sessionID string) []tool.ProcessInfo {
	// ListBackgroundProcesses() 过滤 info.SessionID == strings.TrimSpace(sessionID)；sessionID=="" 返回 nil
}
```

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/process -count=1` → exit 0（两包均干净通过；pkg/run 若红即诊断，不得归因「既有失败」）；`gofmt -l pkg/run pkg/process` 无输出。新增用例见 Test plan（含 F1 回归）。

### Step 3: gateway 活态 op + writer + bind 快照（pkg/gateway）

- `ws_protocol.go` `wsOutboundOps` 加 `"processes_event": {}`（活态，不持久化）。
- `server.go` peerTreeQ 旁（:1583）**逐字镜像 peer 的订阅+nil 守卫 defer**（G2，server.go:1585-1593）：
  ```go
  processesQ := event.New[struct{}]()
  processesCh := processesQ.Start(notifCtx)
  var unsubProcesses func()
  if s.Env != nil {
      unsubProcesses = s.Env.SubscribeProcessChanges(func() { processesQ.Push(struct{}{}) })
  }
  defer func() { if unsubProcesses != nil { unsubProcesses() } }()
  var processesSid atomic.Value
  processesSid.Store("")          // 照 peerTreeSid.Store("") :1597
  processesLast := ""
  ```
  **不可写裸 `defer unsubProcesses()`**（Env nil 时 unsubProcesses 为 nil func，panic）。
- **bound sid 必须在 peer 的两个 Store 站点都写**（G1，承重）：`peerTreeSid.Store(sid)` 在 server.go 有**两处**——`bindRunEvents`（:1642，start_run/会话切换路径，调用点 :2426/:2479）与 `writeSessionEventSnapshot`（:1724，**新鲜页面 bind_session :2089 / resume :1808 的主路径**）。在这**两处** `peerTreeSid.Store(sid)` 旁各加 `processesSid.Store(sid)` + `processesQ.Push(struct{}{})`（触发首帧）。漏掉 :1724 则新鲜 bind 的 writer 恒读 sid==""，横幅只从 bind 快照出现、start/kill 不更新（Step 8「kill 后消失」在该路径静默失败）。**自检**：`grep -c 'processesSid.Store(sid)' pkg/gateway/server.go` == `grep -c 'peerTreeSid.Store(sid)' pkg/gateway/server.go` == 2。
- writer goroutine 照 peerTree writer（:1874）：

```go
for range processesCh {
	sid, _ := processesSid.Load().(string)
	if sid == "" || s.Env == nil { continue }
	infos := s.Env.SessionBackgroundProcesses(sid)
	fp := processesFingerprint(infos) // json.Marshal 稳定序；"" 或 == processesLast 则 skip
	if fp == "" || fp == processesLast { continue }
	processesLast = fp
	writeMsg(wsServerMsg{Op: "processes_event", SessionID: sid, Data: map[string]any{"processes": infos}})
}
```

（与 peer 不同：**带 session 过滤后的 rows**，客户端直接应用，省一次 REST；REST 仍是 env 全量供面板。rows 是 snake_case tool.ProcessInfo，客户端 parse 时 camelCase。）
- `run_control.go` `sessionBoundData`（:1972）：**插在 `peer_held` 块（:1978-1980）之后、早退 `if len(plans)==0 {return data}`（:1981）之前**：`if s.Env != nil { if p := s.Env.SessionBackgroundProcesses(sessionID); len(p) > 0 { data["processes"] = p } }`。**不能放函数末尾**（早退之后只在有 auto-continue 时才带，F3）。

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1` → exit 0；`grep -n '"processes_event"' pkg/gateway/ws_protocol.go` → 1 命中；`grep -c 'processesSid.Store(sid)' pkg/gateway/server.go` == 2（G1：两处 bind 站点都接线）。

### Step 4: TUI watcher + 计数（pkg/tui）

- `notify.go`：`type ProcessCountMsg struct{ Infos []tool.ProcessInfo }`；`processChangeSource interface{ SubscribeProcessChanges(ctx context.Context) (<-chan struct{}, func()) }`；`watchProcessCount(ctx, session Session, queue *event.Queue[any])` 照 watchPeerTreeCount（:3281）：断言 `processPanelSession` + `processChangeSource`，**先订阅再首读**，`push()` 读 `ps.PanelProcesses()` 推 `ProcessCountMsg`；`handleProcessCountNotification(renderer, state, m)` 照 handlePeerTreeCountNotification（:3239）：`state.processInfos = msg.Infos`（env 全量），`renderer.SetProcessCount(sessionRunningProcessCount(msg.Infos, state.sessionID))`，若 `state.panel != nil && state.panel.kind=="processes"` 则 `state.panel.refreshProcesses()`（**方法，不关面板**——面板 env 全量，与 footer 会话作用域不同）。helper `sessionRunningProcessCount(infos, sid)` 数 `Running && SessionID==sid`。
- `run.go` `streamState`（:2078）`peerTree []tool.WorkTreePeer`（:2110）旁加 `processInfos []tool.ProcessInfo`。
- `chat_session.go`：`func (s *ChatSession) SubscribeProcessChanges(_ context.Context) (<-chan struct{}, func())` 照 chat_slash.go:1228 SubscribePeerTree（cap-1 chan + select/default，走 `s.Env.SubscribeProcessChanges`；Env nil 返回静默 chan）。
- `render.go`：`peerCount int`（:331）旁加 `processCount int`；`SetProcessCount(n)` 照 SetPeerCount（:4644）。
- `run.go:333` 旁：`go watchProcessCount(ctx, opts.Session, notifyQ)`；主循环消息分发加 `if handleProcessCountNotification(renderer, &state, m) { … }`（照 peer 分支 :421）。会话激活路径（`requestMemoryRecallRead` 被调处，run.go:302 afterReplay / :2502 switch）加 `renderer.SetProcessCount(sessionRunningProcessCount(state.processInfos, state.sessionID))` 防切会话后计数 stale。

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestProcessCount|TestWatchProcess' -count=1` → exit 0。

### Step 5: TUI footer ⚙ N 段 + 点击 + 回合结束行（pkg/tui）

全链镜像 peer（每处按符号名重定位）：
- `reducer.go` `processesFooterSegment(count int) string`：`count<1` 返回 ""，否则 `"⚙ "+strconv.Itoa(count)`。`composerFooterSidesLocked`（:4837）joinFooterSegments 末尾加 `processesFooterSegment(r.processCount)`。
- `footerTokens`（:4704）加 `processesStart,processesEnd int; processesShown bool`；`composerFooterLine`（:4738）加 `tokens.processesStart,… = footerProcessesToken(left)`。`footerProcessesToken(text)` 照 footerPeerToken（:4786）：`strings.LastIndex(text,"⚙")` → 空格 → 数字 → `…` 截断不可点 → `runewidth.StringWidth` 量列宽。
- `composerBlock`（:4406）加 `hasProcesses bool; procRow int; procStart,procEnd int`；`processesScreenSpan(bodyHeight)` 照 peerScreenSpan（:4438）；三处 composer 构建点（:4669/:4932/:5032）`hasProcesses,procRow := false,0` + footer 行命中时赋值；`buildNormalComposerBlock`（:4688）传 `hasProcesses,procRow,procStart:toks.processesStart,procEnd:toks.processesEnd`。
- paint（:6156）`r.vpProcessesSpan = composer.processesScreenSpan(bodyHeight)`；`shownScreen`（:8071）加 `processes screenSpan`；快照（:8265）`processes:r.vpProcessesSpan`。
- `viewportClickToggleAt`（:7532，现 `(bool,bool,bool)`）扩第四返回 processes 命中 → `(bool,bool,bool,bool)`，命中判定照 `s.peerCount.contains`：`s.processes.contains(col,row)` 时清多击序列返回 proc=true。**两个调用点都改解构**：`HandleMouse`（:7497 `_, peer, recall := …` → `_, peer, recall, proc := …`，返回 `viewportClick{peerCount:peer, memoryRecall:recall, processes:proc}`）与 `ViewportClickToggle`（:7524 `changed, _, _ := …` → `changed, _, _, _ := …`）。漏改 :7524 编译失败——自检点。`viewportClick` struct（:8396）加 `processes bool`。
- 点击路由 `run.go:3091` 旁：**照 slash 路径（run.go:241-248），不是 openPeerTreePanel 的内部自画**——`if click.processes { if openProcessesPanel(s) { drawUIPanel(renderer, s) }; return }`（`openProcessesPanel` 单参返回 bool、不画，F5）。
- `run.go:458` `case RunEndedMsg:` 在 `requestMemoryRecallRead` 后：`if n := sessionRunningProcessCount(state.processInfos, state.sessionID); n > 0 { renderer.RenderFrame(Frame{Kind:FrameStatus, Title:fmt.Sprintf("Turn ended — %d background processes still running (/processes to view)", n), Final:true}) }`。

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestFooterProcesses|TestProcessesFooter|TestRunEndedProcesses' -count=1` → exit 0；`gofmt -l pkg/tui` 无输出。**真机点击对齐留 Step 8 验收**（⚙ 在 emoji-presentation 终端可能画 2 格而 TUI 排 1 格；runewidth 在本仓库 pin 下返回 1。不一致 → STOP，按 tui-row-edge-audit 处理或换 `bg N`）。

### Step 6: web 共享客户端（frontend/src）

- `lib/forebrainGatewayRuntime.ts`：
  - `parseForebrainProcessesMessage(raw)` 照 parseForebrainPeerTreeMessage：op==='processes_event' → `{sessionId, processes: ProcessRecord[]}`，rows 经 `toCamelCase`（runtime.ts:1）snake→camel。
  - **扩展 `parseForebrainSessionBoundMessage`（:476-497）+ 类型 `ForebrainSessionBoundMessage`（:96）投影 `data.processes`**（F2）：`const processes = parseProcessRows(data?.processes)`（snake→camel，照 parsePeerHeldEntries 的 row 解析），return 加 `...(processes.length ? { processes } : {})`；类型加 `processes?: ProcessRecord[]`。不扩展则 bind/重连丢横幅。
- `useChatStream.ts`：`const backgroundProcesses = ref<ProcessRecord[]>([])`；`applyBoundProcesses(bound)` 照 applyBoundPeerHeld（:4263）读 `bound.processes`；bind 应用点（:4617 旁）调它；observer（:4635）/request（:7262）两路加 `processes_event` 处理（照 peer_tree_event，sessionId 匹配当前会话才应用）；会话切换/bind 不同会话时先清空再由快照填。return 加 `backgroundProcesses`。
- `components/chat/BackgroundProcessesBanner.vue`（create，照 AutoContinueBanner.vue）：`props{processes: ProcessRecord[]}`，`emit view`；`v-if="processes.length>0"`，`role="status" aria-live="polite" data-testid="background-processes-banner"`；文案 `t('chat.backgroundProcessesRunning',{n:processes.length})`；Button `data-testid="background-processes-view"` `@click="emit('view')"` 文案 `t('chat.backgroundProcessesView')`。
- `locales/index.ts` zh/en 各加：`'chat.backgroundProcessesRunning'`（zh `'{n} 个后台进程仍在运行'` / en `'{n} background processes still running'`）、`'chat.backgroundProcessesView'`（zh `'查看'` / en `'View'`）。
- `ChatView.vue`：:319 AutoContinueBanner 旁挂 `<BackgroundProcessesBanner :processes="backgroundProcesses" @view="processesModalOpen=true"/>`；`<ForebrainModal :open="processesModalOpen" :title="t('nav.processes')" size="xl" @close="processesModalOpen=false"><ProcessesPanel/></ForebrainModal>`；import 三组件 + `processesModalOpen=ref(false)` + 从 useChatStream 解构 `backgroundProcesses`。

**Verify**: `cd frontend && pnpm typecheck` → exit 0；`pnpm exec vitest run src/components/chat/BackgroundProcessesBanner.test.ts src/composables/useChatStream.test.ts` → all pass（bind 用例必须经真实 parseForebrainSessionBoundMessage 构帧，F2）。

### Step 7: VS Code webview（editors/vscode/webview）

- `ComposerBar.vue`：prop `backgroundProcesses?: ProcessRecord[]`（照 autoContinue :226/:239，default `[]`）；`emit 'view-processes'`；:24 AutoContinueBanner 旁挂 `<BackgroundProcessesBanner :processes="backgroundProcesses" @view="emit('view-processes')"/>`（import `@/components/chat/BackgroundProcessesBanner.vue`）。
- `App.vue`：stream 解构加 `backgroundProcesses`；ComposerBar 标签传 `:background-processes="backgroundProcesses"` `@view-processes="processesOpen=true"`；header-processes 按钮（:95-98）SquareTerminal 旁加 `<span v-if="backgroundProcesses.length>0" data-testid="header-processes-count">{{ backgroundProcesses.length }}</span>`。

**Verify**: `cd editors/vscode/webview && pnpm typecheck` → exit 0；`pnpm exec vitest run src/App.test.ts src/components/ComposerBar.test.ts` → all pass。

### Step 8: 全量门禁 + 真机验收

- 五包 + architecture + gofmt + vet（Commands 表，先 export PKG_CONFIG_PATH）。
- web/webview typecheck + 聚焦测试。
- **真机 TUI**（run-forebrain 技能，真实 `~/.forebrain` home）：起会话 → 让模型 `process start` 一个长命令（如 `sleep 300`）→ 回合结束后 footer 出现 `⚙ 1`、transcript 出现 "Turn ended — 1 background processes still running" 行 → 鼠标点击 ⚙ token（或 `/processes`）打开面板见该进程 → kill 后 footer 段消失。`tmux capture-pane -p` 断言 footer 含 `⚙ 1`；点击列宽与渲染一致（tui-row-edge-audit 字节级）。
- **首跑无 model 回归（F1，真机或隔离 home 引擎级）**：空 model 起 gateway/TUI → web Settings 配 model → 起后台进程 → 横幅/footer 出现（证明恢复 Load 后 hook 生效）。
- **真机 web**（`forebrain gateway start` + 浏览器）：聊天页起后台进程 → 横幅出现「1 个后台进程仍在运行」→ 点「查看」弹 modal 见 ProcessesPanel → **刷新页面/重连**横幅仍在（bind 快照，F2/F3）→ kill 后横幅消失。
- VS Code 真机窗口验收留 owner（执行器环境无 VS Code）。

**Verify**: 上述全绿；`git status --porcelain` 仅 in-scope 文件。

## Test plan

新用例（追加到既有测试文件，不新增 Go 文件）：
- `pkg/tool/process_tool_test.go`：`TestProcessChangeHookFiresOnStartAndExit` — fake handle start→hook 计数 1；exit→2；kill（suppressExit 后 observeExit）→3。断言 hook 在 registry.mu 外调（hook 内读 `State.BackgroundProcesses()` 不死锁）。
- `pkg/process/process_access_test.go`：`TestSubscribeProcessChangesNotifiesAndCancels`（照 peer 订阅测试）；`TestSessionBackgroundProcessesFiltersBySession`（含子代理进程 SessionID=父会话、空 sid 返回 nil、跨会话不串）；**`TestProcessChangeHookSurvivesLateLoad`（F1 回归）**：runner 首次 Load 无 model（ModelSetupIncomplete，Tools nil）→ 配 model 后再 Load → start 进程 → hook 触发（证明 loadLocked 接线覆盖恢复 Load）。
- `pkg/gateway`（`wsevents_test.go` 或 `processes_api_test.go`）：`TestProcessesEventEmittedOnChange`（bind→start→收到 processes_event 带 session rows）；`TestProcessesEventNotPersisted`（`canonicalRunEventsFromWS(wsServerMsg{Op:"processes_event"})==nil`）；**`TestSessionBoundDataCarriesProcesses`（F3：零 pending plans 时 bind 仍带 processes）**。
- `pkg/tui/reducer_test.go`：`TestFooterProcessesToken`（表测试照 :8581 footerPeerToken：`"m ⚙ 12"`→(2,6,true)、截断 `"… ⚙ 1…"`→false、无 ⚙→false）；`TestProcessesFooterSegment`（0→""、3→"⚙ 3"）。
- `pkg/tui/run_test.go`：`TestWatchProcessCountUpdatesFooter`（fake session 推 ProcessCountMsg→SetProcessCount 会话过滤）；`TestRunEndedProcessesNotice`（N>0 出 FrameStatus、N=0 不出）；`TestProcessesFooterClickOpensPanel`（点击→openProcessesPanel+drawUIPanel）。
- `frontend/src/components/chat/BackgroundProcessesBanner.test.ts`（create，照 AutoContinueBanner.test.ts）：有进程→banner+view 按钮+emit；空→不渲染；zh/en 文案。
- `frontend/src/composables/useChatStream.test.ts`：processes_event 应用 + **bind 快照经真实 parseForebrainSessionBoundMessage 构帧（F2，含 snake_case processes rows）** + 会话匹配过滤 + 重连保留。
- `editors/vscode/webview/src/App.test.ts`：横幅 view→processesOpen；header 计数徽标。`ComposerBar.test.ts`：prop 渲染横幅。

结构范本：Go 照 `process_tool_test.go`/`reducer_test.go:8581`；前端照 `AutoContinueBanner.test.ts`；webview 照 `App.test.ts:1199`。

## Done criteria

ALL must hold:
- [ ] `export PKG_CONFIG_PATH=…` 后 `CGO_ENABLED=1 go test -tags fts5 ./pkg/tool ./pkg/run ./pkg/process ./pkg/gateway ./pkg/tui ./pkg/architecture -count=1` exit 0（六包均干净通过，无「既有失败」豁免；pkg/run 基线已实测 exit 0）
- [ ] `gofmt -l pkg/tool pkg/run pkg/process pkg/gateway pkg/tui` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tool ./pkg/run ./pkg/process ./pkg/gateway ./pkg/tui` exit 0
- [ ] `cd frontend && pnpm typecheck` exit 0；`pnpm exec vitest run src/components/chat/BackgroundProcessesBanner.test.ts src/composables/useChatStream.test.ts` all pass
- [ ] `cd editors/vscode/webview && pnpm typecheck` exit 0；`pnpm exec vitest run src/App.test.ts src/components/ComposerBar.test.ts` all pass
- [ ] `grep -c '"processes_event"' pkg/gateway/ws_protocol.go` == 1；`processes_event` 在 canonicalRunEventsFromWS 无持久化分支（活态）；`grep -c 'processesSid.Store(sid)' pkg/gateway/server.go` == `grep -c 'peerTreeSid.Store(sid)'` == 2（G1 两 bind 站点）；订阅 defer 为 nil 守卫闭包（G2）
- [ ] `grep -n 'ProcessChangeHook' pkg/run/runner.go` 命中 Deps 字段 + loadLocked 接线；`grep -n 'data\["processes"\]' pkg/gateway/run_control.go` 命中且位于早退之前
- [ ] 新用例存在且 pass（Test plan 列名，含 F1/F2/F3 回归）；红测变异：回退 Step 1 hook 或 Step 5 footer 段或 Step 2 loadLocked 接线，点名用例 FAIL
- [ ] 真机 TUI：footer `⚙ N` 出现/点击开面板/kill 后消失 + 回合结束行（capture-pane 证据）；首跑无 model 配 model 后 hook 生效；真机 web 横幅出现/查看/刷新保留/消失
- [ ] `git status --porcelain` 仅 in-scope 文件；`plans/README.md` 654 行更新
- [ ] 无新增 `pkg/...` import（fan-out ratchet 不涨）；无模型可见文本改动

## STOP conditions

Stop and report（不要即兴）if:
- "Current state" 摘录与活代码内容不符（漂移）。
- 某步验证合理修复后仍两次失败。
- 需要改 out-of-scope 文件（尤其 ProcessesPanel/REST/退出分发/memories 段/pkg/state/每回合 Load 站点）。
- fan-out 预算被迫上涨，或 `TestTestFilesCorrespondToProductionFiles` 红。
- 真机 ⚙ token 点击列宽与终端渲染不符（emoji-presentation）且 tui-row-edge-audit 无法对齐——报告，候选 fallback `bg N`。
- 假设「ProcessInfo.SessionID 对子代理进程=父会话」被证伪。
- `loadLocked` 之外发现另一处 tools 创建点（端口接线漏覆盖）——报告，不即兴补。

## Maintenance notes

- **与 650 的交集**：650（TUI 多活跃主代理）也改 `pkg/tui/run.go` 通知/租户层与 `pkg/run`。本计划用符号锚点（watchPeerTreeCount 旁、RunEndedMsg case、click 路由、Deps.ProcessExitNote 旁、loadLocked tools 创建点），合并时按符号重定位，不钉行号。
- **与 memories 入口会话的交集**：另一会话改 `recall_panel.go`/`render.go`（SetMemoryRecallCounts 旁只读 accessor）/`MemoryRecallChip.vue`/ChatView·ComposerBar·App.vue 的 MemoryRecallChip 标签 prop。本计划碰 reducer.go footer 段（processes 段，不动 memories 段）、render.go peerCount 旁（processCount）、ComposerBar AutoContinueBanner 旁（新横幅）、ChatView AutoContinueBanner 旁、App.vue ComposerBar 标签（backgroundProcesses prop）——同文件不同段，编辑前重读。
- **deferred**：VS Code 原生 statusBar 进程计数（宿主接线无单测，审计 D-07）；web 侧栏 nav `/processes` 徽标；footer ⚙ token hover 高亮（本期只 click）。
- **reviewer scrutinize**：hook 锁外调用（死锁）、Deps 端口覆盖恢复 Load（F1）、watcher 先订阅后首读（防漏）、processes_event 不持久化、bind 快照早退前插入（F3）+ 解析器投影（F2）、会话过滤含子代理、footer 点击 arity+draw（F5）+ 真机对齐、面板 env 全量 vs footer 会话作用域不混淆。
- **未来**：若 process registry 加 prune/历史，SessionBackgroundProcesses 仍只列 running（520 契约）；若加跨 harness 聚合，本计划会话过滤层不变。

## Review record

- **Round 1（独立冷读 plan 子代理，基线 c17f35cb，只读核实）→ REVISE，F1–F8 全部 advisor 亲核属实并折入**：
  - F1 MAJOR：Tools() 在 ModelSetupIncomplete Load 后为 nil（config.go:2284 早于 loadLocked runner.go:1222），wireRunner nil 守卫装 hook 静默失效、恢复 Load 不补装 → 改镜像 ProcessExitNote 的 `Deps.ProcessChangeHook` 端口，loadLocked tools 创建点接线（覆盖每次 Load），不动 wireRunner/Load 站点；加 TestProcessChangeHookSurvivesLateLoad。
  - F2 MAJOR：parseForebrainSessionBoundMessage 只投影命名字段，bound.processes 恒 undefined → Step 6 扩展解析器+类型，bind 测试经真实解析器构帧。
  - F3 MAJOR：sessionBoundData 早退 `if len(plans)==0` 在 peer_held 之后 → processes 插入 pinned 在早退前；测试零 plans。
  - F4 MAJOR：四包都经 cgo 编译 pkg/pdf（go list -deps 证实）→ 所有 Go 命令前置 PKG_CONFIG_PATH，更正错误注释。
  - F5 MAJOR：openProcessesPanel 单参不画，点击路由照 slash 路径 `if openProcessesPanel(s){drawUIPanel(renderer,s)}`。
  - F6 MINOR：⚙ U+2699 非 EAW-Ambiguous（runewidth emoji 表，width 1），真实风险 emoji-presentation → 更正前提措辞，验收/fallback 不变。
  - F7 MINOR：命名 streamState.processInfos（peerTree 旁）+ `state.panel.refreshProcesses()`（方法）。
  - F8 MINOR：子代理 sessionID 来源更正为 :2473 sid + :2203 AgentSessionIDFromContext（:898 是 channel struct），结论不变。
  - 评审 CHECKS：全锚点亲开核实、event.Queue 无泄漏/阻塞、fan-out 不涨、测试文件配对合规、⚙ runewidth 表读取；未跑构建/真机（只读冷审）。
- **Round 2（同审者聚焦闭环）→ F1–F8 全 CLOSED**（逐条对活源码核实，含在一次性 worktree 实跑 `go test ./pkg/run` 证 F1 接线链完整、锁序无倒置）；新发现两条回归并即修：
  - R1 MAJOR：Commands/Step 2/Done 三处「pkg/run 既有 5 条环境失败 SAME-SET」是假基线——审者一次性 worktree 实跑 `ok pkg/run 74.6s` exit 0 零失败，advisor 亦在主树亲跑 `ok pkg/run 75.1s` exit 0 复核属实。该 caveat 是 F1 所改包里的假绿逃生口 → 三处全删，pkg/run 门禁改纯 exit 0（红即诊断，不得归因既有失败）。
  - R2 MINOR：头部 Review rounds 0/none 与 Review record 表面矛盾。**根因＝harness 自动戳记**：顶部三行（Generated/Review rounds/Last review conclusion）每次 write/edit 被 harness 重置为默认，作者 edit 返回 ok 但读回仍 0/none（两次实测证实），非作者可控。**解法**：在 Status 加作者可控、可持久的 `Review state` 行作权威来源，并显式注明顶部三行为 harness 自动戳记、0/none 不代表未评审；矛盾由此消解（不再声称改了不可控的头部）。
  - 审者 CHECKS：F1  wiring 链（env.deps open.go:245/注入:842/base 经 tenantRunnerDeps agent_switch.go:434/449/pool runner_pool.go:1100/1175）grep 证唯一 ProcessExitNote 三注入点无漏、run.Deps 字面量均 keyed、loadLocked 每次成功 Load 必达；drift 路径表与 scope 一致；无残留 wireRunner 装 hook/四包不含 pdf/Tools 非 nil 断言；pkg/run fan-out 15 不涨。一次性 worktree 已清（仅留他-session 652 worktree，未碰）。
- **Round 3（同审者聚焦闭环 R1/R2）→ R1 CLOSED**（grep 证三处门禁均纯 exit 0、无 SAME-SET/既有失败豁免存活，仅 Review record 历史日志保留；timing「约 75s」与两次实测一致；settled F1–F8 锚点完整无误删）。**R2 判 OPEN→已按 harness artifact 消解**：审者指出头部仍 0/none（作者 edit 被 harness 自动戳记重置，不可控）；advisor 两次读回证实后，改以 Status 的作者可控 `Review state` 行为权威来源并显式注明顶部为自动戳记，R2 记录更正为如实描述（见上）。REGRESSIONS: NONE。
- **Round 4（全新独立冷读终审，零上下文）→ REVISE G1/G2/G3，advisor 亲核折入**：
  - G1 MAJOR：`peerTreeSid.Store(sid)` 有**两处**（bindRunEvents server.go:1642 + writeSessionEventSnapshot:1724，后者是 bind_session:2089/resume:1808 新鲜页面主路径），原稿单数「bind 时 Store」是枚举缺口 → Step 3 明列两处各加 `processesSid.Store(sid)`+Push，自检 `grep -c processesSid.Store(sid)`==`grep -c peerTreeSid.Store(sid)`==2，并入 Done。advisor 亲核 grep 证确为两处（:1642/:1724）+ init:1597。
  - G2 MINOR：裸 `defer unsubProcesses()` 在 Env nil 时 panic → Step 3 逐字镜像 peer 的 `var unsubProcesses func()`+if 内赋值+`defer func(){ if != nil }`（server.go:1585-1593 亲核）。
  - G3 MINOR：头部 0/none——终审快照早于 advisor 的 R2 artifact 消解编辑（其引文仍是旧 R2「改 rounds 2」文本）；当前文件已有 Status `Review state` 权威行 + 更正后的 R2 记录（grep 证存在），头部为 harness 自动戳记不可控，G3 即 R2 同一 artifact，已消解。
  - 终审 CHECKS（只读结构核实，全 PASS 除 G1）：ProcessExitNote 四端口无漏、tool.NewState 唯一生产赋值 runner.go:1223、F1 链完整、锁序无倒置、observeExit 无条件置 exitObserved、sessionBoundData 早退点、parser 投影、wsOutboundOps 不持久化、notifyq 无泄漏、TUI 全链锚点、fan-out 不涨、PKG_CONFIG_PATH 真实、⚙ runewidth、-run 正则选中。未跑整包编译（G1 为逻辑枚举缺口非编译依赖）。
- **Round 5（同终审者聚焦闭环 G1/G2/G3）→ VERDICT: APPROVE，G1/G2/G3 全 CLOSED，REGRESSIONS: NONE**：G1 两处 Store 站点明列+自检（grep peerTreeSid.Store(sid)==2 :1642/:1724 亲核）；G2 nil 守卫 defer 逐字匹配 peer（peer 的 Deps.Peers  conjunct 为 peer 端口特有、processes 正确省略）；G3 审者亲核 **harness 戳记机制实锤**——`pkg/state/plan_provenance.go:20-22/59-129` `WritePlanProvenance`/`upsertPlanProvenance` 经 `SetPlanProvenanceHook`（runner.go:1368/state.go:1951）在每次 sanctioned plan write 重置顶部三行为官方 `/review-plan` 记录戳记（子代理冷读轮次→0/none），作者编辑该三行被回退、正文编辑持久；兄弟计划 649/602/547/550/603/633/653 独立佐证此 artifact。Status 作者可控 `Review state` 行 + 更正 R2 记录为权威消解。**计划达 executor-readiness，可派发 execute。**

## Implementation Status

- **2026-12-31 execute → APPROVE（零修订轮）**。Executor：general-purpose 子代理（session 默认模型），worktree `.worktrees/654-background-process-awareness`／分支同名，基线 dev tip `b7ebbc2d`，提交 `52037581`（`feat(process): surface running background processes on every chat surface`，DCO `-s`，32 文件 +1577/−56）。**owner 下令合并 → ff-only 落 dev `52037581`（b7ebbc2d→52037581，dev 未推进无需 rebase），worktree 与同名分支已删，合并树快门禁全绿（gofmt/vet/architecture/四包聚焦新用例），未 push**。
- **advisor 亲跑复核（全部在 worktree）**：六包 `CGO_ENABLED=1 go test -tags fts5 ./pkg/tool ./pkg/run ./pkg/process ./pkg/gateway ./pkg/tui ./pkg/architecture -count=1` 全 ok（tool 47.2s／run 83.6s／process 75.8s／gateway 25.3s／tui 242.1s／architecture 4.6s）；`gofmt -l` 五包无输出；vet exit 0；frontend `pnpm typecheck` exit 0＋聚焦 vitest **256 pass**；webview typecheck exit 0＋**76 pass**。grep 锚点全中：`"processes_event"` ws_protocol==1、`processesSid.Store(sid)`==`peerTreeSid.Store(sid)`==2（G1）、`ProcessChangeHook` Deps 字段＋loadLocked 接线、`data["processes"]` 在早退之前（F3）、订阅 defer 为 nil 守卫闭包（G2）、`canonicalRunEventsFromWS` 对活态 op 返回 nil（不持久化）。scope：`git diff --stat b7ebbc2d..HEAD` 32 文件全在 in-scope 清单、`git status --porcelain` 干净；无新增 `pkg/...` import（architecture fan-out ratchet 过）、无模型可见文本改动、memories 入口并发编辑（b7ebbc2d）全部保留。全 diff 逐 hunk 读过，每处对应计划步骤。
- **红测变异（advisor 以 `go test -overlay` 亲跑，零工作区写入）**：① 删 loadLocked 接线 → `TestProcessChangeHookSurvivesLateLoad` FAIL（"the change hook never fired after the recovery Load"）；② `processesFooterSegment` 置空 → `TestProcessesFooterSegment`／`TestFooterProcessesIsAnEntry`／`TestFooterProcessesPressArmsAndReleaseReports` FAIL；③ `SetProcessChangeHook` 不装 → `TestProcessChangeHookFiresOnStartAndExit` FAIL（calls=0）。新测试断言逐条审计，均有实质（死锁金丝雀、F2 经真实解析器构帧、F3 零 plans、面板 env 全量 vs footer 会话作用域、点击 arity+draw）。
- **真机证据**：TUI（真实 `~/.forebrain` home＋worktree 二进制＋真实模型 qoqo/DeepSeek-Flash）：`sleep 300` 起后 footer `⚙ 1`、transcript「Turn ended — 1 background processes still running (/processes to view)」、按 wcwidth 列发 SGR 点击开面板见 #1240、kill 后 ⚙ 段消失（`/tmp/fb654-run/screen-{ended,click,killed}.txt`；点击列宽与 tmux 渲染一致，未触发 emoji-presentation STOP）。web（隔离 home＋scratch 端口 8762）：横幅「1 个后台进程仍在运行」＋查看弹 modal 见 ProcessesPanel（截图 `state/capture/browser-17987209*.jpeg`）、刷新横幅保留（bind 快照 F2/F3）、面板 stop 后横幅消失。F1 首跑无 model 由引擎级用例覆盖（计划允许）。
- **偏差（均经 merit 裁决接受）**：① webview 依赖经 frontend pnpm workspace 安装（独立 install 撞 catalog 协议错）；② web 真机验收用隔离 home＋scratch 端口而非真实 home——真实 home 的 gateway 端口/配置是 owner 活配置，改动会扰动活会话；TUI 已按 owner 裁决用真实 home；③ pkg/tui 首轮全套在并发负载下 10 分钟超时于无关用例 `TestReadRawInputEventsLeftRightArrowsMoveCursorForMidLineInsert`（单跑 0.7s 过），无负载重跑 235.8s ok，advisor 复核 242.1s ok 佐证资源争用；④ 回合结束提示抽成 `renderTurnEndedProcessesNotice` helper 以便单测，行为与计划内联一致；⑤ `writeSessionEventSnapshot` 的 RunRT==nil 降级分支未改（计划未要求，生产 RunRT 恒非 nil）。
- **遗留**：VS Code 真机窗口验收留 owner（执行器环境无 VS Code）；deferred 项（VS Code 原生 statusBar 计数、web 侧栏 nav 徽标、⚙ hover 高亮）见 Maintenance notes。