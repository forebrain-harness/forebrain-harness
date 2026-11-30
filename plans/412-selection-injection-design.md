# Plan 412 设计：每轮自动附带当前选区上下文（editor → agent 注入钩子）

> **性质**：plan 412 的 Step 2 产物（设计文档）。基线 `b9554901`。
> **Step 1 结论**：harness 侧最小接缝 = 既有 pre-hook 的 `SystemAddendum` 通道，落点 `pkg/assembly.Hook.run`（ContextEngine 钩子）。
> **不做**：完整实现（plan 412 Out of scope）。Step 3 spike 未做，原因见 §5。

---

## 0. 结论（TL;DR）

| 问题 | 结论 |
|---|---|
| 注入时机 | 每轮。插件宿主在**每次** `start_run` 时读当前 active editor 的选区，有选区就带。 |
| 接缝 | `ws start_run.message.editor_context` → `turn.TurnRequest.EditorContext` → `tool.WithEditorContext(ctx, …)` → `assembly.Hook.run` 渲染进 `SystemAddendum`。 |
| 作用域 | 按**谁带数据**限定：只有插件宿主构造该字段；TUI／web 不构造 → 不注入。不是按 surface 判定（今天 app-server 的 ws Origin 硬编码成 webchat，见 §2.3）。 |
| 开关与默认 | 插件设置 `forebrain.autoSelectionContext`（boolean，默认 **开**）。harness 侧不加 `features.*` 开关——harness 只注入被给的数据，策略属于 editor 侧。 |
| 上下文预算 | addendum 是**尾部单条 meta 消息**，变化时替换（`pkg/run/transcript.go:62`），不随轮次累积；建议给选区设上限（§2.5）。 |
| STOP 条件 | 两条都不触发（§3）。 |
| 与 411 的关系 | 411（IDE MCP，agent→editor）与 412（editor→agent）是同一个「editor bridge」的两半，建议合并设计（§2.7.5）。 |

---

## 1. Step 1：harness 侧注入点（确切文件／符号）

### 1.1 既有 per-turn 外部上下文通道

仓库里「每轮附加一段外部上下文」的**唯一 canonical 通道**是 pre-hook 的 `SystemAddendum`：

| 环节 | 文件:行 | 符号 |
|---|---|---|
| 通道类型 | `pkg/hook/hookctx.go:15-20` | `PreHookResult{Text, SystemAddendum}`、`AgentHook` |
| 多钩子合并 | `pkg/hook/pipeline.go:91-105` | `AgentPipeline.Run` 把每个 hook 的 `SystemAddendum` 顺序拼接（`:101-102`） |
| 进入 run ctx | `pkg/run/run.go:255-269` | `RunPipeline`：`pre.SystemAddendum` → `tool.WithSystemAddendum(ctx, …)`（`:268`） |
| ctx 存取 | `pkg/tool/state.go:193,352-365` | `ctxKeySystemAddendum`、`WithSystemAddendum`、`SystemAddendumFromContext` |
| 进模型 prompt | `pkg/run/transcript.go:31-40,177,214,244` | `promptCacheEnvironmentMessage`（`IsMeta=true`）追加为**尾部单条** meta 消息；`changedPromptCacheEnvironment`（`:62`）在内容变化时**替换**，不新增 |
| 已装好的钩子 | `pkg/process/open.go:821-831` | `AddCorePreHooks(...)` → `env.Hooks`；`ContextEngine: ctxEngine.Hook()`（`:824`） |

已走这条通道的先例：`<git_context>`（`pkg/assembly/git.go:115-131` 的 `Render`，`GitPreHook` 在 `:153`）、`<forebrain_rules>`（`pkg/assembly/rules_hook.go:105`）、`<forebrain_task_context>`（`rules_hook.go:114-119`）、TUI 的 `<project_context>`（`pkg/tui/chat_session.go:635-662`，经 `env.Hooks` 的 `pipe().Add("00-project-context", …)`，`pkg/tui/notify.go:1839`）。

### 1.2 为什么不是 `pkg/assembly` 的 Engine / Source

plan 412 的 Evidence 已经指出 `contextPressureForInjectedContext`（`pkg/assembly/engine.go:159`）只是压力计算。补充核实：

- `assembly.Engine.Build`（`pkg/assembly/engine.go:26-154`）产出的 `ContextItem` 只写进 `AssemblyResult.Items`，由 `SnapshotWriter` 存进 `tools.SetContextSnapshot`（`pkg/process/open.go:803-809`）。
- 该 snapshot 的消费者是 **／context 报告**（`pkg/turn/context.go:71-160`）与**压缩前预检**（`pkg/assembly/preflight.go`），**没有任何一处把它拼进模型 prompt**。
- `AssemblyRequest`（`pkg/assembly/types.go:42-59`）的外部输入只有 `Query`／`WorkingDir`／`Mode` 等，**没有**外部注入字段。

所以「每轮注入一段外部上下文」不能落在 assembly 的 Source 接口上——那会改上下文装配的核心契约（正是 STOP 条件之一）。

### 1.3 接缝形状（最小）

```
插件宿主（VS Code）
  │  ws start_run.message.editor_context
  ▼
pkg/gateway/server.go:896   wsClientMessage.EditorContext        （新增字段）
  │
pkg/gateway/server.go:2794  turn.TurnRequest{EditorContext: …}  （新增一行）
  ▼
pkg/process/run_executor.go:137  agBase = tool.WithEditorContext(agBase, req.EditorContext)
  ▼
pkg/assembly/hook.go:165     Hook.run 读 ctx → out.SystemAddendum
  ▼
pkg/hook/pipeline.go:101     合并进 PreHookResult.SystemAddendum
  ▼
pkg/run/run.go:268           tool.WithSystemAddendum
  ▼
pkg/run/transcript.go:244    尾部 meta 消息（变化时替换）
```

新增代码量：`wsClientMessage` 1 个字段、`TurnRequest` 1 个字段、`runExecutor` 1 行、`tool` 1 组 ctx 存取、`assembly.Hook.run` 约 5 行 + 1 个渲染函数。**不动** `AssemblyRequest`／`Engine.Build`／`Source` 接口／hook pipeline 契约。

### 1.4 类型放哪个包

候选与取舍：

| 落点 | 可行性 | 结论 |
|---|---|---|
| `pkg/turn` | ✗ `turn` 已 import `assembly`（`pkg/turn/model.go:16`），放 `turn` 则 `assembly` 无法引用（`assembly` 不 import `turn`，会成环） | 否 |
| `pkg/assembly` | ✗ `pkg/tool` 不能 import `assembly`（`assembly` import `tool`，`pkg/assembly/hook.go:14`），而 ctx 存取在 `tool` | 否 |
| `pkg/hook` | ✗ `turn` 不 import `hook`（`grep -rn "pkg/hook" pkg/turn` 无命中） | 否 |
| **`pkg/tool`** | ✓ `turn`（`pkg/turn/approval.go:19` 等）、`gateway`、`process`、`assembly` **都已** import `tool`；且 `tool` 已有结构化 ctx 值先例：`SubagentToolPolicy`（`pkg/tool/state.go:523`）、`ToolCompletionPayload`（`:923`） | **采用** |

即：`tool.EditorContext`（结构体）+ `tool.WithEditorContext` / `tool.EditorContextFromContext`，与 `SubagentToolPolicy` 同型。

---

## 2. 设计

### 2.1 数据形状

```go
// pkg/tool/state.go（拟增）
type EditorContext struct {
    FilePath    string             `json:"file_path"`
    RelPath     string             `json:"rel_path,omitempty"`
    LanguageID  string             `json:"language_id,omitempty"`
    StartLine   int                `json:"start_line"`   // 1-based，与编辑器 gutter 一致
    EndLine     int                `json:"end_line"`
    Selection   string             `json:"selection"`
    Diagnostics []EditorDiagnostic `json:"diagnostics,omitempty"`
}

type EditorDiagnostic struct {
    Line     int    `json:"line"`
    Severity string `json:"severity"`
    Source   string `json:"source,omitempty"`
    Message  string `json:"message"`
}
```

渲染（拟增于 `pkg/assembly`，与 `<git_context>`／`<forebrain_rules>` 同族）：

```
<forebrain_editor_context>
file: pkg/foo.go:10-14
```go
func foo() { … }
```
</forebrain_editor_context>
```

要点：
- 复用插件侧既有词表：`SelectionContext`／`FileContext`／`DiagnosticLine`（`editors/vscode/src/promptBuilder.ts:8-38`）、`diagnosticsOf`（同文件 `:100-109`）、`SEVERITY`（`:41`）。**同一份 severity 拼写**（`ERROR/WARNING/INFO/HINT`）两端一致，避免各写一份。
- 行号 1-based，与 `promptBuilder.buildSelectionPrompt` 的 `startLine`/`endLine` 口径一致。
- 不加「问题」文本：问题是用户消息，不是 context。

### 2.2 注入时机

- **每轮**：插件宿主在组 `start_run` 帧时读 `vscode.window.activeTextEditor`，有非空选区就附 `editor_context`。
- 选区为空（光标停驻、未拖选）→ 不带。Cursor 式「选中一段直接问」的前提就是有选区。
- 换会话／切文件：宿主每次现读，天然是「此刻在看哪几行」，不依赖任何持久化的「上次选区」。
- slash 命令／空文本回合：`assembly.Hook.run` 沿用 `Assemble` 的既有早退（`pkg/assembly/hook.go:49-59`：非 interactive trigger、空文本、`/` 开头一律 `ok=false`），不注入——与 `<git_context>` 完全一致。

### 2.3 作用域（为什么不算污染 TUI／web）

- 钩子 `ContextEngine` 确实装在**所有** surface（`pkg/process/open.go:821`，TUI 也复用 `env.Hooks`，`pkg/tui/chat_session.go:1060-1063`）。
- 但它的输出**只由 ctx 里有没有 `EditorContext` 决定**。TUI（`pkg/tui/...`）与 web gateway 的 ws 处理器（`pkg/gateway/server.go:2794`）都不构造这个值 → 输出为空 → 对它们零影响。
- **残余事实**：app-server 的 ws 回合 Origin 被硬编码为 `turn.SurfaceWebChat`（`pkg/gateway/server.go:2796`），`RunSurface: turn.SurfaceVSCode`（`pkg/appserver/appserver.go:119`）只用于 run 记录／executor label。因此**无法**用 `Origin.Surface` 把注入硬限定在 vscode。
- 结论：作用域是**约定式**（发送方限定），不是**强制式**。web gateway 的 ws 是开放端点，任何客户端都能伪造 `editor_context`——但它只是 prompt 文本，信任级别与用户输入相同，不构成越权。
- 若 owner 要硬隔离：把 app-server 的 stdio ws 路径 Origin 改成 `SurfaceVSCode`（`wsConnOptions` 加 surface 字段，`pkg/gateway/server.go:1346`），这是**另一件事**，不在本设计内。

### 2.4 开关与默认值

- 插件设置 `forebrain.autoSelectionContext`（boolean，默认 `true`），宿主在组帧时读取；`false` 时完全不带字段。
- 声明在 `editors/vscode/package.json` 的 `contributes.configuration.properties`（现有 `forebrain.selectionTarget`／`forebrain.includeDiagnostics` 等，见该文件），并在 `editors/vscode/src/config.ts` 加读取函数（对照 `readAppServerConfig`，`config.ts:13-20`）。
- `editors/vscode/src/manifest.test.ts:79-89` 有一份设置键白名单断言，新增键要同步（该测试只检查「列出的键存在」，不禁止多出的键）。
- **harness 侧不加 `features.*` 开关**：`features`（`pkg/config/config.go:164-188`，`EffectiveFeatures`）是跨 surface 的 harness 策略；而「要不要带选区」是 editor 侧策略。加一个 harness 开关会多一处跨 surface 配置与默认值裁决，收益不足。
  - 若 owner 明确要 harness 侧 kill switch（例如预算考虑统一关），按 `features.editor_context` 模式加（`config.go:164` + `load.go:929-933`），默认开。

### 2.5 与 context budget 的交互

- **不累积**：addendum 是尾部单条 meta 消息，`changedPromptCacheEnvironment`（`pkg/run/transcript.go:62-72`）在内容变化时替换同一条；不随轮次增长。
- **不落盘**：该消息是每次请求时按 ctx 重建的（`pkg/run/transcript.go:177`），不写进 transcript 存储 → 不增长存储，也不进 compaction summary。压缩后下一轮由插件重新注入。
- **预算口径的既有缺口**：`AssemblyResult.ProjectedContextTokens` 只算 `assembly items + query`（`pkg/assembly/hook.go:147`），**不含** addendum。这是 `<forebrain_rules>`／`<git_context>` 早就有的缺口，本设计不引入、也不在本期修。若 owner 要求把 editor context 计入占用，那是「context budget 口径统一」的独立话题（plans/403 相关）。
- **上限**：选区可能很大。建议宿主侧截断（例如 32 KiB／约 8K tokens，超出截断并加一行 `（已截断，用文件工具读全文）`），与 `buildFilePrompt` 的 `FILE_CONTEXT_LIMIT = 64 * 1024`（`promptBuilder.ts:39`）同一思路。具体阈值由 owner 定。
- **延迟**：字段搭既有 `start_run` 帧，**零额外往返**。

### 2.6 插件侧要推什么

宿主有**两条** ws egress，都要能带这个字段：

| 回合来源 | 帧的构造点 | 备注 |
|---|---|---|
| 面板 composer | webview 组帧 → 宿主代理 `webviewRpc.socketSend`（`editors/vscode/src/webviewRpc.ts:329-337`） | 共享 web app 的 `useChatStream.ts:6656-6672` 组 `start_run` |
| 命令（Ask About Selection／Add to Thread） | `SessionSocket.startRun`（`editors/vscode/src/sessionSocket.ts:127-140`） | 由 `commands.ts` 的 `startTurn`（`extension.ts:102-106`）调用 |

**推荐方案（A）：宿主在 ws egress 注入**——一个共用 helper（读 active editor、构造 `editor_context`、截断），分别应用于上面两处。

- 优点：webview（共享 web app）**零改动**；每次发送现读，永远新鲜；无光标移动流量。
- 代价：宿主开始「懂」`start_run` 这个 op（今天它是纯字节代理）。可接受——帧词汇本来就是宿主定义的（`webviewRpc.ts:1-12` 的帧词汇表）。

**备选方案（B）：宿主把选区 push 给 webview，webview 组帧**。

- 优点：宿主保持协议无关。
- 代价：要新增一条 push 通道（对照 `workspace`／`theme`／`locale`，`editors/vscode/webview/src/transport.ts:99-140`）、要动**共享** `frontend/src`（加一个 context provider seam）、还要处理光标移动节流。改动面明显更大。

**行为变化（需 owner 裁决）**：今天 `askAboutSelection`（`commands.ts:61-84`）把选区写进**用户消息文本**（`buildSelectionPrompt`）。新方案下同一命令可以只带 `editor_context` + 问题文本，用户消息更干净、且上下文与用户文本分离。是否切换由 owner 定；不切换也不影响本设计（两条路径并存）。

### 2.7 开放问题（含建议）

1. **注入时机** → 每轮（§2.2）。
2. **作用域** → 仅 vscode，按数据限定（§2.3）；硬隔离需另一件事。
3. **开关与默认** → `forebrain.autoSelectionContext` 默认开；harness 不加开关（§2.4）。
4. **上下文预算** → 上限 + 明确它不计入 `ProjectedContextTokens`（既有缺口，§2.5）。
5. **与 411 的关系** → 411（`plans/411-vscode-ide-mcp.md`，IDE MCP：agent 读诊断／开 diff）与 412（editor→agent 选区）是同一个 **editor bridge** 的两半：
   - 411 需要「子进程 → 宿主」的回程通道（今天没有，411 §证据已核实）；
   - 412 只需要「宿主 → 子进程」的既有去路（ws 帧）。
   - 建议：**合并成一个 editor bridge 设计**再落地（与 plan 411 的 STOP 条件「落地前先决定是否合并」一致）。411 不在本 worktree 的计划副本里（该文件在主任树、未进 `b9554901`），本设计只记录关系，不代替 411 的裁决。

### 2.8 一个附带的边界情况

`validateWSClientMessage`（`pkg/gateway/ws_protocol.go:197-218`）与 handler 的空内容检查（`pkg/gateway/server.go:2181`）都要求 `content`／附件／mention 之一非空。若将来想支持「只带选区、没有问题文本」的回合（让代理主动评论选区），这两处都要把 `editor_context` 计入。**建议本期不做**（`选中一段 → 直接问` 总有问句），但记录在此。

---

## 3. STOP 条件核对

| STOP 条件 | 是否触发 | 依据 |
|---|---|---|
| 接缝落点会污染 TUI／web（无法限定 vscode surface） | **否** | 钩子虽全 surface 安装，但输出由 ctx 数据决定；TUI／web 不构造该数据（§2.3）。残余是「约定式作用域」，已写明。 |
| 需要改上下文装配的核心契约 | **否** | 不动 `AssemblyRequest`／`Engine.Build`／`Source` 接口；只加一个 ctx 值 + 一个既有 hook 的输出（§1.2、§1.3）。 |

---

## 4. 成本估计（若落地）

**harness（约 5 处，均为加法）**
- `pkg/tool/state.go`：`EditorContext`／`EditorDiagnostic` 类型 + `WithEditorContext`／`EditorContextFromContext`（对照 `SubagentToolPolicy`，约 30 行含注释）。
- `pkg/turn/model.go:40`：`TurnRequest.EditorContext` 1 字段。
- `pkg/gateway/server.go:896`：`wsClientMessage.EditorContext` 1 字段；`:2794` 的 `TurnRequest` 加 1 行。
- `pkg/process/run_executor.go:137` 后：1 行 `tool.WithEditorContext`。
- `pkg/assembly/hook.go:165`：`run` 里加约 5 行 + 一个渲染函数（对照 `git.go` 的 `Render`）。

**插件（约 4 处）**
- `package.json` 设置声明 + `l10n`（`package.nls.json`／`package.nls.zh-cn.json`）。
- `src/config.ts` 读取函数。
- 一个共用 helper（读 editor、截断、构造字段）+ 两条 egress 的调用。
- 测试：helper 单测 + `webviewRpc`／`sessionSocket` 的帧形状测试；`manifest.test.ts` 键白名单。

**风险**：MED-低。无迁移、无新依赖、无核心契约改动；主要不确定性是「选区体积」与「约定式作用域是否够」。

---

## 5. Spike（Step 3）：未做，原因与配方

**未做。** 原因：
- seam 本身便宜（§1.3），但 spike 的目的是「验证延迟与体积」，需要一个**真实回合**：插件宿主 + app-server + 一个可用模型。这正是 plan 412 Out of scope 的「完整实现」。
- 延迟结论可以从设计直接得出（搭既有帧、零额外往返）；体积结论是一条尾部 meta 消息（§2.5），也不需要真机。
- 本环境没有可用的模型凭据／VS Code 宿主，跑真机会阻塞。

**若 owner 要做，最小配方**（一步一条，便于复现）：
1. harness：按 §1.3 落 5 处加法；`EditorContext` 用固定文本（例如 `pkg/foo.go:1-2` + `func foo(){}`）。
2. 插件：在 `webviewRpc.socketSend` 里对 `op==='start_run'` 的帧注入 `editor_context`（先只做面板路径）。
3. 起 `forebrain gateway start`（或插件宿主 + app-server），真机发一轮「选中一段 → 问它」，确认代理回答里引用了该选区。
4. 测量：
   - 体积：`/context` 或直接看请求 input tokens，对比「带／不带」两轮的差值（应约等于选区 token 数，且**不随轮次增长**——连发 3 轮验证第 2、3 轮不再增加）。
   - 延迟：`start_run` 到首字节的差值（应无显著变化）。

**Verify**：真机证据（代理引用的选区文本 + 三轮 input tokens 对照）。

---

## 6. 验证命令与基线结果

| 用途 | 命令 | 结果 |
|---|---|---|
| 核心测试 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/assembly/... ./pkg/turn/... -count=1` | **pass**（`ok pkg/assembly 1.910s`、`ok pkg/turn 4.427s`） |
| 插件类型检查 | `cd editors/vscode && npm run typecheck` | **exit 0** |

> 基线说明：fresh worktree 缺 gitignored 的 `third_party/{pdfium,libtokenizers}`，直接跑会 `ld: library 'tokenizers' not found`。按 `skills/fresh-worktree-cgo-libs` 的配方接线后通过：`cp` 主树 `third_party/pdfium/darwin_arm64`、`ln -s` 主树 `third_party/libtokenizers`、改 `pdfium.pc` 的 `prefix=`、跑测试时 `export PKG_CONFIG_PATH=<worktree>/third_party/pdfium/darwin_arm64`。这些是 worktree 本地未跟踪文件，不进提交。
