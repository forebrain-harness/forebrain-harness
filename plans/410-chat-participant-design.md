# Plan 410 设计：把 `@Forebrain` 做成 VS Code 原生 Chat 参与者

**Status**: DESIGN（spike 已落 `c349a3f5`；真机 Chat 验收 **NOT RUN**）
**基线**: `b9554901`（spike 提交 `c349a3f5`）
**性质**: 设计/方向文档，不是构建计划。构建计划需 owner 认可本文后另立。

## 0. 证据标记约定与已确认的 API 形状

- `[静态已确认]`：本会话从 `editors/vscode/node_modules/@types/vscode/index.d.ts` 与当前树源码读到，符号可 grep。
- `[需真机]`：只有真机 VS Code Chat 会话才能确认；本会话环境无交互 Chat，未跑。

静态已确认的 API 形状（`editors/vscode/node_modules/@types/vscode/index.d.ts`）：

- `vscode.chat.createChatParticipant(id, handler)` 返回 `ChatParticipant`。
- `ChatRequestHandler = (request, context, response, token) => ProviderResult<ChatResult | void>`。
- `ChatResponseStream.markdown(value)` / `.progress(value)` / `.button(command)` / `.reference(value)` / `.anchor(value, title?)`。
- `ChatRequest.prompt` / `.references` / `.command` / `.model`；`ChatContext.history`（`ChatRequestTurn | ChatResponseTurn`）。
- `ChatResult.errorDetails`（`ChatErrorDetails.message`）。
- `CancellationToken.isCancellationRequested` / `.onCancellationRequested`。
- `ChatPromptReference.value: string | Uri | Location | unknown`、`.modelDescription`、`.id`。

清单贡献点 `contributes.chatParticipants`（`editors/vscode/package.json`）：本机 VS Code 1.148 的扩展点 schema 为 `required:["name","id"]`、`additionalProperties:false`、`name` 匹配 `^[\w-]+$`；spike 声明 `{id:"forebrain.chat", name:"%chatParticipant.name%", description:"%chatParticipant.description%"}`，合规。

## 1. 会话归属与可见性

**结论：默认落到「当前项目最近会话」，并优先面板正在显示的会话；不做「每个 Chat 会话一个 Forebrain 会话」。**

理由与依据：

- API 不暴露 Chat 会话句柄。`ChatContext` 只有 `history`（`ChatContext.history`），`ChatRequest` 没有 chat session id；participant 无法把一个 Chat 会话稳定映射到一个 Forebrain session。[静态已确认]
- 因此复用既有归属契约 `resolveTargetSession`（`editors/vscode/src/sessionTarget.ts`，顺序 `observed ?? explicit ?? recent ?? null`），与 `forebrain.selectionTarget`（`editors/vscode/package.json`）和命令路径 `ForebrainCommands.send`（`editors/vscode/src/commands.ts`）完全一致。[静态已确认]
  - `observed`：面板当前会话，`extension.ts` 的 `observed`，由 `WebviewRpc` 的 `bindSession`（`editors/vscode/src/webviewRpc.ts`）写入。
  - `explicit`：`forebrain.lastTargetSession`（`commands.ts` 的 `LAST_TARGET`）；Chat 复用同一 memento，让 Chat 与命令收敛到同一会话。
  - `recent`：项目最新会话，`newestSession` + `projectForFolder`（`commands.ts` 的 `recent`）。
  - 三者皆空 → 新建，`ForebrainCommands.create` + `sessionTitle`（`commands.ts` / `sessionTarget.ts`）。
- **可见性：是。** 目标是普通 Forebrain 会话，Sessions 视图（`forebrain.sessionsList`）列出它，面板可打开（`WebviewRpc.openChatSession` / `extension.ts` 的 `focusChat`）。[静态已确认]

取舍：

- 目标 ≠ `observed` 时是否自动 `showSession` 把面板切过去？命令路径会（`commands.ts` 的 `if (target !== observed) await this.deps.showSession(target)`）。Chat 默认**不自动切换**，改为在回复里给一个 `ChatResponseStream.button`「在面板中打开」按钮，避免打断用户正在看的会话。见 Q1。
- Chat 视图的 `history` 与 Forebrain 会话历史是两条独立时间线：Chat 里只显示 Chat 提问/回答，Forebrain 会话同时含面板与 Chat 的轮次。默认**不把 `ChatContext.history` 回放进 prompt**（模型看到的是 Forebrain 会话自身的历史）。见 Q2。

## 2. 上下文注入规则

**结论：复用 `promptBuilder.ts` 的 `buildSelectionPrompt` / `buildFilePrompt` / `diagnosticsOf`，新增一层很薄的「`ChatPromptReference` → `SelectionContext`/`FileContext`」翻译，不另写提示拼装。**

规则：

- `$` 引用（`ChatRequest.references`，`ChatPromptReference`）：
  - `value` 为 `Uri`/`Location` 且指向磁盘文件 → 读文件内容（`vscode.workspace.fs.readFile`，与 `ForebrainCommands.askAboutFile` 同法）构造 `FileContext`；若为 `Location`（带 range）→ 构造 `SelectionContext`。
  - `modelDescription` 可作为该引用在 prompt 里的说明；默认先只用 path 标题，保持与既有格式一致。
  - 非文件引用（symbol、terminal 等）→ 不注入（没有对应 `FileContext`/`SelectionContext` 语义），记到 `OutputChannel`。
- 活动文件/选区：[需真机] VS Code 是否把当前编辑器自动放进 `request.references`（Copilot Chat 有「Current file / Current selection」语义）。若不自动注入，则从 `vscode.window.activeTextEditor` 直接读，构造 `FileContext`（无选区）或 `SelectionContext`（有选区），与 `ForebrainCommands.askAboutSelection` / `askAboutFile` 一致。
- 诊断：复用 `diagnosticsOf`，受 `forebrain.includeDiagnostics`（`editors/vscode/package.json`）控制，与命令路径一致。
- 文件截断：`buildFilePrompt` 已按 `FILE_CONTEXT_LIMIT`（64 KiB 字符）截断并附提示。[静态已确认]
- prompt 块顺序保持既有：`In <path>:lines` / `File <path>:` + fence + diagnostics + question（`buildSelectionPrompt` / `buildFilePrompt`）。[静态已确认]
- 见 Q3：`request.prompt` 放在既有 question 位置（默认是）；多引用时每个引用各占一个 block、问题在最后（默认是）。

## 3. 流式渲染方案与失败/取消的呈现

**结论：用 Chat 自己的 `ChatResponseStream`，不复用 webview 的 markdown 流。** webview 的渲染器在 webview 进程内，扩展宿主画不进去；Chat participant 运行在扩展宿主，只能用 `ChatResponseStream`。[静态已确认]

- 文本：宿主 `SessionSocket` 的 `listener` 已收到每一帧（`sessionSocket.ts` 的 `receive` 先 `options.listener(message)`）。帧形如 `{op:'run_event', data:{type, payload, run_id, ...}}`（`frontend/src/lib/forebrainGatewayRuntime.ts` 的 `parseForebrainRunEventMessage`）。`data.type === 'assistant_delta'` 时 `payload.text` → `response.markdown(text)`（`frontend/src/composables/useChatStream.ts` 的 `assistant_delta` 分支）。[静态已确认]
- 思考：`reasoning_delta` 默认**不渲染**（Chat 无 thinking block API）；见 Q4。
- 生命周期：`run_started`/`turn_started` → `response.progress('运行中…')`；`requires_action` → `response.progress('等待审批…')` + 指向面板的一句说明（见 §4）；`turn_completed` → 结束；`run_error`/`turn_refused` → `ChatResult.errorDetails`。
- 失败：`SessionSocket.startRun` 的 `TurnRefusedError`（`turn_refused`/`run_error`/`turn_withdrawn`）与 `AppServerError`（`appServer.ts`，链路未就绪/无二进制）→ 返回 `{ errorDetails: { message } }`（`ChatErrorDetails`）。忙代码（`commands.ts` 的 `BUSY_CODES`：`session_running`/`session_awaiting_approval`/`session_running_elsewhere`/`session_awaiting_approval_elsewhere`）用引擎原句。[静态已确认]
- 取消：`CancellationToken` 触发时停止再 `markdown`，返回 `undefined`。是否同时取消 Forebrain run：协议支持 `cancel_run`（`pkg/gateway/ws_protocol.go` 的 `cancel_run`，需 `run_id`；webview 已在 `useChatStream.ts` 发 `cancel_run`），但 `SessionSocket` 目前只有 `bind`/`startRun`，没有 cancel 方法。默认**不自动取消** Forebrain run（它是真实 agent 运行，取消是更强的动作，面板可能正在看它）；改为给 `ChatResponseStream.button`「停止」，构建计划里给 `SessionSocket` 加 `cancelRun(runId)`。见 Q5。[需真机决策]
- 注意：`run_event` 也发给面板的观察者路径（`sessionState.ts` 的 `reduceRunEvent`），所以 Chat 发起的回合会出现在面板里（若同会话）。[静态已确认]

## 4. 明确不暴露的语义清单

按「不支持＝无入口」产品边界，Chat 内**不出现**：

- **审批卡**：`requires_action`（`sessionState.ts` 的 `PendingApproval`）在 Chat 里只显示一句「请到 Forebrain 面板批准/拒绝」，审批操作留在面板。[静态已确认]
- **plan dock / checklist**：`plan_updated`（`sessionState.ts` 的 `Checklist`）不在 Chat 渲染。
- **子代理抽屉**：`subagent_spawned`/`subagent_ended`（`sessionState.ts` 的 `reduceRunEvent`）不在 Chat 渲染。
- **交付物卡片**：`run_completed` 的 `artifacts`（`sessionState.ts` 的 `DeliveredFile`）不在 Chat 渲染；如需要，给一个「在面板中打开」按钮。
- **追问队列 / steer**：`forebrain.followUpQueueMode` 的 steer/queue 语义属于面板；Chat 一次请求 = 一个 turn。
- **会话管理 UI**：不在 Chat 里新建/切换会话的控件；归属由 §1 决定。
- **命令 / 键位**：不为 Chat 单独加命令或键位。

理由：这些语义在 Chat 里要么没有对应 UI（审批卡、plan dock、子代理抽屉），要么会与面板的全功能视图重复；统一回面板，呼应「不支持＝无入口」。

## 5. 与「每窗一个 app-server」生命周期的关系 + 开放问题与取舍

- **复用同一 `AppServerLink`**：`extension.ts` 的 `boot()` 每窗一个子进程，`requireLink()` 取它；Chat participant 不得自起进程。[静态已确认]
- **复用同一 `SessionSocket`**：`extension.ts` 的 `onConnectionState` 在面板 ready 时创建/绑定 socket；Chat 用 `socket.bind(target, 0)` + `socket.startRun(target, prompt)`（`sessionSocket.ts`）。若 socket 尚未创建（面板未 ready），先确保链路 ready，否则 `errorDetails` 指向面板。[静态已确认]
- **共享 listener**：Chat 的帧过滤按 `data.run_id === 本次 runId`，避免把面板正在跑的回合流进 Chat。[静态已确认]
- **链路中断**：`AppServerLink` 状态变 `unavailable`（`appServer.ts` 的 `AppServerState`）时，`startRun` 会 reject → `errorDetails`；面板同时显示连接状态。[静态已确认]
- **资源**：Chat 不新增进程/线程；只在宿主 socket 上加一个帧消费者，回合结束即退订。

开放问题与取舍：

- **Q1 归属切换**：Chat 是否自动把面板切到目标会话？默认否，给「在面板中打开」按钮。
- **Q2 Chat history 注入**：是否把 `ChatContext.history` 回放进 prompt？默认否。
- **Q3 多引用/活动编辑器注入的 block 组织**：默认逐个 block + 问题在最后；活动编辑器是否自动注入待真机确认。
- **Q4 `reasoning_delta` 渲染**：默认不渲染。
- **Q5 取消联动**：默认不自动 `cancel_run`，给「停止」按钮。
- **Q6 每 Chat 会话一个 Forebrain 会话**：API 不支持（无 chat session 句柄），明确放弃；若未来 VS Code 暴露句柄再评估。
- **Q7 `requires_action` 的入口**：默认给「打开面板」按钮。

## 确认状态汇总

- **静态已确认**：API 形状、`run_event` 帧形状、既有可复用件（`resolveTargetSession` / `buildSelectionPrompt` / `buildFilePrompt` / `diagnosticsOf` / `SessionSocket.startRun` / `httpBackend` / `cancel_run` 协议）。
- **需真机**：`request.references` 是否含活动文件/选区、`assistant_delta` 实际渲染、`errorDetails`/取消的呈现、按钮行为。真机 Chat 验收本会话 **NOT RUN**（环境无交互 VS Code Chat 会话）。
