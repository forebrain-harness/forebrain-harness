# Plan 463: TUI footer 的 ⇄ N 是同目录代理面板的入口

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you
> maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch pkg/tui/notify.go
> pkg/tui/run.go pkg/tui/reducer.go pkg/tui/render.go pkg/tui/plan_drawer.go` 成功后，
> 跑 `git diff --stat 34a1c7c6 -- <这五个文件>` 与 `git status --porcelain -- <这五个文件>`；相对基线的差异必须
> 恰是 plan 466 已落入的那几处（见「Current state」里标 466 的行），此外任一文件有未提交改动，或与摘录不一致即 STOP
> （行号漂移不算，内容不一致才算）。

## Status

- **Priority**: P0（owner 2026-12-08：「必须给tui端的footer…新增UI/UX，点击⇄ N弹出面板显示列表，参考list agents工具消息卡的UI和文案」）
- **Effort**: M
- **Risk**: MED（鼠标手势管线：按下/释放/单击/悬停四条路径都要认新控件，且不能抢走同行其它格子的选区）
- **Depends on**: plan 466（名单随目录变更送达：`PeerTreeCountMsg{Peers}`、`streamState.peerTree`）。与 464、465 互不依赖；
  五份合计是 owner 的一条指令，执行顺序 467 → 464 → 466 → 463 → 465。
- **Category**: feature（TUI）
- **Owner 裁决（2026-12-08，计划评审问答）**：`/status`、`/mcp` 或任何其它命令面板开着时，**⇄ N 不可点击**、
  **hover 不高亮**；面板关闭后恢复。（先定过「关闭并替换」，随后改为「静默失效」，最后定为本条。）
  实现上不需要新门：面板是浮层，浮层开着时 composer 块整体被它取代，footer 那一行不在屏上，命中区与高亮天然不存在；
  唯一能到达的是「面板打开前读入、之后才解析」的旧屏事件，由 `openPeerTreePanel` 里 `state.panel != nil` 的守卫吞掉。
  另：owner 2026-12-08「不要过度设计，不要为不可能发生的事过度设计」——不为「面板开着且 footer 还在屏上」这种不存在的状态加渲染器门。
- **Planned at**: commit `34a1c7c6`，2026-12-08，工作树干净。下文行号均指该提交；标「466」的行指 466 落地后的形态。

## Why this matters

footer 的 `⇄ N`（plan 199 §3.5）只给一个数：同目录树里还有几个在线代理。owner 看到三个 TUI 分别显示 3、3、4 时
无从判断谁被算了进去（2026-12-06 晚的实际原因＝一个被忘记的第四个 TUI 加一个在两次截图之间新开的第五个，见本会话取证）。
把这段数字做成入口，点开即见名单，数字就自解释了。名单的画法不新造：`peer_list`（list agents）工具消息卡已经有一套
对齐的名册行，面板照它画（除 idle 时长一列外：`WorkTreePeer` 没有 `ActiveAgo`，那一列面板不画）。

owner 2026-12-07 常设规则：三端新增界面元素不写说明性句子，只放数据与必要的短标签；不新增图标、边框、底色、分组标题。
本计划新增的唯一可见元素是一个面板：标题两词、每行一个代理、沿用 slash 面板既有的按键提示行。

## Current state

**名单的来源（466 之后）**

- `pkg/tui/notify.go` `PeerTreeCountMsg{Peers []tool.WorkTreePeer}`；`watchPeerTreeCount` 首读一次，之后 rendezvous
  目录每变一次就再读一次（`src.PeerWorkTreePeers(ctx)`），没有定时器。
- `handlePeerTreeCountNotification`：`renderer.SetPeerCount(len(msg.Peers))`；`state.peerTree = msg.Peers`；然后
  `state.panel != nil` 就 `drawUIPanel`，否则 `renderComposerWithState`。它由主循环 `pkg/tui/run.go:368` 先于 reducer 调用。
- `streamState.peerTree []tool.WorkTreePeer`（`run.go`，`panel *uiPanel` 字段旁）。
- `tool.WorkTreePeer{Name, Kind, Status, Task, RecentFiles, MoreFiles}`（`pkg/tool/peer_worktree.go:33-42`）。
  `pkg/tui` 已经 import `pkg/tool`（`render.go:3606`）。
- `pkg/tui/reducer.go:4557-4562` `peerTreeFooterSegment(count int) string` → `"⇄ " + strconv.Itoa(count)`，
  count ≤ 0 时空串。它由 `composerFooterSidesLocked`（`:4513-4538`）拼进 footer 左半的末段。

**footer 行怎么画**

- `pkg/tui/reducer.go:4486-4502` `composerFooterText(termWidth int) string`：左半 + 右半
  （token 预算）经 `layoutComposerFooter`（`render.go:4528-4553`）排成一行；左半放不下时
  `runewidth.Truncate(left, maxWidth-rightWidth-1, "…")`。**唯一调用点** `reducer.go:4431`
  （`buildComposerBlock`，持 `r.mu`）。
- 三个 builder 把 footer 行追加在块尾：`buildReadOnlyComposerBlock`（`reducer.go:4474`）、
  `buildNormalComposerBlock`（`:4670`）、`buildSlashComposerBlock`（`:4755`），都是
  `lines = append(lines, sharedBlockFooterStyle+footerText+sharedBlockReset)`；只读 builder 在有
  `OverlayRows` 时不追加（`:4473`）。
- `composerBlock`（`reducer.go:4228-4248`）已有一个同行控件的先例——plan 进度符 ☑N/M 的命中区：
  `hasProgress/progressRow/progressStart/progressEnd` + `progressScreenSpan(bodyHeight) screenSpan`
  （`:4255-4264`）。符的位置在**最终画出的那一行**上量：`composerStatusLine`（`render.go:5207-5218`）
  先折叠、截断，再 `planProgressToken(text)`（`plan_drawer.go:950-976`，被截断的半个符不算）。

**鼠标管线（四条路径，全部对 `shownScreen` 解析）**

- `shownScreen`（`reducer.go:7548-7572`）带 `jumpButton/progress/historyProgress/drawerClose`
  等 `screenSpan{row, startCol, endCol}`；唯一构造点 `liveScreenLocked`（`:7725-7740`，
  `progress: r.vpProgressSpan`）。
- 悬停：`viewportHoverAt`（`:7160-7195`）→ `planDrawerHoverTarget(s, col, row)`（`plan_drawer.go:920-931`，
  枚举 `hoverTargetNone/Progress/Close` 在 `:445-447`）→ `r.vpControlHover`；画高亮在
  `reducer.go:5756-5763`：`highlightCells(rows[row], start, end, "\x1b[22m"+hoverBgSeq, "\x1b[49m\x1b[2m")`
  （取消淡色再加悬停底色，恢复淡色）。
- 按下：`viewportPressLocked`（`:7967-8042`）对 jump 控件、plan 抽屉控件「武装手势」而不是起选区
  （`viewportPress{armed: true, onJumpButton/onPlanDrawer: true, col, row, screen}`，结构在 `:7810-7820`）。
- 拖动：`viewportDragLocked`（`:8057-8071`）对 `onJumpButton/onPlanDrawer` 直接 return。
- 释放：`viewportRelease`（`:8230-8328`）先处理 `press.onJumpButton`、`press.onPlanDrawer`，
  否则单击落点走 `composerCaret` + `transcriptClickLocked`；返回 `viewportClick{plain, overlay, ...}`
  （`:7824-7829`）。
- 单事件单击（读入器从不产生，仅测试经 `st.handleMouse` 用）：`viewportClickToggleAt(col, row, at) bool`
  （`:7069-7093`），`HandleMouse`（`:7034-7059`）把 `inputEventMouseClick` 路由过去、其余路径返回
  `viewportClick{}`。
- 主循环：`streamState.handleMouse`（`run.go:2709-2718`）调 `renderer.HandleMouse(ev)`，**丢弃返回值**，
  只在视图切换时重画 composer。
- 测试先例：`TestPlanDrawerProgressTokenIsTheEntry`（`plan_drawer_test.go:904-933`），
  夹具 `newPlanDrawerScreen(t, 120, 40)`（`:515`）、`drawnCellAt(row, col)`（`:556`）、
  `clickAt(r, col, row)`（`reducer_test.go:3503`）、画出的行在 `r.vpPainted`。

**面板框架（uiPanel）**

- 面板开着时 composer 块整体被浮层取代（`reducer.go:5367-5386`：`overlayActive && overlayPanel != nil` 时
  `composer = composerBlock{lines: 浮层行, …}`），footer 那一行**不在屏上**：`hasPeer` 为 false → `peerScreenSpan` 回
  `row -1` → 没有命中区、没有高亮。owner 的「面板开着时 ⇄ N 不可点击、不高亮」由此成立，不需要在渲染器里另加判断。
  审批/暂停类 modal（`interactiveInputPauseDepth > 0`）同样是浮层，结论相同。
- `uiPanel`（`run.go:6416-6445`）：`kind string // "status" | "mcp" | "lsp"`。开：`openStatusPanel` 等
  （`:6487-6545`，先查 `interactiveInputPauseDepth.Load() > 0`，再 `setUIPanelActive(true)`，
  赋 `state.panel`）。关：`closeUIPanel`（`:6550-6564`，`setUIPanelActive(false)` + `renderer.EndOverlay()`）。
- 键：`handleUIPanelKey`（`:6590-6641`）——Esc → `panel.back()`（`back` 只对 mcp/lsp 返回 true，
  其它 kind 返回 false 即关闭）、Ctrl+C 关、上下/PgUp/PgDn 在无可选行时 `renderer.ViewportScrollOverlay(step)`。
  主循环在 `run.go:5325-5332` 把非鼠标事件交给它。
- 画：`drawUIPanel`（`render.go:8255-8261`）→ `buildUIPanel(panel, spinner) slashPanel`（`:8271-8285`，
  按 kind 分派）。`panelBuilder`（`:8288-8525`）的行在布局时**按词折行并把连续空格压成一个**
  （`render.go:7951-7969` `rowsStacks`：`wrapPanelWords(l.text, maxInt(1, width-leadWidth))`，`:8366-8395` 跳空词、
  用单空格重拼）。`buildUIPanel` 的调用点只有 `drawUIPanel` 与测试助手 `run_test.go:5513`。
- 浮层的排版宽度：画屏时 `contentWidth := width - viewportRightPadding`（`reducer.go:5353`，`viewportRightPadding = 2`，
  `render.go:68`），`r.overlayPanel.layout(contentWidth, …)`（`reducer.go:5370`）；一行的文本可用宽度是
  `contentWidth - displayLineWidth(lead)`，`panelIndent = "  "`（`render.go:7883`）即 **`termWidth - 4`**。
- 既有标题与提示的写法：`b.title("Manage MCP servers")`（`render.go:8633`）、`b.title("Language servers")`
  （`:8918`）、`b.hint("Esc to close Tab to switch PgUp/PgDn to scroll")`（`:8555`，`hint` 自动转小写 `:8403`）。
  `panelIndent = "  "`（`render.go:7883`），`contentRightMargin = 10`（`render.go:64`）。

**peer_list 卡的行（面板要照它画；`ago` 一列除外）**

- `renderPeerListCard`（`render.go:3605-3648`）与 `peerListCardRows(peers []tool.ReadablePeer)`
  （`:3654-3688`）：每行 `mark + " " + FillRight(name, nameW) + 两格 + state(着色) + 两格 + 灰(detail)`；
  mark 与颜色来自 `peerListStatusMark(status)`（`:3718-3731`：running/busy/shell → `●` 70，
  waiting → `●` 214，idle → `○` 245）；detail 由 `fitPeerListDetail`（`:3739-3774`）从
  `task kind place` 里让出最不要紧的部分；`place` 在 `SameTree` 时是 `"same tree"`（`peerListPlace`，`:3703-3712`）。
  列常量 `:3573-3581`（`peerListColumnGap = "  "`，`peerListNameMaxWidth = 32`）。灰是 `lipgloss.Color("244")`。
- `tool.ReadablePeer`（`pkg/tool/format.go:4127-4145` 起）字段：`Name, Ref, Kind, Status, Task, Cwd,
  SameTree, ActiveAgo, Display, Short, Own, Mark, Tone`。
- 卡的卡头词来自引擎：`pkg/tool/header_parts.go:526-534` → settled 的 `peer_list` 是 `"Listed agents"`，
  它也在 `HeaderActions()`（`:681` 起）与 golden `pkg/tool/testdata/header_actions.json` 里。

## Commands you will need

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
```

| Purpose | Command | Expected on success |
|---|---|---|
| Format | `gofmt -l pkg/tui` | 无输出 |
| Vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui/` | 无输出，exit 0 |
| 聚焦测试 | 见下方代码块（`-run` 的交替不能写在表格里） | 见下方 |
| 架构门禁 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 ./pkg/architecture/` | `ok` |
| 整包 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 ./pkg/tui/` | `ok`（约 4 分钟；数据卷须有数 GiB 余量，见下） |
| 真机 | `run-forebrain` 技能（fake provider、隔离 `FOREBRAIN_HOME`、发键/点击、截图） | Step 4 的六条观察 |

数据卷低于 1 GiB 时 `pkg/tui` 的链接会失败并可能卡死 sqlite 连接：测试超时先 `df -h /System/Volumes/Data`。

聚焦测试必须照下面这样跑（`-run` 的交替用裸 `|`）：

```bash
# 写在 markdown 表格里的 \| 到 shell 里是字面量：go test -run 'A\|B' 会报 [no tests to run] 并 exit 0——
# 表格里那一行曾经的写法就是这样的假绿（评审实跑确认）。
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 -v \
  -run 'TestFooterSaysHowManyAgentsShareTheTree|TestPeerTree|TestFooterPeer' ./pkg/tui/ | tee /tmp/463-focus.log
grep -c 'no tests to run' /tmp/463-focus.log   # 必须为 0
grep -c '^--- FAIL' /tmp/463-focus.log         # 必须为 0
grep -c '^--- PASS' /tmp/463-focus.log         # 必须 ≥ 19（本计划新增 16 条 + 被选中的既有 3 条）
```

## Scope

**In scope**
- `pkg/tui/run.go`、`pkg/tui/reducer.go`、`pkg/tui/render.go`、`pkg/tui/plan_drawer.go`（一个枚举值 + `controlHoverTarget` 一个函数）、
  `pkg/tui/notify.go`（只在 `handlePeerTreeCountNotification` 里加「面板开着就更新/空了就关」的分支）
- 测试：`pkg/tui/reducer_test.go`、`pkg/tui/run_test.go`，以及新建 `pkg/tui/peer_panel_test.go`
  （面板与入口的用例集中放这里）

**Out of scope**
- `/peers` 选择器（`commands.go` 的 `SelectRich`，列的是「可发消息的代理」+ 等你放行的消息，是另一件事）。
- 键盘入口（斜杠命令或热键）：plan 抽屉的 ☑ 符同样只有鼠标入口，本次对齐它；需要键盘入口另立计划。
- 名单的送达方式（466）、引擎（464）、VS Code（465）。
- footer 的字形、位置、语义（`⇄ N` = 其它代理，不含自己）不变。

## Git workflow

- 在 `.worktrees/463-tui-peer-tree-panel` 隔离 worktree 里做（**从 plan 466 的提交建**；或由 operator 先把 464、466
  合进 dev 再从 dev HEAD 建）。
- 一个提交：`feat(tui): the footer's ⇄ count opens the same-tree agents panel`，DCO `git commit -s`。
- **不要** merge 进 dev、不要 push。若 operator 禁止提交，保留未提交改动并说明。
- 465 的 worktree 从本计划的提交建（或 dev 已含 463–466 时从 dev HEAD 建）。

## Steps

### Step 1: footer 的 ⇄ N 记下它在屏幕上的格子

1. `pkg/tui/render.go` `Renderer`：在 `vpProgressSpan screenSpan`（`:507-509`）旁加 `vpPeerSpan screenSpan`
   （同样含义：上一帧画在屏幕上的格子）。命中区的测量只存在 `composerBlock` 与这一处，**不**另存 `Renderer` 字段
   （同一测量两处存真会变成没人读的死状态——评审指出）。

2. `pkg/tui/reducer.go` `composerFooterText`（`:4486-4502`）改签名并在返回前量符：

```go
func (r *Renderer) composerFooterText(termWidth int) (text string, peerStart, peerEnd int, peerShown bool) {
	...原样...
	peerStart, peerEnd, peerShown = footerPeerToken(left)
	return left, peerStart, peerEnd, peerShown
}

// footerPeerToken locates the ⇄ N segment in a rendered footer line's plain
// text and returns its display-column span, measured on the FINAL line — after
// the truncation to the terminal width — so the entry the user can click is
// exactly the token they can see: a token the width cut is not an entry. The
// segment is the footer's own (peerTreeFooterSegment); nothing else on the
// line carries the glyph.
func footerPeerToken(text string) (startCol, endCol int, ok bool) {
	idx := strings.LastIndex(text, "⇄")
	if idx < 0 {
		return 0, 0, false
	}
	end := idx + len("⇄")
	for end < len(text) && text[end] >= '0' && text[end] <= '9' {
		end++
	}
	if end == idx+len("⇄") {
		return 0, 0, false // the glyph alone, no count: nothing to open
	}
	if strings.HasPrefix(text[end:], "…") {
		return 0, 0, false
	}
	startCol = runewidth.StringWidth(text[:idx])
	return startCol, startCol + runewidth.StringWidth(text[idx:end]), true
}
```

   注意 `layoutComposerFooter` 在 `right != ""` 时可能把左半截成 `… ⇄ 1…`，`HasPrefix(…)` 那条就是为它。
   `composerFooterText` 在 `footerMaxWidth <= 0` 时直接返回未排版的 `left`（`:4494-4501`），此时 `footerPeerToken`
   仍可能量出命中区却画不出来——照进度符的先例不动（`composerStatusLine` 同样只按排好的文本量），
   不为此加守卫。
   唯一调用点 `buildComposerBlock`（`:4431`）改为 `footerText, peerStart, peerEnd, peerShown := r.composerFooterText(termWidth)`，
   把三个值传给三个 builder（各加三个形参）。

3. `pkg/tui/reducer.go` `composerBlock`（`:4228-4248`）加同行控件的第二份记录，照进度符的样子：

```go
	// hasPeer says this block drew the footer's ⇄ N token (peerRow is the
	// block-local, un-scrolled index of its row; peerStart/peerEnd the token's
	// display columns). The flag is what says "none": a block that never sets
	// these — an overlay, a read-only composer with menu rows — has the zero
	// value, and a zero peerRow would otherwise read as its first row.
	hasPeer           bool
	peerRow           int
	peerStart, peerEnd int
```

```go
// peerScreenSpan maps the footer's ⇄ N token to the screen cell it was painted
// on, the way progressScreenSpan does for the plan token.
func (b composerBlock) peerScreenSpan(bodyHeight int) screenSpan {
	if !b.hasPeer {
		return screenSpan{row: -1}
	}
	visible := b.peerRow - b.scrollOffset
	if visible < 0 || visible >= len(b.lines) {
		return screenSpan{row: -1}
	}
	return screenSpan{row: bodyHeight + visible, startCol: b.peerStart, endCol: b.peerEnd}
}
```

   三个 builder 在各自追加 footer 行的地方（`reducer.go:4474`、`:4670`、`:4755`）记
   `hasPeer, peerRow := false, 0; if peerShown { hasPeer, peerRow = true, len(lines)-1 }`，并写进返回的 `composerBlock`
   （`:4483`、`:4687`、`:4760` 三处字面量；只读 builder 有 `OverlayRows` 时不追加 footer，`hasPeer` 保持 false）。
   **滚动切片那处也要拷**（`reducer.go:5534-5548` 把 `hasProgress/progressRow/progressStart/progressEnd` 从
   `fullComposer` 抄进可见切片）：`hasPeer/peerRow/peerStart/peerEnd` 照抄，否则 composer 纵向滚动后命中区会落在别的行上。

4. `shownScreen`（`reducer.go:7548-7572`）加 `peerCount screenSpan`（注释：footer 的 ⇄ N 这帧画在哪）；
   `liveScreenLocked`（`:7725-7740`）加 `peerCount: r.vpPeerSpan`。
   画屏处（`reducer.go:5756`）加 `r.vpPeerSpan = composer.peerScreenSpan(bodyHeight)`。

5. 新用例（`peer_panel_test.go`）：
   - `TestFooterPeerCountIsAnEntry`：`newPlanDrawerScreen(t, 120, 40)`、`SetPeerCount(3)`、画屏后
     `r.vpPeerSpan.row >= r.vpBodyHeight`；`drawnCellAt(r.vpPainted[row], startCol) == "⇄"`；宽度恰为
     `runewidth.StringWidth("⇄ 3")`；`endCol` 处是空格。
   - `TestFooterPeerCountTruncatedHasNoEntry`：宽 40、模型名很长使左半被截断成 `…` 结尾 → `row == -1`。
   - `TestFooterPeerCountAbsentHasNoEntry`：`SetPeerCount(0)` → `row == -1`；切到子代理视图（其 footer
     左半没有该段，`subagentFooterLeftLocked` `reducer.go:4577-4584`）→ `row == -1`。

验证：聚焦测试 `ok`；`gofmt -l pkg/tui` 无输出。

### Step 2: 四条鼠标路径认这个控件

1. `pkg/tui/plan_drawer.go:445-447` 的枚举加一个值 `hoverTargetPeerCount`（在 `hoverTargetClose` 之后，
   既有数值不变）。加一个总入口，悬停解析只改一处：

```go
// controlHoverTarget identifies the local control under a screen cell: the
// footer's ⇄ N entry first, then the plan drawer's own controls.
func controlHoverTarget(s shownScreen, col, row int) int {
	if s.peerCount.contains(col, row) {
		return hoverTargetPeerCount
	}
	return planDrawerHoverTarget(s, col, row)
}
```

   `viewportHoverAt`（`reducer.go:7170`）改调 `controlHoverTarget`。
   画高亮（`reducer.go:5757-5763` 之后）加同款一段：

```go
	if r.vpControlHover == hoverTargetPeerCount && r.vpPeerSpan.row >= 0 && r.vpPeerSpan.row < len(rows) {
		// Same treatment as the plan token: the footer is faint, and a faint
		// cell's background is dimmed too, so cancel faint inside the token.
		rows[r.vpPeerSpan.row] = highlightCells(rows[r.vpPeerSpan.row], r.vpPeerSpan.startCol, r.vpPeerSpan.endCol, "\x1b[22m"+hoverBgSeq, "\x1b[49m\x1b[2m")
	}
```

2. `viewportPress`（`reducer.go:7810-7820`）加 `onPeerCount bool`（注释同 `onPlanDrawer`）。
   `viewportPressLocked`（`:7983-7991` 的 plan 抽屉分支之后）加：

```go
	if s.peerCount.contains(col, row) {
		// The footer's ⇄ N is a control like the jump control: the press arms
		// it, so a drag from it cannot select the footer's text.
		r.selectClearLocked()
		r.selectDragging = false
		r.vpPress = viewportPress{armed: true, onPeerCount: true, col: col, row: row, screen: s}
		return
	}
```

   `viewportDragLocked`（`:8061-8071`）加 `if r.vpPress.onPeerCount { return }`。
   `viewportClick`（`:7824-7829`）加 `peerCount bool`（注释：单击落在 footer 的 ⇄ N 上）。
   `viewportRelease`（`:8250-8260` 的 `press.onPlanDrawer` 分支之后）加：

```go
	if press.onPeerCount {
		// The gesture was the entry's: it consumes the click outright — the
		// caret does not move and no card folds — and the run loop opens the
		// panel when the release landed where the press did.
		r.lastClickTime = time.Time{}
		r.lastClickCol, r.lastClickRow = -1, -1
		r.clickCount = 0
		hit := press.screen.peerCount.contains(col, row)
		r.paintViewportLocked() // the press cleared the selection; show it gone
		r.mu.Unlock()
		return viewportClick{peerCount: hit}
	}
```

3. 单事件单击路径：`viewportClickToggleAt` 改回 `(changed bool, peerCount bool)`，在 `s := r.screenAtLocked(at)`
   之后加 `if s.peerCount.contains(col, row) { …同样清多击序列…; r.mu.Unlock(); return false, true }`；
   `ViewportClickToggle(col, row) bool` 保持签名，丢弃第二个返回值。
   `HandleMouse`（`:7039-7040`）的 click 分支改为
   `_, peer := r.viewportClickToggleAt(ev.mouseCol, ev.mouseRow, ev.at); return viewportClick{peerCount: peer}`。

4. 新用例（`peer_panel_test.go`）：
   - `TestFooterPeerCountPressArmsAndReleaseReports`：按下符内 → `r.selectStartRow < 0` 且 `r.vpPress.onPeerCount`；
     `HandleMouse` 释放同格 → `click.peerCount == true`；按下后释放在同行符外一格 → `peerCount == false`；
     按下符外（模型段）→ 照旧起选区（`selectStartRow >= 0`）。
   - `TestFooterPeerCountSingleEventClick`：`HandleMouse(inputEventMouseClick)` 落在符上 → `peerCount == true`，
     落在别处 → false。
   - `TestFooterPeerCountHoverHighlightsTheToken`：`ViewportHover(startCol+1, row)` → `vpControlHover == hoverTargetPeerCount`，
     画出的该行在符内带 `hoverBgSeq`、符外的格子不带（照 `plan_drawer_test.go:1049` 一带的悬停用例写法）。
   - `TestFooterPeerCountGestureEndsTheMultiClickSequence`：符上连按两次不算双击（`clickCount` 归零）。
   - `TestFooterPeerCountHasNoHitZoneUnderAnOverlay`（owner 的「面板开着时不可点击、不高亮」由构造保证，这一条钉住它）：
     画屏后开一个浮层面板（`r.SetOverlayPanel(slashPanel{body: …}, true, false)`）→ `r.vpPeerSpan.row == -1`；
     `ViewportHover` 落在原符的位置 → `vpControlHover != hoverTargetPeerCount`；`HandleMouse` 按下/释放在该位置 → `peerCount == false`。

验证：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 -race -run 'TestFooterPeer|TestPlanDrawerProgressTokenIsTheEntry|TestPlanDrawerWorkedForTokenIsTheEntry' ./pkg/tui/` → `ok`，无 `DATA RACE`。

### Step 3: 面板

1. `pkg/tui/run.go`：`uiPanel.kind` 注释改 `"status" | "mcp" | "lsp" | "peers"`，加字段
   `peers []tool.WorkTreePeer`（注释：`peers` 面板的行，由变更送达时就地更新）。加打开函数：

```go
// openPeerTreePanel opens the panel the footer's ⇄ N names: the other agents
// working in this conversation's directory tree, one row each. It is composer
// state like the slash panels — the transcript keeps streaming above it — and
// reads nothing here: the rows are the ones the last change delivered, so the
// panel and the count cannot disagree.
func openPeerTreePanel(renderer *Renderer, state *streamState) {
	if state == nil || state.panel != nil || interactiveInputPauseDepth.Load() > 0 || len(state.peerTree) == 0 {
		// A command panel (or a modal) is open: the footer is not on screen,
		// and a click that was read before the panel opened must not open
		// this one either. The guard never replaces or closes the open panel
		// (owner 2026-12-08).
		return
	}
	setUIPanelActive(true)
	state.panel = &uiPanel{kind: "peers", peers: state.peerTree, top: true}
	drawUIPanel(renderer, state)
}
```

   `handleMouse`（`run.go:2709-2718`）：

```go
	before := renderer.ActiveView()
	click := renderer.HandleMouse(ev)
	if s != nil && click.peerCount {
		openPeerTreePanel(renderer, s)
		return
	}
	if s != nil && renderer.ActiveView() != before {
		renderComposerWithState(renderer, s)
	}
```

   `handleUIPanelKey`/`back`/`panelAccept` 不改：`peers` 无可选行，上下键与 PgUp/PgDn 走既有的
   `ViewportScrollOverlay`，Esc 经 `back()` 返回 false 关闭，Ctrl+C 关闭，Enter 无动作。

2. `pkg/tui/notify.go` `handlePeerTreeCountNotification`：在 `state.peerTree = msg.Peers` 之后加

```go
		if state.panel != nil && state.panel.kind == "peers" {
			// The list emptied: the footer's segment is gone with it, and a
			// panel for a count that no longer exists closes rather than shows
			// an empty page.
			if len(msg.Peers) == 0 {
				closeUIPanel(renderer, state)
				return true
			}
			state.panel.peers = msg.Peers
		}
```

   其后的重画分支不动（有面板就 `drawUIPanel`，否则 `renderComposerWithState`）。

3. `pkg/tui/render.go`：
   - `panelLine`（`:7898` 起）加一个字段 `prelaid bool`（注释：the text is already laid out in columns and cut
     to the width — `rowsStacks` returns `lead + text` as one row instead of folding it at spaces, which would
     collapse the columns' runs of spaces to one）。在 `rowsStacks` 的 `chips`/`col` 两支之后、`wrapPanelWords`
     之前加：

```go
	if l.prelaid {
		text := l.text
		if l.style != nil && text != "" {
			text = l.style.Render(text)
		}
		return []string{l.lead + text}
	}
```

   - `panelBuilder` 加 `prelaid(prefix, text string)`：`b.body = append(b.body, panelLine{lead: prefix, text: text, prelaid: true})`。
   - `buildUIPanel` 加 `width int` 形参（行要在建造时按宽度截断）：`drawUIPanel` 传 `renderer.layoutTermWidth()`；
     测试助手 `run_test.go:5513` 同步。
   - 加分派 `case "peers": buildPeersPanel(b, panel, width)` 与：

```go
// peerListHeaderWord is the peer_list card's own header word
// (pkg/tool/header_parts.go, "Listed agents"): the panel's head uses the same
// two words so the card and the panel read as one thing.
const peerListHeaderWord = "Listed agents"

// buildPeersPanel is the panel the footer's ⇄ N opens: the same-tree agents,
// one row each, drawn as the peer_list card draws its roster — minus the
// idle-age column, which WorkTreePeer does not carry — and nothing
// else — no columns of explanation, no second section.
func buildPeersPanel(b *panelBuilder, panel *uiPanel, width int) {
	b.title(peerListHeaderWord)
	for _, line := range peerListPanelRows(panel.peers, width) {
		b.prelaid(panelIndent, line)
	}
	b.hint("Esc to close PgUp/PgDn to scroll")
}

// peerListPanelRows lays the roster out as the card does (peerListCardRows,
// fitPeerListDetail): a status mark, the name, the state, then what the agent
// is doing and where — in that order, cut with an ellipsis, never wrapped.
// Every row is same-tree by construction, so each ends the way the card's
// same-tree rows do.
func peerListPanelRows(peers []tool.WorkTreePeer, width int) []string {
	readable := make([]tool.ReadablePeer, 0, len(peers))
	for _, peer := range peers {
		readable = append(readable, tool.ReadablePeer{Name: peer.Name, Kind: peer.Kind, Status: peer.Status, Task: peer.Task, SameTree: true})
	}
	rows := peerListCardRows(readable)
	nameW, stateW := 0, 0
	for _, row := range rows {
		nameW = maxInt(nameW, runewidth.StringWidth(row.name))
		stateW = maxInt(stateW, row.stateW)
	}
	nameW = min(nameW, peerListNameMaxWidth)
	// The overlay lays a row out in termWidth - viewportRightPadding cells and
	// the row's lead takes panelIndent of them (reducer.go:5353, render.go:7951).
	rowWidth := max(1, width-viewportRightPadding-displayLineWidth(panelIndent))
	detailW := rowWidth - 2 - nameW - stateW - 2*len(peerListColumnGap)
	grey := lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	lines := make([]string, 0, len(rows))
	for _, row := range rows {
		mark := lipgloss.NewStyle().Foreground(lipgloss.Color(row.color))
		line := mark.Render(row.glyph) + " " + runewidth.FillRight(truncateMiddle(row.name, nameW), nameW) + peerListColumnGap
		line += mark.Render(row.state) + strings.Repeat(" ", stateW-row.stateW)
		if detail := fitPeerListDetail(row, detailW); detail != "" {
			line += peerListColumnGap + grey.Render(detail)
		}
		lines = append(lines, runewidth.Truncate(line, rowWidth, "…"))
	}
	return lines
}
```

   （`displayLineWidth` 已在本文件用于量带 ANSI 的行；`truncateMiddle`、`maxInt`、`min` 既有。）

4. 新用例（`peer_panel_test.go`）：
   - `TestPeerTreePanelListsTheAgentsLikeTheCard`：`buildUIPanel(&uiPanel{kind: "peers", peers: …},
     "⠋", 110).layout(108, 0, 0, false).lines`（浮层按 `termWidth - 2` 排）—— 头是 `Listed agents`；三个代理各一行：
     `busy` 行以 `●` 起、`idle` 行以 `○` 起；每行含名字、状态词、任务、kind、`same tree`；行数 = 1（头）+ 3 + 提示行，
     没有别的段落；提示行小写、含 `esc to close`。
   - `TestPeerTreePanelColumnsLineUp`（评审 MUST）：同样三行，量每行里状态词（`busy`/`waiting`/`idle`）的**起始显示列**，
     三行相同；名字列的宽度 = 最长名字；去掉 ANSI 后行内状态词与任务之间至少两个空格。列被压成单空格就会红。
   - `TestPeerTreePanelRowsNeverWrap`：在 `layout(58, …)`（termWidth 60）下任务很长 → 每行恰一行（`len(lines)` 不增加）、
     显示宽度 ≤ 58 且以 `…` 收尾；termWidth 30 时同样不折行。
   - `TestPeerTreePanelTitleIsTheCardHeaderWord`：`slices.Contains(tool.HeaderActions(), peerListHeaderWord)`。
   - `TestPeerTreePanelFollowsTheRoster`：`state.panel = &uiPanel{kind:"peers", peers: 两行}`，再以三行的
     `PeerTreeCountMsg{Peers: …}` 调 `handlePeerTreeCountNotification` → `state.panel.peers` 长度 3；再以空名单调 →
     `state.panel == nil` 且 `uiPanelActive.Load() == false`。
   - `TestFooterPeerCountClickOpensThePanel`：`newPlanDrawerScreen(t, 120, 40)`、`SetPeerCount(2)`、画屏，
     `st := &streamState{session: &fakeSession{}, sessionID: "s1"}`，`st.peerTree = 两行`；
     `st.handleMouse(r, inputEvent{kind: inputEventMousePress, mouseCol: start, mouseRow: row})` 再
     `…MouseRelease…` → `st.panel != nil && st.panel.kind == "peers"` 且 `uiPanelActive.Load()`；
     再发 Esc（`inputEventHotkey{hotkey: hotkeyEscapeInterrupt}` 经 `handleUIPanelKey`）→ 面板关闭。
   - `TestFooterPeerCountClickOpensNothingWhileAModalOwnsTheInput`：`interactiveInputPauseDepth` 加一 → 点击不打开。
   - `TestFooterPeerCountClickIsSilentWhileAPanelIsOpen`：`st.panel = &uiPanel{kind: "mcp", cancelMCP: func() { cancelled = true }}`，
     `st.handleMouse` 发落在符上的按下/释放（旧屏事件：命中区是面板打开前那一帧的）→ `st.panel` 仍是那个 mcp 面板、
     `cancelled` 为 false；`closeUIPanel(r, st)` 之后再点 → 面板是 `peers`。

验证：聚焦测试 `ok`；`gofmt -l pkg/tui` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui/` 无输出。

### Step 4: 整包、架构门禁与真机

1. 整包：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 ./pkg/tui/` → `ok`。
2. 架构：`… ./pkg/architecture/` → `ok`（`pkg/tui` 的 import 集合不变）。
3. 真机（`run-forebrain` 技能；两个隔离 `FOREBRAIN_HOME` 的 fake-provider TUI，同一个临时项目，
   peer 目录覆盖一致、CC 开关默认关——plan 199 §5 第 6 步的搭法）：
   - A、B 都发一轮后，A 的 footer 末段是 `⇄ 1`。
   - 向 A 发 SGR 鼠标按下/释放，落在 `⇄ 1` 的格子上（先 `capture-pane` 定位行列）→ A 的 composer 区出现面板：
     头 `Listed agents`，一行以 `●`/`○` 起、含 B 的名字、状态、kind `terminal`、`same tree`，末行提示。
   - Esc 关闭；再点一次重开；关掉 B（466 之后 A 几乎立即知道）→ A 的 footer 段消失、面板自行关闭。
   - 悬停：指针停在符上，`capture-pane -e` 里符内格子带悬停底色（`48;5;…`），符外没有。
   - 窄终端（40 列）且模型名很长使符被截断：点击该处不起面板（无命中区）。
   - macOS Terminal.app 像素核对（owner 常设规则 terminal-app-pixel-verification）：面板行不错位、右缘无缺口。

## Test plan

- 既有：`TestFooterSaysHowManyAgentsShareTheTree`（footer 段不变）、`TestPeerTreeCountNotificationPaintsTheFooter`
  （466 已改为名单夹具）、`TestPlanDrawerProgressTokenIsTheEntry`、`TestPlanDrawerWorkedForTokenIsTheEntry`（进度符入口不受影响）。
- 新：Step 1 的 3 条、Step 2 的 5 条、Step 3 的 8 条（均在 `pkg/tui/peer_panel_test.go`；合计 16）。
- 竞态：`-race` 跑鼠标与面板用例。
- 真机：Step 4 第 3 条的六项观察。

## Done criteria

- [ ] `gofmt -l pkg/tui` 无输出；Vet 行命令 exit 0
- [ ] 聚焦测试、`-race` 聚焦测试、整包 `./pkg/tui/`、`./pkg/architecture/` 均 `ok`
- [ ] `grep -n "hoverTargetPeerCount\|onPeerCount\|click.peerCount\|peerCount.contains" pkg/tui/reducer.go pkg/tui/run.go pkg/tui/plan_drawer.go` 在悬停、按下、拖动、释放、单事件单击、主循环六处都有
- [ ] `grep -c 'case "peers"' pkg/tui/render.go` 为 1 且 `grep -c 'kind == "peers"' pkg/tui/notify.go` 为 1；
  `grep -n "buildUIPanel(" pkg/tui/*.go` 恰 3 行（定义、`drawUIPanel`、`run_test.go` 的助手），后两行的第三个实参分别是
  `r.layoutTermWidth()` 与 `width`
- [ ] 聚焦测试按上方代码块跑：`no tests to run` 为 0、`--- FAIL` 为 0、`--- PASS` ≥ 19
- [ ] 真机六项观察完成，或报告里写明 BLOCKED 的命令与报错
- [ ] `git status --porcelain` 只有 Scope 内的文件
- [ ] `plans/README.md` 本计划状态行已更新

## STOP conditions

- `composerFooterText` 的调用点不再只有 `buildComposerBlock` 一处（有人并行改了 footer 的拼装）。
- `shownScreen` 出现第二个构造点，或 `HandleMouse` 的签名/返回值被别处改成依赖别的含义。
- `state.peerTree` 或 `PeerTreeCountMsg{Peers}` 不存在（466 未落地或被改走样）：STOP，不要在本计划里重做送达。
- 某步验证在合理修正后仍失败两次。
- 真机发现面板行折行或错位不是本计划的布局函数造成（例如 `panelBuilder` 的行布局改了折行规则）：记录现象并 STOP。
- 数据卷余量低于 1 GiB 且 `go clean -cache` 后仍不够：STOP 并报告。

## Maintenance notes

- 评审重点：四条鼠标路径是否都把符当「控件」——按下武装、拖动吞掉、释放消费单击、单事件单击也消费；
  悬停高亮是否只落在符的格子上；符被截断时是否没有命中区；子代理视图的 footer 是否没有命中区。
- 面板与计数同源（`state.peerTree`），空名单关面板：这是「为 0 时不显示」在面板上的对应。
- 面板行照 `peer_list` 卡画，但没有 `ago` 一列（`WorkTreePeer` 无 `ActiveAgo`）；卡上有而面板没有的只有这一列。
- 命令面板开着时 ⇄ N 不可点击、不高亮（owner 2026-12-08）：这是构造保证——浮层取代了 composer 块，footer 不在屏上，
  `hasPeer` 为 false。**没有**为此在渲染器里加「面板开着」的门（owner：不要为不可能发生的事过度设计）；
  运行循环里 `state.panel != nil` 的守卫只挡旧屏事件。本计划从不关闭别人的面板，`/mcp` 的 OAuth 流程不会被打断。
- 命中区用 `hasPeer` 标志而不是 `peerRow < 0`：`composerBlock` 的零值 `peerRow` 是 0，没有 footer 行的块（浮层、
  带菜单行的只读 composer）必须被认成「没有」。
- `panelLine.prelaid` 是本计划唯一对 `panelBuilder` 的扩展：只让一行按原样上屏，不折行、不压空格；其它面板的行仍走
  `wrapPanelWords`。行宽按 `termWidth - 4` 预截断，与浮层实际排版一致（`reducer.go:5353` + `render.go:7951`）。
- 键盘入口（斜杠命令/热键）与面板行可选（回车打开某个代理的视图）是后续项，不在本计划。
- 465 把同一份名单画到 VS Code webview 时，行里的 `kind`/`same tree` 两段来自同一张 `WorkTreePeer`；
  464 让 VS Code 会话出现在这份名单里（kind `vscode conversation`）。

## Implementation Status

- **Verdict**: **APPROVE**（实现完整、范围干净、全部 done criteria 在我自己的运行里通过，真机六项有证据）。
- **Worktree / branch**: `.worktrees/463-tui-footer-peer-tree-panel` / `463-tui-footer-peer-tree-panel`，一个提交 `af40f84e`
  （DCO），从 `405a5f47`（已含 467、464、466）起，未 push。
- **执行者**: `alibaba/deepseek-v4.1-flash-1017`。
- **我亲跑的门**: `gofmt -l pkg/tui` 空；`go vet -tags fts5 ./pkg/tui/` exit 0；聚焦块 `no tests to run` 0 / `--- FAIL` 0 /
  `--- PASS` **19**；`-race` 聚焦 `ok`；整包 `./pkg/tui/` ok 230.0s；`./pkg/architecture/` ok 2.3s；
  `case "peers"` 在 `render.go` 1、`kind == "peers"` 在 `notify.go` 1；`buildUIPanel(` 恰 3 行；六处鼠标路径齐
  （悬停/按下/拖动/释放/单事件单击/主循环）；`git status --porcelain` 空。
- **接受的偏离（每条都由计划自身的缺陷或既有约束逼出来，且有实跑依据）**: ① 计划里的 `footerPeerToken` 片段扫不到命中区——
  `peerTreeFooterSegment` 是 `"⇄ " + N`（有空格），片段在字形后直接扫数字；执行者改为跳过那一格空格，命中区仍是 `⇄ 3` 三格。
  **这条是我的计划写错了。** ② `composerFooterText` 的调用点不止 `buildComposerBlock`（`chat_session_test.go` 等 19 处），
  这恰好命中本计划的 STOP 条件；执行者没有停，而是保留 `composerFooterText` 一行包装、新增 `composerFooterLine` 返四值——
  测量仍只有一处，行为不变，且不必改 Scope 外文件。我接受这个处理，但它本该先停下问我。③ `peer_panel_test.go` 被
  `pkg/architecture` 的「测试文件必须与同名 .go 并置」门禁拒绝，16 条用例整体移入 `reducer_test.go`（Scope 内）。
  **这条也是我的计划写错了。** ④ 去掉整行 `runewidth.Truncate`（它在带 SGR 的整行上按宽度算会把转义序列切断，30 列会花屏），
  改为先让名字列让位、detail 交给 `fitPeerListDetail`。⑤ `TestPeerTreePanelRowsNeverWrap` 改成统计「含代理名的行」
  （30 列时面板提示行会折两行，那是 `panelBuilder` 既有行为）。
- **真机（执行者跑，我未复跑；证据在报告里）**: 两个隔离 home 的 TUI：footer `⇄ 1`；`click 25 40` 后面板出现
  `Listed agents` / `○ proj-fe idle terminal same tree` / `esc to close pgup/pgdn to scroll`；Esc 关闭、再点重开；
  **面板开着时杀掉 B** → 面板自行消失、footer 段同步消失；SGR 悬停后第 40 行只有 token 带 `\x1b[48;5;236m⇄ 1`，
  悬停前无底色；30 列时 footer 被截断、连点 22/24/25 列都不开面板（无命中区）；Terminal.app 截图 `/tmp/fb463-panel.png`
  两行列对齐、右缘无缺口。
- **遗留**: 真机收尾时执行者在**你的屏幕上留下一个空 shell 的 Terminal 窗口**（window id 24960，`close` 无效）；
  其余 tmux 会话、fake provider 与代理进程都已清理。
- **后续**: 465 消费同一份 `WorkTreePeer` 名单画 VS Code 的 chip。
