# Plan 549: TUI 的会话锚点——右缘刻度轨、锚点列表面板与 Alt+↑/↓ 跳转

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**: 基线是 `dev` `7f189cfd`。工作区当前有其它 agent 的
> 未提交改动（可见 `pkg/tui/setup.go`、`pkg/tui/setup_test.go` 等；另有并行计划会追加式
> 修改 `pkg/tui/notify.go`、`pkg/tui/overlays.go`），**不得 revert 或覆盖**；本计划不碰
> 它们。只对 in-scope 路径跑：
>
> ```bash
> git status --porcelain -- pkg/tui/input_events.go pkg/tui/input_events_test.go \
>   pkg/tui/image_open_test.go pkg/tui/reducer.go pkg/tui/render.go pkg/tui/run.go \
>   pkg/tui/plan_drawer.go pkg/tui/session_anchors.go pkg/tui/session_anchors_test.go
> ```
>
> 期望输出为空（in-scope 生产文件在基线上干净）；`git diff --stat 7f189cfd -- <同上路径>` 为空。
> 下面每条内容锚必须命中（**行号漂移不算，内容不一致才算 STOP**）：
>
> ```bash
> grep -Fc 'hotkeyJumpToBottom       inputHotkey = "jump_to_bottom"' pkg/tui/input_events.go                       # 实测 1
> grep -Fc 'func isCtrlEndSequence(seq []byte) bool {' pkg/tui/input_events.go                                      # 实测 1
> grep -Fc 'keyReportSuper = 1 << 3' pkg/tui/input_events.go                                                     # 实测 1
> grep -Fc 'case 0x0c:' pkg/tui/input_events.go                                                                  # 实测 1
> grep -Fc "if uiPanelActive.Load() && b != 0x1b && b != 0x03 && b != '\\t' {" pkg/tui/input_events.go             # 实测 1
> grep -Fc 'if composerReadOnly.Load() && b != 0x1b && b != 0x03 {' pkg/tui/input_events.go                        # 实测 1
> grep -Fc 'var uiPanelActive atomic.Bool' pkg/tui/input_events.go                                               # 实测 1
> grep -Fc 'func TestCtrlOIsUnboundAndNeverEntersTheComposer' pkg/tui/image_open_test.go                         # 实测 1（第 1 步要改写它）
> grep -Fc 'func handleBlockingSlashInput(' pkg/tui/run.go                                                       # 实测 1
> grep -Fc 'case hotkeyJumpToBottom:' pkg/tui/run.go                                                              # 实测 2
> grep -Fc 'func handleIdleHotkey(' pkg/tui/run.go                                                                # 实测 1
> grep -Fc 'func openPeerTreePanel(' pkg/tui/run.go                                                               # 实测 1
> grep -Fc 'func closeUIPanel(' pkg/tui/run.go                                                                    # 实测 1
> grep -Fc 'func panelSelectableRows(panel *uiPanel) []panelRow {' pkg/tui/run.go                                  # 实测 1
> grep -Fc 'type uiPanel struct {' pkg/tui/run.go                                                                 # 实测 1
> grep -Fc 'func (s *streamState) applyPanelAction(' pkg/tui/run.go                                                # 实测 1
> grep -Fc 'func (s *streamState) handleMouse(renderer *Renderer, ev inputEvent) {' pkg/tui/run.go                  # 实测 1
> grep -Fc 'panelProcessCancel  panelRowAction = "process-cancel"' pkg/tui/run.go                                 # 实测 1
> grep -Fc 'renderer.RenderFrame(Frame{Kind: FrameUser, Title: "you", Content: text, Final: true})' pkg/tui/run.go # 实测 2
> grep -Fc 'renderer.RenderFrame(Frame{Kind: FrameUser, Title: "you", Content: displayText, Final: true, turn: foreground})' pkg/tui/run.go # 实测 1
> grep -Fc 'frame := Frame{Kind: FrameUser, Title: "peer"' pkg/tui/run.go                                          # 实测 1（peer 消息，不得标 Anchor）
> grep -Fc 'FrameUser          FrameKind = "user"' pkg/tui/reducer.go                                             # 实测 1
> grep -Fc 'case MsgKindUser:' pkg/tui/reducer.go                                                                 # 实测 1
> grep -Fc 'Kind:    FrameUser,' pkg/tui/reducer.go                                                               # 实测 2（SubagentInputDelivered / subagentPromptFrames）
> grep -Fc 'func (r *Renderer) paintViewportLocked() {' pkg/tui/reducer.go                                        # 实测 1
> grep -Fc 'func (r *Renderer) viewportHoverAt(' pkg/tui/reducer.go                                               # 实测 1
> grep -Fc 'func (r *Renderer) viewportClickToggleAt(' pkg/tui/reducer.go                                         # 实测 1
> grep -Fc 'func (r *Renderer) viewportPressLocked(' pkg/tui/reducer.go                                           # 实测 1
> grep -Fc 'func (r *Renderer) viewportDragLocked(' pkg/tui/reducer.go                                            # 实测 1
> grep -Fc 'func (r *Renderer) viewportRelease(' pkg/tui/reducer.go                                               # 实测 1
> grep -Fc 'type shownScreen struct {' pkg/tui/reducer.go                                                         # 实测 1
> grep -Fc 'type viewportPress struct {' pkg/tui/reducer.go                                                       # 实测 1
> grep -Fc 'func (r *Renderer) liveScreenLocked() shownScreen {' pkg/tui/reducer.go                                # 实测 1
> grep -Fc 'func (r *Renderer) jumpToBottomLocked() {' pkg/tui/reducer.go                                          # 实测 1
> grep -Fc 'func (r *Renderer) ViewportJumpToBottom() {' pkg/tui/reducer.go                                        # 实测 1
> grep -Fc 'spanForBlock(blockID int) (lineSpan, bool)' pkg/tui/reducer.go                                        # 实测 1
> grep -Fc 'viewportRightPadding = 2' pkg/tui/render.go                                                           # 实测 1
> grep -Fc 'func (b *panelBuilder) selectable(selected bool, lead, text string) {' pkg/tui/render.go               # 实测 1
> grep -Fc 'func (b *panelBuilder) hit(col, width int, action string) {' pkg/tui/render.go                         # 实测 1
> grep -Fc 'case "peers":' pkg/tui/render.go                                                                      # 实测 1
> grep -Fc 'func buildPeersPanel(' pkg/tui/render.go                                                              # 实测 1
> grep -Fc 'func (r *Renderer) renderUserMessage(content string) {' pkg/tui/render.go                              # 实测 1
> grep -Fc 'func controlHoverTarget(s shownScreen, col, row int) int {' pkg/tui/plan_drawer.go                     # 实测 1
> grep -Fc 'hoverTargetPeerCount' pkg/tui/plan_drawer.go                                                          # 实测 2
> grep -Fc 'func viewportHistoryWidth(width int, drawerOpen bool) int {' pkg/tui/plan_drawer.go                    # 实测 1
> grep -Fc 'type viewBlock struct {' pkg/tui/tty_session.go                                                       # 实测 1
> grep -Fc 'type viewModel struct {' pkg/tui/tty_session.go                                                       # 实测 1
> grep -Fc 'if origin := state.MessageOrigin(turn.PartsJSON); origin != "" {' pkg/tui/commands.go                  # 实测 1（非空 origin 回放成系统卡，故 MsgKindUser 只可能是本人消息）
> grep -Fc 'Origin  string' pkg/tui/notify.go                                                                     # 实测 1
> ls pkg/tui/session_anchors.go pkg/tui/session_anchors_test.go 2>&1 | grep -c 'No such file'                    # 实测 2（两个新文件都还不存在）
> ```

## Status

- **Priority**: P1
- **Effort**: L
- **Risk**: MED——改的是 `pkg/tui` 的 viewport 绘制、命中测试与按键解码（三个共享最频繁的路径），
  但所有改动只在 TUI 层，不触引擎、不写 transcript、不加接口；rail 只用既有 2 列右留白，
  不重排正文。
- **Depends on**: none（与 `plans/548-session-anchors-web-vscode.md` 无代码依赖，可并行；语义契约两份一致）
- **Category**: direction（feature / UI）
- **Planned at**: commit `7f189cfd`（dev），2026-12-20
- **Owner 已裁决**（2026-12-20，user_interaction）：①锚点＝用户亲自发的每条消息（含排队与中途
  steer；排除 peer / peer_status / process / heartbeat / cron）；②预览＝提问首行 + 该轮助手最终
  答复摘录；③TUI 用既有 2 列右留白里的右缘刻度轨 + 底部锚点列表面板 + `Alt+↑/↓` 跳转；TUI 不做
  悬停预览卡，悬停只高亮刻度。

## Why this matters

长会话里回到某次提问，TUI 目前只有滚轮/PageUp 翻找或 `Ctrl+End` 回到最新。参考截图里的两种
交互——ZCode 的刻度轨（每条用户消息一根刻度、点击跳转）与 WorkBuddy 的「历史提问」浮层列表
（按距离淡出、活动项长刻度、键盘跳转）——在 TUI 的对应物就是：正文右留白里的一列刻度（不占正文
宽度）、`Ctrl+O` 打开的锚点列表（在 composer 区域，非模态），以及 `Alt+↑/↓` 逐锚跳转。语义与
web/VS Code 版完全一致（同一份锚点定义、派生字段与「阅读线」活动锚点规则），三端只差呈现。

## 设计与语义契约（TUI；与 548 web/VS Code 共用同一语义）

### 锚点定义

一条锚点 = 一条**用户亲自发出的消息**，按会话顺序编号（1 起）。TUI 不读 transcript 的
`origin` 字段做判定：回放层（`pkg/tui/commands.go:311-323`）已经把任何非空 `origin` 的 user 行
转成 `MsgKindSystem` 卡片，因此 reducer 产生的 `MsgKindUser` 只可能是本人消息。判定规则：

1. 帧带显式标记 `Frame.Anchor == true`，且 `Kind == FrameUser`、`strings.TrimSpace(Content) != ""`。
2. 只在下列位置打标（全部是本人发出的消息）：
   - `executeComposerSubmission`（提交的提问，`run.go:4889`）
   - `renderDeliveredSteerMessages`（中途 steer，`run.go:3747`）
   - 运行中提交的 `!` 用户 shell 行（`run.go:5836`）
   - reducer `case MsgKindUser`（主对话回放；`reducer.go:2443`，因回放只把 `origin==""`
     的 user 行送进这里，包含回放出来的 `!` 行）
   - reducer `case SubagentInputDeliveredMsg`（子代理视图里送达的消息；仅当
     `strings.TrimSpace(m.Origin) == ""`，即本人键入/steer，peer 等 origin 不打标）
3. **不是锚点**：peer 消息帧（`Title: "peer"`，`run.go:4936`）、子代理派发 prompt
   （`subagentPromptFrames`，`reducer.go:2213`，AgentID 非空、无 Title）、所有
   assistant/thinking/tool/system/status/plan 帧、slash 命令回复、`/btw` 答案。
4. 只有附件没有文字的消息：TUI 的显示文本本身带占位符（如 `[Image #1]`），`Content` 非空，
   是锚点，`title` 即该占位行（与 web 的 `{count} 个附件` 兜底只是呈现差异）。
5. 子代理视图：锚点取自该视图自己的 `perAgentVM`（`activeVMLocked()`），即本人发给该子代理的
   消息；派发 prompt 不是锚点。

### 每条锚点的派生字段

- `title`：`Content` 的第一条非空行，空白折叠为单空格，最多 160 字符（按 rune 计，超出加 `…`）。
- `reply`：该锚点块之后、**下一条锚点块之前**的 `FrameAssistant` 块里，最后一条
  `strings.TrimSpace(Content) != ""` 的正文，经 markdown 净化为单段摘录：去掉围栏行
  （` ``` `/`~~~` 开头）、行首 `#`/`>` 与列表符（`-`/`*`/`+`/`1.` 后跟空白）、
  `[text](url)` 取 `text`、去掉反引号与 `*`/`__` 强调符、空白折叠、最多 300 字符（超出加 `…`）。
  流式进行中的 assistant 块（`Final=false`，Content 是已累积文本）同样参与，取当下内容；
  还没有答复时为空串。
- 锚点的 `row` = 该卡片块在当前布局下的绝对起始行（`viewportRender.spans` 的 `startRow`，
  即用户卡片上边框那一行），`rowCount` = 该块的绘制行数。

### 当前锚点（高亮）与导航游标（与 548 共用同一条规则）

- **阅读线**：**正文区纵向中点**，TUI 即 `readingLine = vr.firstRow + bodyHeight/2`（绝对
  transcript 行）；阅读线锚点 `vpActiveAnchor` = 最后一个「锚点 `row` ≤ readingLine」的锚点；
  若没有（所有锚点都在阅读线下方），取第 1 条；无锚点则 -1。子代理视图用同一公式在它自己的
  布局上计算。`vpActiveAnchor` 每次绘制都按当次布局重算，**只表示阅读位置**，不直接决定高亮。
- **导航游标 `vpAnchorCursor int`**（默认 `-1`）：为 -1 时高亮锚点 = `vpActiveAnchor`；否则
  高亮 = `vpAnchorCursor`。`highlighted = r.highlightedAnchorLocked()`（游标在
  `[0, len(vpAnchors))` 内取游标，否则回落到 `vpActiveAnchor`）是 rail 刻度 `▌`/`█` 的活动
  判定、面板打开时的初始光标与 `Alt+↑/↓` 的基准。
- 设游标：点击刻度、面板 `Enter`/点击行、`Alt+↑/↓` 成功移动都经 `jumpToAnchorLocked(index)`，
  其中 `vpAnchorCursor = index`。**因此即使滚动被夹在边界（贴顶/贴底）或内容根本不足一屏、
  跳转没有产生滚动，被跳到的锚点仍然高亮，`Alt+↑/↓` 也不会钉死在同一个目标上**（548 的
  `cursorIndex` 同义）。
- 清游标（高亮回到阅读线规则）：
  - 手动滚动：`scrollViewportLocked`（滚轮与 PageUp/PageDown/键盘滚动都走它）的 transcript
    分支；
  - 切视图：`setActiveViewLocked`（连同既有 `r.vpHoverRow = -1`）；
  - 尺寸变化：`ViewportResize`（连同既有 `r.vpHoverRow = -1`）；
  - 回到最新：`jumpToBottomLocked`；
  - 锚点身份变化：绘制时若游标越界，或 `anchors[vpAnchorCursor].blockID` 与上一次绘制同下标的
    `blockID` 不同（回放重置/prepend 让下标漂移），置回 -1。**追加**新锚点不动已设游标
    （仍是同一个 blockID）。
  - 程序化的 `jumpToAnchorLocked` 自身设置的 `vpScrollOffset` 不清游标。
- `Alt+↑/↓`：`next = highlighted + delta`；越界（`<0` 或 `>= len(anchors)`）不动并返回 false；
  否则 `jumpToAnchorLocked(next)`。

### 视觉与交互规格

所有颜色用既有 256 色风格（与 `planDrawerAccent = "141"`、边框 `38;5;245` 同一套）；不做新主题。
TUI 不新增任何布局宽度：rail 画在既有的 2 列右留白里，正文换行宽度不变。

1. **右缘刻度轨（rail）**
   - 触发条件：当前视图锚点数 `≥ 2`、`bodyHeight ≥ 8`、`rowWidth ≥ 30`（`rowWidth` 是历史区
     宽度：无抽屉时=终端宽，抽屉打开时=左侧栏宽 `drawerLayout.leftWidth`）。不满足则整条不画、
     无命中区。
   - 位置：列 `railCol = rowWidth - 1`（0 基；历史区最右一列，落在 `viewportRightPadding=2`
     的右留白内；抽屉打开时它在抽屉分隔列左侧，不覆盖抽屉）。
   - 每根刻度画在其**锚点卡片的第一行**（上边框行，绝对 `row` 映射到屏幕行
     `row - vr.firstRow`）。只画屏幕上可见的锚点（`0 ≤ 屏幕行 < bodyHeight`）；两个锚点落在
     同一屏幕行时只画后者一根（更高索引的赢）。
   - 字形与颜色（1 格宽）：
     - 活动锚点：`▌`，色 `141`；
     - 指针悬停的锚点：`█`，色 `255`（悬停项同时是活动项时用 `█` + `141`）；
     - 其余在屏锚点：`▏`，色 `245`。
   - 绘制方式与浮动「Jump to bottom」按钮一致：在拼好的 body 行字符串末尾追加绝对 CUP 覆盖
     （`\x1b[<行>;<列>H\x1b[38;5;<色>m<字形>\x1b[0m`），不改行宽、不折叠正文、不影响行损坏比较。
   - 命中区：该刻度屏幕行的列 `[railCol-1, railCol+1)`（2 格，宽于 1 格字形，便于点击），
     仅当该刻度真的画出时存在。
   - 悬停：指针进入命中区 → `vpControlHover = hoverTargetAnchor`、`vpHoverAnchor = 索引`，
     重绘为悬停字形并抑制该行的普通 transcript 行悬停高亮；移出恢复；同一格重复上报不重绘。
     TUI 无悬停预览卡（owner 裁决）。
   - 点击：在命中区按下 → 清选择并作为控制手势按下（同跳转按钮/⇄ N：拖动不转成文本选择）；
     在**同一刻度**的命中区松开 → 跳到该锚点（居中）。单击事件（`inputEventMouseClick`）路径
     同样直接跳转。滚轮经过 rail 区域不特殊处理，照常滚动 transcript。
   - 抽屉打开时 rail 照画（贴在历史区右缘，即抽屉分隔列左侧）；`planDrawerSplitRow` 之后追加。
2. **`Alt+↑/↓` 逐锚跳转**
   - 解码：接受 xterm 风格 `ESC [ 1 ; 3 A`（Alt+↑）/ `ESC [ 1 ; 3 B`（Alt+↓）与 kitty 键盘协议
     CSI-u 功能键报告 `ESC [ 57352 ; 3 u` / `ESC [ 57353 ; 3 u`。双 ESC 前缀（把 Alt 作为 Meta
     发送 `ESC ESC [ A` 的终端）不在覆盖范围，文档记限制；`Ctrl+O` 列表始终可用。
   - 行为：以**高亮锚点**（导航游标，未设时为阅读线锚点，见上）为基准跳到上一条/下一条；到两端
     （第 1 条按 ↑、最后 1 条按 ↓）不动。无锚点/非 viewport 模式无操作。任何面板打开时
     `Alt+↑/↓` 无效（面板键处理器吞掉未知 hotkey），避免与列表内 `↑/↓` 冲突。
   - `ESC[A` / `ESC[B`（普通上下方向键）行为完全不变（历史/光标/覆盖层导航）。
3. **锚点列表面板（`Ctrl+O` 开关；`kind: "anchors"`）**
   - `Ctrl+O`（字节 `0x0f`）：无面板时打开列表；列表打开时再按 `Ctrl+O` 关闭；
     其它面板打开时忽略；**只读 composer（已结束子代理视图）和面板打开状态下仍能解码**（在读
     字节循环里对 `0x0f` 放行两道闸门；`image_open_test.go` 旧的那条「0x0f 不产生 hotkey」
     断言随之改写，见 Step 1.8）。
   - 面板在 composer 区域（与 `/status`、`/peers`、`/processes` 同一套非模态 `uiPanel`），
     transcript 继续在上方流式绘制，不是模态。
   - 打开时机：`state.panel == nil` 且无模态占用输入（`interactiveInputPauseDepth == 0`）且当前
     视图至少有 1 个锚点；否则静默不打开。打开时对锚点做一份快照（**带 title/reply 派生**，
     见 Step 2(a) 的懒派生规则），光标落在打开瞬间的高亮锚点上（`HighlightedAnchorIndex`）。
   - 头：`title: "Session anchors"`；`subtitle: "Prompt N of M"`（N=光标所在锚点序号 1 起）。
   - 行：每条锚点一行可选行（`b.selectable`），显示 `title`（长标题由面板布局折叠），选中行
     带面板游标 `❯`；每行登记覆盖整行的点击命中 `anchor:<索引>`。
   - 键：`↑/↓`（及 `PgUp/PgDn`）移动选中（`panelSelectableRows` 驱动，越界夹取）；`Enter` 跳到
     选中锚点并关闭面板；`Esc` / `Ctrl+C` 关闭面板（不跳转）；`←/→` 无操作。
   - 鼠标：点击某行 → 跳到该锚点并关闭面板（`panelAction = "anchor:<索引>"` →
     `applyPanelAction`），与 `Enter` 同一结果。
   - 提示行（`b.hint` 会转小写）：`"Enter jump ↑/↓ select Esc close"`。
   - 快照与实时布局：面板只从快照读标题与行数；跳转由渲染器按**当前绘制的锚点列表**（同一顺序，
     锚点只会在尾部追加）解析索引，所以面板打开期间新到的消息不会让跳转错位。面板记录打开时
     的视图 `anchorsView`（`renderer.ActiveView()`）：面板开着时鼠标点子代理卡片会切视图，
     若 `panel.anchorsView != renderer.ActiveView()`，`Enter` 与行点击只关闭面板、不跳转
     （否则会把索引解析到另一个视图的锚点上）。
   - 没有「加载更早的提问」：TUI 回放即整段 transcript（`SurfaceTranscriptMessages` 全量），
     不存在分页。
4. **跳转（居中）**
   - `target = anchor.row - max(0, (bodyHeight - anchor.rowCount) / 2)`，夹到
     `[0, vpLastRender.maxScrollOffset()]`；写入 `vpScrollOffset`；
     `vpFollow = target >= maxScrollOffset`（滚到底才算跟随，否则解除跟随，浮动 Jump to bottom
     按钮照常出现）；`vpFollow` 时清 `vpNewMessages`；清选择/行悬停/控制悬停；设导航游标
     `vpAnchorCursor = index`；随后重绘。
   - 跳转后的高亮由**导航游标**保证（见上「当前锚点（高亮）与导航游标」）：居中后阅读线
     一般也会落在该锚点上，但贴顶/贴底夹取或内容不足一屏时阅读线可能指向别的锚点，高亮仍盯住
     被跳到的锚点，直到用户手动滚动/切视图/缩放/回到底部才交还阅读线规则。
5. **与 web（548）的差异（有意）**
   - 无悬停预览卡（悬停只加粗高亮刻度）；无「加载更早的提问」；rail 刻度画在**真实位置**
     （随内容滚动），不做 web 的等距窗口缩放；列表面板在 composer 区域且行是单行标题（不带答复
     摘录）；多一个 `!` shell 行锚点（web 侧以 `role user` + origin 判定，天然一致）。

## Current state

### 输入层（`pkg/tui/input_events.go`）

- 热键常量：`type inputHotkey string`，`const` 块 53-86；`hotkeyJumpToBottom` 在 77 行。
- 修改键序列工具：`isShiftArrowLeftSequence`（638，Shift+← → `hotkeyEditLastQueued`）、
  `isCtrlEndSequence`（644，Ctrl+End → `hotkeyJumpToBottom`）；它们都在 pendingEscape 续读分支
  （1502 起）于 `escapeSequenceComplete`（1590）之前被检查并 `continue`（1536-1545）。
- CSI-u 解析：`parseKeyReport`（598-616）把 `ESC [ <code> [; <mods>] u` 解成 `code` 与
  「减 1 后」的修饰位；常量 `keyReportCtrl = 1 << 2`、`keyReportSuper = 1 << 3`（590-593）。
  注释写明位含义：shift 1、alt 2、ctrl 4、super 8。**没有 `keyReportAlt` 常量**。
- 普通方向键：`historyBrowseDirection`（653）只看末字节 `A/B`，所以 `ESC[1;3A` 目前会被当成普通
  ↑ 进入历史/覆盖层导航——必须在其之前拦截。
- 控制字节 switch（1801-...）：`0x03`/`0x1b`/`0x02`/`0x16`/`0x10`/`0x18`/`0x0b`/`0x0c`（1859）/
  `0x09`/`'/'`/`\r`/`\n`/`0x7f,0x08`；`0x0f` 目前没有 case，落到 default 的
  `if b < 0x20 { ... continue }`（2020）被丢弃。旧测试
  `TestCtrlOIsUnboundAndNeverEntersTheComposer`（`image_open_test.go:632`）把「Ctrl+O 已从
  open-image 退役、不产生任何 hotkey」钉死了——本计划把 `0x0f` 改绑为 `hotkeyOpenAnchors`，
  必须同步改写该测试（已列入 Scope，见 Step 1.8）。
- 两道闸门在 switch 之前：`composerReadOnly.Load() && b != 0x1b && b != 0x03`（1783，丢弃一切
  输入）与 `uiPanelActive.Load() && b != 0x1b && b != 0x03 && b != '\t'`（1790，面板打开时
  只留 Esc/Ctrl+C/Tab/Enter）。要让 `Ctrl+O` 在这两种状态下也可用，需给两处加
  `b != 0x0f` 例外；pendingEscape 分支（1502）在两道闸门之前，Alt+方向键不受它们影响。
- `uiPanelActive`（`var uiPanelActive atomic.Bool`，2921）与 `setUIPanelActive`（2923）。

### 帧与锚点来源（`pkg/tui/reducer.go` / `run.go` / `commands.go`）

- `Frame` 结构（`reducer.go:77-185`）已有 `Marker`、`MarkdownBody` 等字段，且含切片字段
  （不可 `==` 比较），可安全加 `Anchor bool`。
- `FrameUser` 常量（`reducer.go:41`）；生产代码里的 FrameUser 构造点（grep `Kind: FrameUser`）：
  - `reducer.go:1930` `SubagentInputDeliveredMsg`（`Title: "you"`，`AgentID` 非空；`Origin` 非空
    且可画卡时被 `peerOriginCard` 改写成 `FrameSystem`）
  - `reducer.go:2213` `subagentPromptFrames`（派发 prompt，无 Title）
  - `reducer.go:2445` `case MsgKindUser` → `buildFrame(FrameUser, "you", msg)`（回放本人消息）
  - `run.go:3747`（steer，`renderDeliveredSteerMessages`）、`run.go:4889`
    （`executeComposerSubmission`）、`run.go:5836`（运行中 `!` 行）——都是 `Title: "you"`
  - `run.go:4936` peer 消息帧（`Title: "peer"`）
- 回放：`commands.go:311-323` 把 `state.MessageOrigin(turn.PartsJSON) != ""` 的 user 行转成
  `MsgKindSystem`；`commands.go:324-327` 的 `Message{Kind: kind, ...}` 才进 `MsgKindUser`。
  子代理 worker 回放（`replayWorkerMessages`，`commands.go:1951-1995`）只发
  assistant/reasoning/tool，从不出 `MsgKindUser`。
- 渲染：`renderFrameLinesWithAgents` 的 `case FrameUser:` 调 `renderUserMessage`
  （`render.go:4486`）：首行 `renderSharedBlockBorderLine(blockWidth)`（`─` 横线，5425），
  然后 `› 内容` 行/续行、底边框、一个空行。用户卡片全宽：
  `viewportBlockWidth`（`reducer.go:3035`）对 `FrameUser` 返回 `width + viewportRightPadding`，
  即块宽 = 历史区宽 `rowWidth`（`renderViewport` 的入参 `historyWidth = rowWidth - 2`）。
- 视图模型：`viewBlock`（`tty_session.go:1092`，`id`/`frame`）、`viewModel.blocks`
  （`tty_session.go:1196`）、`activeVMLocked`（`reducer.go:6713`）、`spanForBlock`
  （`reducer.go:3378`）、`lineSpan`（`reducer.go:2932`）、`viewportRender`（`reducer.go:2941`，
  含 `spans []lineSpan`、`firstRow`、`height`）。

### Viewport 绘制与命中（`pkg/tui/reducer.go`）

- `paintViewportLocked`（5439）：
  - `contentWidth := width - viewportRightPadding`（5472）；composer 构建后
    `bodyHeight := height - composerHeight`（5681）；`drawerLayout, drawerOpen :=
    r.planDrawerLayoutLocked(width, bodyHeight)`（5697）；`rowWidth := width`，抽屉打开时
    `rowWidth = drawerLayout.leftWidth`、`historyWidth = viewportHistoryWidth(width, true)`
    （5698-5707）；`vr := renderViewport(activeVM, historyWidth, bodyHeight, offset, ...)`
    （5718）；`r.vpLastRender = vr`（5719）。
  - body 行循环 5759-5827：`canvasRow(vr.lines[row], rowWidth)`，选择/悬停高亮，抽屉
    `planDrawerSplitRow`（5824）；`r.vpHistoryProgress = historyProgress`（5830）。
  - 浮动 Jump to bottom（5837-5848）以 `rows[buttonRow] += fmt.Sprintf("\x1b[%d;%dH...")`
    绝对 CUP 覆盖；这就是 rail 刻度要照用的绘制手法。
  - composer 行与进度/⇄ 令牌悬停（5849-5895）；行写出/损坏比较 5950-6006。
- 屏幕命中快照：`shownScreen`（7700-7732，含 `render`、`bodyHeight`、`jumpButton`、
  `peerCount`、`historyProgress`、`overlayHits`、`view`）、`liveScreenLocked`（7900-7930）、
  `recordScreenLocked`（7944）、`screenAtLocked`（7978）、`screenSpan.contains`（7744）。
- 悬停：`viewportHoverAt`（7312-7347）调用 `controlHoverTarget(s,col,row)`
  （`plan_drawer.go:936`：先 `s.peerCount` 再 `planDrawerHoverTarget`），只在目标变化时重绘
  （7340 的变更比较）。悬停目标常量在 `plan_drawer.go:443-450`（`hoverTargetNone/Progress/Close/
  PeerCount`）。
- 点击/按压：
  - `HandleMouse`（7170-7199）分派；`inputEventMouseClick` → `viewportClickToggleAt`（7210）。
  - `viewportClickToggleAt` 顺序：`s.peerCount` → `planDrawerClickLocked` → `s.jumpButton` →
    `transcriptClickLocked`。
  - `viewportPress`（8009）已有 `onJumpButton`/`onPlanDrawer`/`onPeerCount` 控制手势标记；
    `viewportPressLocked`（8176）对它们逐一 `selectClearLocked` 后 arm；`viewportDragLocked`
    （8274）对它们 `return` 吞掉拖动；`viewportRelease`（8452）对 `onPeerCount` 返回
    `viewportClick{peerCount: hit}`。
  - `renderer.HandleMouse` 返回的 `viewportClick`（8027）在 `run.go:2919 handleMouse` 消费：
    `panelAction != ""` → `applyPanelAction`（`run.go:2945`，目前只处理 `peers`）；
    `peerCount` → `openPeerTreePanel`。
- 滚动：`scrollViewportLocked`（7100）设置 `vpScrollOffset`/`vpFollow = next >= maxOffset`；
  `viewportScrollAtLocked`（6774）按抽屉/overlay/composer 分派，默认滚 transcript。
- Renderer 字段区：`render.go` 286+（`vpHoverRow`/`vpControlHover` 在 515-530，
  `vpHistoryProgress`/`vpOverlayHits` 在 561-570，`vpHoverProgress` 在 576，`vpLastRender` 在 440
  附近）；构造函数 `newRendererAt`（`render.go:773-781`，零值字段需显式初始化的在这里给，
  例如 `vpHoverRow: -1`）。

### 面板（`pkg/tui/run.go` / `pkg/tui/render.go`）

- `uiPanel`（`run.go:6859-6907`，字段 `kind/tab/peers/expanded/page/cursor/.../top/notice/...`）。
  `kind` 现有 `"status"|"mcp"|"lsp"|"peers"|"processes"|"btw"`。
- 打开/关闭：`openStatusPanel`（6960）/`openMCPPanel`/`openLSPPanel`/`openProcessesPanel`（7024）
  都 `setUIPanelActive(true)` 并 `state.panel = &uiPanel{... top: true}`；`openPeerTreePanel`
  （7065）`kind: "peers"` 后 `drawUIPanel`；`closeUIPanel`（7044）`setUIPanelActive(false)` +
  `state.panel = nil` + `renderer.EndOverlay()`。
- 键路由：空闲循环 `if state.panel != nil { if !handleUIPanelKey(renderer,&state,ev) {
  closeUIPanel; renderComposerWithState } continue }`（`run.go:968-978`）；运行中
  `run.go:5755-5762` 同构（关闭后 `closeUIPanel` 即可，`EndOverlay` 重绘）；`handleUIPanelKey`
  （7130-7203）：Esc→`panel.back()`、Ctrl+C→false、←/→→`panel.back()`/`switchTab`、
  ↑/↓/PgUp/PgDn→在 `panelSelectableRows(panel)` 上移动 `cursor`（空则 `ViewportScrollOverlay`）、
  Enter→`panelAccept`（7194-7200）。未知 hotkey 返回 true（面板保持）。
- `panelSelectableRows`（7558-7618）：lsp/processes/btw 各自分支，其余按 mcp 走
  （`panel.inv == nil` 返回 nil）。`panelRow`（7549-7553：`label string; action panelRowAction;
  value string`）；`panelRowAction` 常量 7368-7393（含 `panelProcessCancel` 在末尾）。
- 绘制：`drawUIPanel`（`render.go:8597`）→ `buildUIPanel`（8615，switch `kind`）；
  `panelBuilder`（8699）方法 `title/subtitle/text/prelaid/blank/group/selectable(8936)/
  addSelectable/hit(8725)/hint(8834，转小写)`。`b.hit(col,width,action)` 记在刚加的 body 行上；
  `slashPanel.layout`（8464）把 body 行下标经 `rowStart`/`panelHitsAt`（8557）换算成布局行，
  `overlayHitAt` 命中后经 `viewportRelease`（8522）→ `click.panelAction` →
  `run.go handleMouse` → `applyPanelAction`。现有唯一用 `b.hit` 的面板是 `buildPeersPanel`
  （8646-8666）。
- 热键接线：`handleIdleHotkey`（6491，`case hotkeyJumpToBottom:` 在 6493）；运行中输入的
  未消费 hotkey 在 6117 落到 `_ = handleIdleHotkey(...)`；`handleBlockingSlashInput`
  （1767）的 hotkey switch（1804-1820，`case hotkeyJumpToBottom:` 在 1817）。
- 测试夹具：`pkg/tui/plan_drawer_test.go` 的 `newPlanDrawerScreen(t,width,height)`（526）、
  `newPlanDrawerScreenWithOut`（534，返回 out buffer 以断言重复悬停不写字节）、
  `planDrawerOpenForTest`（585）、`drawnCellAt`（563）；热键重复上报幂等范例
  `TestPlanDrawerHoverHighlightsOnlyTheToken`（1358）；输入解码范例
  `TestReadRawInputEventsEmitsShiftLeftEditLastQueuedHotkey`（`input_events_test.go:158`，
  `os.Pipe` + `readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)` +
  `nextNonDraftEvent`）；`input_events_test.go:1985` 演示 `composerReadOnly.Store(true)` 与
  `t.Cleanup`；`run_test.go:5917` 演示 `setUIPanelActive(true)`（需 cleanup 归零）。
  测试文件对应生产文件的架构守卫：`pkg/architecture/cache_test.go:1563`
  `TestTestFilesCorrespondToProductionFiles`（新 `session_anchors_test.go` 必须有
  `session_anchors.go` 相邻）；import 分组守卫 `TestImportsAreGroupedStdlibFirst`（新文件只用
  stdlib 一组）。
- 真实运行驱动：`.forebrain/skills/run-forebrain/driver.sh`（`build/start/serve/submit/wait/
  screen/click/key/stop`；tmux 窗口 120x40；`click <col> <row>` 发 SGR 鼠标点击；`key -H ...`
  发原始字节）。范例见 `plans/546-shift-tab-plan-mode-under-yolo.md` Step 4。

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| 定点测试（新增用例） | `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestAnchor|TestSessionAnchor|TestAltArrowDirection|TestReadRawInputEventsAltArrow|TestReadRawInputEventsCtrlO' -count=1` | ok，全 PASS |
| 整包测试（约 4 分钟） | `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1` | ok，无 FAIL |
| 结构守卫 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | ok |
| 静态检查 | `gofmt -l pkg/tui`；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` | gofmt 无输出；vet exit 0 |
| 真实运行 | 见 Step 9（`driver.sh build/start/submit/screen/click/key/stop`） | 屏幕与期望逐项一致 |

## 建议执行器工具包

- 先读 `pkg/tui/plan_drawer_test.go` 的 `newPlanDrawerScreenWithOut`、`TestPlanDrawerHoverHighlightsOnlyTheToken`、
  `TestPlanDrawerSplitJumpStaysLeft`，照它们的方式驱动 viewport 并断言 `vpPainted` 行里的
  CUP 覆盖与命中 span。
- 再读 `pkg/tui/btw_panel_test.go:280-300` 与 `run_test.go:5880-5930`，照它们的方式直接调
  `handleUIPanelKey` 与构造 `uiPanel` 测面板键路。
- 真实运行只用 `.forebrain/skills/run-forebrain/driver.sh`，不要另建驱动脚本。

## Scope

**In scope**（只允许改/建这些文件）：

- `pkg/tui/session_anchors.go`（新建）——锚点模型、派生字段（懒派生 `anchorEntriesWithExcerpts`）、
  活动锚点、导航游标（`highlightedAnchorLocked`）、命中辅助、跳转动作编解码、
  Renderer 的锚点查询/跳转方法、`shownAnchor`/`shownScreen.anchorAt`
- `pkg/tui/session_anchors_test.go`（新建）——全部新逻辑与渲染/面板/热键测试
- `pkg/tui/input_events.go`——3 个热键常量、`keyReportAlt`、`altArrowDirection`、reader 分支
  （Alt+方向键、Ctrl+O、两处闸门放行 `0x0f`）
- `pkg/tui/input_events_test.go`——解码测试
- `pkg/tui/image_open_test.go`——**仅**改写 `TestCtrlOIsUnboundAndNeverEntersTheComposer`
  （改名并断言 `0x0f` 发 `hotkeyOpenAnchors`，保留裸 `o` 半；见 Step 1.8）
- `pkg/tui/reducer.go`——`Frame.Anchor` 字段；`case MsgKindUser` 与
  `SubagentInputDeliveredMsg` 打标；`shownScreen.anchors`；`paintViewportLocked` 的锚点派生
  （游标有效性 + 阅读线 `vpActiveAnchor`）与 rail 绘制；游标清除点（`scrollViewportLocked`、
  `setActiveViewLocked`、`ViewportResize`、`jumpToBottomLocked`）；
  `viewportHoverAt`/`viewportClickToggleAt`/`viewportPressLocked`/`viewportDragLocked`/
  `viewportRelease` 的锚点分支与 `viewportPress` 两个字段
- `pkg/tui/run.go`——三处 `"you"` FrameUser 打 `Anchor: true`；`uiPanel.anchors` +
  `uiPanel.anchorsView`；`panelAnchorJump` 常量；`openAnchorsPanel`；`anchorsPanelRows`；
  `panelSelectableRows` 分支；`handleUIPanelKey`（`hotkeyOpenAnchors` 与 anchors 的 Enter，
  含 `anchorsView` 守卫）；`applyPanelAction`；`handleIdleHotkey` 与 `handleBlockingSlashInput`
  的三个新 hotkey
- `pkg/tui/render.go`——Renderer 5 个新字段与构造函数初值；`buildUIPanel` 的 `"anchors"`
  分支；`buildAnchorsPanel`
- `pkg/tui/plan_drawer.go`——`hoverTargetAnchor` 常量一项（常量块）
- `plans/README.md`（仅本计划状态行）

**Out of scope**（即使看起来相关也不要改）：

- web / VS Code 端：`plans/548-session-anchors-web-vscode.md` 负责。
- 任何 Go 包外的接口、gateway、appserver、`pkg/state`、transcript 持久化（锚点纯 TUI 从已
  保留的帧派生，不新增字段存储、不加接口）。
- `pkg/tui/notify.go`、`pkg/tui/overlays.go`、`pkg/tui/setup.go`、`pkg/tui/setup_test.go`
  （并行 agent 的改动）。
- `pkg/tui/tty_session.go`、`pkg/tui/commands.go`：只读取语义（`viewBlock`/`MsgKindUser` 回放
  规则），不改。
- rail 不做悬停预览卡、不做等距窗口缩放、不改正文宽度/换行；列表面板不做答复摘录行、不做搜索/
  过滤/时间戳、不做 `/anchors` 斜杠命令；不覆盖双 ESC 前缀终端的 Alt+方向键编码。

## Git workflow

- 分支：按仓库惯例 `advisor/549-session-anchors-tui`（或派发 worktree 指定的名字）。
- 提交风格：Conventional Commits（例如 `feat(tui): add session anchor rail, list panel and alt-arrow jumps`），
  带 `Signed-off-by`。不要 push、不要合并用户分支。
- 若被派发到隔离 worktree：在 `.worktrees/<name>` 内工作，不碰主树工作区。

## Steps

### Step 1: 按键解码（`input_events.go`）+ 解码测试

1. `pkg/tui/input_events.go` 热键常量块（`hotkeyJumpToBottom` 行后）加：

   ```go
   	// hotkeyAnchorPrev / hotkeyAnchorNext are Alt+↑ / Alt+↓: jump to the
   	// previous / next session anchor in the transcript on screen (plan 549).
   	hotkeyAnchorPrev inputHotkey = "anchor_prev"
   	hotkeyAnchorNext inputHotkey = "anchor_next"
   	// hotkeyOpenAnchors is Ctrl+O: toggle the session-anchor list panel.
   	hotkeyOpenAnchors inputHotkey = "open_anchors"
   ```

2. `keyReportCtrl`/`keyReportSuper` 常量块（590-593）补 `keyReportAlt = 1 << 1`（注释已说明
   位含义 alt 2）。
3. `isCtrlEndSequence` 之后加纯函数：

   ```go
   // altArrowDirection reports Alt+Up (-1) or Alt+Down (+1), and 0 for every
   // other sequence. xterm-style terminals send ESC [ 1 ; 3 A/B (modifier 3 =
   // Alt+1); the kitty keyboard protocol's CSI-u report for the arrows names
   // them by functional code (57352 up, 57353 down) with the same Alt bit.
   func altArrowDirection(seq []byte) int {
   	switch {
   	case bytes.Equal(seq, []byte{0x1b, '[', '1', ';', '3', 'A'}):
   		return -1
   	case bytes.Equal(seq, []byte{0x1b, '[', '1', ';', '3', 'B'}):
   		return 1
   	}
   	code, mods, ok := parseKeyReport(seq)
   	if !ok || mods&keyReportAlt == 0 || mods&^keyReportAlt != 0 {
   		return 0
   	}
   	switch code {
   	case 57352:
   		return -1
   	case 57353:
   		return 1
   	}
   	return 0
   }
   ```

4. reader 的 pendingEscape 分支里、`isCtrlEndSequence` 判断（1541-1545）之后加：

   ```go
   						if direction := altArrowDirection(pendingEscape); direction != 0 {
   							pendingEscape = pendingEscape[:0]
   							if direction < 0 {
   								ch <- inputEvent{kind: inputEventHotkey, hotkey: hotkeyAnchorPrev}
   							} else {
   								ch <- inputEvent{kind: inputEventHotkey, hotkey: hotkeyAnchorNext}
   							}
   							continue
   						}
   ```

   （在 `escapeSequenceComplete`/`historyBrowseDirection` 之前，`ESC[1;3A` 不再被当作普通 ↑。）
5. 两处闸门放行 `0x0f`：1783 改为
   `if composerReadOnly.Load() && b != 0x1b && b != 0x03 && b != 0x0f {`；1790 改为
   `if uiPanelActive.Load() && b != 0x1b && b != 0x03 && b != '\t' && b != 0x0f {`。
6. 控制字节 switch 的 `case 0x0c:` 块之后加：

   ```go
   					case 0x0f:
   						// Ctrl+O toggles the session-anchor list (plan 549). It is
   						// navigation, not typing, so the reader lets it past the
   						// read-only and panel-open gates above; the panel key handler
   						// closes an open anchors list on it.
   						flushBeforeHotkey()
   						ch <- inputEvent{kind: inputEventHotkey, hotkey: hotkeyOpenAnchors}
   ```

7. `pkg/tui/input_events_test.go` 加三个测试：
   - `TestAltArrowDirection`：表驱动断言 4 个 Alt 序列返回 -1/+1，`ESC[A`、`ESC[B`、
     `ESC[1;2A`（Shift+↑）、空序列返回 0。
   - `TestReadRawInputEventsAltArrowEmitsAnchorHotkeys`：照
     `TestReadRawInputEventsEmitsShiftLeftEditLastQueuedHotkey` 的 os.Pipe 写法，依次喂
     `ESC[1;3A`、`ESC[1;3B`、`"\\x1b[57352;3u"`、`"\\x1b[57353;3u"`，各断言
     `inputEventHotkey` 为 `hotkeyAnchorPrev/Next/Prev/Next`。
   - `TestReadRawInputEventsCtrlOEmitsOpenAnchorsHotkey`：三个子用例——普通状态；`setUIPanelActive(true)`
     （`t.Cleanup(func(){ setUIPanelActive(false) })`）；`composerReadOnly.Store(true)`
     （`t.Cleanup(func(){ composerReadOnly.Store(false) })`）——各写 `[]byte{0x0f}` 断言收到
     `hotkeyOpenAnchors`。

8. `pkg/tui/image_open_test.go`：`TestCtrlOIsUnboundAndNeverEntersTheComposer`（632 起）钉的是
   「Ctrl+O 已从 open-image 退役、不产生任何 hotkey」——本步把 `0x0f` 改绑为
   `hotkeyOpenAnchors`，该测试整包必红，必须同步改写（**只改这一个函数**）。把函数注释、
   函数名和 `0x0f` 那段循环换成（`collect` 帮助函数与裸 `'o'` 半原样保留）：

   ```go
   // TestCtrlOEmitsOpenAnchorsHotkeyAndNeverEntersTheComposer pins that Ctrl+O
   // (0x0f) is the session-anchor toggle (plan 549), never the retired
   // open-image hotkey and never typing: the reader emits exactly one
   // hotkeyOpenAnchors and reaches neither the composer draft nor a submitted
   // line. A bare 'o' still types an 'o' — that half of the old regression
   // guard is what keeps the key from being re-bound to a letter.
   func TestCtrlOEmitsOpenAnchorsHotkeyAndNeverEntersTheComposer(t *testing.T) {
   	collect := func(write func(w io.Writer)) []inputEvent {
   		// ... 原样保留 ...
   	}

   	var hotkeys []inputEvent
   	for _, ev := range collect(func(w io.Writer) { _, _ = w.Write([]byte{0x0f}) }) {
   		switch ev.kind {
   		case inputEventHotkey:
   			hotkeys = append(hotkeys, ev)
   		case inputEventDraft, inputEventLine:
   			t.Fatalf("Ctrl+O must not reach the composer, got %+v", ev)
   		}
   	}
   	if len(hotkeys) != 1 || hotkeys[0].hotkey != hotkeyOpenAnchors {
   		t.Fatalf("Ctrl+O must emit exactly hotkeyOpenAnchors, got %+v", hotkeys)
   	}

   	// 裸 'o' 那半原样保留（drafted 断言不变）。
   }
   ```

   （该测试在 `image_open_test.go` 中，用包内未导出符号 `hotkeyOpenAnchors`，同包可直接引用。）

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestAltArrowDirection|TestReadRawInputEventsAltArrow|TestReadRawInputEventsCtrlO|TestCtrlOEmitsOpenAnchorsHotkey' -count=1`
→ ok，全 PASS。

### Step 2: 新建 `pkg/tui/session_anchors.go`（模型 + 纯函数 + 命中/跳转方法）与纯逻辑测试

新建 `pkg/tui/session_anchors.go`（stdlib 一组 import：`fmt`、`regexp`、`strconv`、`strings`、
`unicode/utf8`；第三方面零）。内容分三节：

**(a) 模型与纯函数**

```go
const (
	anchorTitleLimit = 160 // runes; same limit as the web anchors (plan 548)
	anchorReplyLimit = 300 // runes
)

// anchorEntry is one session anchor in the view on screen: the block holding
// the prompt, the absolute transcript row its card starts on (from the last
// renderViewport layout) and the card's drawn row count. title and reply are
// derived lazily — only for the Ctrl+O list snapshot (anchorEntriesWithExcerpts)
// — never on the paint path: the transcript repaints on every streamed delta,
// the working tick, the caret blink and every hover, and the rail itself has
// no preview card, so the paint only ever needs the layout facts.
type anchorEntry struct {
	blockID  int
	row      int
	rowCount int
	title    string
	reply    string
}

// shownAnchor is one anchor tick a paint drew on the rail: the anchor's index
// in the view's anchor list and the screen cells a click on it occupies.
type shownAnchor struct {
	index int
	span  screenSpan
}

// anchorAt reports the anchor whose rail tick covers this screen cell, or -1.
func (s shownScreen) anchorAt(col, row int) int {
	for _, a := range s.anchors {
		if a.span.contains(col, row) {
			return a.index
		}
	}
	return -1
}

// anchorsFromView lists the view's anchors in transcript order, carrying only
// the layout facts (block id, start row, row count) — cheap enough for the
// paint path: one pass over the blocks and one map over the render's spans,
// no formatting and no regexps. Only FrameUser blocks whose frame carries
// Anchor are anchors (set where the person's own message is built, never for
// peer messages or subagent prompts). A block the layout gave no rows has no
// row and is not listed, and a prompt whose content is all whitespace is not
// an anchor.
func anchorsFromView(vm *viewModel, vr viewportRender) []anchorEntry {
	if vm == nil {
		return nil
	}
	spanByID := make(map[int]lineSpan, len(vr.spans))
	for _, span := range vr.spans {
		spanByID[span.blockID] = span
	}
	anchors := make([]anchorEntry, 0, 4)
	for _, b := range vm.blocks {
		if b == nil || b.frame == nil {
			continue
		}
		f := b.frame
		if f.Kind != FrameUser || !f.Anchor || strings.TrimSpace(f.Content) == "" {
			continue
		}
		span, ok := spanByID[b.id]
		if !ok || span.rowCount == 0 {
			continue
		}
		anchors = append(anchors, anchorEntry{
			blockID:  b.id,
			row:      span.startRow,
			rowCount: span.rowCount,
		})
	}
	return anchors
}

// anchorEntriesWithExcerpts returns a copy of entries with title and reply
// filled in from the view's blocks: the first non-empty line of each prompt
// and the markdown-cleaned excerpt of the last non-empty assistant block
// between it and the next anchor. It walks the view once and runs the regexps
// only here — the Ctrl+O list snapshot, never a paint.
func anchorEntriesWithExcerpts(vm *viewModel, entries []anchorEntry) []anchorEntry {
	out := append([]anchorEntry(nil), entries...)
	if vm == nil || len(out) == 0 {
		return out
	}
	next := 0
	for _, b := range vm.blocks {
		if b == nil || b.frame == nil {
			continue
		}
		f := b.frame
		if f.Kind == FrameAssistant {
			if next > 0 {
				if text := strings.TrimSpace(f.Content); text != "" {
					out[next-1].reply = anchorReplySnippet(text)
				}
			}
			continue
		}
		if next < len(out) && b.id == out[next].blockID {
			out[next].title = anchorTitle(f.Content)
			next++
		}
	}
	return out
}

// anchorRowsOf returns the anchors' absolute start rows for activeAnchorIndex.
func anchorRowsOf(anchors []anchorEntry) []int {
	rows := make([]int, len(anchors))
	for i, a := range anchors {
		rows[i] = a.row
	}
	return rows
}

// activeAnchorIndex is the shared reading-line rule: the last anchor whose
// start row is at or above readingLine; the first anchor when every anchor sits
// below it; -1 when there are none.
func activeAnchorIndex(rows []int, readingLine int) int {
	if len(rows) == 0 {
		return -1
	}
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i] <= readingLine {
			return i
		}
	}
	return 0
}

// anchorTitle is the prompt's first non-empty line, whitespace collapsed and
// cut to anchorTitleLimit characters with a trailing ellipsis.
func anchorTitle(content string) string {
	for _, line := range strings.Split(content, "\n") {
		if title := collapseAnchorWhitespace(line); title != "" {
			return truncateAnchorRunes(title, anchorTitleLimit)
		}
	}
	return ""
}

func collapseAnchorWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncateAnchorRunes(s string, max int) string {
	if max < 1 || utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max]) + "…"
}

var (
	anchorLinkPattern     = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	anchorBacktickPattern = regexp.MustCompile("`+")
	anchorStarsPattern    = regexp.MustCompile(`\*+`)
	anchorListPrefix      = regexp.MustCompile(`^([-+*]|\d+[.)])\s+`)
)

// anchorReplySnippet turns a reply's markdown into a one-paragraph excerpt:
// fence lines dropped, heading/quote/list markers removed, links reduced to
// their text, emphasis and backticks stripped, whitespace collapsed, and the
// result cut to anchorReplyLimit characters.
func anchorReplySnippet(text string) string {
	var kept []string
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			continue
		}
		trimmed = strings.TrimLeft(trimmed, "#>")
		trimmed = anchorListPrefix.ReplaceAllString(trimmed, "")
		kept = append(kept, trimmed)
	}
	joined := collapseAnchorWhitespace(strings.Join(kept, " "))
	joined = anchorLinkPattern.ReplaceAllString(joined, "$1")
	joined = anchorBacktickPattern.ReplaceAllString(joined, "")
	joined = strings.ReplaceAll(joined, "**", "")
	joined = strings.ReplaceAll(joined, "__", "")
	joined = anchorStarsPattern.ReplaceAllString(joined, "")
	return truncateAnchorRunes(joined, anchorReplyLimit)
}

// anchorJumpAction / parseAnchorJumpAction carry an anchor-list row's mouse
// click through the overlay hit table (run.go applyPanelAction).
func anchorJumpAction(index int) string {
	return "anchor:" + strconv.Itoa(index)
}

func parseAnchorJumpAction(action string) (int, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(action), "anchor:")
	if !ok {
		return 0, false
	}
	index, err := strconv.Atoi(rest)
	if err != nil || index < 0 {
		return 0, false
	}
	return index, true
}
```

**(b) Renderer 的锚点查询与跳转**

```go
// AnchorEntries returns the anchors of the view on screen as the last paint
// laid them out, with title and reply filled in for the list panel: the
// excerpts are derived here, once per panel open, never on the paint path.
// nil outside viewport mode or with none.
func (r *Renderer) AnchorEntries() []anchorEntry {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.viewportMode || len(r.vpAnchors) == 0 {
		return nil
	}
	return anchorEntriesWithExcerpts(r.activeVMLocked(), r.vpAnchors)
}

// ActiveAnchorIndex is the reading-line anchor of the view on screen, -1 when
// the view has none. It says where the reader is, not what is highlighted.
func (r *Renderer) ActiveAnchorIndex() int {
	if r == nil {
		return -1
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.viewportMode {
		return -1
	}
	return r.vpActiveAnchor
}

// HighlightedAnchorIndex is the anchor the UI treats as current: the
// navigation cursor while it names an anchor of the current paint (the last
// tick clicked, stepped to or chosen in the list), else the reading-line
// anchor. -1 when the view has none.
func (r *Renderer) HighlightedAnchorIndex() int {
	if r == nil {
		return -1
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.viewportMode {
		return -1
	}
	return r.highlightedAnchorLocked()
}

// highlightedAnchorLocked is HighlightedAnchorIndex without the lock. Caller
// holds r.mu.
func (r *Renderer) highlightedAnchorLocked() int {
	if r.vpAnchorCursor >= 0 && r.vpAnchorCursor < len(r.vpAnchors) {
		return r.vpAnchorCursor
	}
	return r.vpActiveAnchor
}

// ViewportJumpToAnchor scrolls the anchor at index into the middle of the
// transcript body (clamped to the scroll range), clearing any selection and
// setting the navigation cursor to it.
func (r *Renderer) ViewportJumpToAnchor(index int) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.viewportMode {
		return
	}
	r.jumpToAnchorLocked(index)
}

// ViewportStepAnchor jumps to the anchor before (-1) or after (+1) the
// highlighted one — the navigation cursor when set, else the reading-line
// anchor — and moves the cursor there. At either end it does nothing and
// reports false.
func (r *Renderer) ViewportStepAnchor(delta int) bool {
	if r == nil || delta == 0 {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.viewportMode || len(r.vpAnchors) == 0 {
		return false
	}
	current := r.highlightedAnchorLocked()
	if current < 0 || current >= len(r.vpAnchors) {
		current = 0
	}
	next := current + delta
	if next < 0 || next >= len(r.vpAnchors) {
		return false
	}
	r.jumpToAnchorLocked(next)
	return true
}

// jumpToAnchorLocked scrolls anchor index into the middle of the body and
// sets the navigation cursor to it, so the highlight stays on the anchor the
// jump asked for even when the scroll clamps at either end. Caller holds r.mu.
func (r *Renderer) jumpToAnchorLocked(index int) {
	if index < 0 || index >= len(r.vpAnchors) {
		return
	}
	a := r.vpAnchors[index]
	bodyHeight := r.vpBodyHeight
	if bodyHeight < 1 {
		bodyHeight = 1
	}
	maxOffset := r.vpLastRender.maxScrollOffset()
	target := a.row - maxInt(0, (bodyHeight-a.rowCount)/2)
	if target < 0 {
		target = 0
	}
	if target > maxOffset {
		target = maxOffset
	}
	r.vpAnchorCursor = index
	r.vpScrollOffset = target
	r.vpFollow = target >= maxOffset
	if r.vpFollow {
		r.vpNewMessages = 0
	}
	r.vpHoverRow = -1
	r.vpControlHover = hoverTargetNone
	r.vpHoverAnchor = -1
	r.selectClearLocked()
	r.paintViewportLocked()
}
```

（`vpAnchors`/`vpActiveAnchor`/`vpAnchorCursor`/`vpHoverAnchor` 字段与 `hoverTargetAnchor`
在 Step 4 加上；本节先写引用，Step 4 完成前整包不编译，这是计划的执行顺序——若想每步可编译，
把本节与 Step 4 放在同一次提交里。）

**(c) 纯逻辑测试**（写进新建的 `pkg/tui/session_anchors_test.go`；用真实 `viewModel` +
`renderViewport(&vm, 80, 24, 0, DiffThemeDark)` 构造 `viewportRender`）：

1. `TestAnchorTitleAndReplySnippet`：首行取用、空白折叠、160 rune 截断加 `…`；空/全空白 →
   `""`。摘录：围栏行被丢、`## 标题`/`> 引用`/`- 列表`/`1. 条目` 去标记、
   `[文档](https://x)` → `文档`、反引号与 `**粗体**`/`*斜体*`/`__下划线__` 去除、多行折叠单段、
   300 rune 截断加 `…`、纯文本二次处理保持不变。
2. `TestAnchorsFromViewAndExcerpts`：`vm.append` 依次放
   `Frame{Kind: FrameUser, Title: "you", Content: "第一条 提问", Anchor: true}`、
   `FrameAssistant{Final: true, Content: "**答复一**\n- 细节"}`、非锚点 FrameUser（`Title: "peer"`
   / `Anchor: false`）、`Frame{Kind: FrameUser, Content: "第二条 提问\n第二行", Anchor: true}`、
   流式 `FrameAssistant{Content: "进行中的答复"}`（`Final: false`）与之后的
   `FrameAssistant{Final: true, Content: "最终答复二"}`。
   断言：`anchorsFromView` 得锚点 2 条，**只有** `blockID/row/rowCount`（`title == ""`、
   `reply == ""`，证明绘制路径不做派生）；`row` 等于该块 `spanForBlock(b.id).startRow`；空
   Content 的锚点帧不入列；非锚点 FrameUser 不入列。再对同一 `anchors` 调
   `anchorEntriesWithExcerpts(&vm, anchors)`：第 1 条 `title == "第一条 提问"`、`reply` 含
   `答复一 细节` 且不含 `答复二`；第 2 条 `title == "第二条 提问"`（只取首行）、`reply` 是
   `最终答复二`（取最后一条，不回看第 1 条尾）。入参切片不被修改。
3. `TestActiveAnchorIndex`：`rows=[10,30,50]`；readingLine 40 → 1；5 → 0；80 → 2；空切片 → -1。
4. `TestAnchorJumpActionRoundTrip`：`anchorJumpAction(3) == "anchor:3"`；解析回 3；`"anchor:-1"`、
   `"anchor:x"`、`"peers"`、`""` 解析失败。

**Verify**: Step 4 完成前先跑
`CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestAnchorTitleAndReplySnippet|TestAnchorsFromView|TestActiveAnchorIndex|TestAnchorJumpActionRoundTrip' -count=1`
（若在 Step 4 之后执行，应直接通过）。

### Step 3: 帧打标（`Frame.Anchor`）

1. `pkg/tui/reducer.go` `Frame` 结构末尾（`TurnDiffs` 之后）加：

   ```go
   	// Anchor marks a FrameUser frame as a session anchor — a message the
   	// person themselves sent (a submitted prompt, a steer, a queued follow-up
   	// or a "!" shell line). Peer messages, subagent prompts and every other
   	// frame leave it false. The rail, the list panel and Alt+↑/↓ read it
   	// (plan 549).
   	Anchor bool
   ```

2. `reducer.go` `case MsgKindUser:`（2443-2445）改成：

   ```go
   	case MsgKindUser:
   		buf := r.agentBuf("")
   		frame := r.buildFrame(FrameUser, "you", msg)
   		frame.Anchor = true
   		return r.withFlushedBuffers(buf, frame, msg.Timestamp)
   ```

3. `reducer.go` `SubagentInputDeliveredMsg` 的 frame 字面量（1929-1936）加一行：
   `Anchor:  strings.TrimSpace(m.Origin) == "",`（`peerOriginCard` 改写的 `FrameSystem` 卡自然
   不带）。
4. `run.go` 中两条完全相同的
   `renderer.RenderFrame(Frame{Kind: FrameUser, Title: "you", Content: text, Final: true})`
   （3747 steer、5836 `!` 行，grep 计数 2）都改成
   `renderer.RenderFrame(Frame{Kind: FrameUser, Title: "you", Content: text, Final: true, Anchor: true})`
   （可用 `replace_all`，两处都应改）。
5. `run.go:4889` 改成
   `renderer.RenderFrame(Frame{Kind: FrameUser, Title: "you", Content: displayText, Final: true, turn: foreground, Anchor: true})`。
6. 不改 `run.go:4936`（`Title: "peer"`）与 `reducer.go:2213`（`subagentPromptFrames`）。

7. 测试 `TestAnchorFrameMarking`（`session_anchors_test.go`）：
   - `(&Reducer{}).Reduce(NewMessageMsg{Msg: Message{Kind: MsgKindUser, Content: "hi"}})` 结果帧里
     有 `Kind==FrameUser && Anchor==true` 的帧；
   - `(&Reducer{}).Reduce(SubagentInputDeliveredMsg{AgentID: "a", Text: "steer", Origin: ""})`
     → 有 `FrameUser` 且 `Anchor==true`；
   - `Origin: state.MessageOriginPeer` 同调用 → 没有任何 `Anchor==true` 的帧（是系统卡）；
   - `(&Reducer{}).subagentPromptFrames(SubagentSpawnedMsg{AgentID: "a", Task: "任务"})` →
     返回 `FrameUser` 且 `Anchor==false`；
   - `buildFrame(FrameAssistant, "", Message{Content: "x"})` 的 `Anchor==false`。

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestAnchorFrameMarking' -count=1`
→ ok（若与 Step 4 合并提交，Step 4 的 Verify 一并覆盖）。

### Step 4: Renderer 锚点状态 + rail 绘制

1. `pkg/tui/render.go` Renderer 结构（`vpHistoryProgress`/`vpOverlayHits` 附近）加：

   ```go
   	// vpAnchors are the active view's session anchors as the last paint laid
   	// them out (plan 549); vpActiveAnchor is the reading-line anchor among
   	// them (-1 when none), vpAnchorCursor the navigation cursor a click, a
   	// list pick or an Alt+↑/↓ step set (-1 when none — the highlight then
   	// follows the reading line), and vpAnchorHits the rail cells that paint
   	// drew — click, press and hover resolve through shownScreen against
   	// these. vpHoverAnchor is the anchor index under the pointer while
   	// vpControlHover == hoverTargetAnchor, else -1.
   	vpAnchors      []anchorEntry
   	vpActiveAnchor int
   	vpAnchorCursor int
   	vpAnchorHits   []shownAnchor
   	vpHoverAnchor  int
   ```

2. `newRendererAt`（`render.go:780`）字面量补
   `vpHoverAnchor: -1, vpActiveAnchor: -1, vpAnchorCursor: -1,`。
3. `pkg/tui/plan_drawer.go` 悬停目标常量块（443-450）在 `hoverTargetPeerCount` 之后加
   `hoverTargetAnchor`（注释：rail 刻度，指针悬停时高亮该刻度）。
4. `pkg/tui/reducer.go` `shownScreen`（7700-7732）末尾加字段：

   ```go
   	// anchors are the anchor ticks the paint drew on the rail, in screen
   	// cells; a click or hover on the rail resolves against them.
   	anchors []shownAnchor
   ```

   `liveScreenLocked`（7900-7915）字面量补 `anchors: r.vpAnchorHits,`。
5. `reducer.go` `paintViewportLocked`：
   - `r.vpLastRender = vr`（5719）之后加：

     ```go
     	// The anchors are layout facts only (block id, start row, row count):
     	// the excerpts are derived when the Ctrl+O list opens (Step 2), never
     	// here — this paint runs on every streamed delta, working tick, caret
     	// blink and hover. The navigation cursor survives a paint only while
     	// it still names the same block at the same index (an appended anchor
     	// leaves it alone; a replay reset or a prepended page drops it).
     	anchors := anchorsFromView(activeVM, vr)
     	if r.vpAnchorCursor >= 0 && (r.vpAnchorCursor >= len(anchors) ||
     		r.vpAnchorCursor >= len(r.vpAnchors) ||
     		anchors[r.vpAnchorCursor].blockID != r.vpAnchors[r.vpAnchorCursor].blockID) {
     		r.vpAnchorCursor = -1
     	}
     	r.vpAnchors = anchors
     	r.vpActiveAnchor = activeAnchorIndex(anchorRowsOf(anchors), vr.firstRow+bodyHeight/2)
     ```

   - `r.vpHistoryProgress = historyProgress`（5830）之后、浮动 Jump to bottom 块（5837）之前加：

     ```go
     	// The session-anchor rail (plan 549): one tick on the right-padding column
     	// of each on-screen prompt card, addressed with a CUP exactly like the
     	// floating jump control, so the transcript keeps its width and wrapping.
     	// Two anchors are the minimum for a rail to help; a short body or a very
     	// narrow history region leaves it off. The active tick is the highlighted
     	// anchor — the navigation cursor when one is set, else the reading line.
     	railCol := rowWidth - 1
     	railOn := len(anchors) >= 2 && bodyHeight >= 8 && rowWidth >= 30
     	highlighted := r.highlightedAnchorLocked()
     	hoverAnchor := -1
     	if r.vpControlHover == hoverTargetAnchor {
     		hoverAnchor = r.vpHoverAnchor
     	}
     	var anchorHits []shownAnchor
     	if railOn {
     		for i, a := range anchors {
     			screenRow := a.row - vr.firstRow
     			if screenRow < 0 || screenRow >= bodyHeight {
     				continue
     			}
     			glyph, color := "▏", "245"
     			switch {
     			case i == hoverAnchor && i == highlighted:
     				glyph, color = "█", "141"
     			case i == hoverAnchor:
     				glyph, color = "█", "255"
     			case i == highlighted:
     				glyph, color = "▌", "141"
     			}
     			rows[screenRow] += fmt.Sprintf("\x1b[%d;%dH\x1b[38;5;%sm%s\x1b[0m", screenRow+1, railCol+1, color, glyph)
     			hit := shownAnchor{index: i, span: screenSpan{row: screenRow, startCol: railCol - 1, endCol: railCol + 1}}
     			if n := len(anchorHits); n > 0 && anchorHits[n-1].span.row == screenRow {
     				anchorHits[n-1] = hit // two anchors on one row: the later keeps the tick
     				continue
     			}
     			anchorHits = append(anchorHits, hit)
     		}
     	}
     	r.vpAnchorHits = anchorHits
     ```

   - 检查：`railCol = rowWidth-1`，`rowWidth` 在抽屉打开时是 `drawerLayout.leftWidth`，CUP 列
     `railCol+1` 落在抽屉分隔列左侧；命中区列 `railCol-1..railCol` 是历史区最右 2 格（右留白），
     不遮正文（正文字宽 `historyWidth = rowWidth-2`；用户卡片全宽到 `rowWidth-1`，刻度覆盖其上
     边框/背景一格，这是有意的贴边效果）。
6. 游标清除点（四条，全部在 `reducer.go`；`jumpToAnchorLocked` 自己写 `vpScrollOffset` 不经
   `scrollViewportLocked`，所以跳转本身不会清掉自己设的游标）：
   - `scrollViewportLocked`（7100）transcript 分支：`r.vpScrollOffset = next` 之后加
     `r.vpAnchorCursor = -1`（滚轮与 PageUp/PageDown 等手动滚动都经这里；`scrollOverlay` 分支
     不碰）；
   - `setActiveViewLocked`（6297）：既有 `r.vpHoverRow = -1` 旁加 `r.vpAnchorCursor = -1`；
   - `ViewportResize`（7361）：既有 `r.vpHoverRow = -1` 旁加 `r.vpAnchorCursor = -1`；
   - `jumpToBottomLocked`（8110 附近）：既有 `r.vpHoverRow = -1` 旁加 `r.vpAnchorCursor = -1`
     （回到最新＝交还阅读线规则）。
7. 测试（`session_anchors_test.go`，用 `newPlanDrawerScreen`/`newPlanDrawerScreenWithOut`）。
   先写一个夹具帮助函数，**长答复保证正文超出一屏**（否则滚动被夹住、阅读线位置随内容变化）：

   ```go
   // appendAnchorTurn renders one anchor prompt and its reply. replyLines long
   // lines make a turn taller than half the body, so at the bottom the reading
   // line sits above the newest anchor's card — the fixture that proves the
   // cursor rule (highlighted stays on a jumped-to anchor even when the reading
   // line points elsewhere).
   func appendAnchorTurn(r *Renderer, prompt string, replyLines int) {
   	r.RenderFrame(Frame{Kind: FrameUser, Title: "you", Content: prompt, Final: true, Anchor: true})
   	r.RenderFrame(Frame{Kind: FrameAssistant, Content: strings.Repeat("答复正文\n", replyLines), Final: true})
   }
   ```

   - `TestSessionAnchorRailPaintsTicks`：120x40；`RenderComposerState` 设一行草稿（使
     `bodyHeight` 稳定）后 `appendAnchorTurn(r, "第一条 提问", 14)` ×3；
     断言 `len(r.vpAnchors)==3`、`len(r.vpAnchorHits)==3`；每个 hit 的 `span.startCol==118`、
     `span.endCol==120`、`span.row == anchorAbsRow - r.vpLastRender.firstRow`；`r.vpPainted[span.row]`
     含 `fmt.Sprintf("\x1b[%d;120H", span.row+1)`；**恰好一根** `▌` 且它在
     `r.vpAnchorHits[r.highlightedAnchorLocked()].span.row` 行上，其余刻度 `▏`；`%d;120H` 不出现在
     非锚点行。不断言初始活动索引具体是几（那是阅读线规则的产物，
     `TestSessionAnchorRailActiveFollowsReadingLine` 与游标用例才钉它）。
   - `TestSessionAnchorRailNeedsTwoAnchors`：只有 1 条锚点 → `len(r.vpAnchorHits)==0`，任何行
     都不含 `;120H`；追加第 2 条锚点后出现。
   - `TestSessionAnchorRailActiveFollowsReadingLine`：3 条锚点（同上夹具）后
     `r.ViewportScroll(-1000)` 滚到顶 → `r.vpActiveAnchor==0`、`r.vpAnchorCursor==-1`、
     刻度 0 那一行是 `▌`；再 `r.ViewportScroll(1000)` 回底 →
     `r.vpActiveAnchor == activeAnchorIndex(anchorRowsOf(r.vpAnchors), r.vpLastRender.firstRow+r.vpBodyHeight/2)`
     且 `!= 2`（夹具前提：最后一轮高于半个 body，阅读线落在最后一条锚点上方——阅读线规则的
     直接体现），`▌` 落在 `r.vpAnchorHits[r.vpActiveAnchor]` 行上。
   - `TestSessionAnchorRailSkipsOffscreenAnchors`：造 12 条锚点 + 长答复，滚到中段后断言
     `vpAnchorHits` 只含屏幕内的索引，且每条 hit 的 `span.row ∈ [0, bodyHeight)`。
   - `TestSessionAnchorRailStaysBesideDrawer`：`fillPlanDrawerTranscript` 风格的 3 条锚点 +
     `planDrawerOpenForTest(t, r)`；断言每条 hit 的 `span.endCol <= r.vpDrawerLayout.leftWidth`，
     且对应行含 `fmt.Sprintf("\x1b[%d;%dH", row+1, r.vpDrawerLayout.leftWidth)` 的 CUP。

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestAnchor|TestSessionAnchor' -count=1`
→ ok，全 PASS（此步之后整包应可编译）。

### Step 5: 悬停、点击、按压与 `Alt+↑/↓` 跳转

1. `reducer.go` `viewportClickToggleAt`（7210-7245）：在 `s.peerCount` 与
   `planDrawerClickLocked` 两个分支之后、`s.jumpButton` 之前加：

   ```go
   	if s.view == r.activeView {
   		if idx := s.anchorAt(col, row); idx >= 0 {
   			// A click on a rail tick is that anchor's: it jumps like the keyboard
   			// and acts on nothing beneath. It also ends any multi-click sequence.
   			r.lastClickTime = time.Time{}
   			r.lastClickCol, r.lastClickRow = -1, -1
   			r.clickCount = 0
   			r.jumpToAnchorLocked(idx)
   			r.mu.Unlock()
   			return true, false
   		}
   	}
   ```

2. `viewportHoverAt`（7312-7347）：
   - `target := controlHoverTarget(s, col, row)` 之后加：

     ```go
     	anchorIdx := -1
     	if s.view == r.activeView {
     		if idx := s.anchorAt(col, row); idx >= 0 {
     			target = hoverTargetAnchor
     			anchorIdx = idx
     		}
     	}
     ```

   - 7340 的变更比较改为
     `if target == r.vpControlHover && hoverRow == r.vpHoverRow && hoverToken == r.vpHoverProgress && anchorIdx == r.vpHoverAnchor { return }`，
     赋值处补 `r.vpHoverAnchor = anchorIdx`。
   - （此时 `target == hoverTargetAnchor != hoverTargetNone`，`hoverRow` 保持 -1，普通行悬停
     高亮被抑制；指针移出后 `anchorIdx == -1` 与旧 `vpHoverAnchor` 不等，触发一次恢复重绘。）
   - 清悬停的两处既有重置点同时清掉 rail 悬停（避免视图切换/缩放后旧索引落在新布局上）：
     - `setActiveViewLocked`（`reducer.go:6297`，既有 `r.vpHoverRow = -1` 处）补
       `if r.vpControlHover == hoverTargetAnchor { r.vpControlHover = hoverTargetNone; r.vpHoverAnchor = -1 }`；
     - `ViewportResize`（`reducer.go:7361`，既有 `r.vpHoverRow = -1` 处）补同样两行。
3. `viewportPress`（8009-8023）加字段：

   ```go
   	// onAnchorRail marks a press on a rail tick (anchorIndex names it): the
   	// release jumps there when it lands on the same tick, and drags are
   	// swallowed so they cannot select the transcript behind the rail.
   	onAnchorRail bool
   	anchorIndex  int
   ```

4. `viewportPressLocked`（8176-8208）：在 `s.peerCount.contains` 分支之后加：

   ```go
   	if s.view == r.activeView {
   		if idx := s.anchorAt(col, row); idx >= 0 {
   			r.selectClearLocked()
   			r.selectDragging = false
   			r.vpPress = viewportPress{armed: true, onAnchorRail: true, anchorIndex: idx, col: col, row: row, screen: s}
   			return
   		}
   	}
   ```

5. `viewportDragLocked`（8274 起）：在 `if r.vpPress.onPeerCount { return }` 之后加
   `if r.vpPress.onAnchorRail { return }`（同注释风格：tick 是点击目标，永不成为选择拖动）。
6. `viewportRelease`（8452 起）：在 `press.onPeerCount` 分支之后加：

   ```go
   	if press.onAnchorRail {
   		// The gesture was a rail tick's: it consumes the click outright — no
   		// caret move, no card fold — and jumps when the release landed on the
   		// tick the press named.
   		r.lastClickTime = time.Time{}
   		r.lastClickCol, r.lastClickRow = -1, -1
   		r.clickCount = 0
   		if press.screen.view == r.activeView && press.screen.anchorAt(col, row) == press.anchorIndex {
   			r.jumpToAnchorLocked(press.anchorIndex)
   		} else {
   			r.paintViewportLocked() // the press cleared the selection; show it gone
   		}
   		r.mu.Unlock()
   		return viewportClick{}
   	}
   ```

7. `run.go` `handleIdleHotkey`（6493 `case hotkeyJumpToBottom:` 之后）加：

   ```go
   	case hotkeyAnchorPrev:
   		// Alt+↑ / Alt+↓ step the view's session anchors (plan 549). While any
   		// panel is open its key handler owns the keys, so this runs only with
   		// the transcript as the target.
   		state.agentControlPrefixArmed = false
   		renderer.ViewportStepAnchor(-1)
   		return true
   	case hotkeyAnchorNext:
   		state.agentControlPrefixArmed = false
   		renderer.ViewportStepAnchor(1)
   		return true
   	case hotkeyOpenAnchors:
   		state.agentControlPrefixArmed = false
   		openAnchorsPanel(renderer, state)
   		return true
   ```

   （`openAnchorsPanel` 在 Step 6 定义；运行中输入的未消费热键经 6117 落到这里，空闲循环经
   1028 落到这里，两处同时生效。）
8. `run.go` `handleBlockingSlashInput` hotkey switch（`case hotkeyJumpToBottom:` 1817 之后）加：

   ```go
   		case hotkeyAnchorPrev:
   			renderer.ViewportStepAnchor(-1)
   		case hotkeyAnchorNext:
   			renderer.ViewportStepAnchor(1)
   		case hotkeyOpenAnchors:
   			openAnchorsPanel(renderer, state)
   ```

9. 测试（`session_anchors_test.go`）：
   - `TestSessionAnchorHoverHighlightsTick`：`newPlanDrawerScreenWithOut`；3 条锚点；取第 1 条
     hit 的 `span.row`，调 `r.ViewportHover(119, span.row)`（列 119 0 基 = CUP 列 120）→
     `r.vpControlHover==hoverTargetAnchor`、`r.vpHoverAnchor==0`、该行含 `█`；清空 out buffer 后
     再发同一格 → buffer 为空（与 `TestPlanDrawerHoverHighlightsOnlyTheToken` 同款幂等断言）；
     `r.ViewportHover(10, span.row)`（正文列）→ `vpHoverAnchor==-1`、`vpControlHover==hoverTargetNone`、
     行恢复 `▏`。
   - `TestSessionAnchorClickJumpsAndCenters`：`appendAnchorTurn(..., 14)` ×3（同上夹具）；先
     断言 `r.vpAnchorCursor == -1`（未点之前跟随阅读线）。`r.ViewportClickToggle(119, hit2.span.row)`
     （点第 3 条刻度，等同单击事件）返回 true；
     `r.vpScrollOffset` 等于 `clamp(anchor[2].row - max(0,(r.vpBodyHeight-rowCount)/2),
     0, maxScrollOffset)`；选择状态已清（`r.selectStartRow < 0`）；**`r.vpAnchorCursor == 2`**，
     且 `r.vpPainted[hit2.span.row]` 行含 `▌`（高亮盯住被点的锚点）。再断言夹具证明点：此时
     `r.vpActiveAnchor != 2`（最后一轮高于半个 body，阅读线在更早的锚点上），被点的刻度仍
     `▌`——这正是导航游标要解决的「跳了但不高亮」。
   - `TestSessionAnchorPressOnRailSwallowsDrag`：`r.HandleMouse(inputEvent{kind: inputEventMousePress,
     mouseCol: 119, mouseRow: span.row})` → `r.vpPress.onAnchorRail`；随后
     `inputEventMouseDrag` 到 `(10, span.row+1)` 与
     `inputEventMouseRelease` 到 `(10, span.row+1)`：无选择（`r.selectDidDrag==false` 且
     `selectStartRow<0`）、`vpScrollOffset` 不变；再按/松都在 `(119, span.row)` → 发生跳转
     （`vpAnchorCursor` 等于该刻度索引）。
   - `TestSessionAnchorStepClampsAtEnds`：`appendAnchorTurn(..., 14)` ×3；先
     `r.ViewportJumpToAnchor(2)`（等价点中第 3 条刻度：`vpAnchorCursor == 2`）；随后：
     `ViewportStepAnchor(-1)` 返回 true 且 `vpAnchorCursor == 1`（刻度 1 行 `▌`）；
     `ViewportStepAnchor(-1)` → 0；`ViewportStepAnchor(-1)` 返回 **false**、`vpAnchorCursor`
     仍 0、`vpScrollOffset` 不变；`ViewportStepAnchor(1)` → 1；`ViewportStepAnchor(1)` → 2；
     `ViewportStepAnchor(1)` 返回 false、仍 2。每一步断言 `vpAnchorCursor` 与
     `r.vpPainted[hitCursor.span.row]` 的 `▌` 同步（不是看 `vpActiveAnchor`）。
   - `TestSessionAnchorCursorResets`：`appendAnchorTurn(..., 14)` ×3；`ViewportJumpToAnchor(2)`
     后 `vpAnchorCursor == 2`；
     1. 手动滚动：`r.ViewportScroll(-3)` → `vpAnchorCursor == -1`，高亮回落到
        `vpAnchorHits[r.vpActiveAnchor]` 行；
     2. 再次 `ViewportJumpToAnchor(2)` 后 `r.ViewportResize()` → `vpAnchorCursor == -1`；
     3. 再次 `ViewportJumpToAnchor(2)` 后 `r.ViewportJumpToBottom()` → `vpAnchorCursor == -1`；
     4. 再次 `ViewportJumpToAnchor(1)` 后追加一轮 `appendAnchorTurn(r, "第四条 提问", 14)` →
        `vpAnchorCursor == 1` 保持（锚点身份没变），`vpAnchors[1].blockID` 等于跳转时那块的 id；
     5. `r.setActiveViewLocked("agent-x")`（或公开的视图切换入口）后（回到主视图前）→
        `vpAnchorCursor == -1`。
   - `TestSessionAnchorHotkeys`：`handleIdleHotkey(context.Background(), nil, r, &streamState{}, nil, nil, hotkeyAnchorPrev)`
     返回 true 且发生跳转；`hotkeyOpenAnchors` 在 Step 6 完成后由 `TestSessionAnchorPanel` 覆盖。

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestSessionAnchor' -count=1` → ok。

### Step 6: 锚点列表面板（`kind: "anchors"`）

1. `run.go` `uiPanel`（6859-6907）加字段：

   ```go
   	// anchors is the session-anchor list's snapshot (kind "anchors"): the
   	// view's anchors as they were when the panel opened — excerpts derived
   	// then, never per paint — with cursor indexing them. Only the titles and
   	// the selection are read from it; a jump resolves against the renderer's
   	// current paint by the same index. anchorsView is the view that snapshot
   	// was taken from: a click on a subagent card while the list is open
   	// switches views, and an index of the old view means nothing in the new
   	// one, so a mismatched list closes without jumping.
   	anchors     []anchorEntry
   	anchorsView string
   ```

2. `run.go` `panelRowAction` 常量块（`panelProcessCancel` 之后）加
   `panelAnchorJump panelRowAction = "anchor-jump"`。
3. `run.go` `openPeerTreePanel` 之后加：

   ```go
   // openAnchorsPanel opens the session-anchor list (Ctrl+O, plan 549): one
   // selectable row per anchor of the view on screen, the cursor on the
   // highlighted anchor (the navigation cursor when set, else the reading-line
   // one). Like the peers panel it is composer state, never a modal — the
   // transcript keeps streaming above it — and it is a no-op when another
   // panel is open, a modal owns the input, or the view has no anchors.
   func openAnchorsPanel(renderer *Renderer, state *streamState) {
   	if renderer == nil || state == nil || state.panel != nil || interactiveInputPauseDepth.Load() > 0 {
   		return
   	}
   	entries := renderer.AnchorEntries()
   	if len(entries) == 0 {
   		return
   	}
   	cursor := renderer.HighlightedAnchorIndex()
   	if cursor < 0 || cursor >= len(entries) {
   		cursor = 0
   	}
   	setUIPanelActive(true)
   	state.panel = &uiPanel{
   		kind:        "anchors",
   		anchors:     entries,
   		anchorsView: renderer.ActiveView(),
   		cursor:      cursor,
   		top:         true,
   	}
   	drawUIPanel(renderer, state)
   }
   ```

4. `run.go` `panelSelectableRows`（7558）在 lsp/processes/btw 分支之后、`if panel.inv == nil`
   之前加：

   ```go
   	if panel.kind == "anchors" {
   		return anchorsPanelRows(panel)
   	}
   ```

   并在 `processPanelRows` 旁加：

   ```go
   // anchorsPanelRows is the session-anchor list's rows: one per anchor in
   // transcript order; value is the anchor's index.
   func anchorsPanelRows(panel *uiPanel) []panelRow {
   	rows := make([]panelRow, 0, len(panel.anchors))
   	for i, a := range panel.anchors {
   		rows = append(rows, panelRow{label: a.title, action: panelAnchorJump, value: strconv.Itoa(i)})
   	}
   	return rows
   }
   ```

5. `run.go` `handleUIPanelKey`（7130-7203）：
   - `switch ev.hotkey {` 之后、`case hotkeyEscapeInterrupt:` 之前加：

     ```go
     	case hotkeyOpenAnchors:
     		// Ctrl+O toggles the list: an open anchors list closes, any other
     		// panel keeps the key as an ignored no-op.
     		if panel.kind == "anchors" {
     			return false
     		}
     		return true
     ```

   - `case hotkeyPanelAccept:` 开头加：

     ```go
     		if panel.kind == "anchors" {
     			// Jump only while the list still describes the view on screen:
     			// a view switch under an open list leaves its index naming
     			// another view's anchor, so the list just closes.
     			if renderer != nil && panel.anchorsView == renderer.ActiveView() &&
     				panel.cursor >= 0 && panel.cursor < len(panel.anchors) {
     				renderer.ViewportJumpToAnchor(panel.cursor)
     			}
     			return false // the list closes once the jump is made (or is stale)
     		}
     ```

   - 说明（`←`/`→` 的既有行为，无需改）：`case hotkeyPanelLeft:`（run.go:7151-7162）对非
     btw/status 面板调 `panel.back()` 并**忽略其返回值**，随后 `return true`——所以 `←` 对
     `kind:"anchors"` 是「面板保持打开、cursor 不变」的无操作，正合规格；`Esc` 走
     `return panel.back()`，anchors 的 `back()` 返回 false → 关闭面板。

6. `run.go` `applyPanelAction`（2945-2958）改为（保留 peers 原逻辑不变）：

   ```go
   func (s *streamState) applyPanelAction(renderer *Renderer, action string) {
   	if s == nil || s.panel == nil {
   		return
   	}
   	if s.panel.kind == "anchors" {
   		// A click on an anchor row jumps there and closes the list, the same
   		// outcome Enter on the row has. A view switch while the list was open
   		// leaves the row's index naming another view's anchor, so it closes
   		// without jumping.
   		idx, ok := parseAnchorJumpAction(action)
   		if ok && renderer != nil && s.panel.anchorsView == renderer.ActiveView() {
   			renderer.ViewportJumpToAnchor(idx)
   		}
   		closeUIPanel(renderer, s)
   		renderComposerWithState(renderer, s)
   		return
   	}
   	if s.panel.kind != "peers" {
   		return
   	}
   	// ... 既有 peers 逻辑原样保留 ...
   }
   ```

7. `render.go` `buildUIPanel`（8615-8635）switch 加 `case "anchors": buildAnchorsPanel(b, panel, width)`；
   在 `buildPeersPanel` 附近加：

   ```go
   // buildAnchorsPanel is the Ctrl+O session-anchor list: one selectable row per
   // anchor with a footer counting where the cursor is. Rows are clickable
   // through the overlay hit table, so a mouse click jumps the way Enter does.
   func buildAnchorsPanel(b *panelBuilder, panel *uiPanel, width int) {
   	b.title("Session anchors")
   	if len(panel.anchors) == 0 {
   		b.text(panelIndent, "No prompts in this view yet", nil)
   		b.hint("Esc to close")
   		return
   	}
   	cursor := panel.cursor
   	if cursor < 0 {
   		cursor = 0
   	}
   	if cursor >= len(panel.anchors) {
   		cursor = len(panel.anchors) - 1
   	}
   	b.subtitle(fmt.Sprintf("Prompt %d of %d", cursor+1, len(panel.anchors)))
   	for i, a := range panel.anchors {
   		b.selectable(i == cursor, "", a.title)
   		b.hit(0, width, anchorJumpAction(i))
   	}
   	b.hint("Enter jump ↑/↓ select Esc close")
   }
   ```

8. 测试 `TestSessionAnchorPanel`（`session_anchors_test.go`）：
   - 纯布局：`entries` 3 条（用 `r.AnchorEntries()` 拿带 title 的快照，或直接构造带 title 的
     `anchorEntry`）；`p := buildUIPanel(&uiPanel{kind: "anchors", anchors: entries, cursor: 1}, "", 100)`；
     断言 `p.head` 含文本 `Session anchors` 与 `Prompt 2 of 3`；`len(p.body)==3`；`p.body[1].lead`
     含 `panelCursor` 且 `p.body[0].lead` 不含；`pl := p.layout(100, 0, 0, false)` 后
     `len(pl.hits)==3` 且 action 依次 `"anchor:0..2"`；`p.hint` 含 `enter jump`（小写）。
   - `panelSelectableRows(&uiPanel{kind:"anchors", anchors: entries})` 返回 3 行、action
     `panelAnchorJump`、value `"0","1","2"`。
   - 键盘：`r` 有 3 条锚点（`appendAnchorTurn(..., 14)` ×3）；`state := &streamState{panel:
     &uiPanel{kind: "anchors", anchors: r.AnchorEntries(), anchorsView: r.ActiveView(), cursor: 2}}`；
     `setUIPanelActive(true)` 并 `t.Cleanup(func(){ setUIPanelActive(false) })`；
     `handleUIPanelKey(r, state, inputEvent{kind: inputEventHotkey, hotkey: hotkeyOverlayUp})` →
     `state.panel.cursor==1`；`hotkeyOverlayDown` 回 2；`hotkeyPanelLeft` 返回 true 且不改 cursor；
     `hotkeyOpenAnchors` 返回 false（面板交由调用方关闭）；`hotkeyPanelAccept` 返回 false 且
     `r.vpAnchorCursor == 2`、`r.vpScrollOffset` 等于锚点 2 的居中目标。
   - 视图漂移守卫：同上的 `state`，先 `r.setActiveViewLocked("agent-x")` 使
     `panel.anchorsView != r.ActiveView()`；`handleUIPanelKey(r, state, {...hotkeyPanelAccept})`
     返回 false 且 `r.vpAnchorCursor` 保持 -1（没有跳转）；重建面板后
     `state.applyPanelAction(r, "anchor:0")` → `state.panel == nil` 且 `r.vpAnchorCursor == -1`
     （只关闭不跳）。
   - 打开/点击：`r` 3 条锚点，先 `r.ViewportJumpToAnchor(1)`（游标=1）；`state := &streamState{}`；
     `openAnchorsPanel(r, state)` → `state.panel.kind=="anchors"`、
     `state.panel.anchorsView == ""`、`cursor == 1`（**高亮锚点，不是阅读线锚点**）、
     `uiPanelActive.Load()==true`、`len(state.panel.anchors)==3` 且 `title != ""`（快照带派生）；
     再 `applyPanelAction(r, "anchor:0")` → `r.vpAnchorCursor == 0`、`r.vpScrollOffset` 变为锚点 0
     的居中目标、`state.panel == nil`、`uiPanelActive.Load()==false`。
     （没有游标时 `openAnchorsPanel` 的光标 = `r.vpActiveAnchor`：另起一例先手动滚动清游标再打开断言。）
   - `TestSessionAnchorHotkeys` 补：`handleIdleHotkey(ctx, nil, r, &streamState{}, nil, nil, hotkeyOpenAnchors)`
     → 返回 true 且面板以 `kind=="anchors"` 打开（cleanup 归零 `uiPanelActive`）；
     `handleBlockingSlashInput(nil, r, &streamState{}, inputEvent{kind: inputEventHotkey, hotkey: hotkeyAnchorNext})`
     返回 false 且发生锚点跳转（`r.vpAnchorCursor` 改变）。

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestAnchor|TestSessionAnchor|TestReadRawInputEventsAltArrow|TestReadRawInputEventsCtrlO|TestAltArrowDirection' -count=1`
→ ok，全 PASS。

### Step 7: 整包、守卫与静态检查

```bash
gofmt -l pkg/tui
CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui
CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1
```

**Verify**: gofmt 无输出；vet exit 0；`pkg/tui` ok（整包约 4 分钟，捕获落点 `ok`）；`pkg/architecture`
ok（含 `TestTestFilesCorrespondToProductionFiles` 与 `TestImportsAreGroupedStdlibFirst`）。

### Step 8: 真实 TUI 运行验收（tmux + driver.sh）

夹具：三条**单行**提问（fake provider `reply` 模式每轮只回一行 `E2E_REPLY_OK`），整段约 21 行，
40 行窗格下三条卡片同屏可见；**断言全部钉在导航游标上**（点击 / `Alt+↑/↓` 设游标），不依赖
「阅读线此刻落在第几条」——阅读线是滚动位置的函数，随内容高度变化，只有游标是确定的。

```bash
D=.forebrain/skills/run-forebrain/driver.sh
$D build
$D start reply 'E2E_REPLY_OK'
# 等 composer 就绪（driver start 已处理信任页）；依次发三条提问，每次等新的答复落地
$D submit '第一条 锚点 提问'; sleep 2
$D submit '第二条 锚点 提问'; sleep 2
$D submit '第三条 锚点 提问'; sleep 2
tmux capture-pane -t forebrain-run -p | grep -cF 'E2E_REPLY_OK'   # 期望 3
$D screen
```

行号帮助（下文反复用；`tmux capture-pane -p` 每行一个屏幕行，1 基）：
`row_of() { tmux capture-pane -t forebrain-run -p | grep -n "$1" | head -1 | cut -d: -f1; }`
刻度画在锚点卡片的**首行**（上边框 `─`），即 `› 第N条 锚点 提问` 行的**上一行**。
Alt+↑/↓ 字节：`$D key -H 1b 5b 31 3b 33 41`（`ESC[1;3A`）、`$D key -H 1b 5b 31 3b 33 42`（`ESC[1;3B`）。

逐项断言（用 `tmux capture-pane -t forebrain-run -p` 读屏）：

1. 右侧末列（第 120 列）出现刻度：`grep -c '▌'` **= 1**（当前高亮锚点一根），`grep -c '▏'` ≥ 1；
   `grep -c '› 第[123]条 锚点 提问'` = 3（夹具前提：三条卡片同屏；不同屏就先把这三条提问
   缩短/减少填充后再验，不能靠滚动后碰运气）。
2. `Alt+↑` 连发三次（到顶后不再动）：光标必停在锚点 1；`grep -c '▌'` = 1，且
   `grep -n '▌' | cut -d: -f1` == `row_of '第一条 锚点 提问'` 减去 1
   （即 `▌` 在第 1 条卡片首行）；`第一条 锚点 提问` 在屏内。
3. `Alt+↓` 一次：`▌` 移到 `row_of '第二条 锚点 提问'` - 1 行（光标 1→2）；再发一次：`▌` 移到
   `row_of '第三条 锚点 提问'` - 1 行（光标 2→3）；**再发一次（越界不动）**：`▌` 仍在第 3 条
   卡片首行；`Alt+↑` 一次：`▌` 回到第 2 条卡片首行。
4. 点击刻度：先 `Alt+↑` 两次把游标移到第 1 条（`▌` 在第 1 条卡片首行，复核一次），再
   `$D click 120 $(( $(row_of '第二条 锚点 提问') - 1 ))` → `▌` 移到第 2 条卡片首行（游标=1，
   不依赖滚轮/阅读线）；点第 3 条刻度重复同一断言（`▌` 移到第 3 条卡片首行）。
5. 列表面板：`$D key C-o`（Ctrl+O）→ 屏幕出现 `Session anchors`、`Prompt 3 of 3`（游标在
   第 3 条，游标继承）与三条提问首行；`$D key Up` → `Prompt 2 of 3`；`$D key Up` →
   `Prompt 1 of 3`；`$D key Enter` → 列表关闭（`Session anchors` 消失）、第 1 条提问可见且
   `▌` 在其卡片首行（光标=0）。
6. 点击面板行：此时游标在第 1 条；`$D key C-o` 打开列表（`Prompt 1 of 3`），找面板行
   `grep -n '第二条 锚点 提问' | grep -v '›'` 得行号 `P`，`$D click 20 $P` → 列表关闭（`Session
   anchors` 消失）且 `▌` 在第 2 条卡片首行（游标=1）。
7. 键盘关闭：`$D key C-o` 后再 `$D key C-o` → 列表关闭（toggle）；`$D key C-o` 打开后
   `$D key Escape` 关闭；再用 `$D key C-o` 打开后 `$D key C-c` 关闭；三次都不改变当前游标
   （关闭后 `▌` 仍在第 2 条卡片首行）。
8. 结束后 `$D stop`；确认 `tui.err` 无 panic/报错。

**Verify**: 上述 1-8 逐项与读屏一致；任何一项不符按 STOP conditions 处理，不删减断言。

## Test plan

- 纯逻辑（`session_anchors_test.go`）：标题/摘录派生与截断/markdown 净化；`anchorsFromView` 的
  过滤（含「绘制路径不派生 title/reply」）与 `anchorEntriesWithExcerpts` 的答复归属（不串到
  下一条锚点后）、流式块、空内容与非锚点帧；`activeAnchorIndex` 三态与空；跳转动作编解码。
- 帧打标：`TestAnchorFrameMarking` 覆盖回放 `MsgKindUser`、子代理送达（本人 vs peer）、派发
  prompt、assistant。
- 渲染与命中（复用 `newPlanDrawerScreen`/`newPlanDrawerScreenWithOut`；夹具
  `appendAnchorTurn` 用长答复使正文超出一屏）：rail 出现阈值（1 vs 2 条）、刻度位置/CUP/字形、
  阅读线活动切换、离屏跳过、抽屉并排；悬停高亮与重复上报幂等；点击/按-拖-松语义；
  `ViewportStepAnchor`（导航游标）两端夹取；`vpAnchorCursor` 的清零点（手动滚动、resize、
  jump-to-bottom、切视图、追加锚点保持）；跳转居中计算与夹取下的高亮。
- 面板：`buildUIPanel` 布局（标题/subtitle/游标/hits/hint）、`panelSelectableRows`、
  `handleUIPanelKey`（上下/Enter/Ctrl+O/←）、`openAnchorsPanel` 初始光标=高亮锚点、
  `anchorsView` 漂移守卫、`applyPanelAction` 点击跳转与关闭、
  `handleIdleHotkey`/`handleBlockingSlashInput` 的 hotkey 接线。
- 解码（`input_events_test.go`）：`altArrowDirection` 表驱动；os.Pipe 喂 4 种 Alt+方向键编码；
  Ctrl+O 在普通/面板打开/只读 composer 三种状态都发 `hotkeyOpenAnchors`；`image_open_test.go`
  的 Ctrl+O 用例改写为「恰好一个 `hotkeyOpenAnchors`、不进 composer、裸 `o` 仍打字」。
- 回归：`go test -tags fts5 ./pkg/tui -count=1` 整包（输入/回放/抽屉/面板既有用例全部通过）；
  `./pkg/architecture` 两个守卫。
- 真机：Step 8 tmux 验收（全部断言钉在导航游标上）。测试文件不得并行（包级终端尺寸）。

## Done criteria

全部成立才算完成：

- [ ] Step 1–7 每条 `Verify` 命令 exit 0，输出全 PASS；`go test -tags fts5 ./pkg/tui -count=1`
      ok；`go test -tags fts5 ./pkg/architecture -count=1` ok；`gofmt -l pkg/tui` 空；
      `go vet -tags fts5 ./pkg/tui` exit 0。
- [ ] 帧打标（每条形如 `grep -Fc '<字面>' <文件>` = 期望，一条一行）：
      `grep -Fc 'Anchor: true' pkg/tui/run.go` = 3（三处 `"you"` 帧）；
      `grep -Fc 'frame.Anchor = true' pkg/tui/reducer.go` = 1（`case MsgKindUser`）；
      `grep -Fc 'Anchor:  strings.TrimSpace(m.Origin) == "",' pkg/tui/reducer.go` = 1（gofmt
      对齐两空格）；`grep -Fc 'Anchor: true' pkg/tui/session_anchors_test.go` ≥ 1。
- [ ] 解码与开关：
      `grep -Fc 'hotkeyAnchorPrev inputHotkey' pkg/tui/input_events.go` = 1；
      `grep -Fc 'hotkeyAnchorNext inputHotkey' pkg/tui/input_events.go` = 1；
      `grep -Fc 'hotkeyOpenAnchors inputHotkey' pkg/tui/input_events.go` = 1；
      `grep -Fc 'hotkey: hotkeyAnchorPrev' pkg/tui/input_events.go` ≥ 1；
      `grep -Fc 'hotkey: hotkeyAnchorNext' pkg/tui/input_events.go` ≥ 1；
      `grep -Fc 'hotkey: hotkeyOpenAnchors' pkg/tui/input_events.go` ≥ 1；
      `grep -Fc 'func TestCtrlOEmitsOpenAnchorsHotkeyAndNeverEntersTheComposer' pkg/tui/image_open_test.go` = 1。
- [ ] 面板接线：`grep -Fc 'openAnchorsPanel(' pkg/tui/run.go` ≥ 3（定义 + handleIdleHotkey +
      handleBlockingSlashInput）；`grep -Fc 'anchorsView' pkg/tui/run.go` ≥ 4（字段、open 赋值、
      handleUIPanelKey、applyPanelAction）。
- [ ] `git status --porcelain` 只含 Scope 列出的文件（`plans/README.md` 为索引行）；out-of-scope
      文件（`notify.go`、`overlays.go`、`setup.go`、`tty_session.go`、`commands.go` 等）无改动。
- [ ] Step 8 真机断言 1–8 全部符合（记录 `driver.sh screen` 输出摘录）；有环境阻塞（无 tmux 等）
      则如实记录为阻塞，不伪造通过。
- [ ] `plans/README.md` 的 549 行更新为 DONE / IN PROGRESS 实际状态。

## STOP conditions

- 任一内容锚与本节记录不符（例如 `handleUIPanelKey` 的签名变了、`planSelectableRows` 已支持
  anchors、`ESC[1;3A` 已被占用、`paintViewportLocked` 的 `rowWidth` 语义变了）。
- in-scope 文件出现他人未提交改动且与计划冲突：停下询问，不要覆盖（run.go/reducer.go/render.go
  是高并行文件，执行前重跑 drift check）。
- `FrameUser` 的 `"you"` 帧发生位置变化或新增了第四处：停下来核对锚点定义后再打标，不要用
  `Title == "you"` 之类启发式兜底。
- 新文件成对守卫（`TestTestFilesCorrespondToProductionFiles`）失败：补齐 `session_anchors.go`
  或把测试放回配对文件，不要改守卫。
- rail 绘制影响了正文宽度/换行、破坏行损坏比较或既有 viewport 测试（`drainCaretRequest`、
  `vpPainted` 行断言等）：停下报告，不要用 `\x1b[K`/改行宽的方式绕过。
- 真机里 `Alt+↑/↓` 在目标终端不触发（编码不在 `ESC[1;3A/B` 与 kitty CSI-u 之内）：在报告里写明
  终端与它实际发送的字节，不要放宽成普通 `↑/↓`（会抢历史导航）；`Ctrl+O` 列表不依赖该编码。
- 任一步 Verify 失败两次（排除可复现环境因素）仍不通过。

## Maintenance notes

- **锚点语义只有一处实现**：`anchorsFromView` / `anchorTitle` / `anchorReplySnippet` /
  `activeAnchorIndex` 都在 `session_anchors.go`；web 端在
  `frontend/src/components/chat/sessionAnchors.ts`（548），两处按同一份语义契约维护。将来加新
  的消息来源（`pkg/state/message_parts.go` 的 `MessageOrigin*`）时，TUI 侧回放分流
  （`commands.go:313`）与 `SubagentInputDeliveredMsg` 的 `Origin == ""` 判定要同步。
- **打标不变量**：`Frame.Anchor` 只在「本人发出的消息」构造点置 true；`Title`/`Kind` 不参与
  判定。新增一个 FrameUser 构造点时先问它是谁发的。
- **rail 只画进 2 列右留白**：`railCol = rowWidth-1`，靠 CUP 追加，不改 `historyWidth`、不改
  正文换行；若未来 `viewportRightPadding` 改成 <2，需同步 rail 的列与命中区宽度。
- **评审重点**：`viewportHoverAt` 变更比较（防每格重绘）、`viewportPress` 新标记在所有
  `on*` 分支（press/drag/release）里的一致性、`s.view == r.activeView` 守卫（陈旧屏幕不跳到新
  视图错锚点）、`0x0f` 放行闸门不影响面板里其它控制字节的丢弃、`b.hit(0,width,...)` 命中在
  滚动/布局换算下的正确性、`jumpToAnchorLocked` 的夹取与 `vpFollow` 语义、`uiPanelActive`
  在测试里的归零（污染会波及整包）、**绘制路径不做派生**（`anchorsFromView` 只带布局事实，
  title/reply 只在 `AnchorEntries()` 的列表快照里派生）、**导航游标**（`vpAnchorCursor` 的
  置位只有 `jumpToAnchorLocked`，清零点只有 Step 4.6 的四处 + 绘制里的 blockID 校验；
  加新清零点时要与 548 `SessionAnchors.vue` 的 `cursorIndex` 规则同步）、`anchorsView` 漂移
  守卫在 Enter 与行点击两条路径都要生效。
- **明确推迟**：TUI 悬停预览卡（owner 已裁决不做）；`/anchors` 斜杠命令；锚点搜索/过滤；
  双 ESC 前缀终端的 Alt+方向键；锚点位置画在滚动条上（TUI 无滚动条）。

## Review notes

- **Round 1（独立冷读，subagent `plan`，2026-12-20）**：判 **REVISE**，12 条发现。
  - 549 的发现与处理：
    - **F1（HIGH）** `image_open_test.go:632 TestCtrlOIsUnboundAndNeverEntersTheComposer` 断言
      `0x0f` 不产生 hotkey，与本计划绑定 Ctrl+O 冲突且该文件不在 Scope → 已把
      `pkg/tui/image_open_test.go` 加入 Scope 与 drift check（新锚
      `func TestCtrlOIsUnboundAndNeverEntersTheComposer # 实测 1`），Step 1.8 给出改写后的
      `TestCtrlOEmitsOpenAnchorsHotkeyAndNeverEntersTheComposer`（恰好一个 `hotkeyOpenAnchors`、
      不进 composer、保留裸 `o` 半），Done criteria 加对应 grep；Current state 与契约 §3 里
      「0x0f 未绑定」的说法同步改正。
    - **F2（HIGH）** 跳转夹取后 `vpActiveAnchor` 由阅读线重算，被跳到的锚点不高亮、
      `Alt+↑` 在顶端永远返回 true → 引入导航游标 `vpAnchorCursor`（契约「当前锚点（高亮）与
      导航游标」：高亮 = 游标 ?? 阅读线；`jumpToAnchorLocked` 设游标；清零点 =
      `scrollViewportLocked`/`setActiveViewLocked`/`ViewportResize`/`jumpToBottomLocked` +
      绘制里的越界/blockID 校验）；`ViewportStepAnchor` 改以高亮锚点为基准；新增
      `HighlightedAnchorIndex`/`highlightedAnchorLocked`；rail 字形判定、面板初始光标都用
      高亮；Step 5.9 的点击/步进/清零三组测试按游标重写，并加夹具证明点
      （长答复使阅读线锚点 ≠ 被点锚点）。
    - **F3（MED）** 每次 paint 对全部块做 4 个正则的摘录派生 → `anchorsFromView` 只产出
      `blockID/row/rowCount`（paint 仍 O(blocks) 一次遍历、无格式化无正则）；新增
      `anchorEntriesWithExcerpts` 仅在 `AnchorEntries()`（Ctrl+O 快照）与
      `openAnchorsPanel` 调用；Step 2(c) 测试断言绘制路径的 entry `title == "" && reply == ""`。
    - **F4（MED）** Step 8 夹具（3 条单行提问）在 40 行窗格里阅读线落在第 2 条，原断言
      「跟随到底时第 3 条是 ▌」等不成立 → Step 8 断言全部改钉在导航游标上（`Alt+↑` 三次到顶、
      步进/越界/回退、点刻度、面板 Prompt N of M / Up / Enter、点面板行、三种关闭），只保留
      「恰好一根 ▌」这类与阅读线位置无关的断言；单测夹具改为 `appendAnchorTurn(..., 14)`
      （长答复，正文超一屏）并在各断言里写明夹具前提。
    - **F5（MED）** Done criteria 的 grep 与实际字面不符（`Anchor: true` vs `frame.Anchor = true`、
      两空格对齐、跨行单引号不是合法 shell）→ 全部改成一条一行的 `grep -Fc '<实际字面>' <文件>`
      并补 image_open_test.go、anchorsView、hotkey 常量/发射的精确 grep。
    - **F6（LOW）** 主张 `←` 会关闭面板、`hotkeyPanelLeft` 返回 false → **核实后驳回**：
      `run.go:7151-7162` 的 `case hotkeyPanelLeft:` 对非 btw/status 面板调 `panel.back()` 后
      **忽略返回值**并 `return true`；`back()` 对 anchors 返回 false 只表示「没有页层可回」，
      面板保持打开、cursor 不变，正是原规格「`←/→` 无操作」。已在 Step 6.5 写明依据。
    - **F7（LOW）** 面板开着时切视图会让行索引解析到别的视图的锚点 → 加 `uiPanel.anchorsView`
      （打开时记 `renderer.ActiveView()`），`handleUIPanelKey` Enter 与 `applyPanelAction`
      在视图不匹配时只关面板不跳转；Step 6.8 加「视图漂移守卫」用例。
  - 548 的发现（F8–F12）在 548 的 Review notes 记录；两份计划共用「当前锚点（高亮）与导航游标」
    同一条规则，两处独立实现（Vue `cursorIndex` / Go `vpAnchorCursor`）。
  - 评审 CHECKS：549 全部 49 条 drift grep 与原 548 drift grep PASS；in-scope 路径干净；
    HEAD `02403dac`（7f189cfd 的祖先关系与其间改动仅 out-of-scope）——执行前仍要按 drift check
    重跑。单测/整包/真机未跑（评审只读）。
  - 待本轮修订后的复审（closure）回填。
  - **Round 1 closure（同一评审，`subagent_continue`）**：F1–F7 全部 **CLOSED**（含 F6 的
    驳回被确认：`←` 无操作、面板不关）；F8、F11 是 548 侧的缺口（548 侧已另行修正：游标清零
    规则按身份对齐为「append 保留 / prepend·替换清」，并新增「点 `.conversation-scroll-button`
    清游标」等价于本计划的 `jumpToBottomLocked`；App.test 配方补 `/events` 与
    `/subagent-history` 路由）。549 自身在 closure 中无 open 项。
  - CHECKS（closure）：549 全部 49 条 drift grep 复跑通过；in-scope 9 个路径 `git status` 与
    `git diff --stat 7f189cfd` 为空；Done criteria 的新字面与计划代码/gofmt 对得上（含
    `anchorsView` = 5、`openAnchorsPanel(` = 3）；嵌入片段与真实源（`input_events.go`、
    `reducer.go`、`run.go`、`render.go`、`plan_drawer_test.go`）逐一核实；跨计划契约定稿一致
    （锚点定义、派生字段、阅读线与导航游标规则）。单测/整包/真机仍未跑（只读评审）。
  - **聚焦复审（同一评审，548 的 F8/F11 修正后）**：判 **APPROVE**——F8、F11 均 CLOSED
    （548 游标清零规则与 549 逐条对齐：append 保留、prepend·替换清、点「回到最新」= 549 的
    `jumpToBottomLocked`）；549 文本未变，F1–F7 的 CLOSED 结论维持。**当前无 open 发现**。

## Implementation Status

- **2026-12-20 `execute`（advisor 派发单一 executor 进隔离 worktree；tech lead 评审）→ APPROVE，0 修订轮；548 合入后 rebase 到 dev tip 再 ff-only 合入 dev `f0f0d530`，worktree/分支已删，未 push**
- Worktree `.worktrees/exec-549-session-anchors-tui`（分支同名，基线 `545076c0`），原 commit `1d6992b7`，在 548 合入后 rebase 为 `f0f0d530 feat(tui): add session anchor rail, list panel and alt-arrow jumps`；9 文件 +1658/−21，全部在 Scope 内（`plans/README.md` 由 reviewer 维护，未由执行器改动）。
- Reviewer 亲跑（worktree 与合并后主树各复跑）：`gofmt -l pkg/tui` 空；`go vet -tags fts5 ./pkg/tui` exit 0；聚焦新测试全 PASS；`go test -tags fts5 ./pkg/tui -count=1` ok（worktree 233.862s、主树 231.482s）；`go test -tags fts5 ./pkg/architecture -count=1` ok；done-criteria greps 全符合（`Anchor: true` run.go=3、`frame.Anchor = true`=1、`Anchor:  strings.TrimSpace(m.Origin) == "",`=1、hotkey 常量/发射各 1、`openAnchorsPanel(`=3、`anchorsView`=5、`TestCtrlOEmitsOpenAnchorsHotkeyAndNeverEntersTheComposer`=1）。Step 8 真机由 reviewer 用 `.forebrain/skills/run-forebrain/driver.sh`（tmux 120x40、fake provider `reply 'E2E_REPLY_OK'`）逐项复跑通过：3 条单行提问同屏（`▌`=1、`▏`=2、3 个提问行）、Alt+↑×3 到第 1 条卡片首行（行 13）、Alt+↓ 到第 2/3 条（行 21/29）且越界不动、Alt+↑ 回第 2 条、点击刻度 120 列逐条跳转（29→21→13→29）、Ctrl+O 列表 `Prompt 3 of 3` / Up×2 / Enter 关闭并跳第 1 条、点击面板第 2 行（row 26）关闭并跳第 2 条、C-o 切换 / Esc / C-c 三种关闭均保持游标、`tui.err` 空。
- 已采受的 documented deviations（按 merit 裁决）：
  1. 计划代码片段 `b.frame == nil` 不编译（`viewBlock.frame` 是 `Frame` 值类型）→ `anchorsFromView`/`anchorEntriesWithExcerpts` 两处循环去掉该判断；`session_anchors.go` 未 import 未使用的 `fmt`。
  2. 测试夹具 `appendAnchorTurn` 用 `strings.Repeat("- 答复正文\n", replyLines)`（列表项一行一渲染行；计划原句连续纯文本会被 markdown 折成一段、轮次仅 ~7 行，无法满足「正文超一屏 / 阅读线不在最新锚点」前提）；断言全部保留，夹具前提用显式 `t.Fatalf("fixture: ...")` 钉住。
  3. `TestSessionAnchorRailActiveFollowsReadingLine` 用不等长轮次（16/16/8 行 → 20/20/12 渲染行）：等长轮次下「滚到顶 active=0」需轮高 > bodyHeight/2 而「滚到底 active≠2」需轮高 < bodyHeight/2，计划两条前提算术互斥；规则本身由 `activeAnchorIndex` 单测与两端断言共同钉住。
  4. `anchorReplySnippet` 按计划自己的实现只丢围栏行（围栏内文本保留），测试期望与实现一致。
  5. `go.work.sum` 被 go 工具触碰后在提交前还原（不在 commit 内）。
- 合并态主树复跑（2026-12-20，与 548 同批）：`go clean -cache` 后 gofmt 空、vet 0、`pkg/tui` ok 231.482s、`pkg/architecture` ok 2.367s；前端 111+60 tests、typecheck/build、e2e 全绿。
