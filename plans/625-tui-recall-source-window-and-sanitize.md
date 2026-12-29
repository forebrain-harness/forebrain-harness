# Plan 625: TUI Recall Source 可滚动、保留缩进软换行与控制字符测量前清洗（F27/F29）

- **Generated and delivered by**: qkey/deepseek-flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (round 1 REVISE → 修订 → 闭环评审 APPROVE)

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in the "STOP conditions" section occurs, stop and report — do not
> improvise. Do not edit `plans/README.md` or this plan file (the reviewer
> maintains their status).
>
> **Drift check (run first)**: `git status --porcelain -- pkg/tui/recall_panel.go pkg/tui/recall_panel_test.go pkg/tui/render.go pkg/tui/run.go`
> and read the code quoted in `Current state` below: `pkg/tui/recall_panel.go`'s
> `func buildRecallSource`, `func recallSourceLines`, `func buildMemoryRecallDetail`,
> `func applyMemoryRecallClick` and `type memoryRecallPanelState`, `pkg/tui/render.go`'s
> `func panelSideWindow`, `func (p slashPanel) layoutSideBySide`,
> `type panelSide`, `type panelLayout`, `func panelHitsAt`, and `pkg/tui/run.go`'s
> `handleUIPanelKey` up/down/page branch. Line numbers may move; the quoted
> text must match. A departure from `Current state` on the blocks this plan
> actually edits → STOP 1. Your worktree's starting HEAD is whatever
> `git rev-parse HEAD` prints in Step 0 item 1; it may be `7d193fea` or a later
> commit (e.g. after plan 617 merged), and anything already committed before it
> is neither drift nor an out-of-scope change — the Done boundary check is
> measured from that recorded SHA, not from `7d193fea`.
>
> **Depends on plan 617** (`plans/617-panel-hits-below-window-clip.md`, APPROVE):
> 617 only rewrote `func panelHitsAt`'s doc comment and added
> `room := tailStart - headLines - 1` plus the `start >= top+room` cut in
> `pkg/tui/render.go`. That change is **expected** and is read as present in
> `Current state` (`grep -c 'room := tailStart - headLines - 1' pkg/tui/render.go`
> → `1`). This plan touches none of `panelHitsAt`. A clean worktree cut from
> `7d193fea` also lacks the main tree's uncommitted Excerpt fix
> (`pkg/memory/recall.go`, `pkg/tui/recall_panel.go`,
> `frontend/src/lib/memoryRecall.ts` and their tests) — **expected**: this plan
> never edits `excerptOf` or any `pkg/memory` file, and its `recall_panel.go`
> anchors are all outside the excerpt-rendering loop except the one loop the
> plan edits deliberately (Owner decision 8, a one-token change that reads the
> same in both states).

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED（改 4 个文件的现有面板绘制/布局/键路由：Source 行从「一行硬截断」改为「悬挂缩进软换行」、右栏加独立滚动窗口（`panelSideWindow` 签名 + `panelLayout` 新增两个字段）、recall 详情里 ↑/↓/PgUp/PgDn 改绑到 Source 滚动、源行文本测量前清洗；不改任何持久化结构、不写库、不发网络请求、不加依赖；回滚 = 回退提交）
- **Depends on**: `plans/617-panel-hits-below-window-clip.md`
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树含派发简报说明的前置补丁：617 已合入 `pkg/tui/render.go` 的 `panelHitsAt` 修正）

## Owner decisions（本计划已定死的契约，不给执行器留二选一）

1. **Source 行软换行：按列宽折，优先在空格后折，字符一个不丢**。源行文本先清洗（decision 3），再按「`panelIndent` + 行号列（右对齐到本块最大行号宽度）+ 两空格」为 lead、余下宽度为 `textWidth` 的列宽折算成若干 chunk：
   - 一个 chunk 最长 `textWidth` 格；若整行放不下，折在「能放下的前缀里最后一个空格之后」（该空格留在本行行尾，下一行从下一个词开始）；只有整行里连一个空格都不在前缀里、或该词本身比一整行还宽时，才在词内硬断；
   - **不折叠、不压缩空白**：文件行自己的前导缩进和行内连续空格原样保留（这是 `wrapPanelWords` 做不到的——它 `strings.Split(text, " ")` 后跳过空段，前导缩进会被吃掉，所以本计划**不能**用 `wrapPanelWords` 铺源行）；
   - **不省略号、不硬截断**：现有 `prelaid` 那条路是 `rowsStacks` 直接返回一行、再由 `layoutSideBySide` 的 `xansi.TruncateWc(row, sideWidth, "")` 砍掉尾部，`layout`（堆叠）那条路连砍都不砍、溢出到终端边缘被 `fitRow` 砍——两条路现在都丢掉源行的尾巴，本计划让它们都完整折出来。
2. **续行悬挂缩进 = 文本首列**（沿用既有 Cited 列表行的写法，见 `recall_panel.go` 的 `memoryRecallListRow` 注释「The scope sits in the row's lead so soft-wrapped lines hang under the path's first column」）：续行的 lead 是 `strings.Repeat(" ", panelIndent宽度+numberWidth+2)` 个空格，即悬在源行文本的第一列之下；首行仍是 `panelIndent + 行号(+右对齐空格) + "  "`。**文件行自己的前导空白留在首行的正文里，不在续行重复**（重复会按每行缩进量吃掉不等量的列宽，且每个源码行都会给出不同宽度）。选中态引用行（cited）整行用 `panelTitleStyle`、非引用行只有行号用 `panelGlyphStyle`——单行能放下时**输出与今天逐字节相同**（既有测试的 `panelTitleStyle.Render("2  - Every inbound…")` 与 `panelGlyphStyle.Render("3")+"  - Retry policy…"` 断言继续成立）。
3. **控制字符清洗在测量与折行之前**：`recallSourceText(text)` 是源行（与未引用条目的 excerpt 行，见 decision 8）文本进入面板的**唯一入口**，它先复用同包既有的 `sanitizeTerminalInputText`（`pkg/tui/tty_session.go`）剥掉 CSI/OSC 与两字节 ESC 控制序列、丢掉全部 C0/DEL（保留 `\n` 与 `\t`）、把 `\r\n`/`\r` 归一成 `\n`，再补两件「单行源行」特有的事：
   - `\n` 一律丢弃（一行源文本不换行；这也让 `\r` 的归一结果与今天 `fitRow` 丢 `\r` 的效果一致：`carriage\rreturn` → `carriagereturn`）；
   - `\t` 按**文本自己的列**展开到 8 列制表位（`recallTabStop = 8`，`n := 8 - col%8`），`col` 逐 rune 用 `runewidth.RuneWidth` 累加；
   - C1 控制符（U+0080..U+009F）同样丢弃（`fitRow` 只丢字节 `< 0x20` 和 `0x7f`，C1 会原样打到终端）。
   清洗结果**只用于绘制**：`memory.RecallSnapshot.Lines` / `Window.Lines` 的内容与 `recallSourceLines` 选行的语义一个字不改（「Source 只画模型见过的快照行」是红线）。
4. **Source 的滚动键位（recall 详情屏，`detail >= 0`）**：`↑`/`↓` 滚 1 行，`PgUp`/`PgDn` 滚一页（沿用 `uiPanelPageRows` = 10）；引用行的切换仍用 `←`/`→`（详情屏提示行本来就只写给 `←/→ citation`）。**列表屏（`detail < 0`）行为不变**：`↑`/`↓` 仍移动列表光标。
5. **两种布局，同一对键，两种载体**：
   - **分栏（`width - viewportRightPadding >= recallSplitMinContentWidth`，宽屏）**：右侧 Source 栏自己滚动。状态是 `memoryRecallPanelState.sourceTop`：`-1` 表示**未滚动**（沿用今天的行为——窗口滑到把引用行 `[focusStart, focusEnd)` 留在屏上）；`>= 0` 表示读者滚到的「除标题行外第一行」下标。`panelSideWindow` 负责把它夹到 `[0, maxTop]`，并把**当前窗口起始行与上限**报回（`panelLayout.sideTop` / `panelLayout.sideMaxScroll`），键处理据此夹取，因此到底/到顶后再按键两个方向都停住（不回弹、不越滚）。
   - **堆叠（窄屏）**：Source 行就是面板自己的 body 前段，滚动走渲染器现成的 body 滚动 `renderer.ViewportScrollOverlay(step)`（`overlayMaxScrollLocked(…)` 已经按 `layout.maxTop` 夹好）。
   分栏判定统一用 `width-viewportRightPadding >= recallSplitMinContentWidth`（`buildRecallSource` 内与 `recallScrollSource` 各判一次，同一常量、同一表达式）。
6. **滚动状态何时复位**：**换引用的每条路径**都要把 `sourceTop` 置回 `-1`（回到「跟着引用行走」的默认窗口）：`open`（打开某条记忆的详情）、`stepCitation`（键盘 `←`/`→` 换引用）与 `applyMemoryRecallClick` 的引用行点击分支（鼠标点引用行换引用，与 `←`/`→` 同一语义）。三条路径都写 `st.sourceTop = -1`；`back` 不必复位（下次 `open` 会复位）。`↑`/`↓`/`PgUp`/`PgDn` 不改 `panel.cursor`（引用行光标不动）。
7. **详情屏提示行逐字定稿**（`b.hint` 会把整行转小写，箭头不受影响）：按「有无多引用 + 有无 Source 块」拼：
   - 单引用且有 Source 块：`↑/↓ scroll esc to go back`（面板里是 `  ↑/↓ scroll esc to go back`）
   - 多引用且有 Source 块：`←/→ citation ↑/↓ scroll esc to go back`（面板里是 `  ←/→ citation ↑/↓ scroll esc to go back`）
   - 单引用且无 Source 块（`Available == false` 或 `Window == nil`）：`esc to go back`（**不变**）
   - 多引用且当前引用无 Source 块：`←/→ citation esc to go back`（**不变**）
   `PgUp`/`PgDn` 也滚动但提示行只写 `↑/↓`，与列表面板提示行只写 `↑/↓ to navigate`（`PgUp`/`PgDn` 同样本来就能翻页而不写）保持一致。文案规则照守：全小写、无中点 `·`、不暴露内部字段名。
8. **未引用条目的 excerpt 行同样清洗**（同一面板、同一份文件内容、同样经 `wrapPanelWords` 测量 → 同样的缺陷类别）：`buildMemoryRecallDetail` 里铺 excerpt 行那处把 `line` 换成 `recallSourceText(line)`，只此一处、只有这一个调用改动；excerpt 的取行规则（`recallMaxExcerptLines`）与 `excerptOf` 的语义不动（`pkg/memory` 不在 In scope）。
9. **测试放在既有配对文件 `pkg/tui/recall_panel_test.go`，不新建 `recall_source_test.go`**：架构门禁 `TestTestFilesCorrespondToProductionFiles`（`pkg/architecture/cache_test.go`）要求声明 Test 函数的 `X_test.go` 与 `X.go` 并排，`recall_source_test.go` 没有配对生产文件会被拒（与计划 617 把新测试放进 `render_test.go` 同一先例）。本计划 In scope 清单已按此列出 `pkg/tui/recall_panel_test.go`。
10. **`reducer.go` 不在 In scope，本计划不需要改它**：分栏滚动的「夹取 + 上报」全部落在 `render.go` 的 `panelSideWindow`/`panelLayout` 与 `run.go` 的键处理里；堆叠滚动直接复用 `reducer.go` 已有的 `ViewportScrollOverlay`（只调用、不改）。`overlayScrollOffset` 的写回路径原样不动。
11. **不改任何快照/引用/采集语义**：`pkg/memory` 一个字不动；`recallSourceLines` 仍只画 `record.Window` 范围 ±2 行的快照行；`record.Available == false` 时仍只画 `Location not recorded. No highlight available.`，且此时详情屏提示行不含 `↑/↓ scroll`（没有块可滚）。

## Why this matters

回忆面板的 Source 是用户核对「模型到底引用了哪几行、原文长什么样」的唯一窗口。今天它有两个硬伤：① 长行把尾巴砍掉——分栏时 `xansi.TruncateWc` 砍在栏宽、堆叠时溢出到终端边缘被 `fitRow` 砍，源行后半截（往往正是引用要说明的那半句）根本看不到，而 `prelaid` 又让行永远不折行，所以也没有「续行」可言；② Source 块比可见窗口高时无法滚动——分栏时 `panelSideWindow` 只把窗口居中到引用行上，±2 行上下文与大范围引用（如一次引用 13 行）落在窗口外的行永远看不到；堆叠时 body 由「跟随引用行」驱动，一条引用时 `↑`/`↓` 只能把光标夹在唯一那行上，Source 头被顶在屏幕上沿之上。再加上源文件里的 ANSI/`\t`/`\r`/C0 字节是**在宽度测量之后**才在 `fitRow` 被清洗的：`\t` 被算成 0 宽（折行算错位），SGR 被保留（文件里的 `\x1b[31m` 真的把面板染红、`\x1b[K` 真的清掉行尾）。修后：源行完整折成悬挂缩进的续行、Source 块在两种布局下都能滚到任何一行、文件字节在测量前就洗掉。

## Root cause and evidence（发现编号 F27 / F29）

### 因果链 1（F27：长源行被砍 + 无法滚动）

1. `pkg/tui/recall_panel.go` 的 `func buildRecallSource(b *panelBuilder, entry memory.RecalledEntry, record memory.CitationRecord, side bool)`（基线约 `:527-580`）把每条源行交给 `prelaid(panelIndent, panelTitleStyle.Render(number+"  "+text))` / `prelaid(panelIndent, panelGlyphStyle.Render(number)+"  "+text)`。
2. `prelaid` 落到 `panelLine{..., prelaid: true}`（`pkg/tui/render.go` `func (b *panelBuilder) prelaid`），而 `func (l panelLine) rowsStacks(width int, stack bool)` 对 `prelaid` 的返回值是 `[]string{l.lead + text}`——**一行，不折行，也不量宽度**。
3. 分栏路径：`func (p slashPanel) layoutSideBySide(...)` 对 side 行做 `sideBody = append(sideBody, xansi.TruncateWc(row, sideWidth, ""))` → 超出 `sideWidth` 的尾巴被砍掉（无省略号、无续行）。
   堆叠路径：`func (p slashPanel) layout(...)` 对 body 行**不做任何截断**（只 `l.rowsStacks(bodyWidth, false)`），一旦宽于终端，最终由 `func (r *Renderer) paintViewportLocked` 的 `canvasRow(composer.lines[i], width)` → `fitRow` 在终端宽处砍掉。
4. 滚动：分栏时 `func panelSideWindow(left []string, focusStart, focusEnd, room int) []string` 只有「把窗口居中到引用行 `[focusStart, focusEnd)`」这一个行为，没有读者偏移；`slashPanel.layout`/`layoutSideBySide` 的 `top`（= `r.overlayScrollOffset`）只滚 body（Cited 左栏）。
   键路由：`handleUIPanelKey` 的 `case hotkeyOverlayUp, hotkeyOverlayDown, hotkeyPanelPageUp, hotkeyPanelPageDown` 先看 `panelSelectableRows(panel)`；recall 详情屏的 `memoryRecallRows` 返回「每条引用一行」（`detail >= 0` 时 `len(records) >= 1`），所以四条键只会把引用光标夹在 `[0, n-1]`，`renderer.ViewportScrollOverlay` 这条「滚动正文」的路根本不走；`stepCitation` 在 `n < 2` 时直接 return，单引用时连光标都不会动。
   换引用一共三条路：`open`（Enter / 点列表行）、`stepCitation`（键盘 `←`/`→`）、`applyMemoryRecallClick` 的引用行点击分支（鼠标点引用行，`pkg/tui/recall_panel.go` 约 `:245-258`）。基准行为里点击分支只写 `panel.cursor = index`，而「换了引用就把右栏窗口交回自动」这件事对三条路都成立（Owner decision 6），所以新增的 `sourceTop` 复位必须三条路齐——少一条，点完引用行右栏就还停在读者滚到的旧窗口上，新选中的引用行可以整行不在屏上。

**复现与观察到的错误结果（作者在 `/tmp` 隔离树上实跑，基线代码未改）**

探针输入：一条被引用的记忆，快照 20 行、每行 `    indented body of line %02d with a run of words that goes well past any pane width we ship`（4 空格缩进），引用范围 line 8-9（±2 → 源行 6..11，共 6 行）。`width=120, rows=11`（即 120 列的 24 行终端：`slashPanelHeight(24)-1 = 11`，`headLines=5`，`room=5`）：

- 分栏（`p.side != nil`）：右栏每行在栏宽 59 处被砍，无一折行——
  `8      indented body of line 08 with a run of words that`（尾巴 `goes well past any pane width we ship` 消失）；
  窗口只画得出 3 行：`8 / 9 / 10`，参考的 `6`、`7`、`11`（±2 上下文）**整行消失**，`maxTop=0`（body 只有 2 条引用 + note，无可滚），按 `↑`/`↓`/`PgUp`/`PgDn` 只会动引用光标，滚不到 `6`、`7`、`11`。
- 堆叠（`width=60`，`side=false`，同一 `rows=11`）：body 行**不折行也不截断**，探针里那条源行在布局里就是 96 格（`2 + 行号 1 + 两空格 + 文件自己的 4 空格 + 87 字符`），而面板只有 60 格（生产上 `contentWidth = 58`）——溢出部分要到 `drawUIPanel` 之后的 `fitRow` 才被砍；`maxTop=7`（body 17 行、`room=5`）说明 body 确实比窗口高，但 `↑`/`↓` 被夹在唯一那条引用上、`layout.top` 由 follow 钉在引用行，Source 标题行（body 第 0 行）永远到不了屏幕。

### 因果链 2（F29：控制字符在测量之后才清洗）

1. 源行文本来自快照（`memory.RecallSnapshotLine.Text` / `CitationWindow.Lines`），是任意记忆文件/项目文件的原文，可以含 `\x1b[31m`、`\r`、`\t`、`\x00`、`\x07`。`buildRecallSource` 直接把 `line.Text` 拼进行文本。
2. 测量全在清洗之前：`xansi.TruncateWc(row, sideWidth, "")` 用 `ansi.StringWidth`（`\t`、`\r`、C0 计 0 宽），`displayLineWidth`（`sgrPattern` 只剥 SGR）同理。于是 `\t` 被算成**零宽**：一条含 8 个制表符的行量出来只有 32 格，判定「放得下」→ 不折行、不截断。
3. 清洗只在最后一刻由 `pkg/tui/reducer.go` 的 `func fitRow(line string, width int)` 发生（`fitPaintRow`/`canvasRow` 是行进入画布的唯一入口）：它 `paintTabStop = 8` 展开 `\t`、丢掉 `< 0x20` 与 `0x7f` 的字节，但 `paintKeepsSequence` **保留** SGR(`…m`) 与 EL(`…K`)。
4. 还有一处同样在测量之后的「改写」：**引用行的正文会经过 `panelTitleStyle.Render(...)`，而 lipgloss 的 `Render` 把 `\t` 展开成 4 个空格**（探针实跑：`panelTitleStyle.Render("a\tb") = "a    b"`，而 `panelGlyphStyle.Render("a")+"\t"+"b"` 仍是 `"a\tb"`）。于是同一条 `\t` 源行，引用时被 lipgloss 展成 4 格、非引用时留到 `fitRow` 展成 8 列制表位——**同一条文件行按「是否被引用」画出两种宽度**，而布局量它的时候一律按 0 宽。
5. 结果（探针实跑，`width=120, height=40`，快照 5 行分别为 `\x1b[31mred alert\x1b[0m tail` / `carriage\rreturn` / `tab\there\tand\tmore` / `nul\x00byte and \x07 bell` / `5      …`，抓 `out` 缓冲里真正写出的字节）：
   - `1  \x1b[31mred alert\x1b[0m tail` —— **文件里的 SGR 原样进了终端**（面板被它染色，`\x1b[K` 会清掉行尾）；行宽却按 0 宽算的；
   - `2  carriagereturn` —— `\r` 在 `fitRow` 才丢，布局阶段它仍占着一格宽度账；
   - `3  tab    here    and    more    indent    outside` —— 引用行先被 lipgloss 展成 4 格/制表符再进终端，**布局量它的时候算 0 格**：探针里 `displayLineWidth("tab\there\tand") = 10`，实际展开后占 20+ 格；因此「量出来放得下」的 tab 行在屏幕上溢出、尾巴被 `fitRow` 砍掉；
   - `4  nulbyte and  bell` —— `\x00`、`\x07` 同样拖到最后才丢。
   即：**布局量到的宽度 ≠ 读者看到的宽度**，折行/截断按错误的宽度做决定。

### 竞争解释与排除

- 「`prelaid` 本来就该截断，只是没画省略号？」——不是：`prelaid` 的文档就写着调用方自己裁到面板宽（`buildPeersPanel` 自己裁），Source 行从未裁过自己，所以 `layout`（堆叠）那条路的溢出是明确缺陷，而分栏那条路的 `TruncateWc` 砍掉引用行正文也不是「设计如此」（引用行整行被砍时用户看不到引用内容）。
- 「滚动该由 `reducer.go` 的 `overlayScrollOffset` 统一管？」——分栏时它滚的是左栏 body（Cited），已有测试 `TestMemoryRecallPanelSourceStaysPinnedWhenCitedScrolls` 钉住「左栏滚动时右栏完全不动」，所以右栏必须有自己的窗口状态（Owner decision 5）；堆叠时右栏不存在、Body 就是「Source + Cited」，`ViewportScrollOverlay` 正是现成的载体（Owner decision 10，不改 `reducer.go`）。
- 「ANSI 已经由 `displayLineWidth`/`sgrPattern` 处理了？」——`sgrPattern` 只在量宽度时把 SGR 当 0 宽，**不删**；真正写出去的字节里 SGR 仍在（探针原文 `1  \x1b[31mred alert\x1b[0m tail`），且 `\t`/`\r`/C0 的宽度账目与画出来的不一致（探针实测 `\t` 计 0 宽）。

### 红态/绿态证据

见文末 `评审记录` 的「起草 dry-run 自验」：Step 1 只加测试（`--upto-block 2`）时 4 个新测试 + 1 条被改写的提示行断言全部断言失败（非编译失败），全量回放后 4 个新测试 + 66 条面板/overlay/回忆面板回归全绿。

## Current state

目标文件角色：`pkg/tui/recall_panel.go` 是只读回忆 overlay（列表/详情/Source 块/键与点击语义）；`pkg/tui/render.go` 是面板渲染与布局（`panelBuilder`/`panelLine`/`slashPanel`/`layout`/`layoutSideBySide`/`panelSide`/`panelSideWindow`/`panelHitsAt`）；`pkg/tui/run.go` 是面板键路由（`handleUIPanelKey` 及面板 helper）；`pkg/tui/recall_panel_test.go` 是 `recall_panel.go` 的配对测试文件。以下全部是作者在基线树（`7d193fea` + 617 补丁）上实读的逐字摘录。

- `pkg/tui/recall_panel.go` 的 `import` 块（现在**没有** `unicode/utf8` 与 `runewidth`）：
  ```go
  import (
  	"context"
  	"strconv"
  	"strings"
  	"time"

  	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
  )
  ```
- `pkg/tui/recall_panel.go` 的视图状态与三处复位点（本计划只加一个 `sourceTop` 字段与三行 `st.sourceTop = -1`：`open`、`stepCitation`、点击引用行）：
  ```go
  // memoryRecallPanelState is the overlay's view state: the collector's answer,
  // the list's row order and the entry open on the detail (-1 on the list).
  type memoryRecallPanelState struct {
  	recall  *memory.MemoryRecall
  	entries []memory.RecalledEntry
  	detail  int
  }
  ```
  ```go
  	state := &memoryRecallPanelState{recall: recall, detail: -1}
  ```
  ```go
  	st.detail = index
  	panel.cursor = 0
  	panel.top = true
  }
  ```
  ```go
  	panel.cursor = ((panel.cursor+step)%n + n) % n
  }
  ```
- `pkg/tui/recall_panel.go` 的 `func buildMemoryRecallDetail` 尾部（未引用条目的 excerpt 循环、Source 调用点与提示行；本计划改这三处）：
  ```go
  			for i, line := range strings.Split(entry.Excerpt, "\n") {
  				if i >= recallMaxExcerptLines {
  					break
  				}
  				b.text(panelIndent, line, &panelGlyphStyle)
  			}
  ```
  ```go
  	cursor := memoryRecallCursor(panel, len(records))
  	buildRecallSource(b, entry, records[cursor], width-viewportRightPadding >= recallSplitMinContentWidth)
  	heading := "Cited"
  ```
  ```go
  	hint := "esc to go back"
  	if len(records) > 1 {
  		hint = "←/→ citation esc to go back"
  	}
  	b.hint(hint)
  }
  ```
- `pkg/tui/recall_panel.go` 的 `func buildRecallSource` 全貌（本计划重写这一段：函数头 + 行循环）：
  ```go
  // buildRecallSource draws one citation's source lines into the fixed right pane
  // (side) or into the shared body (narrow stacked fallback): the snapshot lines
  // around the cited range, numbered as the file numbers them, with the cited
  // lines themselves highlighted and named as the side pane's focus. A record the
  // collector could not vouch for says so plainly — no range, no highlight and no
  // invented line.
  func buildRecallSource(b *panelBuilder, entry memory.RecalledEntry, record memory.CitationRecord, side bool) {
  	prelaid := b.prelaid
  	plain := b.text
  	if side {
  		prelaid = b.sidePrelaid
  		plain = b.sideText
  	}
  	head := panelAccentStyle.Render("Source")
  ```
  ```go
  	lines := recallSourceLines(entry, record)
  	numberWidth := 0
  	for _, line := range lines {
  		if w := len(strconv.Itoa(line.Number)); w > numberWidth {
  			numberWidth = w
  		}
  	}
  	for _, line := range lines {
  		number := strconv.Itoa(line.Number)
  		if pad := numberWidth - len(number); pad > 0 {
  			number = strings.Repeat(" ", pad) + number
  		}
  		text := line.Text
  		if strings.TrimSpace(text) == "" {
  			text = " "
  		}
  		if line.Number >= record.Window.StartLine && line.Number <= record.Window.EndLine {
  			if side {
  				if b.side == nil {
  					b.side = &panelSide{}
  				}
  				if b.side.focusEnd == b.side.focusStart {
  					b.side.focusStart = len(b.side.lines)
  				}
  				b.side.focusEnd = len(b.side.lines) + 1
  			}
  			prelaid(panelIndent, panelTitleStyle.Render(number+"  "+text))
  			continue
  		}
  		prelaid(panelIndent, panelGlyphStyle.Render(number)+"  "+text)
  	}
  }
  ```
- `pkg/tui/recall_panel.go` 的 `func applyMemoryRecallClick`（点击路由；本计划只在引用行分支补一行 `st.sourceTop = -1`）：
  ```go
  // applyMemoryRecallClick acts on a click on one of the overlay's own rows: a
  // list row opens its detail the way Enter does, a citation row highlights the
  // window the source block shows.
  func applyMemoryRecallClick(panel *uiPanel, action string) {
  	if panel == nil || panel.memoryRecall == nil {
  		return
  	}
  	st := panel.memoryRecall
  	if index, ok := parseMemoryRecallClick(action, memoryRecallEntryAction); ok {
  		panel.cursor = index
  		st.open(panel, index)
  		return
  	}
  	if index, ok := parseMemoryRecallClick(action, memoryRecallCitationAction); ok {
  		panel.cursor = index
  	}
  }
  ```
  它的调用者是 `pkg/tui/run.go` 的 `func (s *streamState) applyPanelAction(renderer *Renderer, action string)`（点完就 `drawUIPanel(renderer, s)`，所以点击路径会立刻重画）。
- `pkg/tui/render.go` 的 `type panelSide` 与 `type panelLayout`（本计划各加字段）：
  ```go
  // panelSide is the fixed right pane of a two-pane panel. lines[0] is its heading
  // row, kept on the pane's first row of the window whenever the window has more
  // than one row; focusStart and focusEnd name the logical lines of lines whose
  // cited content must stay inside the window when lines is taller than the room.
  type panelSide struct {
  	lines                []panelLine
  	focusStart, focusEnd int
  }
  ```
  ```go
  // panelLayout is a panel laid out in a given number of rows.
  type panelLayout struct {
  	lines []string
  	// caretRow and caretCol place the field's caret; caretRow is -1 when the
  	// panel has no field.
  	caretRow, caretCol int
  	// top is the first body row shown, maxTop the furthest it can go.
  	top, maxTop int
  	// hits are the panel's clickable regions in the laid-out panel's own
  	// lines: a hit the scroll took out of view is not among them.
  	hits []panelHit
  }
  ```
- `pkg/tui/render.go` 的 `func panelSideWindow`（整段，本计划改签名与函数体）与它的两个调用点（`layoutSideBySide` 的 `rows <= 0` 与 `rows > 0` 分支；行号参考：函数在约 `:8833-8865`，调用点在约 `:8801` 与 `:8824`）：
  ```go
  func panelSideWindow(left []string, focusStart, focusEnd, room int) []string {
  	out := make([]string, maxInt(0, room))
  	if len(left) == 0 || room <= 0 {
  		return out
  	}
  	if room <= 1 || len(left) <= room {
  		for i := 0; i < room && i < len(left); i++ {
  			out[i] = left[i]
  		}
  		return out
  	}
  	out[0] = left[0]
  	rest := left[1:]
  	restRoom := room - 1
  	rfs := clampInt(focusStart-1, 0, len(rest))
  	rfe := clampInt(focusEnd-1, rfs, len(rest))
  	restTop := 0
  	if rfe-rfs >= restRoom {
  		restTop = rfs
  	} else {
  		restTop = rfs - (restRoom-(rfe-rfs))/2
  	}
  	restTop = clampInt(restTop, 0, maxInt(0, len(rest)-restRoom))
  	for i := 0; i < restRoom && restTop+i < len(rest); i++ {
  		out[1+i] = rest[restTop+i]
  	}
  	return out
  }
  ```
  ```go
  		rightWindow := panelSideWindow(sideBody, sideFocusStart, sideFocusEnd, room)
  		out.lines = append(out.lines, joinPanelColumns(leftWindow, rightWindow, bodyWidth)...)
  		out.lines = append(out.lines, "")
  ```
  ```go
  	rightWindow := panelSideWindow(sideBody, sideFocusStart, sideFocusEnd, room)
  	out.lines = append(out.lines, joinPanelColumns(leftWindow, rightWindow, bodyWidth)...)
  	out.hits = panelHitsAt(hits, rowStart, headLines, out.top, tailRowStart, headLines+room+1)
  ```
- `pkg/tui/render.go` 的两处相关约定（实读，不改）：`func (b *panelBuilder) prelaid(prefix, text string)` 记 `panelLine{lead: prefix, text: text, prelaid: true}`；`func (l panelLine) rowsStacks(width int, stack bool)` 对 `prelaid` 返回 `[]string{l.lead + text}`；`func wrapPanelWords(text string, width int) []string` 按空格切并**跳过空段**（所以不能用它铺源行）；`func panelHitsAt` 含 617 的 `room := tailStart - headLines - 1`（本计划不动）；`panelIndent = "  "`、`viewportRightPadding = 2`、`panelColumnGap = 2`（`pkg/tui/panel_columns.go`）；`func slashPanelHeight(termH int) int { return termH / 2 }`；`func (r *Renderer) layoutTermWidth() int`；`func termHeightOrDefault() int`；`maxInt`（`reducer.go:4330`）、`clampInt`（`run.go:7632`）。
- `pkg/tui/run.go` 的 `handleUIPanelKey` 的四键分支（本计划在 `step` 算好之后、`panelSelectableRows` 之前插入 recall 详情判定）：
  ```go
  		if ev.hotkey == hotkeyOverlayUp || ev.hotkey == hotkeyPanelPageUp {
  			step = -step
  		}
  		if rows := panelSelectableRows(panel); len(rows) > 0 {
  			panel.cursor = clampInt(panel.cursor+step, 0, len(rows)-1)
  			return true
  		}
  		// A page without a selection scrolls its content instead.
  		if renderer != nil {
  			renderer.ViewportScrollOverlay(step)
  		}
  		return true
  ```
  以及插入锚点（`recallScrollSource` 紧跟 `handleUIPanelKey` 之后）：
  ```go
  // back returns to the previous mcp or lsp page; at the top it reports false,
  // which closes the panel.
  ```
- 同包既有 helper（实读，直接复用）：`func sanitizeTerminalInputText(s string) string`（`pkg/tui/tty_session.go`，剥 CSI/OSC/两字节 ESC、丢 C0 与 DEL、保留 `\n`/`\t`、`\r\n`→`\n`）；`func (r *Renderer) ViewportScrollOverlay(delta int) bool`（`pkg/tui/reducer.go`，滚 overlay 面板 body 并按 `overlayMaxScrollLocked()` 夹）；`func fitRow(line string, width int) (string, bool)` 与 `paintKeepsSequence`（`pkg/tui/reducer.go`，保留 SGR/EL——问题正出在它太晚）。
- 测试侧现有 helper（实读，均已在 `pkg/tui` 的 `_test.go` 里，可直接用）：
  - `pkg/tui/recall_panel_test.go`：`recallTestFixture()`, `recallPanelFor(recall *memory.MemoryRecall, detail int) *uiPanel`, `recallPanelLayout(t *testing.T, panel *uiPanel, width int) panelLayout`, `recallPlainLines(layout panelLayout) []string`, `lineWith(lines []string, want string) string`, `recallColumnCells(row string, from, to int) string`（约 `:819`）, `recallManyCitationsFixture(count int) *memory.MemoryRecall`, `memoryRecallFooterScreen(t *testing.T, width, height int) *Renderer`
  - `pkg/tui/plan_drawer_test.go:526` `func newPlanDrawerScreen(t *testing.T, width, height int) *Renderer`（内部 `setForcedTermSize` + `EnableViewportMode`）
  - `pkg/tui/chat_session_test.go:1230` `func stripANSI(s string) string`
  - 面板真实绘制/键路由样板：`TestMemoryRecallPanelKeyboardAndClickRouting`（`handleUIPanelKey` + `inputEvent{kind: inputEventHotkey, hotkey: ...}`）、`TestMemoryRecallPanelSourceStaysPinnedWhenCitedScrolls`、`TestMemoryRecallPanelWideCitedRangeKeepsHighlightVisible`、`TestMemoryRecallPanelNarrowWidthStacksWithBlankBeforeSource`
  - `pkg/tui/recall_panel_test.go` 现有 import 里已有 `fmt`、`strings`、`testing`、`memory`、`require`，新测试不需要加 import
  - 被改写的既有断言（提示行文案）：`require.Equal(t, "  ←/→ citation esc to go back", lines[len(lines)-1])`（`TestMemoryRecallPanelDetailHighlightsCitedRange` 末尾）
- 架构门禁（实读）：`pkg/architecture/cache_test.go` 的 `TestTestFilesCorrespondToProductionFiles`（`X_test.go` 必须有并排的 `X.go`）、`TestFileNamesHaveAtMostTwoUnderscores`、fan-out 预算表（本计划不新增包级依赖）。
- 项目约定：`gofmt` 必须干净；Conventional Commits（`git commit -s` + `Executed-by:` footer）；文案不用中点 `·`；面板提示行全小写；本改动纯内存字符串与布局计算，无路径、无 I/O、无 SQL，macOS/Windows/Linux 行为一致。

## Commands you will need

在 worktree 根目录执行；先 `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`（若派发方已给等价环境按派发方为准），所有 `go test` 带 `CGO_ENABLED=1`、`-tags fts5`、`-count=1`、`FOREBRAIN_HOME="$(mktemp -d)"`。

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l pkg/tui/recall_panel.go pkg/tui/recall_panel_test.go pkg/tui/render.go pkg/tui/run.go` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` | exit 0，无输出 |
| 焦点测试（4 个新测试） | 下方代码块第 1 条 | exit 0，`grep -c '^--- PASS:'` 恰 4、`grep -c '^--- FAIL:'` 0、`grep -c 'no tests to run'` 0 |
| 红态（Step 1 后、生产未修） | 下方代码块第 2 条 | exit 非 0，`--- FAIL:` 恰 5（4 个新测试 + 被改写的提示行断言）、`no tests to run` 0、编译通过 |
| 回归（面板/overlay/回忆面板 62 既有 + 4 新 = 66） | 下方代码块第 3 条 | exit 0，`--- PASS:` 恰 66、`--- FAIL:` 0、`no tests to run` 0 |
| 架构门禁 | 下方代码块第 4 条 | `arch_exit=0`，且包结果行计数 = 1 |

```bash
# 1) 焦点：4 个新测试
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestMemoryRecallSourceLongLinesSoftWrapHangingUnderText$|^TestMemoryRecallSourcePaneScrollsWithArrowKeys$|^TestMemoryRecallSourceStackedDetailScrollsBody$|^TestMemoryRecallSourceTextStripsControlBytesBeforeMeasuring$' -count=1 -v > /tmp/recall_source_focus.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/recall_source_focus.log; grep -c '^--- FAIL:' /tmp/recall_source_focus.log; grep -c 'no tests to run' /tmp/recall_source_focus.log

# 2) 红态（Step 1 的 2 个测试块已就位、生产未修）：5 个用例都应 FAIL
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestMemoryRecallSourceLongLinesSoftWrapHangingUnderText$|^TestMemoryRecallSourcePaneScrollsWithArrowKeys$|^TestMemoryRecallSourceStackedDetailScrollsBody$|^TestMemoryRecallSourceTextStripsControlBytesBeforeMeasuring$|^TestMemoryRecallPanelDetailHighlightsCitedRange$' -count=1 -v > /tmp/recall_source_red.log 2>&1; echo "exit=$?"; grep -c '^--- FAIL:' /tmp/recall_source_red.log; grep -c 'no tests to run' /tmp/recall_source_red.log

# 3) 回归：面板/overlay/回忆面板（62 既有 + 4 新 = 66 个顶层用例）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestPanel|^TestSlashPanel|^TestMemoriesPanel|^TestMemoryRecall|^TestOverlayHitClickReportsThePanelAction$|^TestHandleMouseAppliesThePanelAction$|^TestPeerTreePanel|^TestSessionAnchorPanel$' -count=1 -v > /tmp/recall_source_regress.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/recall_source_regress.log; grep -c '^--- FAIL:' /tmp/recall_source_regress.log; grep -c 'no tests to run' /tmp/recall_source_regress.log

# 4) 架构门禁（机器判据：退出码 + 包结果行计数；`ok` 与包路径之间是空白字符，不要写字面 \t）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 > /tmp/plan625_arch.log 2>&1; echo "arch_exit=$?"; grep -E '^ok[[:space:]]+github.com/forebrain-harness/forebrain-harness/pkg/architecture' /tmp/plan625_arch.log | wc -l
```

fresh worktree 准备（若派发方给的 worktree 里 `pkg/gateway/dist` 只有 `.gitkeep`、`third_party/*` 未软链，与计划 610 同型）：

```bash
cp -R "${MAIN_CHECKOUT}/pkg/gateway/dist/." pkg/gateway/dist/
for lib in libtokenizers pdfium; do [ -e "third_party/$lib" ] || ln -s "${MAIN_CHECKOUT}/third_party/$lib" "third_party/$lib"; done
```

（`MAIN_CHECKOUT` 为派发方告知的主检出路径，命令里不要写死 `/Users/...`；本计划不碰前端与 VS Code，**不需要** `node_modules` 与 `pnpm`。若 `pkg/architecture` 里 `TestWebBuildLoadsNoExternalAsset` 报 `no documents were read under .../pkg/gateway/dist`，那是树缺构建产物的环境现象，与本计划改动无关，按上面复制产物即可；不要改测试、不要改 `pkg/gateway`。）

## Scope

**In scope**（只许修改这些文件）：
- `pkg/tui/recall_panel.go`：`import` 块加 `unicode/utf8` 与 `github.com/mattn/go-runewidth`；`memoryRecallPanelState` 加 `sourceTop` 字段 + `newMemoryRecallPanelState` 初值 `-1` + `open`/`stepCitation`/`applyMemoryRecallClick`（引用行点击分支）三处复位；新增 4 个 helper（`recallTabStop`、`recallSourceColumn`、`recallSourceText`、`recallWrapSourceText`）；重写 `buildRecallSource` 的签名（去掉 `side bool`，加 `width, scroll int`）与行循环；`buildMemoryRecallDetail` 的 excerpt 循环单行清洗、`buildRecallSource` 调用点、提示行拼装。其余任何函数（`recallSourceLines`、`recallRangeLabel`、`memoryRecallListRow`、`recallCitationRow`、`recallDetailMeta`、`memoryRecallStatsLine`、`memoryRecallRows` 等）一个字不动。
- `pkg/tui/recall_panel_test.go`：改 1 行既有提示行断言（`TestMemoryRecallPanelDetailHighlightsCitedRange` 末尾）；在文件末尾追加 3 个 helper（`recallLongSourceFixture`、`recallSourceRightCells`、`recallDirtySourceFixture`）+ 4 个新测试（`TestMemoryRecallSourceLongLinesSoftWrapHangingUnderText`、`TestMemoryRecallSourcePaneScrollsWithArrowKeys`、`TestMemoryRecallSourceStackedDetailScrollsBody`、`TestMemoryRecallSourceTextStripsControlBytesBeforeMeasuring`），其中 3 条修订断言（非引用行续行悬挂缩进、点击引用行复位右栏窗口、未引用 excerpt 的清洗）都在块 2 里；其余既有测试与 helper 一个字不动。
- `pkg/tui/render.go`：`panelSide` 加 `scroll` 字段；`panelLayout` 加 `sideTop, sideMaxScroll` 字段；`panelSideWindow` 加第 5 个参数并返回 `(window, shownTop, maxTop)`；`layoutSideBySide` 的两处调用点。`panelHitsAt`（617 改的）、`layout`、`layoutSideBySide` 的窗口/命中/room 计算、`rowsStacks`、`panelLine`、`prelaid`、`wrapPanelWords`、`displayLineWidth` 等一律不动。
- `pkg/tui/run.go`：`handleUIPanelKey` 的四键分支加 5 行 recall 详情判定；在 `handleUIPanelKey` 之后新增 `func recallScrollSource(renderer *Renderer, panel *uiPanel, step int)`。其余任何函数不动。

**Out of scope**（不要碰，哪怕看起来相关）：
- `plans/README.md` 与本计划文件（由 reviewer 维护）。
- `pkg/tui/reducer.go`（`overlayScrollOffset`、`ViewportScrollOverlay`、`fitRow`/`paintKeepsSequence`、`liveScreenLocked` 等一律不改；本计划只**调用**既有的 `ViewportScrollOverlay` 与读 `overlayMaxScrollLocked` 的既有行为）、`pkg/tui/overlays.go`、`pkg/tui/tty_session.go`（`sanitizeTerminalInputText` 只调用不改）、`pkg/tui/channels.go`、`pkg/tui/input_events.go`。
- `pkg/tui/memory_panel.go`、`pkg/tui/memory_panel_test.go`、`pkg/tui/chat_slash.go`（计划 616）、`pkg/tui/render_test.go`（计划 617）、`pkg/tui/plan_drawer_test.go`、`pkg/tui/panel_columns.go`。
- 不新建 `pkg/tui/recall_source.go` / `pkg/tui/recall_source_test.go` 等任何新文件（Owner decision 9）。
- `pkg/memory/**`（快照/引用/采集/excerpt 语义一个字不动）、`pkg/gateway/**`、`pkg/architecture/**`（门禁只读）、`frontend/**`、`editors/**`。
- 同批兄弟计划：628（记忆开关/重置/说明文案）、无 625 之外的 recall 面板改动；计划 629 与 631 均 `Depends on` 本计划（它们在本计划定稿的 `sourceTop` / `recallSourceText` / `recallWrapSourceText` / `panelLayout.sideTop|sideMaxScroll` 契约之上继续，本计划不改它们的文件）。

## Git workflow

在派发方提供的 worktree（形如 `.worktrees/<name>`）内工作，不要自己创建 worktree。按逻辑单元提交（Conventional Commits，例如 `fix(tui): wrap and scroll the memory recall source block`、`fix(tui): strip control bytes from recall source lines before measuring`），提交用 `git commit -s`（DCO）并带 footer `Executed-by: qkey/deepseek-flash@max`（必须能通过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。**永不 push、永不 merge 到用户分支**。若派发简报要求留工作区不提交则按简报执行。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

在 worktree 根执行：

```bash
git rev-parse HEAD > /tmp/plan625_start_sha
cat /tmp/plan625_start_sha
git status --porcelain -- pkg/tui/recall_panel.go pkg/tui/recall_panel_test.go pkg/tui/render.go pkg/tui/run.go
grep -c '^func buildRecallSource' pkg/tui/recall_panel.go
grep -c '^func recallSourceLines' pkg/tui/recall_panel.go
grep -c 'func (st \*memoryRecallPanelState) stepCitation' pkg/tui/recall_panel.go
grep -c 'sourceTop' pkg/tui/recall_panel.go
grep -c '^func panelSideWindow' pkg/tui/render.go
grep -c 'panelSideWindow(' pkg/tui/render.go
grep -c '^func (p slashPanel) layoutSideBySide' pkg/tui/render.go
grep -c 'room := tailStart - headLines - 1' pkg/tui/render.go
grep -c 'sideMaxScroll' pkg/tui/render.go
grep -c '^func recallScrollSource' pkg/tui/run.go
grep -c '^func sanitizeTerminalInputText' pkg/tui/tty_session.go
grep -c '^func recallColumnCells' pkg/tui/recall_panel_test.go
grep -c 'require.Equal(t, "  ←/→ citation esc to go back", lines\[len(lines)-1\])' pkg/tui/recall_panel_test.go
grep -rn 'func TestMemoryRecallSource' pkg/tui/ | wc -l
ls pkg/tui/recall_source_test.go
```

在基线树（`7d193fea` + 617 补丁）实跑过的期望输出：
- `git rev-parse HEAD > /tmp/plan625_start_sha; cat /tmp/plan625_start_sha` → 40 位 commit SHA，**这就是「起点 HEAD」**，`Done criteria` 的越界检查拿它当基准。`/tmp/plan625_start_sha` 只在动手前写这一次，之后重跑 Step 0 用 `cat` 核对、**不要覆盖**（执行器 worktree 的起点 HEAD 不必等于 `7d193fea`；起点之前已提交的改动不算越界）。
- `git status --porcelain -- pkg/tui/recall_panel.go pkg/tui/recall_panel_test.go pkg/tui/render.go pkg/tui/run.go` → 无输出（干净）。若只有 `render.go` 的 `panelHitsAt` 段带 617 的 `room := tailStart - headLines - 1`（已提交或未提交都算预期），照常继续。
- `grep -c '^func buildRecallSource' pkg/tui/recall_panel.go` → `1`；`^func recallSourceLines` → `1`；`func (st \*memoryRecallPanelState) stepCitation` → `1`。
- `grep -c 'sourceTop' pkg/tui/recall_panel.go` → `0`（本计划的新字段还不存在）。
- `grep -c '^func panelSideWindow' pkg/tui/render.go` → `1`；`panelSideWindow(` → `3`（1 个定义 + 2 个调用点）；`^func (p slashPanel) layoutSideBySide` → `1`。
- `grep -c 'room := tailStart - headLines - 1' pkg/tui/render.go` → `1`（**计划 617 的契约符号**，缺失说明前置计划没合入 → STOP 2）。
- `grep -c 'sideMaxScroll' pkg/tui/render.go` → `0`；`grep -c '^func recallScrollSource' pkg/tui/run.go` → `0`（本计划的新符号都还不存在）。
- `grep -c '^func sanitizeTerminalInputText' pkg/tui/tty_session.go` → `1`（复用的清洗器在）。
- `grep -c '^func recallColumnCells' pkg/tui/recall_panel_test.go` → `1`；`grep -c 'require.Equal(t, "  ←/→ citation esc to go back", lines\[len(lines)-1\])' pkg/tui/recall_panel_test.go` → `1`（被改写的那条断言，基线原样）。
- `grep -rn 'func TestMemoryRecallSource' pkg/tui/ | wc -l` → `0`（新测试名全仓无重名）。
- `ls pkg/tui/recall_source_test.go` → `No such file or directory`（该文件按 Owner decision 9 不创建）。
- 再逐字核对 `Current state` 里 `recall_panel.go` 的 `import`/`memoryRecallPanelState`/`newMemoryRecallPanelState`/`open`/`stepCitation`/excerpt 循环/`buildRecallSource` 调用点/提示行锚点/`buildRecallSource` 两段、`render.go` 的 `panelSide`/`panelLayout`/`panelSideWindow`/两个调用点、`run.go` 的四键分支与 `back` 注释行与摘录一致（允许行号移动与 `panelHitsAt` 段的 617 改动）。内容不符 → STOP 1。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

两个 EDIT 块，都只改 `pkg/tui/recall_panel_test.go`。

**块 1** —— 详情屏提示行文案断言（`TestMemoryRecallPanelDetailHighlightsCitedRange` 末尾那一行；Owner decision 7 的逐字定稿）：

<!-- EDIT pkg/tui/recall_panel_test.go -->
Find:
```go
	require.Equal(t, "  ←/→ citation esc to go back", lines[len(lines)-1])
```
Replace:
```go
	require.Equal(t, "  ←/→ citation ↑/↓ scroll esc to go back", lines[len(lines)-1])
```

**块 2** —— 在文件末尾（最后一个测试 `TestMemoryRecallPanelListSortsCitedFirstWithinEachGroup` 的收尾三行之后）追加 3 个 helper 与 4 个新测试：

<!-- EDIT pkg/tui/recall_panel_test.go -->
Find:
```go
		detailLines := recallPlainLines(recallPanelLayout(t, panel, 120))
		require.Contains(t, detailLines[2], path, "opening row %d shows that entry's detail", i)
	}
}
```
Replace:
```go
		detailLines := recallPlainLines(recallPanelLayout(t, panel, 120))
		require.Contains(t, detailLines[2], path, "opening row %d shows that entry's detail", i)
	}
}

// recallLongSourceFixture is one cited entry whose snapshot lines are all a
// four-space indented sentence wider than any Source pane: each line folds
// into two rows. lines is how many snapshot lines the entry carries and
// citedFrom/citedTo name the cited range.
func recallLongSourceFixture(lines, citedFrom, citedTo int) *memory.MemoryRecall {
	snapshot := make([]memory.RecallSnapshotLine, 0, lines)
	for n := 1; n <= lines; n++ {
		snapshot = append(snapshot, memory.RecallSnapshotLine{
			Number: n,
			Text:   fmt.Sprintf("    indented body of line %02d with a run of words that goes well past any pane width we ship", n),
		})
	}
	record := memory.CitationRecord{
		RecalledID: "r1", Path: "MEMORY.md", LineStart: citedFrom, LineEnd: citedTo,
		Note: "citation note", At: "2026-12-27T12:21:00Z",
		SessionID: "s-main", Agent: memory.RecallAgentMain, Available: true,
		Window: &memory.CitationWindow{StartLine: citedFrom, EndLine: citedTo, Lines: snapshot[citedFrom-1 : citedTo]},
	}
	return &memory.MemoryRecall{
		Recalled: []memory.RecalledEntry{{
			ID: "r1", Scope: memory.RecallScopeProject, Path: "MEMORY.md",
			Kind: memory.RecallKindFile, Source: memory.RecallSourceRead, Tokens: 410,
			FirstSeen: memory.RecallFirstSeen{At: "2026-12-27T12:01:00Z", SessionID: "s-main", Agent: memory.RecallAgentMain},
			Snapshot:  &memory.RecallSnapshot{StartLine: 1, Lines: snapshot},
		}},
		Cited:    []memory.CitationRecord{record},
		Counts:   memory.RecallCounts{Recalled: 1, Cited: 1, CitedPercent: 100},
		Sessions: []memory.SessionRef{{ID: "s-main", Role: memory.RecallRoleMain}},
	}
}

// recallSourceRightCells reads the Source pane's own column off the rows of a
// side-by-side recall detail.
func recallSourceRightCells(lines []string, sideOffset, sideWidth int) []string {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		out = append(out, strings.TrimRight(recallColumnCells(line, sideOffset, sideOffset+sideWidth), " "))
	}
	return out
}

// TestMemoryRecallSourceLongLinesSoftWrapHangingUnderText pins the fold of a
// source line wider than the pane: the line keeps its tail instead of being cut
// at the pane's edge, its continuation row hangs under the line's first column
// of text so it never reads as a new numbered line, and the file's own leading
// whitespace stays in the line it was written on.
func TestMemoryRecallSourceLongLinesSoftWrapHangingUnderText(t *testing.T) {
	const width, rows = 120, 40
	bodyWidth := (width - viewportRightPadding - panelColumnGap) / 2
	sideOffset := bodyWidth + panelColumnGap
	sideWidth := width - viewportRightPadding - sideOffset

	panel := recallPanelFor(recallLongSourceFixture(5, 3, 3), 0)
	p := buildUIPanel(panel, "", width)
	require.NotNil(t, p.side)
	lines := recallPlainLines(p.layout(width-viewportRightPadding, rows, 0, false))

	for i, line := range lines {
		require.LessOrEqual(t, displayLineWidth(line), width-viewportRightPadding,
			"row %d overflows the panel: %q", i, line)
	}
	right := strings.Join(recallSourceRightCells(lines, sideOffset, sideWidth), "\n")
	// The numbered line keeps the file's own four-space indent after its
	// number column, and the tail the pane could not fit on that row follows
	// on the next one instead of being dropped.
	require.Contains(t, right, "3      indented body of line 03 with a run of words")
	require.Contains(t, right, "\n     that goes well past any pane width we ship")
	// Every source line of the ±2 context folds the same way, onto rows that
	// fit the pane: nothing the snapshot held is cut at the pane's edge.
	for _, line := range recallSourceRightCells(lines, sideOffset, sideWidth) {
		require.LessOrEqual(t, displayLineWidth(line), sideWidth, "source row %q overflows the pane", line)
		require.NotContains(t, line, "…", "a folded line keeps its text instead of eliding it")
	}
	// A continuation row hangs under the text's first column: the panel's
	// indent plus the number column and its two spaces.
	hang := strings.Repeat(" ", len(panelIndent)+1+2)
	require.Contains(t, right, hang+"that goes well past any pane width we ship",
		"a folded line's continuation hangs under the text's first column, not the panel's margin")
	// A line the citation does not highlight folds the same way: its
	// continuation hangs under the text's first column too, never at the
	// panel's margin.
	require.Contains(t, right, "1      indented body of line 01 with a run of words\n"+hang+"that goes well past any pane width we ship",
		"a non-cited line's continuation hangs under the text's first column as well")
}

// TestMemoryRecallSourcePaneScrollsWithArrowKeys pins scrolling of the pinned
// Source pane: ↑/↓ move the pane's window a row at a time, they stop at either
// end of the block, they never move the Cited cursor, and ←/→ still pick the
// citation — which puts the pane back to sliding on the cited lines.
func TestMemoryRecallSourcePaneScrollsWithArrowKeys(t *testing.T) {
	t.Cleanup(func() { setUIPanelActive(false) })
	const width, height = 120, 24
	bodyWidth := (width - viewportRightPadding - panelColumnGap) / 2
	sideOffset := bodyWidth + panelColumnGap
	sideWidth := width - viewportRightPadding - sideOffset
	rows := slashPanelHeight(height) - 1

	r := newPlanDrawerScreen(t, width, height)
	recall := recallLongSourceFixture(20, 10, 11)
	recall.Cited = append(recall.Cited, memory.CitationRecord{
		RecalledID: "r1", Path: "MEMORY.md", LineStart: 16, LineEnd: 16,
		Note: "second citation", At: "2026-12-27T12:31:00Z",
		SessionID: "s-main", Agent: memory.RecallAgentMain, Available: true,
		Window: &memory.CitationWindow{StartLine: 16, EndLine: 16, Lines: recall.Recalled[0].Snapshot.Lines[15:16]},
	})
	recall.Counts.Cited = 2
	panel := recallPanelFor(recall, 0)
	state := &streamState{panel: panel}
	key := func(hotkey inputHotkey) bool {
		return handleUIPanelKey(r, state, inputEvent{kind: inputEventHotkey, hotkey: hotkey})
	}
	pane := func() string {
		p := buildUIPanel(panel, "", width)
		return strings.Join(recallSourceRightCells(recallPlainLines(p.layout(width-viewportRightPadding, rows, 0, false)), sideOffset, sideWidth), "\n")
	}

	// Before anyone scrolls it the pane slides to the cited lines: its first
	// row is the context above them, not the head of the block.
	opened := pane()
	require.Contains(t, opened, "10      indented body of line 10")
	require.NotContains(t, opened, "line 08", "the pane starts on the cited lines, not the head of the block")

	// ↓ moves the pane, never the Cited cursor.
	require.True(t, key(hotkeyOverlayDown))
	require.Equal(t, 0, panel.cursor, "↓ scrolls the Source pane instead of moving the Cited cursor")
	scrolled := pane()
	require.NotEqual(t, opened, scrolled, "↓ moved the Source pane's window")
	require.NotContains(t, scrolled, "10      indented body of line 10", "the pane's first rows moved past the cited line")

	// PgDn and further ↓s reach the tail of the block and stop there.
	for i := 0; i < 12; i++ {
		require.True(t, key(hotkeyPanelPageDown))
	}
	atEnd := pane()
	require.Contains(t, atEnd, "13      indented body of line 13")
	require.True(t, key(hotkeyOverlayDown))
	require.Equal(t, atEnd, pane(), "a held ↓ stops at the last row of the block")
	// One ↑ from there moves the window back at once: the scroll was clamped
	// as it went, not left standing past the last row.
	require.True(t, key(hotkeyOverlayUp))
	require.NotEqual(t, atEnd, pane(), "↑ right after the last row moves the window")

	// ↑ walks back up and stops at the head of the block.
	for i := 0; i < 30; i++ {
		require.True(t, key(hotkeyOverlayUp))
	}
	atHead := pane()
	require.Contains(t, atHead, "8      indented body of line 08")
	require.True(t, key(hotkeyOverlayUp))
	require.Equal(t, atHead, pane(), "a held ↑ stops at the first row of the block")
	require.Equal(t, 0, panel.cursor, "scrolling never moves the Cited cursor")

	// → still picks the other citation, and the pane goes back to sliding on
	// the lines the newly picked citation highlights.
	require.True(t, key(hotkeyPanelRight))
	require.Equal(t, 1, panel.cursor)
	picked := pane()
	require.Contains(t, picked, "16      indented body of line 16")
	require.NotContains(t, picked, "line 08", "picking a citation puts the pane back on its cited lines")

	// A click on a citation row picks it the way ←/→ does, and puts the pane
	// back on the lines that citation highlights as well.
	for i := 0; i < 2; i++ {
		require.True(t, key(hotkeyOverlayDown))
	}
	require.NotEqual(t, picked, pane(), "↓ moved the pane away from the cited lines")
	state.applyPanelAction(r, memoryRecallClickAction(memoryRecallCitationAction, 0))
	require.Equal(t, 0, panel.cursor, "the clicked citation is the one the detail highlights")
	clicked := pane()
	require.Contains(t, clicked, "10      indented body of line 10")
	require.NotContains(t, clicked, "line 08", "a clicked citation puts the pane back on its cited lines")
}

// TestMemoryRecallSourceStackedDetailScrollsBody pins the narrow fallback: with
// no side pane the Source lines are the panel's own body, and ↑/↓ / PgUp/PgDn
// scroll that body so the head of a long Source block is reachable even when a
// single citation holds the Cited cursor.
func TestMemoryRecallSourceStackedDetailScrollsBody(t *testing.T) {
	t.Cleanup(func() { setUIPanelActive(false) })
	const width, height = 60, 24
	require.Less(t, width-viewportRightPadding, recallSplitMinContentWidth, "this case needs the stacked layout")

	r := newPlanDrawerScreen(t, width, height)
	panel := recallPanelFor(recallLongSourceFixture(20, 10, 11), 0)
	state := &streamState{panel: panel}
	key := func(hotkey inputHotkey) bool {
		return handleUIPanelKey(r, state, inputEvent{kind: inputEventHotkey, hotkey: hotkey})
	}
	// What the screen shows right after the detail opened: the panel is
	// installed the way the loop installs it, then painted again after the key.
	screen := func() string {
		drawUIPanel(r, state)
		shown := r.liveScreenLocked()
		var b strings.Builder
		for i := 0; i < slashPanelHeight(height); i++ {
			b.WriteString(stripANSI(shown.lineAt(r.vpBodyHeight+1+i)) + "\n")
		}
		return b.String()
	}

	opened := screen()
	require.NotContains(t, opened, "Source", "the citation row holds the body's scroll at first")
	require.Contains(t, opened, "Cited")
	require.Contains(t, opened, "lines 10-11")

	// ↑ and PgUp scroll the body up: the Source heading and the head of the
	// block come into view although the Cited cursor did not move.
	for i := 0; i < 20; i++ {
		require.True(t, key(hotkeyPanelPageUp))
	}
	require.Equal(t, 0, panel.cursor, "↑ scrolls the body instead of moving the Cited cursor")
	up := screen()
	require.Contains(t, up, "Source  lines 10-11")
	require.Contains(t, up, "8      indented body of line 08 with a run of words")
	require.NotContains(t, up, "↑ ", "the body is at its first row: nothing is left above it")
}

// recallDirtySourceFixture is one cited entry whose snapshot lines carry the
// control bytes a file of any kind can hold — an ANSI colour sequence and an
// erase-to-end-of-row, a carriage return, tabs, a NUL and a BEL, and one
// tab-heavy line wider than the pane only after its tabs are drawn — plus one
// uncited entry whose Excerpt carries the same kind of bytes.
func recallDirtySourceFixture() *memory.MemoryRecall {
	lines := []memory.RecallSnapshotLine{
		{Number: 1, Text: "\x1b[31mred alert\x1b[0m tail\x1b[Kcut"},
		{Number: 2, Text: "carriage\rreturn"},
		{Number: 3, Text: "tab\there\tand\tmore"},
		{Number: 4, Text: "nul\x00byte and \x07 bell"},
		{Number: 5, Text: "col1\tcol2\tcol3\tcol4\tcol5\tcol6\tcol7\tcol8\tcol9"},
		{Number: 6, Text: "    four space indent"},
	}
	return &memory.MemoryRecall{
		Recalled: []memory.RecalledEntry{{
			ID: "r1", Scope: memory.RecallScopeProject, Path: "MEMORY.md",
			Kind: memory.RecallKindFile, Source: memory.RecallSourceRead, Tokens: 410,
			FirstSeen: memory.RecallFirstSeen{At: "2026-12-27T12:01:00Z", SessionID: "s-main", Agent: memory.RecallAgentMain},
			Snapshot:  &memory.RecallSnapshot{StartLine: 1, Lines: lines},
		}, {
			ID: "r2", Scope: memory.RecallScopeProject, Path: "notes/dirty-note.md",
			Kind: memory.RecallKindNote, Source: memory.RecallSourceRead, Tokens: 64,
			FirstSeen: memory.RecallFirstSeen{At: "2026-12-27T12:02:00Z", SessionID: "s-main", Agent: memory.RecallAgentMain},
			Excerpt:   "\x1b[31mexcerpt red alert\x1b[0m tail\x1b[Kcut",
		}},
		Cited: []memory.CitationRecord{{
			RecalledID: "r1", Path: "MEMORY.md", LineStart: 2, LineEnd: 5,
			Note: "citation note", At: "2026-12-27T12:21:00Z",
			SessionID: "s-main", Agent: memory.RecallAgentMain, Available: true,
			Window: &memory.CitationWindow{StartLine: 2, EndLine: 5, Lines: lines[1:5]},
		}},
		Counts:   memory.RecallCounts{Recalled: 2, Cited: 1, CitedPercent: 50},
		Sessions: []memory.SessionRef{{ID: "s-main", Role: memory.RecallRoleMain}},
	}
}

// TestMemoryRecallSourceTextStripsControlBytesBeforeMeasuring pins the cleaning
// order: a source line's control bytes are gone before the pane measures and
// folds it, so no sequence of the file's reaches the terminal, no tab is
// counted as free width, and the text the reader sees is the text that was
// folded.
func TestMemoryRecallSourceTextStripsControlBytesBeforeMeasuring(t *testing.T) {
	const width, rows = 120, 40
	bodyWidth := (width - viewportRightPadding - panelColumnGap) / 2
	sideOffset := bodyWidth + panelColumnGap
	sideWidth := width - viewportRightPadding - sideOffset

	panel := recallPanelFor(recallDirtySourceFixture(), 0)
	p := buildUIPanel(panel, "", width)
	require.NotNil(t, p.side)
	layout := p.layout(width-viewportRightPadding, rows, 0, false)
	right := recallSourceRightCells(recallPlainLines(layout), sideOffset, sideWidth)
	joined := strings.Join(right, "\n")

	// No sequence of the file's survives into the rows the panel lays out —
	// neither the colour it asked for nor an erase-to-end-of-row. The raw rows
	// carry the panel's own SGR, so look for the file's own two sequences.
	raw := strings.Join(layout.lines, "\n")
	require.NotContains(t, raw, "\x1b[31m", "the file's own colour must not reach the terminal")
	require.NotContains(t, raw, "\x1b[K", "the file's own erase-to-end-of-row must not reach the terminal")
	require.Contains(t, joined, "1  red alert tailcut", "the line's text is kept, its escape sequences are not")
	// The other control bytes are gone too, and the text around them is whole.
	require.NotContains(t, joined, "\r")
	require.NotContains(t, joined, "\x00")
	require.NotContains(t, joined, "\x07")
	require.Contains(t, joined, "2  carriagereturn")
	require.Contains(t, joined, "4  nulbyte and  bell")

	// A tab is width the reader sees: the tab-heavy line folds onto rows that
	// fit the pane and keeps its last column instead of being cut off at the
	// terminal's edge.
	require.Contains(t, joined, "tab     here    and     more", "tabs expand at the tab stop of the text's own column")
	require.Contains(t, joined, "col9", "the tab-heavy line folds instead of losing its tail")
	for _, line := range right {
		require.LessOrEqual(t, displayLineWidth(line), sideWidth, "source row %q overflows the pane", line)
	}

	// Ordinary indentation is not a control: the file's four spaces stay.
	require.Contains(t, joined, "6      four space indent")

	// An uncited entry's excerpt is the same kind of file text on the same
	// panel, and it is cleaned the same way before it is measured.
	uncited := -1
	for i, entry := range newMemoryRecallPanelState(recallDirtySourceFixture()).entries {
		if entry.Excerpt != "" {
			uncited = i
		}
	}
	require.NotEqual(t, -1, uncited, "the fixture keeps one uncited entry to show an excerpt")
	excerpt := buildUIPanel(recallPanelFor(recallDirtySourceFixture(), uncited), "", width).layout(width-viewportRightPadding, rows, 0, false)
	require.NotContains(t, strings.Join(excerpt.lines, "\n"), "\x1b[31m", "the excerpt's own colour must not reach the terminal")
	require.NotContains(t, strings.Join(excerpt.lines, "\n"), "\x1b[K", "the excerpt's own erase-to-end-of-row must not reach the terminal")
	require.Contains(t, strings.Join(recallPlainLines(excerpt), "\n"), "excerpt red alert tailcut")
}
```

**本步结束后累计补丁块数 = 2**（`replay.py --plan <本计划> --tree <干净副本> --upto-block 2` 即红态）。

**Verify**（红态，预期失败）：
```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestMemoryRecallSourceLongLinesSoftWrapHangingUnderText$|^TestMemoryRecallSourcePaneScrollsWithArrowKeys$|^TestMemoryRecallSourceStackedDetailScrollsBody$|^TestMemoryRecallSourceTextStripsControlBytesBeforeMeasuring$|^TestMemoryRecallPanelDetailHighlightsCitedRange$' -count=1 -v > /tmp/recall_source_red.log 2>&1; echo "exit=$?"; grep -c '^--- FAIL:' /tmp/recall_source_red.log; grep -c 'no tests to run' /tmp/recall_source_red.log
```
期望：`exit=1`，`--- FAIL:` = `5`，`no tests to run` = `0`，且**编译通过**、5 条失败全是断言失败（原文见 `评审记录`）：`TestMemoryRecallSourceLongLinesSoftWrapHangingUnderText` 缺 `"3      indented body of line 03 with a run of words\n     that goes well past any pane width we ship"`（被栏宽砍掉）；`TestMemoryRecallSourcePaneScrollsWithArrowKeys` 报 `↓ scrolls the Source pane instead of moving the Cited cursor`（失败于 `require.Equal(t, 0, panel.cursor, …)`，实际 1）；`TestMemoryRecallSourceStackedDetailScrollsBody` 报 `"…" does not contain "Source  lines 10-11"`；`TestMemoryRecallSourceTextStripsControlBytesBeforeMeasuring` 报含 `\x1b[31m` 的 `NotContains`；`TestMemoryRecallPanelDetailHighlightsCitedRange` 报 `expected: "  ←/→ citation esc to go back" actual: "  ←/→ citation ↑/↓ scroll esc to go back"`。若出现 `build failed` 或失败数不是 5 → STOP 5。

### Step 2: 源行清洗 + 保留缩进的软换行（recall_panel.go + panelSide 的滚动字段）

**不接滚动**：本步先把 `recallSourceText`/`recallWrapSourceText`/`recallSourceColumn` 与重写后的 `buildRecallSource` 落地，并把 `sourceTop`（初值 `-1`）、三处复位与 `panelSide.scroll` 字段就位——此时 `layoutSideBySide` 还没读 `scroll`，所以状态是惰性的（Step 3 才接键与窗口）。块 3 到块 14 共 12 块。

**块 3** —— `pkg/tui/recall_panel.go` 的 import 块（加 `unicode/utf8` 与 `runewidth`）：

<!-- EDIT pkg/tui/recall_panel.go -->
Find:
```go
import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
)
```
Replace:
```go
import (
	"context"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/mattn/go-runewidth"
)
```

**块 4** —— 视图状态加 `sourceTop`（Owner decision 5）：

<!-- EDIT pkg/tui/recall_panel.go -->
Find:
```go
// memoryRecallPanelState is the overlay's view state: the collector's answer,
// the list's row order and the entry open on the detail (-1 on the list).
type memoryRecallPanelState struct {
	recall  *memory.MemoryRecall
	entries []memory.RecalledEntry
	detail  int
}
```
Replace:
```go
// memoryRecallPanelState is the overlay's view state: the collector's answer,
// the list's row order, the entry open on the detail (-1 on the list) and where
// the reader scrolled that detail's Source block to.
type memoryRecallPanelState struct {
	recall  *memory.MemoryRecall
	entries []memory.RecalledEntry
	detail  int
	// sourceTop is the Source block's first body row below its heading, -1
	// while the block still slides to keep the cited lines on screen.
	sourceTop int
}
```

**块 5** —— 初值 `-1`（未滚动）：

<!-- EDIT pkg/tui/recall_panel.go -->
Find:
```go
	state := &memoryRecallPanelState{recall: recall, detail: -1}
```
Replace:
```go
	state := &memoryRecallPanelState{recall: recall, detail: -1, sourceTop: -1}
```

**块 6** —— 打开详情时复位（Owner decision 6）：

<!-- EDIT pkg/tui/recall_panel.go -->
Find:
```go
	st.detail = index
	panel.cursor = 0
	panel.top = true
}
```
Replace:
```go
	st.detail = index
	st.sourceTop = -1
	panel.cursor = 0
	panel.top = true
}
```

**块 7** —— 键盘换引用（`←`/`→`）时复位右栏窗口（Owner decision 6 的第一条）：

<!-- EDIT pkg/tui/recall_panel.go -->
Find:
```go
	panel.cursor = ((panel.cursor+step)%n + n) % n
}
```
Replace:
```go
	panel.cursor = ((panel.cursor+step)%n + n) % n
	st.sourceTop = -1
}
```

**块 8** —— 点击引用行换引用时复位右栏窗口（Owner decision 6 的第二条；CR625-01：点击分支此前只写 `panel.cursor`，点完引用行右栏还停在读者滚到的旧窗口上）：

<!-- EDIT pkg/tui/recall_panel.go -->
Find:
```go
	if index, ok := parseMemoryRecallClick(action, memoryRecallCitationAction); ok {
		panel.cursor = index
	}
}
```
Replace:
```go
	if index, ok := parseMemoryRecallClick(action, memoryRecallCitationAction); ok {
		panel.cursor = index
		st.sourceTop = -1
	}
}
```

**块 9** —— 未引用条目的 excerpt 行同样清洗（Owner decision 8）：

<!-- EDIT pkg/tui/recall_panel.go -->
Find:
```go
				b.text(panelIndent, line, &panelGlyphStyle)
```
Replace:
```go
				b.text(panelIndent, recallSourceText(line), &panelGlyphStyle)
```

**块 10** —— `pkg/tui/render.go` 的 `panelSide` 加 `scroll` 字段（Owner decision 5；本步只加字段，窗口读取在 Step 3）：

<!-- EDIT pkg/tui/render.go -->
Find:
```go
type panelSide struct {
	lines                []panelLine
	focusStart, focusEnd int
}
```
Replace:
```go
type panelSide struct {
	lines                []panelLine
	focusStart, focusEnd int
	// scroll is the pane's first row below its heading, or -1 while the pane
	// keeps the cited rows [focusStart, focusEnd) in view instead: the Source
	// block the reader has not scrolled yet.
	scroll int
}
```

**块 11** —— 4 个新 helper + `buildRecallSource` 的文档、签名与开头（去掉 `side bool`，改为 `width, scroll int`；`side` 在函数内按 `width-viewportRightPadding >= recallSplitMinContentWidth` 判定，并把 `scroll` 传给 side pane）：

<!-- EDIT pkg/tui/recall_panel.go -->
Find:
```go
// buildRecallSource draws one citation's source lines into the fixed right pane
// (side) or into the shared body (narrow stacked fallback): the snapshot lines
// around the cited range, numbered as the file numbers them, with the cited
// lines themselves highlighted and named as the side pane's focus. A record the
// collector could not vouch for says so plainly — no range, no highlight and no
// invented line.
func buildRecallSource(b *panelBuilder, entry memory.RecalledEntry, record memory.CitationRecord, side bool) {
	prelaid := b.prelaid
	plain := b.text
	if side {
		prelaid = b.sidePrelaid
		plain = b.sideText
	}
	head := panelAccentStyle.Render("Source")
```
Replace:
```go
// recallTabStop is the tab interval the Source block expands a source line's
// tabs against, counted from the text's own first column.
const recallTabStop = 8

// recallSourceColumn is the cells the Source block has at a terminal width:
// the right column when Cited and Source sit side by side, the whole body
// otherwise — the split slashPanel.layout lays the rows out in.
func recallSourceColumn(width int, side bool) int {
	content := maxInt(1, width-viewportRightPadding)
	if !side {
		return content
	}
	body := maxInt(1, (content-panelColumnGap)/2)
	return maxInt(1, content-body-panelColumnGap)
}

// recallSourceText is one snapshot line's text as the Source block measures
// and draws it: the panel's composer sanitizer strips the terminal control
// sequences a file can carry, so no byte of the file reaches the terminal
// after the row was measured. Two things are left for a single source row: a
// line break never splits the row, and a tab becomes the spaces a terminal
// draws it as, at the tab stop of the text's own column, so the width the
// pane folds against is the width the reader sees.
func recallSourceText(text string) string {
	clean := sanitizeTerminalInputText(text)
	var b strings.Builder
	b.Grow(len(clean))
	col := 0
	for _, rn := range clean {
		switch {
		case rn == '\n':
			// A source row is one line: the snapshot already split the file
			// into lines, and the \r the sanitizer turned into a break only
			// ever cost the row a column.
		case rn == '\t':
			n := recallTabStop - col%recallTabStop
			b.WriteString(strings.Repeat(" ", n))
			col += n
		case rn >= 0x80 && rn <= 0x9f:
			// C1 controls print nothing here either.
		default:
			b.WriteRune(rn)
			col += runewidth.RuneWidth(rn)
		}
	}
	return b.String()
}

// recallWrapSourceText folds one source line's text into the chunks the pane
// draws, each at most width cells: a chunk breaks just after the last space
// inside it when that still leaves text on the row, so a word is only cut
// inside itself when it is wider than a whole row. Every character of the
// text survives, in order — the line's own indentation and runs of spaces
// stay exactly as the file spelled them.
func recallWrapSourceText(text string, width int) []string {
	if width < 1 {
		width = 1
	}
	var chunks []string
	for text != "" {
		cols, fit, lastSpace := 0, 0, 0
		for i := 0; i < len(text); {
			rn, size := utf8.DecodeRuneInString(text[i:])
			w := runewidth.RuneWidth(rn)
			if cols+w > width {
				break
			}
			cols += w
			i += size
			fit = i
			if rn == ' ' {
				lastSpace = i
			}
		}
		if fit == 0 {
			// A glyph wider than the whole row keeps a row of its own
			// instead of looping forever.
			_, size := utf8.DecodeRuneInString(text)
			fit = size
		}
		cut := fit
		if fit < len(text) && lastSpace > 0 && strings.TrimSpace(text[:lastSpace]) != "" {
			cut = lastSpace
		}
		chunks = append(chunks, text[:cut])
		text = text[cut:]
	}
	return chunks
}

// buildRecallSource draws one citation's source lines into the fixed right pane
// (side) or into the shared body (narrow stacked fallback): the snapshot lines
// around the cited range, numbered as the file numbers them, with the cited
// lines themselves highlighted and named as the side pane's focus. A record the
// collector could not vouch for says so plainly — no range, no highlight and no
// invented line.
//
// A source line wider than the pane's column folds instead of losing its tail,
// its continuation rows hanging under the line's first column of text so a
// wrapped line never reads as a new numbered line. The pane shows the window the
// reader scrolled it to (scroll >= 0) and slides to keep the cited lines on
// screen while they have not scrolled it (scroll < 0).
func buildRecallSource(b *panelBuilder, entry memory.RecalledEntry, record memory.CitationRecord, width, scroll int) {
	side := width-viewportRightPadding >= recallSplitMinContentWidth
	prelaid := b.prelaid
	plain := b.text
	if side {
		prelaid = b.sidePrelaid
		plain = b.sideText
		if b.side == nil {
			b.side = &panelSide{}
		}
		b.side.scroll = scroll
	}
	head := panelAccentStyle.Render("Source")
```

**块 12** —— `buildRecallSource` 的行循环：清洗 → 折算 → 悬挂缩进续行（Owner decisions 1、2、3；`hang` 在引用行与非引用行两条分支上都得用上）：

<!-- EDIT pkg/tui/recall_panel.go -->
Find:
```go
	lines := recallSourceLines(entry, record)
	numberWidth := 0
	for _, line := range lines {
		if w := len(strconv.Itoa(line.Number)); w > numberWidth {
			numberWidth = w
		}
	}
	for _, line := range lines {
		number := strconv.Itoa(line.Number)
		if pad := numberWidth - len(number); pad > 0 {
			number = strings.Repeat(" ", pad) + number
		}
		text := line.Text
		if strings.TrimSpace(text) == "" {
			text = " "
		}
		if line.Number >= record.Window.StartLine && line.Number <= record.Window.EndLine {
			if side {
				if b.side == nil {
					b.side = &panelSide{}
				}
				if b.side.focusEnd == b.side.focusStart {
					b.side.focusStart = len(b.side.lines)
				}
				b.side.focusEnd = len(b.side.lines) + 1
			}
			prelaid(panelIndent, panelTitleStyle.Render(number+"  "+text))
			continue
		}
		prelaid(panelIndent, panelGlyphStyle.Render(number)+"  "+text)
	}
}
```
Replace:
```go
	lines := recallSourceLines(entry, record)
	numberWidth := 0
	for _, line := range lines {
		if w := len(strconv.Itoa(line.Number)); w > numberWidth {
			numberWidth = w
		}
	}
	// The number column and its two spaces are the row's lead, so a folded
	// line's continuation hangs under the source line's own first column of
	// text.
	hang := strings.Repeat(" ", numberWidth+2)
	textWidth := maxInt(1, recallSourceColumn(width, side)-displayLineWidth(panelIndent)-numberWidth-2)
	for _, line := range lines {
		number := strconv.Itoa(line.Number)
		if pad := numberWidth - len(number); pad > 0 {
			number = strings.Repeat(" ", pad) + number
		}
		text := recallSourceText(line.Text)
		if strings.TrimSpace(text) == "" {
			text = " "
		}
		cited := line.Number >= record.Window.StartLine && line.Number <= record.Window.EndLine
		for i, chunk := range recallWrapSourceText(text, textWidth) {
			switch {
			case cited:
				lead := number + "  "
				if i > 0 {
					lead = hang
				}
				prelaid(panelIndent, panelTitleStyle.Render(lead+chunk))
			case i == 0:
				prelaid(panelIndent, panelGlyphStyle.Render(number)+"  "+chunk)
			default:
				prelaid(panelIndent, hang+chunk)
			}
			if cited && side {
				if b.side.focusEnd == b.side.focusStart {
					b.side.focusStart = len(b.side.lines) - 1
				}
				b.side.focusEnd = len(b.side.lines)
			}
		}
	}
}
```

**块 13** —— `buildMemoryRecallDetail` 的 `buildRecallSource` 调用点（传终端宽度与 `sourceTop`）：

<!-- EDIT pkg/tui/recall_panel.go -->
Find:
```go
	buildRecallSource(b, entry, records[cursor], width-viewportRightPadding >= recallSplitMinContentWidth)
```
Replace:
```go
	buildRecallSource(b, entry, records[cursor], width, st.sourceTop)
```

**块 14** —— 详情屏提示行（Owner decision 7 的逐字定稿）：

<!-- EDIT pkg/tui/recall_panel.go -->
Find:
```go
	hint := "esc to go back"
	if len(records) > 1 {
		hint = "←/→ citation esc to go back"
	}
	b.hint(hint)
}
```
Replace:
```go
	hints := make([]string, 0, 3)
	if len(records) > 1 {
		hints = append(hints, "←/→ citation")
	}
	if records[cursor].Available && records[cursor].Window != nil {
		// There is a Source block to scroll: say so, the way the peers panel
		// names the keys that move its body.
		hints = append(hints, "↑/↓ scroll")
	}
	hints = append(hints, "esc to go back")
	b.hint(strings.Join(hints, " "))
}
```

**本步结束后累计补丁块数 = 14**。

**Verify**：
1. `gofmt -l pkg/tui/recall_panel.go pkg/tui/render.go` → 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` → exit 0。
2. 焦点（`go test -tags fts5 ./pkg/tui -run '^TestMemoryRecallSource' -count=1 -v`）：`exit=1`，`--- PASS:` = `2`（`TestMemoryRecallSourceLongLinesSoftWrapHangingUnderText`、`TestMemoryRecallSourceTextStripsControlBytesBeforeMeasuring`），`--- FAIL:` = `2`（`TestMemoryRecallSourcePaneScrollsWithArrowKeys`、`TestMemoryRecallSourceStackedDetailScrollsBody` —— 滚动键要 Step 3 才接），`no tests to run` = `0`。这两条红是本步的**预期**状态（作者实跑核对：`--- PASS:` 2 / `--- FAIL:` 2）；若本该绿的 2 条也红 → 按下一条读失败原文并修到绿（STOP 5 的门槛是「同一 Verify 修一次后二次仍失败」）。
3. 回归（第 3 条，`^TestMemoryRecall` 也会选中 2 个新滚动用例）：`exit=1`，`--- PASS:` = `64`，`--- FAIL:` = `2`（`TestMemoryRecallSourcePaneScrollsWithArrowKeys`、`TestMemoryRecallSourceStackedDetailScrollsBody`），`no tests to run` = `0`；替换后的提示行断言（`TestMemoryRecallPanelDetailHighlightsCitedRange`）应在 PASS 列（作者实跑：`--- PASS:` 64 / `--- FAIL:` 2，失败正是那两条滚动用例）。

### Step 3: 接上 Source 的滚动（render.go 的窗口 + run.go 的键）

块 15 到块 20 共 6 块。

**块 15** —— `pkg/tui/render.go` 的 `panelLayout` 加 `sideTop, sideMaxScroll`（Owner decision 5）：

<!-- EDIT pkg/tui/render.go -->
Find:
```go
	// top is the first body row shown, maxTop the furthest it can go.
	top, maxTop int
```
Replace:
```go
	// top is the first body row shown, maxTop the furthest it can go.
	top, maxTop int
	// sideTop is the first side-pane row below its heading that the pane
	// shows, and sideMaxScroll the furthest that row can go: a reader's scroll
	// key moves the pane inside [0, sideMaxScroll] from wherever it stands.
	// Both are zero when the panel has no side pane or the pane fits whole.
	sideTop, sideMaxScroll int
```

**块 16** —— `panelSideWindow` 加读者偏移并回报窗口位置与上限：

<!-- EDIT pkg/tui/render.go -->
Find:
```go
// panelSideWindow picks the room side-pane rows for one window: lines[0] (the
// Source heading) stays on the pane's first row, and the rest of the window is
// centred on the cited rows [focusStart, focusEnd) so they stay on screen when
// the side pane itself is taller than the room. Blank rows fill any unused
// tail of the window.
func panelSideWindow(left []string, focusStart, focusEnd, room int) []string {
	out := make([]string, maxInt(0, room))
	if len(left) == 0 || room <= 0 {
		return out
	}
	if room <= 1 || len(left) <= room {
		for i := 0; i < room && i < len(left); i++ {
			out[i] = left[i]
		}
		return out
	}
	out[0] = left[0]
	rest := left[1:]
	restRoom := room - 1
	rfs := clampInt(focusStart-1, 0, len(rest))
	rfe := clampInt(focusEnd-1, rfs, len(rest))
	restTop := 0
	if rfe-rfs >= restRoom {
		restTop = rfs
	} else {
		restTop = rfs - (restRoom-(rfe-rfs))/2
	}
	restTop = clampInt(restTop, 0, maxInt(0, len(rest)-restRoom))
	for i := 0; i < restRoom && restTop+i < len(rest); i++ {
		out[1+i] = rest[restTop+i]
	}
	return out
}
```
Replace:
```go
// panelSideWindow picks the room side-pane rows for one window: lines[0] (the
// Source heading) stays on the pane's first row, and the rest of the window
// shows the pane's rows from top on. top < 0 is a pane nobody has scrolled: its
// window is centred on the cited rows [focusStart, focusEnd) so they stay on
// screen when the side pane itself is taller than the room. It reports the row
// the window starts at and the furthest row it can start at, so a scroll key
// knows where the pane stands and where it stops. Blank rows fill any unused
// tail of the window.
func panelSideWindow(left []string, focusStart, focusEnd, room, top int) (window []string, shownTop, maxTop int) {
	out := make([]string, maxInt(0, room))
	if len(left) == 0 || room <= 0 {
		return out, 0, 0
	}
	if room <= 1 || len(left) <= room {
		for i := 0; i < room && i < len(left); i++ {
			out[i] = left[i]
		}
		return out, 0, 0
	}
	out[0] = left[0]
	rest := left[1:]
	restRoom := room - 1
	maxTop = maxInt(0, len(rest)-restRoom)
	restTop := top
	if top < 0 {
		rfs := clampInt(focusStart-1, 0, len(rest))
		rfe := clampInt(focusEnd-1, rfs, len(rest))
		if rfe-rfs >= restRoom {
			restTop = rfs
		} else {
			restTop = rfs - (restRoom-(rfe-rfs))/2
		}
	}
	restTop = clampInt(restTop, 0, maxTop)
	for i := 0; i < restRoom && restTop+i < len(rest); i++ {
		out[1+i] = rest[restTop+i]
	}
	return out, restTop, maxTop
}
```

**块 17** —— `layoutSideBySide` 的 `rows <= 0` 分支调用点：

<!-- EDIT pkg/tui/render.go -->
Find:
```go
		rightWindow := panelSideWindow(sideBody, sideFocusStart, sideFocusEnd, room)
		out.lines = append(out.lines, joinPanelColumns(leftWindow, rightWindow, bodyWidth)...)
		out.lines = append(out.lines, "")
```
Replace:
```go
		rightWindow, sideTop, sideMaxScroll := panelSideWindow(sideBody, sideFocusStart, sideFocusEnd, room, p.side.scroll)
		out.sideTop, out.sideMaxScroll = sideTop, sideMaxScroll
		out.lines = append(out.lines, joinPanelColumns(leftWindow, rightWindow, bodyWidth)...)
		out.lines = append(out.lines, "")
```

**块 18** —— `layoutSideBySide` 的 `rows > 0` 分支调用点：

<!-- EDIT pkg/tui/render.go -->
Find:
```go
	rightWindow := panelSideWindow(sideBody, sideFocusStart, sideFocusEnd, room)
	out.lines = append(out.lines, joinPanelColumns(leftWindow, rightWindow, bodyWidth)...)
	out.hits = panelHitsAt(hits, rowStart, headLines, out.top, tailRowStart, headLines+room+1)
```
Replace:
```go
	rightWindow, sideTop, sideMaxScroll := panelSideWindow(sideBody, sideFocusStart, sideFocusEnd, room, p.side.scroll)
	out.sideTop, out.sideMaxScroll = sideTop, sideMaxScroll
	out.lines = append(out.lines, joinPanelColumns(leftWindow, rightWindow, bodyWidth)...)
	out.hits = panelHitsAt(hits, rowStart, headLines, out.top, tailRowStart, headLines+room+1)
```

**块 19** —— `pkg/tui/run.go`：recall 详情屏的四键改绑到 Source 滚动（Owner decisions 4、5）：

<!-- EDIT pkg/tui/run.go -->
Find:
```go
		if ev.hotkey == hotkeyOverlayUp || ev.hotkey == hotkeyPanelPageUp {
			step = -step
		}
		if rows := panelSelectableRows(panel); len(rows) > 0 {
```
Replace:
```go
		if ev.hotkey == hotkeyOverlayUp || ev.hotkey == hotkeyPanelPageUp {
			step = -step
		}
		if panel.kind == memoryRecallPanelKind && panel.memoryRecall != nil && panel.memoryRecall.detail >= 0 {
			// On the detail these keys scroll the Source block; the citation
			// the detail highlights is picked with ←/→.
			recallScrollSource(renderer, panel, step)
			return true
		}
		if rows := panelSelectableRows(panel); len(rows) > 0 {
```

**块 20** —— `pkg/tui/run.go`：`recallScrollSource` helper（紧跟 `handleUIPanelKey`）：

<!-- EDIT pkg/tui/run.go -->
Find:
```go
// back returns to the previous mcp or lsp page; at the top it reports false,
// which closes the panel.
```
Replace:
```go
// recallScrollSource moves the open recall detail's Source block by step rows
// — ↑/↓ one row, PgUp/PgDn one page. Side by side the Source pane keeps a
// window of its own and the move lands on the row the pane can still start
// at, so a held key stops at either end; where the panel stacks its rows the
// Source lines are the panel's own body, which the renderer scrolls and clamps
// for every panel alike.
func recallScrollSource(renderer *Renderer, panel *uiPanel, step int) {
	if renderer == nil || panel == nil || panel.memoryRecall == nil {
		return
	}
	width := renderer.layoutTermWidth()
	if width-viewportRightPadding < recallSplitMinContentWidth {
		renderer.ViewportScrollOverlay(step)
		return
	}
	st := panel.memoryRecall
	p := buildUIPanel(panel, "", width)
	layout := p.layout(maxInt(1, width-viewportRightPadding), slashPanelHeight(termHeightOrDefault())-1, 0, false)
	top := st.sourceTop
	if top < 0 {
		top = layout.sideTop
	}
	st.sourceTop = clampInt(top+step, 0, layout.sideMaxScroll)
}

// back returns to the previous mcp or lsp page; at the top it reports false,
// which closes the panel.
```

**本步结束后累计补丁块数 = 20**（全量回放）。

**Verify**：
1. 焦点（`Commands you will need` 第 1 条）：`exit=0`、`grep -c '^--- PASS:'` = `4`、`grep -c '^--- FAIL:'` = `0`、`grep -c 'no tests to run'` = `0`，4 个测试名各有一行 `--- PASS:`：`TestMemoryRecallSourceLongLinesSoftWrapHangingUnderText`、`TestMemoryRecallSourcePaneScrollsWithArrowKeys`、`TestMemoryRecallSourceStackedDetailScrollsBody`、`TestMemoryRecallSourceTextStripsControlBytesBeforeMeasuring`。
2. 回归（第 3 条）：`exit=0`、`--- PASS:` = `66`、`--- FAIL:` = `0`、`no tests to run` = `0`（62 个既有面板/overlay/回忆面板用例 + 4 个新用例）。
3. `gofmt -l pkg/tui/recall_panel.go pkg/tui/recall_panel_test.go pkg/tui/render.go pkg/tui/run.go` → 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` → exit 0。
4. 架构门禁（第 4 条，先做 fresh worktree 准备）→ `arch_exit=0`，且 `grep -E '^ok[[:space:]]+github.com/forebrain-harness/forebrain-harness/pkg/architecture' /tmp/plan625_arch.log | wc -l` = `1`。
5. 全包 `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -timeout 20m` → `ok`（约 4 分钟；作者实跑 `ok … 236.513s`，无 FAIL）。

## Test plan

新增 4 个测试与 3 个 helper（全部在 `pkg/tui/recall_panel_test.go`，参照既有 `TestMemoryRecallPanelSourceStaysPinnedWhenCitedScrolls` / `TestMemoryRecallPanelKeyboardAndClickRouting` / `TestMemoryRecallPanelWideCitedRangeKeepsHighlightVisible` 的模式）：

| 测试 | 覆盖 |
|---|---|
| `TestMemoryRecallSourceLongLinesSoftWrapHangingUnderText`（新，F27 折行） | 缺陷回归 + 边界：分栏详情（`width=120` 真实终端的 `width-viewportRightPadding` 布局，`rows=40` 让 ±2 上下文全在窗内），快照每行 4 空格缩进且宽于栏（引用范围 line 3-3，所以 1/2/4/5 行是**非引用行**）；断言 ① 每一行都不超面板宽；② 引用行首行保留文件自己的 4 空格缩进 `3      indented body of line 03 with a run of words`，被栏宽放不下的尾巴在**下一行**出现（`\n     that goes well past any pane width we ship`，5 个空格 = `panelIndent` 2 + 行号 1 + 2）；③ 所有右栏行宽 ≤ 栏宽且不含 `…`（不省略号、不截断）；④ **非引用行**（`1      indented body of line 01 …`）的续行同样落在 `hang` 上（`1      indented body of line 01 with a run of words\n     that goes well past any pane width we ship`，CR625-03）——把非引用分支的 `hang` 去掉这条就红。修复前 ② 就红（被 `xansi.TruncateWc` 砍掉）。 |
| `TestMemoryRecallSourcePaneScrollsWithArrowKeys`（新，F27 滚动 + 键位） | 缺陷回归 + 交互：`newPlanDrawerScreen(120, 24)` + 2 条引用（10-11、16）+ 20 行快照；断言 ① 初始窗口跟着引用行（含 `10      indented body of line 10`、不含 `line 08`）；② `↓` 后 `panel.cursor` 仍为 0（键改绑到 Source 滚动）且窗内容变了、不再含引用行；③ 12 次 `PgDn` 后窗尾出现 `13      indented body of line 13`，再 `↓` 内容不变（到底停住），随后一次 `↑` 立刻让窗往回动一格（滚动是**走一步夹一步**，不是停在越界值上）；④ 30 次 `↑` 后窗头出现 `8      indented body of line 08`，再 `↑` 内容不变（到顶停住），且 `panel.cursor` 仍 0；⑤ `→` 切到第二条引用（`panel.cursor == 1`），窗口回到跟随（含 `16      indented body of line 16`、不含 `line 08`）；⑥ `↓`×2 之后 `state.applyPanelAction(r, memoryRecallClickAction(memoryRecallCitationAction, 0))`（**鼠标点引用行**，CR625-01）→ `panel.cursor == 0` 且右栏回到跟随（含 `10      indented body of line 10`、不含 `line 08`）。修复前 ② 的 `panel.cursor` 断言先红（基线把 `↓` 当成移动引用光标）。 |
| `TestMemoryRecallSourceStackedDetailScrollsBody`（新，F27 窄屏滚动） | 缺陷回归 + 真实绘制路径：`newPlanDrawerScreen(60, 24)`（`60-2 < 60` 触发堆叠）；`drawUIPanel` 真实安装面板、用 `liveScreenLocked().lineAt(r.vpBodyHeight+1+i)` 读画出来的行；断言 ① 刚打开时引用行把 body 滚动钉住（屏上无 `Source`，有 `Cited` 与 `lines 10-11`）；② 20 次 `PgUp` 后 `panel.cursor` 仍 0、屏上出现 `Source  lines 10-11` 与 `8      indented body of line 08 with a run of words`，且屏上不再有 `↑ ` 滚动提示（到顶了）。修复前 ② 红（`ViewportScrollOverlay` 不走，Source 头永远到不了屏幕）。 |
| `TestMemoryRecallSourceTextStripsControlBytesBeforeMeasuring`（新，F29） | 缺陷回归 + 测量顺序：夹具是一条被引用记忆（快照 6 行分别含 `\x1b[31m…\x1b[0m`+`\x1b[K`、`\r`、`\t`、`\x00`/`\x07`、一行 9 列 tab 分隔的长行、一行 4 空格缩进）**加一条未引用记忆**（同夹具的 `r2`，其 `Excerpt` 含 `\x1b[31mexcerpt red alert\x1b[0m tail\x1b[Kcut`）；断言 ① **原始**布局行里不含 `\x1b[31m` 与 `\x1b[K`（面板自己的 SGR 仍在，所以查的是文件那两个具体序列），且文本仍在（`1  red alert tailcut`，`\x1b[K` 之后的 `cut` 也保住了）；② `\r`、`\x00`、`\x07` 都没了且周围文字完好（`2  carriagereturn`、`4  nulbyte and  bell`）；③ tab 按文本自身列展开（`tab     here    and     more`），tab 长行完整折行保住末列 `col9`，所有右栏行宽 ≤ 栏宽；④ 普通 4 空格缩进不被误伤（`6      four space indent`）；⑤ 打开那条**未引用**记忆的详情（按 `newMemoryRecallPanelState` 的 entries 顺序找出带 `Excerpt` 的那条，不写死下标）：它的原始布局行里同样不含 `\x1b[31m` 与 `\x1b[K`，且可见文本里有 `excerpt red alert tailcut`（CR625-02）——把 excerpt 那处的 `recallSourceText` 去掉这条就红。修复前 ① 红（探针实测基线把 `\x1b[31m` 原样送进终端）、② 的 `\r` 红、③ 的 `col9` 红（tab 被算 0 宽 → 不折行 → 溢出被砍）。 |
| `TestMemoryRecallPanelDetailHighlightsCitedRange`（既有，改写 1 行提示行断言） | 文案逐字定稿（Owner decision 7）：`"  ←/→ citation ↑/↓ scroll esc to go back"`。这是**文案断言**的更新，不是放宽缺陷断言——同测试其余断言（行号列、引用行样式、Source 与 Cited 同排）一个字不动。 |

回归（`Commands you will need` 第 3 条）：`./pkg/tui` 的 62 个既有面板/overlay/回忆面板用例 + 4 个新用例 = 66，重点是 `TestMemoryRecallPanelSourceStaysPinnedWhenCitedScrolls`（左栏滚动时右栏逐格不动：`auto` 窗口仍居中）、`TestMemoryRecallPanelWideCitedRangeKeepsHighlightVisible`（`scroll = -1` 时引用行仍在窗内）、`TestMemoryRecallPanelNarrowWidthStacksWithBlankBeforeSource`（`p.side == nil` 不变）、`TestMemoryRecallPanelDetailUnavailableRangeIsHonest` 与 `TestMemoryRecallPanelUncitedEntryShowsSnapshotAndHonestLine`（提示行仍是 `esc to go back`）、`TestMemoryRecallPanelKeyboardAndClickRouting`（列表屏 `↑`/`↓` 仍移光标）、`TestPanelHitsAtDropsRowsOutsideTheWindow` 等 617 的用例。另加 `./pkg/architecture`（测试文件配对、下划线个数、fan-out 预算）与 `./pkg/tui` 全包。预期全绿。

## Done criteria

每条都在 worktree 根、路径限定，作者已在 `/tmp` 树实跑核过：

- [ ] `gofmt -l pkg/tui/recall_panel.go pkg/tui/recall_panel_test.go pkg/tui/render.go pkg/tui/run.go` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` exit 0。
- [ ] 焦点（`Commands you will need` 第 1 条）→ `exit=0`，`grep -c '^--- PASS:' /tmp/recall_source_focus.log` = `4`，`grep -c '^--- FAIL:'` = `0`，`grep -c 'no tests to run'` = `0`，且 4 个测试名各有一行 `--- PASS:`。
- [ ] 回归（第 3 条）→ `exit=0`，`grep -c '^--- PASS:' /tmp/recall_source_regress.log` = `66`，`grep -c '^--- FAIL:'` = `0`，`grep -c 'no tests to run'` = `0`。若同一 worktree 已合入计划 616 / 628 的同前缀用例，`--- PASS:` 会等于 66 + 它们新增的同前缀用例数：两态判据都是 `--- FAIL:` = `0`、`no tests to run` = `0`、本计划 4 个新测试名各有一行 `--- PASS:`，并把实际 PASS 数写进报告。
- [ ] 全包 `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -timeout 20m` → `ok`，无 FAIL。
- [ ] 架构门禁（第 4 条，先做 fresh worktree 准备）→ `arch_exit=0`，`grep -E '^ok[[:space:]]+github.com/forebrain-harness/forebrain-harness/pkg/architecture' /tmp/plan625_arch.log | wc -l` = `1`。
- [ ] 新符号落地计数：`grep -c '^func recallSourceText' pkg/tui/recall_panel.go` = `1`；`grep -c '^func recallWrapSourceText' pkg/tui/recall_panel.go` = `1`；`grep -c '^func recallSourceColumn' pkg/tui/recall_panel.go` = `1`；`grep -c '^const recallTabStop = 8' pkg/tui/recall_panel.go` = `1`；`grep -c 'sourceTop' pkg/tui/recall_panel.go` = `7`；`grep -c 'st.sourceTop = -1' pkg/tui/recall_panel.go` = `3`（`open` / `stepCitation` / `applyMemoryRecallClick` 的引用行点击分支三条复位齐）；`grep -c '^func recallScrollSource' pkg/tui/run.go` = `1`；`grep -c 'sideMaxScroll' pkg/tui/render.go` = `7`；`grep -c '^func panelSideWindow' pkg/tui/render.go` = `1`；`grep -c 'panelSideWindow(' pkg/tui/render.go` = `3`；`grep -c 'panelSideWindow(sideBody, sideFocusStart, sideFocusEnd, room, p.side.scroll)' pkg/tui/render.go` = `2`；`grep -c 'room := tailStart - headLines - 1' pkg/tui/render.go` = `1`（617 的符号仍在，本计划没删它）。
- [ ] 新测试与 helper 计数：`grep -c '^func TestMemoryRecallSource' pkg/tui/recall_panel_test.go` = `4`；`grep -c '^func recallLongSourceFixture' pkg/tui/recall_panel_test.go` = `1`；`grep -c '^func recallSourceRightCells' pkg/tui/recall_panel_test.go` = `1`；`grep -c '^func recallDirtySourceFixture' pkg/tui/recall_panel_test.go` = `1`；`grep -c 'require.Equal(t, "  ←/→ citation ↑/↓ scroll esc to go back", lines\[len(lines)-1\])' pkg/tui/recall_panel_test.go` = `1`；`grep -c 'TODO: ' pkg/tui/recall_panel.go pkg/tui/run.go pkg/tui/render.go` 每文件 `0`（无占位注释）。
- [ ] 未触碰清单：`git status --porcelain -- pkg/memory frontend editors pkg/gateway pkg/architecture` 为空；`git status --porcelain -uall -- pkg/tui | grep -c '^??'` = `0`（不新建文件）；`test ! -e pkg/tui/recall_source_test.go`、`test ! -e pkg/tui/recall_source.go`。
- [ ] `git status --porcelain -- pkg/tui/recall_panel.go pkg/tui/recall_panel_test.go pkg/tui/render.go pkg/tui/run.go` 只列出这 4 个路径（提交后为空）；`git status --porcelain -- pkg/tui/reducer.go pkg/tui/overlays.go pkg/tui/memory_panel.go pkg/tui/tty_session.go pkg/tui/render_test.go` 为空（Out of scope 没被改）。
- [ ] 越界检查（允许清单过滤后必须为空）——下方代码块 → `wc -l` = `0`、`cat` 无内容。允许项只有三类：本计划 In scope 的 4 个文件；主树预存的 Excerpt 修复（`pkg/memory/recall.go`、`pkg/memory/recall_test.go`、`frontend/src/lib/memoryRecall.ts`、`frontend/src/components/chat/MemoryRecallPopover.test.ts`）与 `plans/README.md`；计划 616 / 628 已同步合入同一 worktree 时的它们自己的 In scope 文件。**其它任何路径被改动都判红**（含 `pkg/tui/reducer.go`、`pkg/memory/**`、`pkg/architecture/**`、`frontend/**`、`editors/**`、本计划文件）。
- [ ] 逻辑提交（Conventional Commits，`-s` + `Executed-by: qkey/deepseek-flash@max` footer），未 push。

```bash
# 5) 越界检查：Step 0 记录的 START_SHA 以来的全部改动（已提交 + 未提交 + 已暂存）减去允许清单，剩下的必须为空
START_SHA=$(cat /tmp/plan625_start_sha 2>/dev/null); echo "START_SHA=$START_SHA"; echo "HEAD=$(git rev-parse HEAD)"
test -n "$START_SHA" || echo "FATAL: /tmp/plan625_start_sha 缺失，本条的 0 行结果无效——先回 Step 0 第 1 条补记"
{ git diff --name-only "$START_SHA" HEAD; git diff --name-only; git diff --name-only --cached; } | sort -u \
  | grep -v -E '^(pkg/tui/recall_panel\.go|pkg/tui/recall_panel_test\.go|pkg/tui/render\.go|pkg/tui/run\.go)$' \
  | grep -v -E '^(pkg/memory/recall\.go|pkg/memory/recall_test\.go|frontend/src/lib/memoryRecall\.ts|frontend/src/components/chat/MemoryRecallPopover\.test\.ts|plans/README\.md)$' \
  | grep -v -E '^(pkg/tui/memory_panel\.go|pkg/tui/memory_panel_test\.go|pkg/tui/chat_slash\.go)$' \
  > /tmp/plan625_boundary.txt
wc -l < /tmp/plan625_boundary.txt; cat /tmp/plan625_boundary.txt
```

`START_SHA` 为空说明 Step 0 的第 1 条被跳过：回到 Step 0 补记，**不要**拿 `7d193fea` 或别的 commit 顶替。第 5 条要求先完成逻辑提交（`$START_SHA..HEAD` 才有内容）；若尚未提交，前两段 diff 仍会覆盖工作区里的改动。

## STOP conditions

1. Step 0 的任一 grep 计数/内容与期望不符——尤其 `pkg/tui/recall_panel.go` 的 `buildRecallSource`（文档 + 签名 + 行循环）、`memoryRecallPanelState`、`newMemoryRecallPanelState`、`open`/`stepCitation` 的收尾、excerpt 循环、`buildRecallSource` 调用点、提示行；`pkg/tui/render.go` 的 `panelSide`、`panelLayout`、`panelSideWindow`、两个调用点、`panelHitsAt` 的 617 形态；`pkg/tui/run.go` 的四键分支与 `back` 注释行；`pkg/tui/recall_panel_test.go` 的那条提示行断言与文件末尾收尾三行——与 `Current state` 摘录对不上（内容漂移，行号移动不算）。
2. 前置计划 617 的契约符号不在：`grep -c 'room := tailStart - headLines - 1' pkg/tui/render.go` 不是 `1`（说明 617 没合入或又被改回），或 `panelHitsAt` 不在 `pkg/tui/render.go` 里。
3. 需要修改 Out of scope 文件才能让测试通过——尤其 `pkg/tui/reducer.go`（`overlayScrollOffset` 写回、`ViewportScrollOverlay`、`fitRow`）、`pkg/tui/tty_session.go`（`sanitizeTerminalInputText`）、`pkg/memory/**`（改快照/引用语义）、`pkg/tui/plan_drawer_test.go` / `pkg/tui/chat_session_test.go`（缺 helper）、`pkg/tui/panel_columns.go`；或需要新建 `pkg/tui/recall_source.go` / `pkg/tui/recall_source_test.go` / 任何新文件。
4. 架构门禁（`TestTestFilesCorrespondToProductionFiles` / `TestFileNamesHaveAtMostTwoUnderscores` / `fanOutBudgets` / 分层规则 / SQL 快照或 schema 迁移约束）要求超出本计划契约——例如要求把新 helper 搬出 `recall_panel.go` 到新文件、或新增包级 import 触发 fan-out 预算（本计划只新增 `unicode/utf8` 与已在 `pkg/tui` 里用的 `github.com/mattn/go-runewidth`，不新增模块依赖）；被要求改预算表或白名单即停下报告。
5. Step 1 的红态不是测试失败（`build failed` / `no tests to run`），或失败测试名/数量不是「4 个 `TestMemoryRecallSource*` + `TestMemoryRecallPanelDetailHighlightsCitedRange`」这 5 条；或同一 Verify 修复一次后第二次仍失败——停止并附两次完整输出。
6. 回归失败点落在非本计划改动的 peer 文件/包上（例如 616 正在改的 `pkg/tui/memory_panel_test.go`、617 的 `pkg/tui/render_test.go`、628 正在改的记忆面板文件）——原样上报，不修、不回退、不绕过。
7. 某个 `Find` 锚在目标文件里匹配次数不是 1（含 `pkg/tui/recall_panel.go` 的 import / 状态结构 / 两处复位（`open` 与 `stepCitation`）/ `applyMemoryRecallClick` 的引用行分支 / excerpt 行 / `buildRecallSource` 两段 / 调用点 / 提示行，`pkg/tui/render.go` 的 `panelSide` / `panelLayout` / `panelSideWindow` / 两个调用点，`pkg/tui/run.go` 的四键分支与 `back` 注释行，`pkg/tui/recall_panel_test.go` 的提示行断言与末尾三行）；或 Step 0 发现这些位置已经带本计划的新符号（`sourceTop` / `recallSourceText` / `sideMaxScroll` / `recallScrollSource`）。
8. 实跑发现「`panelLayout.sideTop` / `sideMaxScroll` 在非分栏布局里被当成有意义的值用」或需要改 `layout`（非分栏分支）才能让窄屏滚动工作——那说明契约失效（Owner decision 5 的堆叠载体是 `ViewportScrollOverlay`），停下报告。

## Maintenance notes

- **性能**：`buildRecallSource` 每行只多一次 `sanitizeTerminalInputText`（O(len) 字节扫描）与一次 rune 折行 O(len)；`recallScrollSource` 每次滚动键多一次 `buildUIPanel` + `layout`（回忆面板只有几十行），与既有的 `overlayMaxScrollLocked` 每次滚轮都重算一次 layout 同量级。无新增 goroutine、无 I/O、无锁顺序变化（`recallScrollSource` 只写 `memoryRecallState` 自己的字段，`ViewportScrollOverlay` 自己持锁；**不**在未持锁时读 `overlayScrollOffset`）。
- **内存/上界**：折行会把一条超长源行变成多行 panelLine；快照行本身已由 `memory.RecallMaxLineRunes` 截断（`clipLine`），所以单行输入上界有保证；`recallSourceLines` 只取 ±2 行，Source 块行数上界 = 引用范围行数 × 折行数，仍受既有面板 body 行数规模约束。没有无限增长的状态：`sourceTop` 被 `sideMaxScroll` 夹住。
- **健壮性**：非法 UTF-8 字节（`utf8.DecodeRuneInString` 给 size 1、宽 1）在 `recallWrapSourceText` 里按 1 列推进，不会死循环（`fit == 0` 的宽字形分支保证每轮至少吐一个 rune）；`textWidth` 被 `maxInt(1, …)` 兜底；`scroll` 在 `panelSideWindow` 里夹到 `[0, maxTop]`，键处理再夹一次，因此到底/到顶两个方向都停住；`sideMaxScroll == 0`（块能整块放下）时按滚动键不改状态。
- **跨平台**：纯字符串与整数计算，无路径、无换行差异（输入行已按 `\n` 切），macOS/Windows/Linux 一致。`\t` 的展开宽度是**自定的**（`recallTabStop = 8`，按文本自己的列），不依赖终端；清洗后源行里已没有 `\t`，所以 `fitRow` 的 `paintTabStop` 与 lipgloss `Render` 里那条 `\t`→4 空格的改写都不会再碰源行——引用行与非引用行画出同一个宽度。
- **reviewer 必查点**：① 分栏滚动后 `TestMemoryRecallPanelSourceStaysPinnedWhenCitedScrolls` 逐格不动仍成立（`scroll < 0` 分支保留了原居中公式）；② 短行输出与基线逐字节相同（单行能放下时不产生续行）；③ `recallSourceText` 只用 `sanitizeTerminalInputText`（同包既有），未引入新依赖；④ `sourceTop` 复位点齐（`open` / `stepCitation` / `applyMemoryRecallClick` 的引用行点击分支三条路）；⑤ `PgUp`/`PgDn` 在列表屏仍移动列表光标（`detail < 0` 的判定在插入的分支里）；⑥ `reducer.go` / `pkg/memory` 一字未改；⑦ 新增的三条钉死断言都在（非引用行续行 `hang`、点击引用行复位、未引用 excerpt 清洗）。
- **刻意延后 / 已知限制**：① `sanitizeTerminalInputText` 里那条 `orphanSGRMousePattern`（`(?:\[)?<[0-9]+;[0-9]+[Mm]`）会把源行里恰好形如 `<0;0;0M` 的文本当孤儿鼠标序列删掉——这是复用同包清洗器的代价，源行（记忆/项目文件正文）里出现该形态极罕见，为单一实现约定接受；要改这条规则得改 `tty_session.go`（Out of scope）。② 续行不在文件行自己的缩进上再叠缩进（Owner decision 2：悬挂到文本首列），因此深缩进行的内容首列与续行首列相差一个缩进量。③ 未引用条目的 excerpt 走 `b.text` + `wrapPanelWords`（词折、压缩连续空格），本计划只给它做了清洗，没有改成悬挂缩进折行——excerpt 是「提醒」不是源码块，且改它要动 `recallMaxExcerptLines` 的既有布局断言。④ 引用行里的行号超过 9 时（`numberWidth = 2+`）`textWidth` 会自动减 1，未单独写测试断言（`recallWrapSourceText` 与 `hang` 都是按 `numberWidth` 推导的）。⑤ 记忆列表行的 path 与详情 meta 行同样来自文件系统/会话数据，但路径不含控制字节（目录项名不可能含 `\x1b` 之外的 C0 与否不在本发现范围），未清洗。
- **回滚**：`git revert` 单个提交即可（4 个文件、无状态迁移、无持久化影响）；`memoryRecallPanelState.sourceTop` 是纯内存视图状态，回滚不需要数据迁移。

## 评审记录

### 起草 dry-run 自验（作者实跑；第 1 轮修订后已按 20 块重测）

- **基线树（隔离副本）**：`/private/tmp/p625b/final`（与第 1 轮同法：`python3 /tmp/memory-plans-gen/mktree.py <树> --from-tree /private/tmp/memory-plans-gen/base/for-625 --go`；`base/for-625` = `w1-src` + 计划 617 的 3 块）。另建干净副本 `--from-tree base/for-625`：`/private/tmp/p625b/red`（只回放前 2 块）、`/private/tmp/p625b/s2`（回放前 14 块）、`/private/tmp/p625b/final`（全量回放 20 块）、`/private/tmp/p625b/t1`（作者手工目标树，用于逐字节对照）。主检出只读、零写入。
- **完整回放**：
  `python3 /tmp/memory-plans-gen/replay.py --plan <本计划> --tree /private/tmp/p625b/final` →
  `OK 625-tui-recall-source-window-and-sanitize.md: edits=20 new_files=0 files=pkg/tui/recall_panel.go,pkg/tui/recall_panel_test.go,pkg/tui/render.go,pkg/tui/run.go`；
  回放结果与作者手工目标树逐字节相同（4 个文件 `diff -q` 全部 same）；`gofmt -l` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` exit 0、无输出。
- **红态验证**（`--upto-block 2`，只 Step 1 的 2 个测试块）：
  `python3 /tmp/memory-plans-gen/replay.py --plan <本计划> --tree /private/tmp/p625b/red --upto-block 2` →
  `OK 625-tui-recall-source-window-and-sanitize.md: edits=2 new_files=0 files=pkg/tui/recall_panel_test.go`；
  跑 `Commands you will need` 第 2 条 → `exit=1`，`--- FAIL:` = `5`，`--- PASS:` = `0`，`no tests to run` = `0`，`build failed` = `0`（**编译通过**，5 条全是断言失败；第 1 轮修订新增的三条断言都在这些测试函数体内，不产生编译错误）。逐条原文：
  1. `TestMemoryRecallPanelDetailHighlightsCitedRange`：
     `Not equal: expected: "  ←/→ citation ↑/↓ scroll esc to go back" actual: "  ←/→ citation esc to go back"`（文案改动前的旧提示行）
  2. `TestMemoryRecallSourceLongLinesSoftWrapHangingUnderText`：
     `"...\n  Source  line 3\n  1      indented body of line 01 with a run of words that\n  2      indented body of line 02 with a run of words that\n  3      indented body of line 03 with a run of words that\n ..." does not contain "\n     that goes well past any pane width we ship"`（每行在栏宽处被 `TruncateWc` 砍掉，没有续行）
  3. `TestMemoryRecallSourcePaneScrollsWithArrowKeys`：
     `Not equal: expected: 0 actual: 1` + `Messages: ↓ scrolls the Source pane instead of moving the Cited cursor`（基线把 `↓` 当成移动引用光标）
  4. `TestMemoryRecallSourceStackedDetailScrollsBody`：
     `"  Memory recall\n\n  MEMORY.md\n  project  looked up  410 tokens  20:01  main\n\n  13      indented body of line 13 with a run of words that goes well past any pane width we ship\n\n  Cited\n> 20:21  main  lines 10-11\n  ↑ 6 more ↓ 1 more\n  esc to go back\n\n" does not contain "Source  lines 10-11"`（PgUp 走不到 Source 头）
  5. `TestMemoryRecallSourceTextStripsControlBytesBeforeMeasuring`：
     `"  Cited   …   Source  lines 2-5\n> 20:21  main  lines 2-5  1  \x1b[31mred alert\x1b[0m tail\x1b[Kcut\n    “citation note”   2  carriage\rreturn\n   3  tab    here    and    more\n   4  nul\x00byte and \a bell\n   5  col1    col2    col3    col4    col5    col6    col7 \n   6      four space indent\n …" should not contain "\x1b[31m"` + `Messages: the file's own colour must not reach the terminal`
- **中间态验证（Step 2 后即 `--upto-block 14`，`/private/tmp/p625b/s2`）**：`edits=14` 回放成功；`gofmt -l` 无输出、`go vet` exit 0（该步代码可编译）；焦点 4 个新测试 `--- PASS:` = `2` / `--- FAIL:` = `2`（绿的正是折行与清洗两条——含本轮新增的**非引用续行断言**与**未引用 excerpt 断言**；红的正是两个滚动用例）；回归 `--- PASS:` = `64` / `--- FAIL:` = `2`（同样只有那两个滚动用例红）。与 Step 2 的 Verify 文案逐项一致。
- **绿态验证**（全量回放后）：
  - 焦点（第 1 条）：`exit=0`、`grep -c '^--- PASS:' /tmp/recall_source_focus.log` = `4`、`--- FAIL:` = `0`、`no tests to run` = `0`；4 条 `--- PASS:` 逐条：`TestMemoryRecallSourceLongLinesSoftWrapHangingUnderText`、`TestMemoryRecallSourcePaneScrollsWithArrowKeys`、`TestMemoryRecallSourceStackedDetailScrollsBody`、`TestMemoryRecallSourceTextStripsControlBytesBeforeMeasuring`。
  - 回归（第 3 条）：`exit=0`、`--- PASS:` = `66`、`--- FAIL:` = `0`、`no tests to run` = `0`（62 既有 + 4 新）。
  - 架构门禁（第 4 条，树里 `pkg/gateway/dist` 有产物）：`arch_exit=0`，`grep -E '^ok[[:space:]]+github.com/forebrain-harness/forebrain-harness/pkg/architecture' /tmp/plan625_arch.log | wc -l` = `1`。
  - 全包 `./pkg/tui`（与 `final` 逐字节相同的树）：`ok github.com/forebrain-harness/forebrain-harness/pkg/tui 233.935s`（无 FAIL）。
  - `gofmt -l <4 文件>` 无输出；`go vet` exit 0。
- **反证（mutation，6 组，均在 `/private/tmp/p625b/m*` 的副本上改一处后复跑 4 个新测试；红的那条以外的 3 条都仍绿）**：
  1. **CR625-01 钉死点**：去掉 `applyMemoryRecallClick` 引用行分支的 `st.sourceTop = -1` → `TestMemoryRecallSourcePaneScrollsWithArrowKeys` 红：
     `"\n\n\n\n\n  Source  lines 10-11\n  11      indented body of line 11 with a run of words\n      that goes well past any pane width we ship\n  12      indented body of line 12 with a run of words\n\n" does not contain "10      indented body of line 10"`（点完引用行，右栏还停在旧窗口，新选中的引用行整行不在屏上）。
  2. **CR625-02 钉死点**：把 excerpt 那处改回 `b.text(panelIndent, line, &panelGlyphStyle)` → `TestMemoryRecallSourceTextStripsControlBytesBeforeMeasuring` 红：
     `"  Memory recall\n\n  notes/dirty-note.md\n  project  looked up  64 tokens  20:02  main\n\n  Result\n  \x1b[31mexcerpt red alert\x1b[0m tail\x1b[Kcut\n\n  Not cited. It may be unused — or simply not reported.\n …" should not contain "\x1b[31m"` + `Messages: the excerpt's own colour must not reach the terminal`。
  3. **CR625-03 钉死点**：非引用续行分支去掉 `hang`（`prelaid(panelIndent, chunk)`）→ `TestMemoryRecallSourceLongLinesSoftWrapHangingUnderText` 红：
     `"…\n  1      indented body of line 01 with a run of words\n  that goes well past any pane width we ship\n  2      …\n  3      indented body of line 03 with a run of words\n     that goes well past any pane width we ship\n …" does not contain "1      indented body of line 01 with a run of words\n     that goes well past any pane width we ship"` + `Messages: a non-cited line's continuation hangs under the text's first column as well`（引用行仍带 5 空格、非引用行掉到 2 空格）。
  4. 去掉 `recallSourceText` 的 tab 展开（`case rn == '\t'` 只写原 rune，`col` 不推进）→ `TestMemoryRecallSourceTextStripsControlBytesBeforeMeasuring` 红：
     `"...\n  3  tab    here    and    more\n ..." does not contain "tab     here    and     more"` + `Messages: tabs expand at the tab stop of the text's own column`。
  5. 去掉 `recallScrollSource` 的上限夹取（`st.sourceTop = clampInt(top+step, 0, layout.sideMaxScroll)` → `st.sourceTop = top + step`）→ `TestMemoryRecallSourcePaneScrollsWithArrowKeys` 红：
     `Should not be: "\n\n\n\n\n  Source  lines 10-11\n      that goes well past any pane width we ship\n  13      indented body of line 13 with a run of words\n      that goes well past any pane width we ship\n\n"` + `Messages: ↑ right after the last row moves the window`（越界状态让「到底后一次 ↑」变成死键）。
  6. 去掉 `recallWrapSourceText` 的断词优先（`cut := fit; _ = lastSpace`）→ `TestMemoryRecallSourceLongLinesSoftWrapHangingUnderText` 红：续行断言 `\n     that goes well past any pane width we ship` 不成立（硬切在列边界，文字与悬挂前缀错位）。
- **测试片段三问自检结论**：
  - helper 签名实读：`recallPanelFor`/`recallPanelLayout`/`recallPlainLines`/`recallColumnCells`/`recallManyCitationsFixture`（`pkg/tui/recall_panel_test.go`）、`newPlanDrawerScreen`（`pkg/tui/plan_drawer_test.go:526`）、`stripANSI`（`pkg/tui/chat_session_test.go:1230`）、`handleUIPanelKey`/`drawUIPanel`/`slashPanelHeight`/`panelColumnGap`/`viewportRightPadding`/`panelIndent`（生产文件）——全部在基线树实读，签名与 `Current state` 一致。
  - fake/触发前置：`recallLongSourceFixture`/`recallDirtySourceFixture` 只造 `memory.MemoryRecall` 数据（不 stub 面板/渲染器）；`recallDirtySourceFixture` 现在带两条 `Recalled`（被引用的 `r1` 与未引用、带脏 `Excerpt` 的 `r2`），用例按 `newMemoryRecallPanelState(...).entries` 的顺序找 `Excerpt != ""` 的那条当下标，不写死 `detail` 索引；触发路径是真实的 `buildUIPanel` + `slashPanel.layout`、真实的 `handleUIPanelKey` 与 `state.applyPanelAction`（点击），堆叠用例还走真实 `drawUIPanel` + `liveScreenLocked().lineAt`，即屏幕上真正画出的行。
  - 默认值不顶掉被测对象：`newPlanDrawerScreen` 设了 `setForcedTermSize(width,height)` 并启用 viewport 模式（`layoutTermWidth()` 返回该宽、`termHeightOrDefault()` 返回该高、`overlayMaxScrollLocked` 用 `overlayPanel`）；用例里的 `pane()` 自己 `buildUIPanel` + `layout(width-viewportRightPadding, slashPanelHeight(height)-1, 0, false)` 复现生产布局，不依赖渲染器残留状态；`memoryRecallPanelState.sourceTop` 由 `recallPanelFor` → `newMemoryRecallPanelState` 初始化为 `-1`，用例的前置状态明确。
- **未跑项及原因**：① `go test ./...` 全仓全量（单条 >3 分钟、本机数据卷余量紧张（约 25Gi），按规则未跑；改动的 `./pkg/tui` 全包与 `./pkg/architecture` 已跑）；② Windows / Linux 真机（纯字符串与整数计算，无平台分支、无路径 I/O）；③ 真机 TUI（真实 `~/.forebrain` + tmux）互动验证——本计划的视觉行为由真实绘制路径的断言（`drawUIPanel` + `liveScreenLocked().lineAt`）与真实字节探针（`newPlanDrawerScreenWithOut` 抓写出的字节）覆盖，未起 tmux 会话。

### 修订记录（第 1 轮评审后）

第 1 轮冷读评审结论 **REVISE（3 MINOR）**，逐条修法与实测（均在 `/tmp/p625b/*` 新树上跑，块数 19 → **20**，K_red 仍 **2**，新增生产块插在块 7 之后，原块 8–19 顺延为块 9–20，全计划的块号引用与「累计补丁块数」（13→14、19→20）已同步）：

1. **CR625-01（点击引用行不复位 `sourceTop`）**：`applyMemoryRecallClick` 的引用行分支原来只写 `panel.cursor = index`，点完引用行右栏仍停在读者滚到的旧窗口，新选中的引用行可以整行不在屏上（评审绿树探针：`↓`×2 后 `sourceTop=6`，点 `recall-citation:1` → `cursor=1` 但右栏画的是 17/18 行）。修法：新增**块 8** 在该分支补 `st.sourceTop = -1`（与 `open`（块 6）、`stepCitation`（块 7）组成三条换引用路径的齐备复位，见 Owner decision 6 与 Scope）；`TestMemoryRecallSourcePaneScrollsWithArrowKeys` 末尾追加点击复位断言（`↓`×2 → `state.applyPanelAction(r, memoryRecallClickAction(memoryRecallCitationAction, 0))` → `panel.cursor == 0` 且右栏含 `10      indented body of line 10`、不含 `line 08`）。实测：绿（全量回放 focus 4 PASS）；反证 m1（去掉那一行）→ 该断言红（原文见上「反证 1」）。
2. **CR625-02（未引用 excerpt 行清洗无测试钉住）**：`recallDirtySourceFixture` 增加未引用条目 `r2`（`Excerpt: "\x1b[31mexcerpt red alert\x1b[0m tail\x1b[Kcut"`，`Counts.Recalled` 1→2 / `CitedPercent` 100→50）；`TestMemoryRecallSourceTextStripsControlBytesBeforeMeasuring` 末尾按 `newMemoryRecallPanelState(...).entries` 找 `Excerpt != ""` 的下标打开该详情，断言原始布局行不含 `\x1b[31m` 与 `\x1b[K`、可见文本含 `excerpt red alert tailcut`（仍 4 条焦点测试，未新增 Test 函数）。实测：绿；反证 m2（把该处改回 `b.text(panelIndent, line, &panelGlyphStyle)`）→ 该断言红（原文见「反证 2」）。
3. **CR625-03（非引用行续行悬挂缩进无测试钉住）**：`TestMemoryRecallSourceLongLinesSoftWrapHangingUnderText` 追加非引用行续行断言 `"1      indented body of line 01 with a run of words\n"+hang+"that goes well past any pane width we ship"`（`hang` = `panelIndent` 2 + 行号 1 + 2 = 5 空格）。实测：绿；反证 m3（非引用分支去 `hang`，改 `prelaid(panelIndent, chunk)`）→ 该断言红：引用行仍 5 空格、非引用行掉到 2 空格（原文见「反证 3」）。
4. **复验（修订后全跑）**：`--list-blocks` = 20 块、目标 ⊆ 4 个 In scope 文件；干净树 `--upto-block 2` 红态 5 FAIL / 0 PASS / 0 no-tests / 0 build-failed；`--upto-block 14` 中间态 2 PASS / 2 FAIL（回归 64 PASS / 2 FAIL）；全量 20 块回放与手工目标树逐字节相同，焦点 4 PASS、回归 66 PASS / 0 FAIL、`./pkg/tui` 全包 `ok … 233.935s`、`./pkg/architecture` `arch_exit=0`（1 条 ok 行）、`gofmt -l` 空、`go vet` exit 0；6 组 mutation（m1–m3 为本轮新钉死的三处、m4–m6 为第 0 轮的三处）在修订后的树上全部复验，各自只让预期的那条测试红。
5. **头部**：`Review rounds: 1`、`Last review conclusion: REVISE (revised, awaiting reviewer closure)`。

（待 reviewer 闭环复核后追加结论）
- **第 1 轮修订闭环（同一评审员）**：`VERDICT: APPROVE`，**CR625-01/02/03 全部 CLOSED**。实跑：20 块（新块 8 `applyMemoryRecallClick` 点击分支补 `st.sourceTop = -1`，与 `open`/`stepCitation` 三条复位齐备）；`grep -c 'st.sourceTop = -1'` = 3、`sourceTop` = 7；红 `--upto-block 2` 5 FAIL/0 PASS、中间态 `--upto-block 14` 焦点 2 PASS/2 FAIL + 回归 64/2、全量 20 块焦点 4 PASS + 回归 66 PASS、`./pkg/tui` 全包 ok（234.9s）、`gofmt` 空、`go vet` exit 0；三组反证均恰红对应测试（去 click 复位 → `…PaneScrollsWithArrowKeys` 红 `recall_panel_test.go:1223`；回退 excerpt 清洗 → `should not contain "\x1b[31m"` + `the excerpt's own colour must not reach the terminal`；非引用续行去 `hang` → `a non-cited line's continuation hangs under the text's first column as well`）；Done grep 全对；块号/累计引用（Step1=2/Step2=14/累计=20）无旧数字残留。文档小瑕（Current state 旧句「两处复位/两行」）已改为「三处复位点/三行 `st.sourceTop = -1`」。评审未跑项：`./pkg/architecture` 本轮未重跑（上轮同基线整包 ok；本轮仅加 1 行无 import 变化）、Windows/Linux 真机与 tmux 真机互动。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。4 条焦点 4 PASS（逐名核过）、回归 83 PASS、整包 `./pkg/tui` `ok 239.808s`（后台跑+轮询）、`pkg/architecture` 1 条 ok；16 项符号/测试 grep 全中（`recallSourceText` / `recallWrapSourceText` / `recallSourceColumn` / `const recallTabStop = 8` 各 1、`sourceTop` 7、`st.sourceTop = -1` 3、`recallScrollSource` 1、`sideMaxScroll` 7、`panelSideWindow` 1 / 调用 3 含 2 处带 `p.side.scroll`、617 的 `room := tailStart - headLines - 1` 仍在 1、4 个新测试 + 3 个 helper、三文件 `TODO:` 0）；无新文件、无越界。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-625-recall-source-window`，提交 `ad9febda`（`fix(tui): wrap, scroll and clean the memory recall source block`）。
- **收口**：ff-only 落 dev `ad9febda`（未 push）；worktree/分支已删。
- **计数对账**：回归 66→83 是计划允许的「616/628 同前缀用例已合入」态，零失败。
