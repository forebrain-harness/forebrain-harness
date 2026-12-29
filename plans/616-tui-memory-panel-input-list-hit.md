# Plan 616: TUI `/memories` 面板核心修复：标题 rune 输入、列表全量分页与光标、命中区与字段光标、保存消息状态、非 viewport 守卫（F22/F24/F26/F31/F32）

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (round 1 REVISE → 修订 → 独立闭环评审 APPROVE)

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in the "STOP conditions" section occurs, stop and report — do not
> improvise. Do not edit `plans/README.md` or this plan file (the reviewer
> maintains their status).
>
> **Drift check (run first)**: `git status --porcelain -- pkg/tui/memory_panel.go pkg/tui/memory_panel_test.go pkg/tui/chat_slash.go`
> and read those three files against `Current state` below (line numbers may
> move; the quoted function bodies and comments must match). A clean worktree
> cut from `7d193fea` lacking the main tree's uncommitted Excerpt fix
> (`pkg/memory/recall.go`, `pkg/tui/recall_panel.go`,
> `frontend/src/lib/memoryRecall.ts` and their tests) is **expected** — this
> plan touches none of those files. A worktree that also carries plan 617's
> `panelHitsAt` change in `pkg/tui/render.go` is **expected** too (617 owns
> `render.go`; this plan never edits it). Content mismatch in the three in-scope
> files → STOP 1.

## Status

- **Priority**: P0
- **Effort**: M
- **Risk**: LOW（只改 TUI `/memories` 面板的自身文件与 `ChatSession.ListMemoryFiles` 的取数方式；不改 `MemoryLibrary` 接口、不改 `pkg/memory` 文件服务、不写库、不迁移、不动 `render.go`；回滚 = 回退提交）
- **Depends on**: none
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树含简报说明的前置补丁）

## Owner decisions（本计划已定死的契约，不给执行器留二选一）

1. **标题按 rune 编辑与移动光标（F22）**：`newNoteKey` 的插入/粘贴/空格删除全部用 `[]rune` 在 `m.caret`（rune 下标）处切分（与既有 Backspace/Delete 写法一致），并补 `rawKeyLeft`/`rawKeyRight`/`rawKeyHome`/`rawKeyEnd`（单行标题：Home=0，End=`len([]rune)`）。不新增包级 import（用 `len([]rune(text))`，不引 `unicode/utf8`）。
2. **列表全量分页 + 最新在前（F24）**：`MemoryLibrary` 接口只有 `ListMemoryFiles(scope string)`（无 page 参数），面板不可能自己翻页，所以翻页放回会话实现 `ChatSession.ListMemoryFiles`（`pkg/tui/chat_slash.go`）→ 新助手 `listAllMemoryFiles(memory.FileService, memory.FileScope)` 循环 `Page=1,2,...`、`PageSize: memory.MemoryListMaxPage`、`Sort: "updated", Desc: true` 拼页直到收齐。**终止条件（无死循环）**：服务返回的 `answer.Page != page`（目录缩小导致 `FileService.List` 夹到最后一页）→ 先 break 且不追加该页；`len(answer.Files) == 0` → break；`len(all.Files) >= answer.Total` → break（`all.Files` 每轮只增不减，循环必停）。返回 `FilePage{Files: all, Total: 最后一页报告的 Total, Page: 1, PageSize: len(all)}`。
3. **`chat_slash_test.go` 不需要改动、也不进 scope**：作者在基线树 grep `ListMemoryFiles|memories` → `grep -c 'ListMemoryFiles\|memories' pkg/tui/chat_slash_test.go` = `0`（该文件 39 个测试里没有任何 `/memories` 或 `ListMemoryFiles` 调用）；所以单页改全量分页**不会**打红 `chat_slash_test.go`，无需请求主控把它加进清单。回归命令里仍跑 `-run '^TestChatSession'`（10 个既有会话测试）作为 `chat_slash.go` 改动的回归。
4. **`indexOfFile` 未命中返回 -1**（与函数注释一致）；`saveEditor` 新建笔记保存后：`indexOfFile(rel) >= 0` → `m.cursor = idx`；未命中 → `m.clampCursor()`（**禁止**指到某个旧文件并显示 `Saved` 新文件）。
5. **保存已有文件后 detail 用最新行（F32）**：两处写入成功后先 `m.errMsg = ""` 再 `m.refresh()`；保存已有文件分支**仅当** `m.errMsg == ""`（刷新无错）**且** `indexOfFile(m.editingRel) >= 0` 才设 `m.notice = "Saved " + m.editingRel` 并 `m.openDetail(m.files[m.tab][idx])`（最新 `SizeBytes`/`UpdatedAt`/`Preview`）；否则 `m.screen = memoryScreenList` + `m.clampCursor()`，**不设 `notice`、不调 `openDetail`**，保留刷新错误，绝不拿旧 `m.row` 冒充。新笔记分支同样：只在 `m.errMsg == ""` 且 `indexOfFile(rel) >= 0` 时 `m.cursor = idx`，否则 `m.clampCursor()`（写入成功故 `m.notice = "Saved " + rel` 照旧保留；刷新失败时 `panelMessages` 的错误优先规则让屏幕上只有那条刷新错误）。
6. **消息归属（F32）**：`saveEditor` 每次写入成功后先清 `m.errMsg` 再 `m.refresh()`（否则上一次被拒绝的保存留下的 `"Write some content."` 会挂到列表屏、被 `errMsg` 优先规则盖掉新的 `Saved ...`）；`openDetail` 保持「清 `errMsg`、不清 `notice`」（`saveEditor` 先设 `notice` 再调 `openDetail`，`Saved ...` 必须留在刚保存的文件上）；`activateListRow` 与 `switchTab` 进屏即清 `m.notice, m.errMsg = "", ""`；`panelMessages` 让 **`errMsg` 优先**：有 `errMsg` 只画 `errMsg` 一行、否则画 `notice`（同一屏绝不同时出现旧 `Saved ...` 与新错误）；`newNoteKey` 的每个编辑/移动键清掉旧的 `"Enter a title."`（非空输入后不再挂旧校验错）。
7. **命中区（F26）**：`b.hit` 记的是 `len(b.body)-1`（刚加的那一行），所以每个可点区域必须**紧跟它那一行的 `addSelectable`/`text` 之后**登记：
   - `listPanel`：label 行 `addSelectable` 后立刻 `b.hit(0, 4096, "open:"+strconv.Itoa(i))`，有 preview 时 `b.text(preview)` 后再登记同一条 `open:i` 命中（两行任一处点开同一文件）；无 preview 的行只有 label 一行命中。
   - `resetPanel`：每个选项的 label 行后登记 `reset-choose:i`，desc 行后的既有登记保留（两行同 action）。**reset 的单击行为按原型与 plan 587 定死**：`plans/581-memories-panel-prototype.html` 里 reset 选项用 `tuiActionRowHtml(o.label, o.desc, 'tui-reset-choose', i, …)` 画成一个 `<button data-act="tui-reset-choose" data-id="…">`（label + desc 同在一个按钮里），点击处理 `chooseTuiReset(el.dataset.id)` **立即执行该选项的 reset 并回列表**（没有「先选中、再确认」的中间态）；现有 `fire` 的 `reset-choose` 分支就是 `m.runReset(...)`，键盘 Enter 也是直接执行。所以 label 与 desc 两行点击都**直接执行**对应选项，不新增「仅选中」语义。
   - `discardPanel`：`Keep editing` 行后 `b.hit(0, 4096, "discard:keep")`，`Discard changes` 行后 `b.hit(0, 4096, "discard:discard")`（两次 `addSelectable` 之间必须各配一条 hit，不能两行加完再补两条）；`fire` 的 `"discard"` 分支收紧成 `switch arg { case "keep": …; case "discard": … }`，其它 arg 不动（`discardKey` 的键盘路径不变）。
8. **字段点击定位光标（F26「字段光标断裂」）**：`placeClick` 在解析 body/tail 命中之前先调 `m.placeFieldClick(p, line, col)`：若 `p.field != nil` 且 `m.sel.onFieldBar(p, line)`（点击落在字段条上，复用既有方法），用 `caretIndexForClick(p.field.text, p.field.textCol(), col)` 求 rune 下标：新笔记屏 `m.caret = idx`；编辑器屏 `m.caret = multilineLineStart(m.value, m.caret) + idx`（字段只画光标所在行）。不改 `render.go`、不新增 `panelField` 方法。
9. **点击命中的 body/tail 分类改按面板自己的 `p.hits`（列表一行两条命中带来的必须改动）**：label+preview 同为 `open:i` 后，旧 `memoryClickAction` 的「一行窗口位移」会把「+1 位移后同一行仍是同一 action」当作 tail 稳定命中，从而在**未知窗口**（`trust=false`，光标在 tail、未画过面板）下也放行 body 命中——现有 `TestMemoriesPanelClickOnTailStaysExactWhenScrolled` 实测被打红（`a body hit on an unknown window is refused`，`expected: 0 actual: 1`）。定死改为：`memoryClickAction(p slashPanel, placed []panelHit, line, col int, trust bool)`——`p.hits` 里 `hit.line >= len(p.body)` 的 action 是 tail 命中（固定尾行，laid-out 行号与窗口无关，永远可点）；其余是 body 命中，只有 `trust`（画过窗口）时可点；body 命中与 tail 命中覆盖同一 cell 时 tail 胜出。删除 `placeClick` 里的 `shift`/`shifted` 位移陪跑与 `memoryClickAction` 的旧签名/旧「panelHitsAt 下方未裁」注释。
10. **非 viewport 守卫（F31）**：`SelectMemoryLibrary` 第一行（`acquireComposerInput` 之前）：`if s.renderer != nil && !s.renderer.IsViewportMode() { return fmt.Errorf("/memories needs an interactive terminal to open its panel") }`，错误文案与 `pkg/tui/commands.go:2504` 完全一致（`handleMemories` 会 `c.renderer.PrintError(err)`）。`renderer == nil`（管道测试的 `newRawSelector(r, nil)`）**不触发**守卫：走 `driveMemoryPanel` 的 4 个既有 memory panel 管道测试（`pkg/tui/memory_panel_test.go` 里 `driveMemoryPanel(t, lib, ...)` 的 4 处调用）以及全部 11 个既有 `TestMemoriesPanel*` 测试照旧全绿。
11. **`editorPanel` 的 head/body 拆行逻辑一个字不动**（留给计划 623 / F23，它 `Depends on` 本计划）。
12. **不碰**：`pkg/tui/render.go`（计划 617 改 `panelHitsAt`、计划 625 改其它部分）、`pkg/tui/chat_slash_test.go`（计划 624）、`pkg/tui/memory_panel.go` 的 `editorPanel`（计划 623）、`pkg/memory/files.go`（计划 607）、`pkg/tui/recall_panel.go`（计划 625/628）。

## Why this matters

`/memories` 是 owner 管记忆库的唯一 TUI 入口。今天它在几个最常用的动作上给出错的结果：新笔记标题一打中文就变乱码（`é署¨`）；库里超过一页（50 个）文件时，tab 徽标说 56 个而列表只显示最旧的 50 个，刚保存的新笔记根本不在列表里、光标还跳到某个旧文件上；文件行只有预览行能点、reset 选项只有描述能点、discard 确认两个选项完全点不动；在编辑器/标题字段里点一下不会把光标放到点击的字上、标题里按 ←/→/Home/End 不动；保存后详情还显示保存前的大小和时间，旧 `Saved ...` 提示会跟着你走到别的文件甚至和错误同时显示；在没有 viewport 渲染器时打开面板会进入一个盲循环，吃键但屏幕上永远没有画面。修后这些路径各自只走唯一、正确的那条。

## Root cause and evidence（发现编号 F22 / F24 / F26 / F31 / F32）

**F22 — 标题下标按 rune 计、切片按 byte 切**

1. `memory_panel.go` `newNoteKey` 的 `rawKeyPaste`（`:426-429`）、`rawKeyRune`（`:430-432`）、`rawKeySpace`（`:433-435`）写的是 `m.noteTitle[:m.caret] + ... + m.noteTitle[m.caret:]`——byte 切片，而 `m.caret` 是 rune 计数（同函数里的 `rawKeyBackspace`/`rawKeyDelete` 用的都是 `runes := []rune(m.noteTitle)` 的 rune 切片）。
2. 复现（作者在 `/tmp` 树实跑）：`m.newNoteKey` 依次输入 `'部'`、`'署'` → `m.noteTitle` 实测为 `"é署¨"`（期望 `"部署"`，红态日志原文 `expected: "部署" actual: "é署¨"`）。
3. `newNoteKey` 的 switch 里没有 `rawKeyLeft`/`rawKeyRight`/`rawKeyHome`/`rawKeyEnd` 分支（`editorKey` 四个都有，`:319-330`），标题输入时这些键被静默吞掉。

**F24 — 只取第 1 页 50 条且升序；未命中返回 0**

1. `chat_slash.go` `ListMemoryFiles`（`:1483-1489`）写死 `memory.FileListQuery{Page: 1, PageSize: memory.MemoryListMaxPage}`，`Sort` 为空 → `FileService.List`（`pkg/memory/files.go:311`）按 `UpdatedAt` **升序**排序且只服务第 1 页（`MemoryListMaxPage=50`）：60 个文件只回最旧的 50 条。
2. `memory_panel.go` `refresh`（`:124-135`）用 `page.Total` 当 tab 计数（`m.counts[i] = page.Total` → 60/56），却用 `page.Files` 当行（50）→ 徽标与行数不一致；新建笔记保存后 `saveEditor` 的 `m.cursor = m.indexOfFile(rel)`（`:380`）在 `m.files[m.tab]` 里找不到新文件时 `indexOfFile`（`:395-402`）`return 0`（注释写的是 `-1`）→ 光标落到第 0 行（升序下是最旧的文件）。复现（红态日志原文）：60 文件 `page.Files` `should have 60 item(s), but has 50`、`m.files[0]` 同样 50 条；`indexOfFile("notes/not-in-the-listing.md")` 返回 `0`（期望 `-1`）。
3. 面板只调 `m.lib.ListMemoryFiles(scope)`（`channels.go:752` 的 `MemoryLibrary` 接口只有 `(scope string)`，**没有 page**），所以面板无法自己在接口上翻页；翻页只能在 `chat_slash.go` 的实现里做。

**F26 — 命中区错位/缺失与字段光标断裂**

1. `listPanel`（`:743-750`）：`b.addSelectable(...)`（label 行）→ 有 preview 才 `b.text(...)` → 最后 `b.hit(0, 4096, "open:"+strconv.Itoa(i))`；`panelBuilder.hit` 记录 `line: len(b.body)-1`。有 preview 时命中落在 preview 行，label 行点不动；`m.listPanel()` 的 `p.hits` 里只有一条 `open:i` 在 preview 行。复现：`p.body[hitLines[0]].col` 实测为 `""`（label 行不是命中行），红态原文 `"" does not contain "MEMORY.md"`。
2. `resetPanel`（`:961-970`）：命中只在 `b.text(desc)` 之后登记一次 → label 行点不动，只有 desc 行可点。红态原文 `[2] should have 2 item(s), but has 1`（`option "This project's memories": label and description are both clickable`）。
3. `discardPanel`（`:1007-1014`）：两个 `addSelectable` 完全没有 `b.hit` → 两个选项都点不动；而 `fire` 的 `"discard"` 分支（`:661-672`）是 `if arg == "keep" ... else { 丢弃 }`，任何非 keep 的 arg 都会被当成丢弃。复现：`DiscardHitsChooseTheRowTheyName` 红态原文 `Keep editing carries its own click region`；`DiscardUnknownActionLeavesTheQuestionOpen` 红态原文 `expected: 6 actual: 1`（`fire("discard:elsewhere")` 把屏切到 detail 并丢草稿）。
4. `placeClick`（`:556-591`）只解析 body/tail 命中，从不处理 `p.field` → 点标题字段/编辑器字段不移动 `m.caret`；红态原文 `expected: 1 actual: 0`（`the click on the second rune's first cell places the caret before it`）。
5. 列表 label+preview 两条命中落地后，`memoryClickAction` 的旧「位移稳定」判据失效（见 Owner decisions 9）：作者在 a616 绿态中间态实跑既有 `TestMemoriesPanelClickOnTailStaysExactWhenScrolled` → `Error: Not equal: expected: 0 actual: 1`，`Messages: a body hit on an unknown window is refused`。

**F31 — 非 viewport 渲染器下 `SelectMemoryLibrary` 盲循环**

1. `SelectMemoryLibrary`（`:94-117`）直接 `acquireComposerInput()` 后循环 `readKeyWithMode` → `m.render()`；`showPanel`（`overlays.go:5843`）只在 `s.standalone()`（renderer==nil 且 out!=nil）或 `s.inViewportOverlay()`（renderer 且 `IsViewportMode()`）时真画；**renderer 非 nil 但非 viewport** 时什么都不画，屏幕空白却持续读键。`handleMemories`（`commands.go:2485-2505`）只在 `c.selector` 不是 `MemoryLibrarySelector` 时才报 `"/memories needs an interactive terminal to open its panel"`，而 `*rawSelector` 永远实现该接口（method 挂在类型上），所以 `renderer != nil && !viewport` 时永远走不进那句拒绝。
2. 复现（红态）：`newRawSelector(closedPipe, NewRenderer(...))`（viewportMode=false）调 `SelectMemoryLibrary` → 实测返回 `"read |0: file already closed"`（读循环真的跑进去了），期望 `"/memories needs an interactive terminal to open its panel"`。

**F32 — 保存后 detail 旧事实；notice 跨文件/跨 tab 残留、与错误同屏**

1. `saveEditor` 保存已有文件（`:388-391`）后 `m.refresh()` 再 `m.openDetail(m.row)`——`m.row` 是写之前的 `FileRow`（旧 `SizeBytes`/`UpdatedAt`），`openDetail` 只重读 `content` 不换 `row`：详情头继续显示保存前的大小与时间。复现红态原文：`expected: 16 actual: 6`，`the detail shows the size the file has now`。
2. `openDetail`（`:248`）清 `errMsg` 不清 `notice`；`activateListRow`（`:219`）打开另一文件、`switchTab`（`:212`）切 tab 都不清 `notice` → 旧 `Saved ...` 横幅跟着换屏；红态原文 `Should be empty, but was Saved MEMORY.md`。
3. `panelMessages`（`:711-718`）先画 `notice` 再画 `errMsg`（两行同屏可以同时出现旧成功与新错误）。
4. `newNoteKey` 的 `rawKeyEnter` 在空标题时设 `m.errMsg = "Enter a title."`，之后任何输入都不清 → 红态原文 `Should be empty, but was Enter a title.`。

**竞争解释与排除**

- F24 是「面板 refresh 没翻页」还是「`FileService.List` 分页错」？——`pkg/memory/files_test.go:41-96` 已钉住 `List` 的分页/排序契约（`PageSize` 上限、`Desc`、越界页夹到最后一页），`List` 是对的；错在调用方只要第 1 页且没定排序。F24 也不能靠改 `FileService`（不在 scope，且分页是它的契约）。
- F26 的 label 点不动是 `panelHitsAt` 还是 `memory_panel.go`？——`panelHitsAt` 在 617 才改且它按 `hit.line` 映射已有命中；这里 `p.hits` 本身就缺 label 行的命中，根因在 `listPanel`/`resetPanel`/`discardPanel` 的登记位置。
- F31 是 `handleMemories` 的 fallback 文案不对？——fallback 的文案已经正确；问题是 `*rawSelector` 永远满足 `MemoryLibrarySelector`，所以 fallback 在真实 TUI 里永远不可达；守卫必须放在 `SelectMemoryLibrary` 自己身上。

## Current state

目标文件角色：`pkg/tui/memory_panel.go` 是 `/memories` 面板的全部逻辑（列表/详情/编辑器/新建笔记/reset/confirm/discard 屏、命中登记、点击解析、消息行）；`pkg/tui/memory_panel_test.go` 是它的配对测试文件（11 个既有测试 + 夹具 helper）；`pkg/tui/chat_slash.go` 是 `ChatSession` 的 slash 命令实现，其中 `ListMemoryFiles` 是 `/memories` 面板取数的唯一入口。以下都是作者在基线树 `7d193fea` 上实读的逐字摘录。

- `pkg/tui/chat_slash.go`（约 `:1483-1489`，本计划替换它并新增 `listAllMemoryFiles`）：
  ```go
  func (s *ChatSession) ListMemoryFiles(scope string) (memory.FilePage, error) {
  	fileScope, err := s.memoryFileScope(scope)
  	if err != nil {
  		return memory.FilePage{}, err
  	}
  	return memoryFileService.List(fileScope, memory.FileListQuery{Page: 1, PageSize: memory.MemoryListMaxPage})
  }
  ```
- `pkg/tui/memory_panel.go` 的 `SelectMemoryLibrary` 开头（`:94-97`）：
  ```go
  func (s *rawSelector) SelectMemoryLibrary(lib MemoryLibrary) error {
  	release, err := s.acquireComposerInput()
  	if err != nil {
  		return err
  	}
  ```
- `pkg/tui/memory_panel.go` 的 `refresh`（`:124-135`，不改）：
  ```go
  func (m *memoryPanel) refresh() {
  	for i, scope := range memoryTabScopes {
  		page, err := m.lib.ListMemoryFiles(scope)
  		if err != nil {
  			m.errMsg = err.Error()
  			continue
  		}
  		m.counts[i] = page.Total
  		m.files[i] = page.Files
  	}
  }
  ```
- `pkg/tui/memory_panel.go` 的 `switchTab`（`:212-215`）、`activateListRow` 开头（`:219-224`）、`indexOfFile`（`:395-402`）、`saveEditor`（`:371-391`，整段见 Step 4 的 FIND 块）、`panelMessages`（`:711-718`）、`newNoteKey`（`:404-438`）、`placeClick`（`:556-591`）、`memoryClickAction`（`:594-632`）、`fire` 的 `discard` 分支（`:661-672`）、`listPanel` 行循环（`:735-751`）、`resetPanel` 选项循环（`:961-970`）、`discardPanel`（`:1007-1015`）——每块的确切原文全部写在下面 Step 1/3/4 的 FIND 块里（执行器照抄即可，内容即基线原文）。
- 基线关键计数（作者实跑，供 Step 0 对照）：`grep -c 'm.noteTitle\[:m.caret\]' pkg/tui/memory_panel.go` = `3`（paste/rune/space）；`grep -c '^\treturn 0$' pkg/tui/memory_panel.go` = `1`（就是 `indexOfFile` 那行）；`grep -c 'm.openDetail(m.row)'` = `1`；`grep -c 'm.cursor = m.indexOfFile(rel)'` = `1`；`grep -c '"open:"+strconv.Itoa(i)'` = `1`；`grep -c '"reset-choose:"+strconv.Itoa(i)'` = `1`；`grep -c 'discard:keep\|discard:discard'` = `0`；`grep -c 'placeFieldClick\|caretIndexForClick'` = `0`；`grep -c 'IsViewportMode'` = `0`；`grep -c 'rawKeyLeft\|rawKeyRight\|rawKeyHome\|rawKeyEnd'` = `4`（`editorKey` 里那 4 个 case，说明常量存在）；`grep -c 'func listAllMemoryFiles' pkg/tui/chat_slash.go` = `0`；`grep -c 'ListMemoryFiles\|memories' pkg/tui/chat_slash_test.go` = `0`；`grep -c '^func TestMemoriesPanel' pkg/tui/memory_panel_test.go` = `11`；`grep -c '^func TestChatSession' pkg/tui/*_test.go` 合计 = `10`。
- 新测试用到的既有 helper / 类型（实读，全部已在 `pkg/tui/memory_panel_test.go` 的 import 里：`context/fmt/os/filepath/regexp/strconv/strings/testing/time/memory/run/state/require`，**不需要改 import 块**）：
  - `newFakeMemoryLibrary(t) (*fakeMemoryLibrary, memory.Root, memory.Root)`（`:31`）；`fakeMemoryLibrary` 的 `ListMemoryFiles/ReadMemoryFile/WriteMemoryFile/DeleteMemoryFile/NewMemoryNoteRelPath/ResetMemories`（`:64-127`）；`writeMemoryTestFile(t, root, rel, content)`（`:129`）；`memoryPanelWithLibrary(t, lib) *memoryPanel`（`:220`）
  - `sessionEnv{Home, SQL, MemoryStore, Runner}.session() *ChatSession`（`chat_session_test.go:1614`）；`state.OpenStateForTest(ctx, path)`、`memory.NewStore(db, "main")`、`run.Runner{Deps: &run.Deps{Home, WorkspaceRoot, ProjectKey}}` 的用法照抄 `memory_panel_test.go:501-515` 的 `TestChatSessionResetMemoriesScopesNeverCross`
  - `parsedKey{kind, r, text}`（`overlays.go:5133`）；`rawKeyRune/rawKeyLeft/rawKeyRight/rawKeyHome/rawKeyEnd/rawKeyPaste/rawKeyBackspace/rawKeyEnter/rawKeyEscape`（`overlays.go:5099-5126`）；`newRawSelector(in, renderer)`（`overlays.go:4435`）；`NewRenderer(&out, &out)`、`renderer.viewportMode` / `overlayActive` / `IsViewportMode()`（`render.go:4954`）；`(&rawSelector{renderer, mu, composer})` 的构造照抄 `memory_panel_test.go:560-567`
  - `panelBuilder`（`newPanelBuilder()` / `body`，用于 `panelMessages` 断言，`render.go:9073-9150`）；`memoryShortPath(row.Path)`、`memoryResetOptions()`、`m.memoryResetOptions()[i].label/.desc`、`memoryScreen*` 常量（同文件）；`caretIndexForClick` / `multilineLineStart` / `multilineLineEnd`（`reducer.go:9283`、`overlays.go:6412/6423`，生产代码会用）
  - `setForcedTermSize(120, 40)`（`render_test.go:2078`，同包可用）
- `pkg/memory/files.go` 的 `List` 契约（不改，只用它）：`MemoryListMaxPage = 50`（`:43`）；排序 `Sort=="created"` 用 `CreatedAt`，否则 `UpdatedAt`；相等时 `Path` 升序；`Desc` 只对时间生效；`served` 夹到 `[1, pages]`；只给服务页的行读 `Preview`；返回 `FilePage{Files, Total, Page, PageSize}`。`UpdatedAt = info.ModTime().Unix()`（`collectMemoryFiles`，`:235`），所以测试用 `os.Chtimes` 定序（秒级）。
- 架构门禁（实读）：`pkg/architecture/cache_test.go:1560` `TestFileNamesHaveAtMostTwoUnderscores`、`:1585` `TestTestFilesCorrespondToProductionFiles`（`X_test.go` 必须与 `X.go` 并排——本计划三个文件都是既有配对，不新建文件）、`fanOutBudgets`（本计划不新增任何包级 import，`pkg/tui` 的 fan-out 计数不变）。
- 项目约定：`gofmt` 必须干净；Conventional Commits（`git commit -s` + `Executed-by:` footer）；文案不用中点 `·`、不暴露内部字段；跨平台：本改动只在 `pkg/tui` 的 Go 代码内，路径拼接沿用 `memory.FileService` 与既有测试的 `filepath.Join`，Windows/macOS/Linux 语义一致。

## Commands you will need

在 worktree 根目录执行；先 `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`（若派发方已给等价环境按派发方为准），所有 `go test` 带 `CGO_ENABLED=1`、`-tags fts5`、`-count=1`、`FOREBRAIN_HOME="$(mktemp -d)"`。

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l pkg/tui/memory_panel.go pkg/tui/memory_panel_test.go pkg/tui/chat_slash.go` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` | exit 0，无输出 |
| 焦点（12 个新测试） | 下方代码块第 1 条 | exit 0，`grep -c '^--- PASS:'` 恰 12、`--- FAIL:` 0、`no tests to run` 0 |
| 红态（Step 1 后、生产未修） | 下方代码块第 2 条 | exit 非 0，`--- FAIL:` 恰 14、`no tests to run` 0（断言红，非编译红） |
| 回归（既有 23 + 新 12 = 35） | 下方代码块第 3 条 | exit 0，`--- PASS:` 恰 35、`--- FAIL:` 0、`no tests to run` 0 |
| 架构门禁 | 下方代码块第 4 条 | exit 0，包结果 `ok` |

```bash
# 1) 焦点：12 个新测试
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestMemoriesPanelNewNoteTitleEditsAndMovesByRune$|^TestMemoriesPanelNewNoteTitleTypingClearsRefusal$|^TestChatSessionListMemoryFilesServesEveryPageNewestFirst$|^TestMemoriesPanelListServesEveryFileAndNewNoteLandsOnCursor$|^TestMemoriesPanelListHitsCoverLabelAndPreview$|^TestMemoriesPanelResetHitsCoverLabelAndDesc$|^TestMemoriesPanelDiscardHitsChooseTheRowTheyName$|^TestMemoriesPanelDiscardUnknownActionLeavesTheQuestionOpen$|^TestMemoriesPanelFieldClickPlacesCaret$|^TestMemoriesPanelSaveRefreshesTheDetailFacts$|^TestMemoriesPanelMessagesBelongToTheScreenThatSetThem$|^TestMemoriesPanelNeedsInteractiveTerminalWhenNotViewport$' -count=1 -v > /tmp/mem_panel_focus.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/mem_panel_focus.log; grep -c '^--- FAIL:' /tmp/mem_panel_focus.log; grep -c 'no tests to run' /tmp/mem_panel_focus.log

# 2) 红态（Step 1 的 2 个测试块已就位、生产未修）：12 个新测试 + 2 个既有 scroll click 测试都应 FAIL
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestMemoriesPanelNewNoteTitleEditsAndMovesByRune$|^TestMemoriesPanelNewNoteTitleTypingClearsRefusal$|^TestChatSessionListMemoryFilesServesEveryPageNewestFirst$|^TestMemoriesPanelListServesEveryFileAndNewNoteLandsOnCursor$|^TestMemoriesPanelListHitsCoverLabelAndPreview$|^TestMemoriesPanelResetHitsCoverLabelAndDesc$|^TestMemoriesPanelDiscardHitsChooseTheRowTheyName$|^TestMemoriesPanelDiscardUnknownActionLeavesTheQuestionOpen$|^TestMemoriesPanelFieldClickPlacesCaret$|^TestMemoriesPanelSaveRefreshesTheDetailFacts$|^TestMemoriesPanelMessagesBelongToTheScreenThatSetThem$|^TestMemoriesPanelNeedsInteractiveTerminalWhenNotViewport$|^TestMemoriesPanelClickAfterScrollResolvesVisibleRow$|^TestMemoriesPanelClickOnTailStaysExactWhenScrolled$' -count=1 -v > /tmp/mem_panel_red.log 2>&1; echo "exit=$?"; grep -c '^--- FAIL:' /tmp/mem_panel_red.log; grep -c 'no tests to run' /tmp/mem_panel_red.log

# 3) 回归：/memories 面板全部 + ChatSession 全部 + SlashPanel 布局（既有 23 + 新 12 = 35）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestMemoriesPanel|^TestChatSession|^TestSlashPanel' -count=1 -v > /tmp/mem_panel_regress.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/mem_panel_regress.log; grep -c '^--- FAIL:' /tmp/mem_panel_regress.log; grep -c 'no tests to run' /tmp/mem_panel_regress.log

# 4) 架构门禁
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1
```

`pkg/architecture` 的 fresh worktree 准备：若 `pkg/gateway/dist` 只有被跟踪的 `.gitkeep`，`TestWebBuildLoadsNoExternalAsset` 会以 `no documents were read under .../pkg/gateway/dist` 失败——这是树缺构建产物的环境现象，与本计划改动无关；按派发方要求先从主检出复制产物（**强制覆盖 `.gitkeep`**）：

```bash
cp -R "${MAIN_CHECKOUT}/pkg/gateway/dist/." pkg/gateway/dist/
```

（`MAIN_CHECKOUT` 为派发方告知的主检出路径，命令里不要写死 `/Users/...`；若派发方未给该变量，则如实记录该条因 dist 未构建失败、其余全绿，不要改测试、不要改 `pkg/gateway`。）

## Scope

**In scope**（只许修改这些文件）：
- `pkg/tui/memory_panel.go`：`SelectMemoryLibrary` 守卫、`newNoteKey`、`indexOfFile`、`saveEditor`、`activateListRow`、`switchTab`、`panelMessages`、`placeClick` + 新 `placeFieldClick` + `memoryClickAction`、`fire` 的 `discard` 分支、`listPanel`/`resetPanel`/`discardPanel` 的命中登记。**`editorPanel` 一字不动。**
- `pkg/tui/memory_panel_test.go`：追加 12 个新测试；`memoryPanelClickFixture` 的 60 文件断言从 50 改为 60；`fakeMemoryLibrary.ListMemoryFiles` 改为调用 `listAllMemoryFiles`（镜像会话实现）。其余 11 个既有测试的断言一律不动。
- `pkg/tui/chat_slash.go`：`ChatSession.ListMemoryFiles` 改为 `listAllMemoryFiles(...)` + 新助手 `listAllMemoryFiles`。**只动这一处**，文件里其它函数不动。

**Out of scope**（不要碰，哪怕看起来相关）：
- `plans/README.md` 与本计划文件（由 reviewer 维护）。
- `pkg/tui/render.go`：计划 617 改 `panelHitsAt`、计划 625 改其它部分——本计划**一个字不改** `render.go`（`caretIndexForClick`、`multilineLineStart`、`onFieldBar`、`fieldBar`、`panelField.textCol` 都是既有方法，只调用）。
- `pkg/tui/chat_slash_test.go`：计划 624 要改它；已 grep 确认它不测 `ListMemoryFiles`（0 命中），本计划**不改**它。
- `pkg/tui/memory_panel.go` 的 `editorPanel`（`:878-907`，计划 623 / F23 接手）；`pkg/tui/memory_panel.go` 的 `detailPanel`、`confirmPanel`、`newNotePanel`、`resetKey`、`confirmKey`、`discardKey`、`runReset`、`runConfirm`、`clampCursor` 的实现（不改）。
- `pkg/tui/recall_panel.go` / `pkg/tui/recall_panel_test.go`（计划 625/628）、`pkg/tui/overlays.go`、`pkg/tui/reducer.go`、`pkg/tui/channels.go`（尤其 `MemoryLibrary` 接口签名不改）、`pkg/tui/commands.go`。
- `pkg/memory/**`（`pkg/memory/files.go` 计划 607 负责；`FileService.List`/`MemoryListMaxPage` 只调用不改）、`pkg/gateway/**`、`frontend/**`、`editors/**`。
- 任何「顺手」改 `editorPanel` 拆行、改 `MemoryLibrary` 接口加 page 参数、改 `pkg/memory` 排序默认值、或在 `memory_panel.go` 里自建翻页循环（翻页只许在 `chat_slash.go` 的 `listAllMemoryFiles` 一处）。

## Git workflow

在派发方提供的 worktree（形如 `.worktrees/<name>`）内工作，不要自己创建 worktree。按逻辑单元提交（Conventional Commits，例如 `fix(tui): serve the whole /memories listing and fix its panel input, hits and state`），提交用 `git commit -s`（DCO）并带 footer `Executed-by: <你的 UI footer 模型显示名>@<effort>`（必须能通过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。**永不 push、永不 merge 到用户分支**。若派发简报要求留工作区不提交则按简报执行。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

在 worktree 根执行：

```bash
git status --porcelain -- pkg/tui/memory_panel.go pkg/tui/memory_panel_test.go pkg/tui/chat_slash.go
grep -c 'm.noteTitle\[:m.caret\]' pkg/tui/memory_panel.go
grep -c '^\treturn 0$' pkg/tui/memory_panel.go
grep -c 'm.openDetail(m.row)' pkg/tui/memory_panel.go
grep -c 'm.cursor = m.indexOfFile(rel)' pkg/tui/memory_panel.go
grep -c '"open:"+strconv.Itoa(i)' pkg/tui/memory_panel.go
grep -c '"reset-choose:"+strconv.Itoa(i)' pkg/tui/memory_panel.go
grep -c 'discard:keep\|discard:discard' pkg/tui/memory_panel.go
grep -c 'placeFieldClick\|caretIndexForClick' pkg/tui/memory_panel.go
grep -c 'IsViewportMode' pkg/tui/memory_panel.go
grep -c 'rawKeyLeft\|rawKeyRight\|rawKeyHome\|rawKeyEnd' pkg/tui/memory_panel.go
grep -c '^func (m \*memoryPanel) newNoteKey' pkg/tui/memory_panel.go
grep -c 'return memoryFileService.List(fileScope, memory.FileListQuery{Page: 1, PageSize: memory.MemoryListMaxPage})' pkg/tui/chat_slash.go
grep -c 'func listAllMemoryFiles' pkg/tui/chat_slash.go
grep -c 'ListMemoryFiles\|memories' pkg/tui/chat_slash_test.go
grep -c '^func TestMemoriesPanel' pkg/tui/memory_panel_test.go
grep -c '^func TestChatSession' pkg/tui/*_test.go | awk -F: '{s+=$2} END{print s}'
grep -rn 'func TestMemoriesPanelNewNoteTitle\|func TestChatSessionListMemoryFiles\|func TestMemoriesPanelListServes\|func TestMemoriesPanelListHitsCover\|func TestMemoriesPanelResetHitsCover\|func TestMemoriesPanelDiscardHits\|func TestMemoriesPanelDiscardUnknown\|func TestMemoriesPanelFieldClick\|func TestMemoriesPanelSaveRefreshes\|func TestMemoriesPanelMessagesBelong\|func TestMemoriesPanelNeedsInteractive' pkg/tui | wc -l
```

在基线 `7d193fea` 实跑过的期望输出（顺序同上）：
- `git status --porcelain -- ...` → 无输出（干净）。
- `3`（`newNoteKey` 的三处 byte 切片）；`1`（`indexOfFile` 的 `return 0`）；`1`（`m.openDetail(m.row)`）；`1`（`m.cursor = m.indexOfFile(rel)`）；`1`（`open:i` 的 hit）；`1`（`reset-choose:i` 的 hit）；`0`（还没有 discard 命中）；`0`（还没有字段点击）；`0`（还没有 viewport 守卫）；`4`（`editorKey` 的四个 `rawKey*` case——常量存在）；`1`；`1`（`chat_slash.go` 的单页 `List` 调用）；`0`（还没有 `listAllMemoryFiles`）；`0`（`chat_slash_test.go` 不测 `/memories`）；`11`（既有 `TestMemoriesPanel*`）；`10`（既有 `TestChatSession*` 合计）；`0`（新测试名全仓无重名）。
- 再逐字核对 `pkg/tui/chat_slash.go` 的 `ListMemoryFiles`、`pkg/tui/memory_panel.go` 的 `SelectMemoryLibrary` 开头与 `Current state` 摘录一致，且 Step 1/3/4 的每个 FIND 块在该文件里各恰好出现 1 次（内容不符 → STOP 1）。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

两个 EDIT 块，都只改 `pkg/tui/memory_panel_test.go`（不新增 import，全部用既有 import）。

**块 1** —— 在文件末尾最后一个测试（`TestMemoriesPanelClickOnTailStaysExactWhenScrolled`）结尾之后追加 12 个新测试（F22/F24/F26/F31/F32 各一到三个）。`Find` 锚在该测试最后两行，全文唯一：

<!-- EDIT pkg/tui/memory_panel_test.go -->
Find:
```go
	m.placeClick(hitLine, hitCol)
	require.Equal(t, memoryScreenNewNote, m.screen, "the tail hit is exact whatever the body window is")
}
```
Replace:
```go
	m.placeClick(hitLine, hitCol)
	require.Equal(t, memoryScreenNewNote, m.screen, "the tail hit is exact whatever the body window is")
}

// --- plan 616: the /memories panel's title input, listing, hits, field and
// --- message state ---------------------------------------------------------

// failingListLibrary is the fake library with a listing that can be made to
// fail while every other call still reads and writes the real temporary
// library: the scene of a save whose refresh cannot read the listing back.
type failingListLibrary struct {
	*fakeMemoryLibrary
	fail bool
}

func (f *failingListLibrary) ListMemoryFiles(scope string) (memory.FilePage, error) {
	if f.fail {
		return memory.FilePage{}, fmt.Errorf("listing unavailable")
	}
	return f.fakeMemoryLibrary.ListMemoryFiles(scope)
}

// memoryPanelWithFailingList opens the panel over that library and hands back
// the switch that makes the next listing call fail.
func memoryPanelWithFailingList(t *testing.T, lib *fakeMemoryLibrary) (*memoryPanel, *failingListLibrary) {
	t.Helper()
	failer := &failingListLibrary{fakeMemoryLibrary: lib}
	m := &memoryPanel{lib: failer}
	m.refresh()
	return m, failer
}

// TestMemoriesPanelNewNoteTitleEditsAndMovesByRune pins the note title as
// text: typing, pasting and the arrow/home/end keys work in runes, so a title
// written in Chinese stays whole and the caret names the rune it was moved to.
func TestMemoriesPanelNewNoteTitleEditsAndMovesByRune(t *testing.T) {
	lib, _, _ := newFakeMemoryLibrary(t)
	m := memoryPanelWithLibrary(t, lib)
	m.screen = memoryScreenNewNote
	press := func(k parsedKey) { m.newNoteKey(k) }
	runeKey := func(r rune) parsedKey { return parsedKey{kind: rawKeyRune, r: r} }

	press(runeKey('部'))
	press(runeKey('署'))
	require.Equal(t, "部署", m.noteTitle, "a title typed in Chinese stays valid text")
	require.Equal(t, 2, m.caret)

	press(parsedKey{kind: rawKeyLeft})
	require.Equal(t, 1, m.caret)
	press(runeKey('中'))
	require.Equal(t, "部中署", m.noteTitle, "a rune inserted mid-title splits it by rune, not by byte")
	require.Equal(t, 2, m.caret)

	press(parsedKey{kind: rawKeyHome})
	require.Equal(t, 0, m.caret)
	press(runeKey('「'))
	require.Equal(t, "「部中署", m.noteTitle)
	require.Equal(t, 1, m.caret)

	press(parsedKey{kind: rawKeyEnd})
	require.Equal(t, 4, m.caret)
	press(parsedKey{kind: rawKeyPaste, text: "终\n"})
	require.Equal(t, "「部中署终 ", m.noteTitle, "a pasted newline becomes a space in the single-line title")
	require.Equal(t, 6, m.caret)

	press(parsedKey{kind: rawKeyLeft})
	press(parsedKey{kind: rawKeyBackspace})
	require.Equal(t, "「部中署 ", m.noteTitle)
	require.Equal(t, 4, m.caret)

	press(parsedKey{kind: rawKeyRight})
	require.Equal(t, 5, m.caret, "→ moves one rune and stops at the end of the title")
}

// TestMemoriesPanelNewNoteTitleTypingClearsRefusal pins the refused-title line:
// it answers the Enter that was refused, and typing again takes it away.
func TestMemoriesPanelNewNoteTitleTypingClearsRefusal(t *testing.T) {
	lib, _, _ := newFakeMemoryLibrary(t)
	m := memoryPanelWithLibrary(t, lib)
	m.screen = memoryScreenNewNote
	m.newNoteKey(parsedKey{kind: rawKeyEnter})
	require.Equal(t, "Enter a title.", m.errMsg)
	require.Equal(t, memoryScreenNewNote, m.screen, "an empty title keeps the form open")

	m.newNoteKey(parsedKey{kind: rawKeyRune, r: 'a'})
	require.Empty(t, m.errMsg, "typing again drops the refusal the last Enter earned")
	require.Equal(t, "a", m.noteTitle)
}

// TestChatSessionListMemoryFilesServesEveryPageNewestFirst drives the session's
// own list answer over a real scope holding more files than one page: every
// file is served, newest updated first, so the panel's tab count and its rows
// can never disagree and a brand-new file is never missing from the answer.
func TestChatSessionListMemoryFilesServesEveryPageNewestFirst(t *testing.T) {
	home := t.TempDir()
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	store := memory.NewStore(db, "main")
	const projectKey = "-Test-memlist"
	runner := &run.Runner{Deps: &run.Deps{Home: home, WorkspaceRoot: filepath.Join(home, "workspace"), ProjectKey: projectKey}}
	session := sessionEnv{Home: home, SQL: db, MemoryStore: store, Runner: runner}.session()

	roots, err := memory.ResolveRootsForAgent(strings.TrimSpace(runner.StateRoot()))
	require.NoError(t, err)
	projectRoot := roots.Scope(memory.Scope{Kind: memory.ScopeProject, Key: projectKey})

	const count = 60
	base := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	for i := 0; i < count; i++ {
		name := fmt.Sprintf("n-%02d.md", i)
		rel := "notes/" + name
		writeMemoryTestFile(t, projectRoot, rel, fmt.Sprintf("body %d", i))
		when := base.Add(time.Duration(i) * time.Minute)
		require.NoError(t, os.Chtimes(filepath.Join(projectRoot.MemoryRoot, "notes", name), when, when))
	}

	page, err := session.ListMemoryFiles(memoryScopeProject)
	require.NoError(t, err)
	require.Equal(t, count, page.Total)
	require.Len(t, page.Files, count, "a scope past one page is still served whole")
	seen := make(map[string]bool, count)
	for i, row := range page.Files {
		require.False(t, seen[row.Path], "row %d repeats %s", i, row.Path)
		seen[row.Path] = true
	}
	require.Equal(t, "notes/n-59.md", page.Files[0].Path, "the newest updated file leads the listing")
	require.Equal(t, "notes/n-00.md", page.Files[count-1].Path, "the oldest updated file closes it")
	require.Equal(t, "body 59", page.Files[0].Preview, "the first page's rows carry their previews")
	require.Equal(t, "body 9", page.Files[50].Preview, "the second page's rows carry theirs too")
}

// TestMemoriesPanelListServesEveryFileAndNewNoteLandsOnCursor pins what the
// panel does with a scope larger than one page: the listing serves every file
// newest first, a path the listing does not carry answers -1, and a note saved
// through the panel leaves the cursor on the note itself rather than on some
// older file's row.
func TestMemoriesPanelListServesEveryFileAndNewNoteLandsOnCursor(t *testing.T) {
	lib, _, project := newFakeMemoryLibrary(t)
	base := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	for i := 0; i < 60; i++ {
		name := fmt.Sprintf("n-%02d.md", i)
		rel := "notes/" + name
		writeMemoryTestFile(t, project, rel, fmt.Sprintf("body %d", i))
		when := base.Add(time.Duration(i) * time.Minute)
		require.NoError(t, os.Chtimes(filepath.Join(project.MemoryRoot, "notes", name), when, when))
	}
	m := memoryPanelWithLibrary(t, lib)
	require.Len(t, m.files[0], 60, "every file in the scope is reachable in the list")
	require.Equal(t, 60, m.counts[0])
	require.Equal(t, "notes/n-59.md", m.files[0][0].Path, "the newest updated file leads the listing")
	require.Equal(t, -1, m.indexOfFile("notes/not-in-the-listing.md"))

	m.screen = memoryScreenEditor
	m.editingRel = ""
	m.noteTitle = "Deploy freeze"
	m.value = []rune("remember the freeze")
	m.caret = len(m.value)
	m.saveEditor()
	require.Equal(t, memoryScreenList, m.screen)
	require.Len(t, lib.notePaths, 1)
	rel := lib.notePaths[0]
	require.Equal(t, "Saved "+rel, m.notice)
	require.Equal(t, 0, m.cursor, "the cursor sits on the note just saved")
	require.Equal(t, rel, m.files[0][m.cursor].Path)
	require.Equal(t, 61, m.counts[0])
}

// TestMemoriesPanelListHitsCoverLabelAndPreview pins each file row's whole area
// as one click target: the label line and the preview line under it both open
// the same file, and a row without a preview still has its label clickable.
func TestMemoriesPanelListHitsCoverLabelAndPreview(t *testing.T) {
	lib, _, project := newFakeMemoryLibrary(t)
	writeMemoryTestFile(t, project, "MEMORY.md", "# project prefs")
	writeMemoryTestFile(t, project, "notes/quiet.md", "")
	m := memoryPanelWithLibrary(t, lib)

	p := m.listPanel()
	previewRows := 0
	for i, row := range m.files[m.tab] {
		action := "open:" + strconv.Itoa(i)
		var hitLines []int
		for _, hit := range p.hits {
			if hit.action == action {
				hitLines = append(hitLines, hit.line)
			}
		}
		require.NotEmpty(t, hitLines, "row %s has a click region", row.Path)
		require.Contains(t, p.body[hitLines[0]].col, memoryShortPath(row.Path), "the label row is the first region")
		if row.Preview == "" {
			require.Len(t, hitLines, 1, "row %s has only its label line", row.Path)
			continue
		}
		previewRows++
		require.Len(t, hitLines, 2, "row %s: the label and its preview are both regions", row.Path)
		require.Equal(t, row.Preview, p.body[hitLines[1]].text)
	}
	require.Equal(t, 1, previewRows, "the core file carries a preview; the empty note does not")

	// Clicking an open region opens that file.
	m.fire("open:0")
	require.Equal(t, memoryScreenDetail, m.screen)
	require.Equal(t, m.files[m.tab][0].Path, m.row.Path)
}

// TestMemoriesPanelResetHitsCoverLabelAndDesc pins each reset option as one
// click target: its label and its description both choose that option, and the
// choice resets exactly the scope the row names.
func TestMemoriesPanelResetHitsCoverLabelAndDesc(t *testing.T) {
	lib, global, project := newFakeMemoryLibrary(t)
	writeMemoryTestFile(t, project, "MEMORY.md", "# project")
	writeMemoryTestFile(t, global, "MEMORY.md", "# global")
	m := memoryPanelWithLibrary(t, lib)
	m.screen = memoryScreenReset
	m.resetCursor = 0

	p := m.resetPanel()
	options := m.memoryResetOptions()
	for i, option := range options {
		action := "reset-choose:" + strconv.Itoa(i)
		var hitLines []int
		for _, hit := range p.hits {
			if hit.action == action {
				hitLines = append(hitLines, hit.line)
			}
		}
		require.Len(t, hitLines, 2, "option %q: label and description are both clickable", option.label)
		require.Contains(t, p.body[hitLines[0]].col, option.label)
		require.Equal(t, option.desc, p.body[hitLines[1]].text)
	}

	// Choosing by click resets exactly the scope the row names and leaves the
	// other scope standing.
	m.fire("reset-choose:" + strconv.Itoa(1))
	require.Equal(t, []string{memoryScopeGlobal}, lib.resets)
	require.Equal(t, memoryScreenList, m.screen)
	require.Equal(t, "Global memory reset.", m.notice)
	content, err := lib.ReadMemoryFile(memoryScopeProject, "MEMORY.md")
	require.NoError(t, err)
	require.Equal(t, "# project", content.Content)
}

// TestMemoriesPanelDiscardHitsChooseTheRowTheyName pins the discard question as
// clickable: Keep editing returns to the editor with the draft intact, and
// Discard changes drops the draft the way Enter on it does.
func TestMemoriesPanelDiscardHitsChooseTheRowTheyName(t *testing.T) {
	lib, _, project := newFakeMemoryLibrary(t)
	writeMemoryTestFile(t, project, "MEMORY.md", "before")
	m := memoryPanelWithLibrary(t, lib)
	m.openDetail(m.files[0][0])
	m.fireDetailAction("Edit")
	m.value = []rune("before-x")
	m.caret = len(m.value)
	m.editorKey(parsedKey{kind: rawKeyEscape})
	require.Equal(t, memoryScreenDiscard, m.screen)

	p := m.discardPanel()
	require.Len(t, p.body, 2)
	require.Equal(t, "Keep editing", p.body[0].text)
	require.Equal(t, "Discard changes", p.body[1].text)
	hits := map[string]int{}
	for _, hit := range p.hits {
		hits[hit.action] = hit.line
	}
	keepLine, keepOK := hits["discard:keep"]
	require.True(t, keepOK, "Keep editing carries its own click region")
	require.Equal(t, 0, keepLine)
	discardLine, discardOK := hits["discard:discard"]
	require.True(t, discardOK, "Discard changes carries its own click region")
	require.Equal(t, 1, discardLine)

	m.fire("discard:keep")
	require.Equal(t, memoryScreenEditor, m.screen)
	require.Equal(t, "before-x", string(m.value), "keeping the draft leaves the editor's text alone")

	m.editorKey(parsedKey{kind: rawKeyEscape})
	require.Equal(t, memoryScreenDiscard, m.screen)
	m.fire("discard:discard")
	require.Equal(t, memoryScreenDetail, m.screen)
	require.Empty(t, m.value)
}

// TestMemoriesPanelDiscardUnknownActionLeavesTheQuestionOpen pins the discard
// screen's only two outcomes: a region naming anything else does nothing.
func TestMemoriesPanelDiscardUnknownActionLeavesTheQuestionOpen(t *testing.T) {
	m := &memoryPanel{screen: memoryScreenDiscard, confirmCursor: 0, editingRel: "MEMORY.md", value: []rune("draft")}
	m.fire("discard:elsewhere")
	require.Equal(t, memoryScreenDiscard, m.screen)
	require.Equal(t, 0, m.confirmCursor)
	require.Equal(t, "draft", string(m.value))
}

// TestMemoriesPanelFieldClickPlacesCaret pins the form's field as a text field:
// a click on its bar puts the caret on the rune the clicked cell shows, on the
// new-note title and inside the editor's line.
func TestMemoriesPanelFieldClickPlacesCaret(t *testing.T) {
	setForcedTermSize(120, 40)
	defer setForcedTermSize(0, 0)
	lib, _, project := newFakeMemoryLibrary(t)
	writeMemoryTestFile(t, project, "MEMORY.md", "alpha\nbeta\ngamma")
	m := memoryPanelWithLibrary(t, lib)
	renderer := NewRenderer(&strings.Builder{}, &strings.Builder{})
	renderer.viewportMode = true
	renderer.overlayActive = true
	m.sel = &rawSelector{renderer: renderer, mu: renderer.Mu(), composer: renderer}

	// The new-note title: the cell of the second rune puts the caret before it.
	m.screen = memoryScreenNewNote
	m.noteTitle = "部署计划"
	m.caret = 0
	panel := m.currentPanel()
	require.NotNil(t, panel.field)
	textRow := panel.fieldRow(m.sel.panelWidth(), m.sel.panelRows())
	require.GreaterOrEqual(t, textRow, 0)
	m.placeClick(textRow, panel.field.textCol()+2)
	require.Equal(t, 1, m.caret, "the click on the second rune's first cell places the caret before it")
	m.placeClick(textRow, panel.field.textCol())
	require.Equal(t, 0, m.caret, "the first cell puts the caret at the start of the title")

	// The editor: the field shows the caret's line, so the click moves the
	// caret inside that line.
	m.screen = memoryScreenEditor
	m.value = []rune("alpha\nbeta\ngamma")
	m.caret = len(m.value)
	m.baseline = string(m.value)
	m.editingRel = "MEMORY.md"
	panel = m.currentPanel()
	require.NotNil(t, panel.field)
	require.Equal(t, "gamma", string(panel.field.text))
	textRow = panel.fieldRow(m.sel.panelWidth(), m.sel.panelRows())
	lineStart := multilineLineStart(m.value, m.caret)
	m.placeClick(textRow, panel.field.textCol()+3)
	require.Equal(t, lineStart+3, m.caret, "the click lands on the fourth rune of the line the field shows")
	m.placeClick(textRow, panel.field.textCol()+100)
	require.Equal(t, multilineLineEnd(m.value, m.caret), m.caret, "a click past the text puts the caret at the line's end")
}

// TestMemoriesPanelSaveRefreshesTheDetailFacts pins the detail screen after a
// save: the size and updated time it shows are the file's now, not the facts
// read before the write.
func TestMemoriesPanelSaveRefreshesTheDetailFacts(t *testing.T) {
	lib, _, project := newFakeMemoryLibrary(t)
	writeMemoryTestFile(t, project, "MEMORY.md", "before")
	old := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	require.NoError(t, os.Chtimes(filepath.Join(project.MemoryRoot, "MEMORY.md"), old, old))

	m := memoryPanelWithLibrary(t, lib)
	m.openDetail(m.files[0][0])
	require.Equal(t, int64(len("before")), m.row.SizeBytes)
	require.Equal(t, old.Unix(), m.row.UpdatedAt)

	m.fireDetailAction("Edit")
	m.value = []rune("before and after")
	m.caret = len(m.value)
	m.saveEditor()
	require.Equal(t, memoryScreenDetail, m.screen)
	require.Equal(t, "Saved MEMORY.md", m.notice)
	require.Equal(t, int64(len("before and after")), m.row.SizeBytes, "the detail shows the size the file has now")
	require.Equal(t, "before and after", m.content)
	require.Greater(t, m.row.UpdatedAt, old.Unix(), "the detail shows the time the file was saved")

	// A listing that cannot be read back after the write leaves the rows read
	// before it standing: the panel goes back to the list with the listing's
	// own refusal instead of showing those stale facts as the file's now.
	lib2, _, project2 := newFakeMemoryLibrary(t)
	writeMemoryTestFile(t, project2, "MEMORY.md", "before")
	m2, failer := memoryPanelWithFailingList(t, lib2)
	m2.openDetail(m2.files[0][0])
	require.Equal(t, int64(len("before")), m2.row.SizeBytes)
	m2.fireDetailAction("Edit")
	m2.value = []rune("before and after")
	m2.caret = len(m2.value)
	failer.fail = true
	m2.saveEditor()
	failer.fail = false
	require.Equal(t, memoryScreenList, m2.screen, "an unread listing sends the save back to the list, not the detail")
	require.Equal(t, "listing unavailable", m2.errMsg, "the listing's own refusal stands")
	require.Empty(t, m2.notice, "no saved banner over a listing the panel could not read back")
	require.Equal(t, int64(len("before")), m2.row.SizeBytes, "the detail facts are not the stale ones read before the write")
}

// TestMemoriesPanelMessagesBelongToTheScreenThatSetThem pins the panel's two
// message lines: a saved banner is dropped when the person opens another file
// or changes tab, and an error never shares the screen with a stale notice.
func TestMemoriesPanelMessagesBelongToTheScreenThatSetThem(t *testing.T) {
	lib, _, project := newFakeMemoryLibrary(t)
	writeMemoryTestFile(t, project, "MEMORY.md", "# project")
	writeMemoryTestFile(t, project, "notes/one.md", "one")
	writeMemoryTestFile(t, project, "notes/two.md", "two")
	m := memoryPanelWithLibrary(t, lib)

	// A notice set on one file does not follow the person to another.
	m.notice = "Saved MEMORY.md"
	m.activateListRow(m.indexOfFile("notes/one.md"))
	require.Equal(t, memoryScreenDetail, m.screen)
	require.Empty(t, m.notice, "opening another file drops the previous file's notice")

	// Switching tab drops the notice too: a banner about one scope's file has
	// nothing to say about the other scope.
	m.screen = memoryScreenList
	m.notice = "Saved notes/one.md"
	m.switchTab()
	require.Empty(t, m.notice)
	require.Equal(t, 0, m.cursor)

	// An error outranks a stale notice: the body carries the failure and never
	// the old success line beside it.
	m.notice = "Saved MEMORY.md"
	m.errMsg = "file not found"
	m.screen = memoryScreenList
	b := newPanelBuilder()
	m.panelMessages(b)
	require.Len(t, b.body, 1)
	require.Equal(t, "file not found", b.body[0].text)

	// A refused save leaves its reason standing; the save that follows takes
	// the reason away, so the list shows the new banner alone.
	lib2, _, _ := newFakeMemoryLibrary(t)
	m2 := memoryPanelWithLibrary(t, lib2)
	m2.screen = memoryScreenNewNote
	m2.noteTitle = "Deploy freeze"
	m2.saveEditor()
	require.Equal(t, "Write some content.", m2.errMsg)
	require.Equal(t, memoryScreenNewNote, m2.screen)
	m2.value = []rune("ok")
	m2.caret = len(m2.value)
	m2.saveEditor()
	require.Equal(t, memoryScreenList, m2.screen)
	require.Empty(t, m2.errMsg, "the save that follows a refusal drops the refusal")
	require.Len(t, lib2.notePaths, 1)
	rel := lib2.notePaths[0]
	require.Equal(t, "Saved "+rel, m2.notice)
	require.Equal(t, 0, m2.cursor, "the cursor sits on the note just saved")
	require.Equal(t, rel, m2.files[0][m2.cursor].Path)
	b2 := newPanelBuilder()
	m2.panelMessages(b2)
	require.Len(t, b2.body, 1)
	require.Equal(t, "Saved "+rel, b2.body[0].text, "the new banner is not hidden by the refusal it replaced")
}

// TestMemoriesPanelNeedsInteractiveTerminalWhenNotViewport pins the panel's
// guard against a renderer that paints no viewport: with nothing on screen the
// input loop would take keys for a list the person cannot see, so the panel
// refuses before it reads and before it touches the library.
func TestMemoriesPanelNeedsInteractiveTerminalWhenNotViewport(t *testing.T) {
	lib, _, project := newFakeMemoryLibrary(t)
	writeMemoryTestFile(t, project, "MEMORY.md", "# project")
	r, w, err := os.Pipe()
	require.NoError(t, err)
	require.NoError(t, w.Close())
	require.NoError(t, r.Close())
	renderer := NewRenderer(&strings.Builder{}, &strings.Builder{})
	sel := newRawSelector(r, renderer)
	require.False(t, renderer.IsViewportMode(), "a bare renderer is not in viewport mode")

	err = sel.SelectMemoryLibrary(lib)
	require.Error(t, err)
	require.Equal(t, "/memories needs an interactive terminal to open its panel", err.Error())

	content, readErr := lib.ReadMemoryFile(memoryScopeProject, "MEMORY.md")
	require.NoError(t, readErr)
	require.Equal(t, "# project", content.Content, "the refused panel never touched the library")
	require.Empty(t, lib.resets)
}
```

**块 2** —— `memoryPanelClickFixture`：注释里「serves its 50-row page」改为全量，断言从 `memory.MemoryListMaxPage`(50) 改为 `60`（这是**修正缺陷断言**：60 个文件的分页齐全后列表应含全部 60 条，而非放宽）：

<!-- EDIT pkg/tui/memory_panel_test.go -->
Find:
```go
// memoryPanelClickFixture builds the scrolled-click scene: 60 project files
// on disk (the listing serves its 50-row page), the panel over a
// viewport-mode renderer whose overlay state says the paint showed the body
// from top, at the test's pinned terminal size.
func memoryPanelClickFixture(t *testing.T, top int) (*memoryPanel, *Renderer, func()) {
	t.Helper()
	setForcedTermSize(120, 40)
	lib, _, project := newFakeMemoryLibrary(t)
	for i := 0; i < 60; i++ {
		writeMemoryTestFile(t, project, fmt.Sprintf("notes/file-%02d.md", i), fmt.Sprintf("body %d", i))
	}
	m := memoryPanelWithLibrary(t, lib)
	require.Len(t, m.files[0], memory.MemoryListMaxPage)
```
Replace:
```go
// memoryPanelClickFixture builds the scrolled-click scene: 60 project files
// on disk (the listing serves every one of them across its pages), the panel
// over a viewport-mode renderer whose overlay state says the paint showed the
// body from top, at the test's pinned terminal size.
func memoryPanelClickFixture(t *testing.T, top int) (*memoryPanel, *Renderer, func()) {
	t.Helper()
	setForcedTermSize(120, 40)
	lib, _, project := newFakeMemoryLibrary(t)
	for i := 0; i < 60; i++ {
		writeMemoryTestFile(t, project, fmt.Sprintf("notes/file-%02d.md", i), fmt.Sprintf("body %d", i))
	}
	m := memoryPanelWithLibrary(t, lib)
	require.Len(t, m.files[0], 60, "a scope past one page is listed whole: every file is reachable")
```

**本步结束后累计补丁块数 = 2**（`replay.py --plan <本计划> --tree <干净副本> --upto-block 2` 即红态）。

**Verify**（红态，预期失败）：
```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestMemoriesPanelNewNoteTitleEditsAndMovesByRune$|^TestMemoriesPanelNewNoteTitleTypingClearsRefusal$|^TestChatSessionListMemoryFilesServesEveryPageNewestFirst$|^TestMemoriesPanelListServesEveryFileAndNewNoteLandsOnCursor$|^TestMemoriesPanelListHitsCoverLabelAndPreview$|^TestMemoriesPanelResetHitsCoverLabelAndDesc$|^TestMemoriesPanelDiscardHitsChooseTheRowTheyName$|^TestMemoriesPanelDiscardUnknownActionLeavesTheQuestionOpen$|^TestMemoriesPanelFieldClickPlacesCaret$|^TestMemoriesPanelSaveRefreshesTheDetailFacts$|^TestMemoriesPanelMessagesBelongToTheScreenThatSetThem$|^TestMemoriesPanelNeedsInteractiveTerminalWhenNotViewport$|^TestMemoriesPanelClickAfterScrollResolvesVisibleRow$|^TestMemoriesPanelClickOnTailStaysExactWhenScrolled$' -count=1 -v > /tmp/mem_panel_red.log 2>&1; echo "exit=$?"; grep -c '^--- FAIL:' /tmp/mem_panel_red.log; grep -c 'no tests to run' /tmp/mem_panel_red.log
```
期望：`exit=1`，`--- FAIL:` = `14`，`no tests to run` = `0`，**编译通过**（不是 `build failed`），14 条全是断言失败：12 个新测试各自失败（原文见评审记录）+ `TestMemoriesPanelClickAfterScrollResolvesVisibleRow` / `TestMemoriesPanelClickOnTailStaysExactWhenScrolled` 在 `memoryPanelClickFixture` 的 `should have 60 item(s), but has 50` 处失败。若出现 `build failed` 或失败数不是 14 → STOP 5。

### Step 2: `chat_slash.go` 的 `ListMemoryFiles` 改为全量分页、最新在前（F24 数据侧）

一个 EDIT 块，只改 `pkg/tui/chat_slash.go`（替换 `ListMemoryFiles` 并新增 `listAllMemoryFiles`）：

<!-- EDIT pkg/tui/chat_slash.go -->
Find:
```go
func (s *ChatSession) ListMemoryFiles(scope string) (memory.FilePage, error) {
	fileScope, err := s.memoryFileScope(scope)
	if err != nil {
		return memory.FilePage{}, err
	}
	return memoryFileService.List(fileScope, memory.FileListQuery{Page: 1, PageSize: memory.MemoryListMaxPage})
}
```
Replace:
```go
// ListMemoryFiles answers the scope's whole listing, newest updated first: the
// panel reads it as one list, so a scope holding more files than one page is
// still served whole — the tab count and the rows come from the same answer,
// and a file the count includes is never missing from the rows.
func (s *ChatSession) ListMemoryFiles(scope string) (memory.FilePage, error) {
	fileScope, err := s.memoryFileScope(scope)
	if err != nil {
		return memory.FilePage{}, err
	}
	return listAllMemoryFiles(memoryFileService, fileScope)
}

// listAllMemoryFiles reads a scope's listing page by page until every row the
// listing counts has been read. It stops when the listing serves a page other
// than the one asked for (the scope shrank under the walk), when a page names
// no row, or when the rows read meet the count the listing reported — so the
// loop cannot run on forever against a changing directory.
func listAllMemoryFiles(svc memory.FileService, fileScope memory.FileScope) (memory.FilePage, error) {
	all := memory.FilePage{Page: 1}
	for page := 1; ; page++ {
		answer, err := svc.List(fileScope, memory.FileListQuery{
			Page:     page,
			PageSize: memory.MemoryListMaxPage,
			Sort:     "updated",
			Desc:     true,
		})
		if err != nil {
			return memory.FilePage{}, err
		}
		if len(answer.Files) == 0 || answer.Page != page {
			break
		}
		all.Files = append(all.Files, answer.Files...)
		all.Total = answer.Total
		if len(all.Files) >= answer.Total {
			break
		}
	}
	all.PageSize = len(all.Files)
	return all, nil
}
```

**本步结束后累计补丁块数 = 3**。

**Verify**：
```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestChatSessionListMemoryFilesServesEveryPageNewestFirst$|^TestChatSession' -count=1 -v > /tmp/mem_panel_step2.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/mem_panel_step2.log; grep -c '^--- FAIL:' /tmp/mem_panel_step2.log; grep -c 'no tests to run' /tmp/mem_panel_step2.log
```
期望：`exit=0`，`--- PASS:` 恰 `11`（`TestChatSessionListMemoryFilesServesEveryPageNewestFirst` + 10 个既有 `TestChatSession*`），`--- FAIL:` `0`，`no tests to run` `0`。此时面板侧测试仍红（`fakeMemoryLibrary` 还没跟着会话走全量分页）——预期，下一步处理。

### Step 3: 测试夹具对齐（修正 fake，非放宽断言）

一个 EDIT 块，只改 `pkg/tui/memory_panel_test.go` 的 `fakeMemoryLibrary.ListMemoryFiles`：让它镜像 `ChatSession.ListMemoryFiles` 全量分页（调用 Step 2 的 `listAllMemoryFiles`）。**这是修正测试夹具自身，不是放宽任何缺陷断言**（既有 `memoryPanelClickFixture` 断言、11 个既有测试的断言一字未动）。

<!-- EDIT pkg/tui/memory_panel_test.go -->
Find:
```go
func (f *fakeMemoryLibrary) ListMemoryFiles(scope string) (memory.FilePage, error) {
	fileScope, err := f.scope(scope)
	if err != nil {
		return memory.FilePage{}, err
	}
	return memory.FileService{}.List(fileScope, memory.FileListQuery{Page: 1, PageSize: memory.MemoryListMaxPage})
}
```
Replace:
```go
// ListMemoryFiles mirrors the session's own answer: every page of the scope's
// listing, newest updated first, the way ChatSession serves it.
func (f *fakeMemoryLibrary) ListMemoryFiles(scope string) (memory.FilePage, error) {
	fileScope, err := f.scope(scope)
	if err != nil {
		return memory.FilePage{}, err
	}
	return listAllMemoryFiles(memory.FileService{}, fileScope)
}
```

**本步结束后累计补丁块数 = 4**。

**Verify**：
```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestMemoriesPanelClickAfterScrollResolvesVisibleRow$|^TestMemoriesPanelClickOnTailStaysExactWhenScrolled$' -count=1 -v > /tmp/mem_panel_step3.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/mem_panel_step3.log; grep -c '^--- FAIL:' /tmp/mem_panel_step3.log; grep -c 'no tests to run' /tmp/mem_panel_step3.log
```
期望：`exit=0`，`--- PASS:` 恰 `2`，`--- FAIL:` `0`，`no tests to run` `0`（`memoryPanelClickFixture` 的 60 条断言与两个 scroll-click 既有测试转绿）。`TestMemoriesPanelListServesEveryFileAndNewNoteLandsOnCursor` 此时仍红在 `m.indexOfFile("notes/not-in-the-listing.md") == -1` 那条断言（实测 `expected: -1 actual: 0`——`indexOfFile` 的修改在 Step 4 块 7）——预期。其余新测试（F22/F26/F31/F32）仍红——预期，Step 4 处理。

### Step 4: `memory_panel.go` 的 F22/F24-光标/F26/F31/F32 修复

15 个 EDIT 块，全部只改 `pkg/tui/memory_panel.go`，按下面顺序应用（每块的 FIND 在其前序块之后仍恰好 1 次）：

**块 5 — F31 非 viewport 守卫**（`SelectMemoryLibrary` 第一行）：

<!-- EDIT pkg/tui/memory_panel.go -->
Find:
```go
func (s *rawSelector) SelectMemoryLibrary(lib MemoryLibrary) error {
	release, err := s.acquireComposerInput()
```
Replace:
```go
func (s *rawSelector) SelectMemoryLibrary(lib MemoryLibrary) error {
	if s.renderer != nil && !s.renderer.IsViewportMode() {
		// A renderer that is not painting the viewport draws no panel: the loop
		// would sit on the keyboard with nothing on screen, taking keys for a
		// list the person cannot see.
		return fmt.Errorf("/memories needs an interactive terminal to open its panel")
	}
	release, err := s.acquireComposerInput()
```

**块 6 — F22 + F26/F32 标题编辑**（`newNoteKey` 整函数：rune 切片 + ←/→/Home/End + 编辑键清 `errMsg`）：

<!-- EDIT pkg/tui/memory_panel.go -->
Find:
```go
func (m *memoryPanel) newNoteKey(key parsedKey) bool {
	switch key.kind {
	case rawKeyEscape, rawKeyCtrlC:
		m.screen = memoryScreenList
	case rawKeyEnter:
		if strings.TrimSpace(m.noteTitle) == "" {
			m.errMsg = "Enter a title."
			return false
		}
		m.errMsg = ""
		m.openEditor("")
	case rawKeyBackspace:
		runes := []rune(m.noteTitle)
		if m.caret > 0 {
			m.noteTitle = string(runes[:m.caret-1]) + string(runes[m.caret:])
			m.caret--
		}
	case rawKeyDelete:
		runes := []rune(m.noteTitle)
		if m.caret < len(runes) {
			m.noteTitle = string(runes[:m.caret]) + string(runes[m.caret+1:])
		}
	case rawKeyPaste:
		text := strings.ReplaceAll(key.text, "\n", " ")
		m.noteTitle = m.noteTitle[:m.caret] + text + m.noteTitle[m.caret:]
		m.caret += len([]rune(text))
	case rawKeyRune:
		m.noteTitle = m.noteTitle[:m.caret] + string(key.r) + m.noteTitle[m.caret:]
		m.caret++
	case rawKeySpace:
		m.noteTitle = m.noteTitle[:m.caret] + " " + m.noteTitle[m.caret:]
		m.caret++
	}
	return false
}
```
Replace:
```go
// newNoteKey runs one key through the new-note form: the title is text, so
// every edit and every caret move counts runes the way the editor counts them,
// and typing again drops the refusal the last Enter earned.
func (m *memoryPanel) newNoteKey(key parsedKey) bool {
	switch key.kind {
	case rawKeyEscape, rawKeyCtrlC:
		m.screen = memoryScreenList
	case rawKeyEnter:
		if strings.TrimSpace(m.noteTitle) == "" {
			m.errMsg = "Enter a title."
			return false
		}
		m.errMsg = ""
		m.openEditor("")
	case rawKeyBackspace:
		m.errMsg = ""
		runes := []rune(m.noteTitle)
		if m.caret > 0 {
			m.noteTitle = string(runes[:m.caret-1]) + string(runes[m.caret:])
			m.caret--
		}
	case rawKeyDelete:
		m.errMsg = ""
		runes := []rune(m.noteTitle)
		if m.caret < len(runes) {
			m.noteTitle = string(runes[:m.caret]) + string(runes[m.caret+1:])
		}
	case rawKeyLeft:
		m.errMsg = ""
		if m.caret > 0 {
			m.caret--
		}
	case rawKeyRight:
		m.errMsg = ""
		if m.caret < len([]rune(m.noteTitle)) {
			m.caret++
		}
	case rawKeyHome:
		m.errMsg = ""
		m.caret = 0
	case rawKeyEnd:
		m.errMsg = ""
		m.caret = len([]rune(m.noteTitle))
	case rawKeyPaste:
		m.errMsg = ""
		text := strings.ReplaceAll(key.text, "\n", " ")
		runes := []rune(m.noteTitle)
		m.noteTitle = string(runes[:m.caret]) + text + string(runes[m.caret:])
		m.caret += len([]rune(text))
	case rawKeyRune:
		m.errMsg = ""
		runes := []rune(m.noteTitle)
		m.noteTitle = string(runes[:m.caret]) + string(key.r) + string(runes[m.caret:])
		m.caret++
	case rawKeySpace:
		m.errMsg = ""
		runes := []rune(m.noteTitle)
		m.noteTitle = string(runes[:m.caret]) + " " + string(runes[m.caret:])
		m.caret++
	}
	return false
}
```

**块 7 — F24 `indexOfFile` 未命中返回 -1**：

<!-- EDIT pkg/tui/memory_panel.go -->
Find:
```go
func (m *memoryPanel) indexOfFile(rel string) int {
	for i, row := range m.files[m.tab] {
		if row.Path == rel {
			return i
		}
	}
	return 0
}
```
Replace:
```go
func (m *memoryPanel) indexOfFile(rel string) int {
	for i, row := range m.files[m.tab] {
		if row.Path == rel {
			return i
		}
	}
	return -1
}
```

**块 8 — F24/F32 `saveEditor`**（两处写入成功后先清 `m.errMsg` 再 `m.refresh()`；未命中 `clampCursor()`；保存已有文件只在刷新无错且命中时设 `notice` 并用刷新后的 `FileRow` 开详情，否则回列表保留刷新错误）：

<!-- EDIT pkg/tui/memory_panel.go -->
Find:
```go
// saveEditor stores the editor's text: an existing file writes in place, a
// new note takes the shared service's stamped path first. A refusal keeps the
// editor and shows the reason inline.
func (m *memoryPanel) saveEditor() {
	content := []byte(string(m.value))
	if m.editingRel == "" {
		if strings.TrimSpace(string(content)) == "" {
			m.errMsg = "Write some content."
			return
		}
		rel, err := m.lib.NewMemoryNoteRelPath(m.scope(), m.noteTitle)
		if err != nil {
			m.errMsg = err.Error()
			return
		}
		if err := m.lib.WriteMemoryFile(m.scope(), rel, content); err != nil {
			m.errMsg = err.Error()
			return
		}
		m.refresh()
		m.screen = memoryScreenList
		m.notice = "Saved " + rel
		m.cursor = m.indexOfFile(rel)
		m.value, m.caret = nil, 0
		return
	}
	if err := m.lib.WriteMemoryFile(m.scope(), m.editingRel, content); err != nil {
		m.errMsg = err.Error()
		return
	}
	m.refresh()
	m.notice = "Saved " + m.editingRel
	m.openDetail(m.row)
}
```
Replace:
```go
// saveEditor stores the editor's text: an existing file writes in place, a
// new note takes the shared service's stamped path first. A refusal keeps the
// editor and shows the reason inline, and a save that follows one drops that
// reason. After a save the panel shows what the refreshed listing says about
// the file, never the facts read before the write: a listing that cannot name
// the saved file sends the panel back to the list with the listing's own
// refusal instead of standing the old facts up as the file's.
func (m *memoryPanel) saveEditor() {
	content := []byte(string(m.value))
	if m.editingRel == "" {
		if strings.TrimSpace(string(content)) == "" {
			m.errMsg = "Write some content."
			return
		}
		rel, err := m.lib.NewMemoryNoteRelPath(m.scope(), m.noteTitle)
		if err != nil {
			m.errMsg = err.Error()
			return
		}
		if err := m.lib.WriteMemoryFile(m.scope(), rel, content); err != nil {
			m.errMsg = err.Error()
			return
		}
		m.errMsg = ""
		m.refresh()
		m.screen = memoryScreenList
		// The write landed, so the banner stands; a refresh that failed has
		// its own error outrank it on screen (panelMessages).
		m.notice = "Saved " + rel
		if idx := m.indexOfFile(rel); m.errMsg == "" && idx >= 0 {
			m.cursor = idx
		} else {
			m.clampCursor()
		}
		m.value, m.caret = nil, 0
		return
	}
	if err := m.lib.WriteMemoryFile(m.scope(), m.editingRel, content); err != nil {
		m.errMsg = err.Error()
		return
	}
	m.errMsg = ""
	m.refresh()
	if idx := m.indexOfFile(m.editingRel); m.errMsg == "" && idx >= 0 {
		m.notice = "Saved " + m.editingRel
		m.openDetail(m.files[m.tab][idx])
		return
	}
	// The refreshed listing cannot name the saved file (a listing that failed
	// left the old rows standing): go back to the list with the listing's own
	// refusal instead of showing the facts read before the write as the
	// file's now.
	m.screen = memoryScreenList
	m.clampCursor()
}
```

**块 9 — F32 `activateListRow` 进屏清两条消息**：

<!-- EDIT pkg/tui/memory_panel.go -->
Find:
```go
func (m *memoryPanel) activateListRow(index int) {
	files := m.files[m.tab]
```
Replace:
```go
func (m *memoryPanel) activateListRow(index int) {
	m.notice, m.errMsg = "", ""
	files := m.files[m.tab]
```

**块 10 — F32 `switchTab` 清两条消息**：

<!-- EDIT pkg/tui/memory_panel.go -->
Find:
```go
func (m *memoryPanel) switchTab() {
	m.tab = (m.tab + 1) % len(memoryTabScopes)
	m.cursor = 0
}
```
Replace:
```go
func (m *memoryPanel) switchTab() {
	m.tab = (m.tab + 1) % len(memoryTabScopes)
	m.cursor = 0
	m.notice, m.errMsg = "", ""
}
```

**块 11 — F32 `panelMessages` 错误优先**：

<!-- EDIT pkg/tui/memory_panel.go -->
Find:
```go
// panelMessages is the notice and error line every screen opens its body
// with: what just happened, or what went wrong, above the screen's own rows.
func (m *memoryPanel) panelMessages(b *panelBuilder) {
	if m.notice != "" {
		b.text(panelIndent, m.notice, &panelOKStyle)
	}
	if m.errMsg != "" {
		b.text(panelIndent, m.errMsg, &panelFailStyle)
	}
}
```
Replace:
```go
// panelMessages is the notice and error line every screen opens its body
// with: what just happened, or what went wrong, above the screen's own rows.
// An error outranks a notice: the one line answers the screen's last action,
// never two contradictory answers at once.
func (m *memoryPanel) panelMessages(b *panelBuilder) {
	if m.errMsg != "" {
		b.text(panelIndent, m.errMsg, &panelFailStyle)
		return
	}
	if m.notice != "" {
		b.text(panelIndent, m.notice, &panelOKStyle)
	}
}
```

**块 12 — F26 `placeClick` 先判字段点击**：

<!-- EDIT pkg/tui/memory_panel.go -->
Find:
```go
	width, rows := m.sel.panelWidth(), m.sel.panelRows()
	p := m.currentPanel()
	// The painted window: the panel paint path stores the laid-out body top
```
Replace:
```go
	width, rows := m.sel.panelWidth(), m.sel.panelRows()
	p := m.currentPanel()
	if m.placeFieldClick(p, line, col) {
		return
	}
	// The painted window: the panel paint path stores the laid-out body top
```

**块 13 — F26/Owner decisions 9 `placeClick` 去掉位移陪跑，改调 `memoryClickAction(p, ...)`**：

<!-- EDIT pkg/tui/memory_panel.go -->
Find:
```go
	follow := !trust && p.focusEnd > p.focusStart
	layout := p.layout(width, rows, top, follow)
	// The shift companion: a one-row window move tells the two hit kinds
	// apart (see memoryClickAction). Where the clamp has no room upward it
	// shifts down instead, and where the body fits at all every window is
	// the same and nothing moves.
	shift := 1
	if top >= layout.maxTop {
		shift = -1
	}
	shifted := p.layout(width, rows, top+shift, false).hits
	action := memoryClickAction(layout.hits, shifted, line, col, trust)
	if action == "" {
		return
	}
	m.fire(action)
	m.render()
}
```
Replace:
```go
	follow := !trust && p.focusEnd > p.focusStart
	layout := p.layout(width, rows, top, follow)
	action := memoryClickAction(p, layout.hits, line, col, trust)
	if action == "" {
		return
	}
	m.fire(action)
	m.render()
}
```

**块 14 — F26 新增 `placeFieldClick`**（插在 `placeClick` 与 `memoryClickAction` 之间）：

<!-- EDIT pkg/tui/memory_panel.go -->
Find:
```go
	m.fire(action)
	m.render()
}

// memoryClickAction is the action of the laid-out hit the click landed on, or
```
Replace:
```go
	m.fire(action)
	m.render()
}

// placeFieldClick moves the caret onto the cell a click on the open form's
// field bar landed on: the new-note title, or the editor line the field shows.
// It reports whether the click was on the bar at all.
func (m *memoryPanel) placeFieldClick(p slashPanel, line, col int) bool {
	if p.field == nil || !m.sel.onFieldBar(p, line) {
		return false
	}
	idx := caretIndexForClick(p.field.text, p.field.textCol(), col)
	switch m.screen {
	case memoryScreenNewNote:
		m.caret = idx
	case memoryScreenEditor:
		m.caret = multilineLineStart(m.value, m.caret) + idx
	default:
		return false
	}
	return true
}

// memoryClickAction is the action of the laid-out hit the click landed on, or
```

**块 15 — F26/Owner decisions 9 `memoryClickAction` 按 `p.hits` 分 body/tail**：

<!-- EDIT pkg/tui/memory_panel.go -->
Find:
```go
// memoryClickAction is the action of the laid-out hit the click landed on, or
// "" when the cell shows no hit or shows only a body hit the window does not
// vouch for.
//
// Two facts decide it. First, the window: a body hit is only the row the
// paint showed at that line when the window it was resolved against is the
// painted one (trust); on an unknown window a body hit is refused rather
// than guessed. Second, the overlap: panelHitsAt drops the hits the scroll
// took out above the window but not those left below it, so a body row the
// window no longer shows can leave a stale hit beside a tail hit on the same
// laid-out line — and the paint drew the tail row there. A tail hit keeps
// its line under a one-row window shift while a body hit moves with the
// window, so when candidates disagree, the hit that survives the shift is
// the one on screen and wins.
func memoryClickAction(painted, shifted []panelHit, line, col int, trust bool) string {
	var first, stable panelHit
	var hasFirst, hasStable bool
	for _, hit := range painted {
		if hit.line != line || col < hit.col || col >= hit.col+hit.width {
			continue
		}
		if !hasFirst {
			first, hasFirst = hit, true
		}
		for _, moved := range shifted {
			if moved.line == line && moved.action == hit.action && col >= moved.col && col < moved.col+moved.width {
				stable, hasStable = hit, true
				break
			}
		}
	}
	if hasStable {
		return stable.action
	}
	if hasFirst && trust {
		return first.action
	}
	return ""
}
```
Replace:
```go
// memoryClickAction is the action of the laid-out hit the click landed on, or
// "" when the cell shows no hit or shows only a body hit the window does not
// vouch for.
//
// Two facts decide it. First, the kind: a hit the panel marks past its body is
// on the fixed tail, whose laid-out lines do not depend on the window, so it
// always fires. Second, the window: a body hit is only the row the paint
// showed at that line when the window it was resolved against is the painted
// one (trust); on an unknown window a body hit is refused rather than
// guessed. When a body hit and a tail hit cover the same cell, the tail hit
// is the row the paint drew there and wins — inside a trusted window a body
// row cannot reach a tail line.
func memoryClickAction(p slashPanel, placed []panelHit, line, col int, trust bool) string {
	tail := make(map[string]bool)
	for _, hit := range p.hits {
		if hit.line >= len(p.body) {
			tail[hit.action] = true
		}
	}
	body := ""
	for _, hit := range placed {
		if hit.line != line || col < hit.col || col >= hit.col+hit.width {
			continue
		}
		if tail[hit.action] {
			return hit.action
		}
		if body == "" {
			body = hit.action
		}
	}
	if trust {
		return body
	}
	return ""
}
```

**块 16 — F26 `fire` 的 `discard` 分支收紧为 keep/discard 两个 arg**：

<!-- EDIT pkg/tui/memory_panel.go -->
Find:
```go
	case "discard":
		if arg == "keep" {
			m.screen = memoryScreenEditor
		} else {
			m.confirmCursor = 1
			m.value, m.caret = nil, 0
			if m.editingRel != "" {
				m.screen = memoryScreenDetail
			} else {
				m.screen = memoryScreenNewNote
			}
		}
```
Replace:
```go
	case "discard":
		switch arg {
		case "keep":
			m.screen = memoryScreenEditor
		case "discard":
			m.confirmCursor = 1
			m.value, m.caret = nil, 0
			if m.editingRel != "" {
				m.screen = memoryScreenDetail
			} else {
				m.screen = memoryScreenNewNote
			}
		}
```

**块 17 — F26 `listPanel` 行循环：label 行与 preview 行都登记 `open:i`**：

<!-- EDIT pkg/tui/memory_panel.go -->
Find:
```go
			b.addSelectable(selected, line)
			if row.Preview != "" {
				b.text(panelIndent, row.Preview, &panelHintStyle)
				if selected {
					b.focusEnd = len(b.body)
				}
			}
			b.hit(0, 4096, "open:"+strconv.Itoa(i))
```
Replace:
```go
			b.addSelectable(selected, line)
			b.hit(0, 4096, "open:"+strconv.Itoa(i))
			if row.Preview != "" {
				b.text(panelIndent, row.Preview, &panelHintStyle)
				b.hit(0, 4096, "open:"+strconv.Itoa(i))
				if selected {
					b.focusEnd = len(b.body)
				}
			}
```

**块 18 — F26 `resetPanel` 选项：label 行与 desc 行都登记 `reset-choose:i`**：

<!-- EDIT pkg/tui/memory_panel.go -->
Find:
```go
		line := panelLine{col: option.label, colWidth: displayLineWidth(option.label)}
		b.addSelectable(selected, line)
		b.text(panelIndent, option.desc, &panelHintStyle)
		if selected {
			b.focusEnd = len(b.body)
		}
		b.hit(0, 4096, "reset-choose:"+strconv.Itoa(i))
```
Replace:
```go
		line := panelLine{col: option.label, colWidth: displayLineWidth(option.label)}
		b.addSelectable(selected, line)
		b.hit(0, 4096, "reset-choose:"+strconv.Itoa(i))
		b.text(panelIndent, option.desc, &panelHintStyle)
		b.hit(0, 4096, "reset-choose:"+strconv.Itoa(i))
		if selected {
			b.focusEnd = len(b.body)
		}
```

**块 19 — F26 `discardPanel` 两行各登记自己的命中**：

<!-- EDIT pkg/tui/memory_panel.go -->
Find:
```go
	b.addSelectable(m.confirmCursor == 0, panelLine{text: "Keep editing"})
	b.addSelectable(m.confirmCursor == 1, panelLine{text: "Discard changes"})
	b.hint("enter to choose esc to keep editing")
```
Replace:
```go
	b.addSelectable(m.confirmCursor == 0, panelLine{text: "Keep editing"})
	b.hit(0, 4096, "discard:keep")
	b.addSelectable(m.confirmCursor == 1, panelLine{text: "Discard changes"})
	b.hit(0, 4096, "discard:discard")
	b.hint("enter to choose esc to keep editing")
```

**本步结束后累计补丁块数 = 19**（全量回放）。

**Verify**（全绿）：
1. 焦点（`Commands you will need` 第 1 条）：`exit=0`，`grep -c '^--- PASS:'` = `12`，`grep -c '^--- FAIL:'` = `0`，`grep -c 'no tests to run'` = `0`，12 个测试名逐条 `--- PASS:`：`TestMemoriesPanelNewNoteTitleEditsAndMovesByRune`、`TestMemoriesPanelNewNoteTitleTypingClearsRefusal`、`TestChatSessionListMemoryFilesServesEveryPageNewestFirst`、`TestMemoriesPanelListServesEveryFileAndNewNoteLandsOnCursor`、`TestMemoriesPanelListHitsCoverLabelAndPreview`、`TestMemoriesPanelResetHitsCoverLabelAndDesc`、`TestMemoriesPanelDiscardHitsChooseTheRowTheyName`、`TestMemoriesPanelDiscardUnknownActionLeavesTheQuestionOpen`、`TestMemoriesPanelFieldClickPlacesCaret`、`TestMemoriesPanelSaveRefreshesTheDetailFacts`、`TestMemoriesPanelMessagesBelongToTheScreenThatSetThem`、`TestMemoriesPanelNeedsInteractiveTerminalWhenNotViewport`。
2. 回归（第 3 条）：`exit=0`，`--- PASS:` = `35`（23 个既有 + 12 个新），`--- FAIL:` = `0`，`no tests to run` = `0`。
3. `gofmt -l pkg/tui/memory_panel.go pkg/tui/memory_panel_test.go pkg/tui/chat_slash.go` → 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` → exit 0。
4. 架构门禁（第 4 条，先做 `cp -R "${MAIN_CHECKOUT}/pkg/gateway/dist/." pkg/gateway/dist/`）→ `ok github.com/forebrain-harness/forebrain-harness/pkg/architecture`。

## Test plan

新增 12 个测试（全部追加在 `pkg/tui/memory_panel_test.go`，参照该文件既有的 `memoryPanelWithLibrary` + `newFakeMemoryLibrary` + `writeMemoryTestFile` 夹具与 `memory_panel_test.go:501` 的真 `ChatSession` 夹具模式）：

| 测试 | 覆盖 |
|---|---|
| `TestMemoriesPanelNewNoteTitleEditsAndMovesByRune`（新） | F22 缺陷回归：中文标题 `'部''署'` 得 `"部署"`（修复前 `"\xe9署\x83\xa8"`）；← 移光标后中间插 `'中'` 得 `"部中署"`；Home/End 跳转；粘贴 `"终\n"`（换行变空格）得 `"「部中署终 "`；Backspace/→ 边界。 |
| `TestMemoriesPanelNewNoteTitleTypingClearsRefusal`（新） | F32 正常/边界：空标题 Enter 设 `"Enter a title."` 并留在表单；再打一个字符后 `errMsg` 清空。 |
| `TestChatSessionListMemoryFilesServesEveryPageNewestFirst`（新） | F24 缺陷回归 + 真实会话实现：真 state + `ChatSession` + 真项目记忆根、60 个文件（`os.Chtimes` 逐分钟递增定序）；`session.ListMemoryFiles("project")` 返回 `Total=60`、`len(Files)=60`（修复前 50）、路径无重复、最新（`n-59`）在前、最旧（`n-00`）在后、两页的行都带 `Preview`（`Files[0].Preview=="body 59"`、`Files[50].Preview=="body 9"`）。 |
| `TestMemoriesPanelListServesEveryFileAndNewNoteLandsOnCursor`（新） | F24 面板侧 + 光标：60 文件（过去时间）→ `len(m.files[0])=60`、`counts[0]=60`、最新在前、`indexOfFile("不存在")==-1`（修复前 0）；随后从编辑器保存新笔记（fake 记录路径）→ `screen==list`、`notice=="Saved "+rel`、`cursor==0` 且 `files[0][0].Path==rel`（最新在前，光标落在新笔记上）、`counts[0]==61`。 |
| `TestMemoriesPanelListHitsCoverLabelAndPreview`（新） | F26 缺陷回归：每个文件行的 `open:i` 命中在 label 行（`p.body[hits[0]].col` 含 `memoryShortPath`）与 preview 行（`p.body[hits[1]].text == row.Preview`）各一条；空内容文件只有 label 一条；`m.fire("open:0")` 打开对应文件详情。修复前 label 行不是命中行。 |
| `TestMemoriesPanelResetHitsCoverLabelAndDesc`（新） | F26 缺陷回归：三个 reset 选项各两条 `reset-choose:i` 命中（label 行含 label、desc 行等于 desc）；`m.fire("reset-choose:1")` 只重置 global（`lib.resets==["global"]`）、回列表、`notice=="Global memory reset."`、项目文件仍在。修复前每个选项只有 1 条命中。 |
| `TestMemoriesPanelDiscardHitsChooseTheRowTheyName`（新） | F26 缺陷回归：dirty 编辑器 Esc 进 discard；`discardPanel` 两行文本 + `discard:keep` 在行 0、`discard:discard` 在行 1（修复前两个命中都不存在）；`fire("discard:keep")` 回编辑器且草稿 `"before-x"` 仍在；再 Esc 进 discard 后 `fire("discard:discard")` 回 detail 且 `value` 清空。 |
| `TestMemoriesPanelDiscardUnknownActionLeavesTheQuestionOpen`（新） | F26 边界：`fire("discard:elsewhere")` 不换屏、不动 `confirmCursor`、不清草稿（修复前走 else 丢弃并把屏切到 detail）。 |
| `TestMemoriesPanelFieldClickPlacesCaret`（新） | F26 缺陷回归：`setForcedTermSize(120,40)` + viewport renderer 绑到 `m.sel`；新笔记标题 `"部署计划"` 点第 2 个 rune 的 cell → `caret==1`，点首格 → `caret==0`；编辑器 `value="alpha\nbeta\ngamma"` `caret=16`（字段画 `"gamma"`），点行首+3 → `caret==11+3`，点文本之后 → `caret==16`（`multilineLineEnd`）。修复前点击不改 `caret`。 |
| `TestMemoriesPanelSaveRefreshesTheDetailFacts`（新） | F32 缺陷回归：`MEMORY.md` 内容 `"before"`、mtime 设 2 小时前 → 详情 `SizeBytes=6`、`UpdatedAt=old`；编辑成 `"before and after"` 保存 → 仍停 detail、`notice=="Saved MEMORY.md"`、`m.row.SizeBytes==16`（修复前 6）、`content=="before and after"`、`m.row.UpdatedAt > old`。**第二段（刷新失败路径）**：`failingListLibrary`（`ListMemoryFiles` 返回 `"listing unavailable"`）下保存 `"before and after"` → `screen==list`（修复前 `detail`）、`errMsg=="listing unavailable"`（修复前 `""`）、`notice==""`（修复前 `"Saved MEMORY.md"`）、`m.row.SizeBytes==6`（旧事实不被当成现在的文件）。 |
| `TestMemoriesPanelMessagesBelongToTheScreenThatSetThem`（新） | F32 缺陷回归 + 边界：设 `notice="Saved MEMORY.md"` 后 `activateListRow(indexOfFile("notes/one.md"))` → detail 且 `notice==""`（修复前残留）；设 `notice` 后 `switchTab()` → `notice==""` 且 `cursor==0`；同时设 `notice` 与 `errMsg` 时 `panelMessages(b)` 只画 1 行（`"file not found"`，修复前 2 行）。**第二段（保存后的错误清理）**：新笔记空内容 `saveEditor()` 得 `errMsg=="Write some content."` 并留在 new-note 屏；填 `"ok"` 再 `saveEditor()` → `screen==list`、`errMsg==""`（修复前仍挂 `"Write some content."`）、`notice=="Saved "+rel`、`cursor==0` 指向该新笔记、`panelMessages` 只画那一行 `"Saved "+rel`（修复前被旧错误盖掉）。 |
| `TestMemoriesPanelNeedsInteractiveTerminalWhenNotViewport`（新） | F31 缺陷回归：`newRawSelector(已关闭的 pipe, NewRenderer(...))`（viewportMode=false）调 `SelectMemoryLibrary` → 立即返回错误，文案恰为 `"/memories needs an interactive terminal to open its panel"`（修复前返回 `"read |0: file already closed"`：读循环真的跑进去了），且记忆文件/`lib.resets` 未被改动。 |

修改的既有测试/夹具：`memoryPanelClickFixture`（断言 50 → 60 并更新注释）；`fakeMemoryLibrary.ListMemoryFiles`（改调 `listAllMemoryFiles`，镜像会话实现）。其余 11 个既有 `TestMemoriesPanel*`、2 个 `TestSlashPanel*`、10 个既有 `TestChatSession*` 断言不动，作为回归。

回归命令（`Commands you will need` 第 3 条）：`-run '^TestMemoriesPanel|^TestChatSession|^TestSlashPanel'` → 35 PASS / 0 FAIL（既有 23 + 新 12）；另跑 `./pkg/architecture` 门禁。

## Done criteria

每条都在 worktree 根、路径限定、作者已在 `/tmp` 树实跑核过：

- [ ] `gofmt -l pkg/tui/memory_panel.go pkg/tui/memory_panel_test.go pkg/tui/chat_slash.go` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` exit 0。
- [ ] 焦点（`Commands you will need` 第 1 条）→ `exit=0`，`grep -c '^--- PASS:' /tmp/mem_panel_focus.log` = `12`，`grep -c '^--- FAIL:'` = `0`，`grep -c 'no tests to run'` = `0`，且 12 个测试名各有一行 `--- PASS:`。
- [ ] 回归（第 3 条）→ `exit=0`，`grep -c '^--- PASS:' /tmp/mem_panel_regress.log` = `35`，`grep -c '^--- FAIL:'` = `0`，`grep -c 'no tests to run'` = `0`。
- [ ] 架构门禁（第 4 条，先 `cp -R "${MAIN_CHECKOUT}/pkg/gateway/dist/." pkg/gateway/dist/`）→ `ok \tgithub.com/forebrain-harness/forebrain-harness/pkg/architecture`。
- [ ] `grep -c 'func listAllMemoryFiles' pkg/tui/chat_slash.go` = `1`；`grep -c 'return listAllMemoryFiles(memoryFileService, fileScope)' pkg/tui/chat_slash.go` = `1`；`grep -c 'Page: 1, PageSize: memory.MemoryListMaxPage' pkg/tui/chat_slash.go` = `0`；`grep -c 'return listAllMemoryFiles(memory.FileService{}, fileScope)' pkg/tui/memory_panel_test.go` = `1`。
- [ ] `grep -c 'm.noteTitle\[:m.caret\]' pkg/tui/memory_panel.go` = `0`；`grep -c '^\treturn 0$' pkg/tui/memory_panel.go` = `0`；`grep -c 'm.openDetail(m.row)' pkg/tui/memory_panel.go` = `0`；`grep -c 'm.cursor = m.indexOfFile(rel)' pkg/tui/memory_panel.go` = `0`；`grep -c 'discard:keep' pkg/tui/memory_panel.go` = `1`；`grep -c 'discard:discard' pkg/tui/memory_panel.go` = `1`；`grep -c 'placeFieldClick' pkg/tui/memory_panel.go` = `3`（`placeClick` 里的调用 + `placeFieldClick` 的注释首行与定义行）；`grep -c 'IsViewportMode' pkg/tui/memory_panel.go` = `1`；`grep -cF 'func memoryClickAction(p slashPanel, placed []panelHit, line, col int, trust bool) string' pkg/tui/memory_panel.go` = `1`（`-F` 固定串，避免 `[]` 被 grep 当括号表达式）；`grep -c 'shifted' pkg/tui/memory_panel.go` = `0`。
- [ ] `editorPanel` 未改（函数块逐字比对）——下方 `Done criteria` 代码块第 5 条 → 两侧抽取行数相等（实测 `36`）且 `editorPanel_same=0`（同一行里的 `cmp -s` 逐字节相同；行数 < 20 也算红，避免两边都抽空而假绿）。
- [ ] 越界检查（允许清单过滤后必须为空）——下方 `Done criteria` 代码块第 6/6b 条这两条命令都必须是 `0`：`git diff --name-only 7d193fea` 减去允许清单后 0 行；`git ls-files --others --exclude-standard -- pkg frontend editors` 0 个（未新建源文件）。允许项只有三类：本计划 In scope 的 3 个文件；主树预存的 Excerpt 修复（`pkg/memory/recall.go`、`pkg/memory/recall_test.go`、`pkg/tui/recall_panel.go`、`pkg/tui/recall_panel_test.go`、`frontend/src/lib/memoryRecall.ts`、`frontend/src/components/chat/MemoryRecallPopover.test.ts`）；`plans/README.md` 与计划 617 的 `pkg/tui/render.go`。**其它任何被跟踪路径被改动都判红**（含 `pkg/tui/chat_slash_test.go`、`pkg/memory/files.go`、`pkg/gateway/**`、`frontend/**` 与 `editors/**` 的其它文件、`pkg/architecture/**`、`plans/616-*.md` 若已被跟踪）。命令比的是 `git diff --name-only 7d193fea`（工作区对基线提交），所以**未提交与已提交两种状态都判同一份结果**，不另设已提交分支。未跟踪文件 `git diff` 看不见，故用第二条 `git ls-files --others` 命令覆盖；`plans/` 不在该命令的 pathspec 内（计划文件以未跟踪形式交付在 worktree 里，属正常），`pkg/gateway/dist/*` 已在 `.gitignore` 里会被 `--exclude-standard` 过滤掉。
- [ ] `git status --porcelain -- pkg/tui/memory_panel.go pkg/tui/memory_panel_test.go pkg/tui/chat_slash.go` 只列出这三个路径（提交后该范围为空）。
- [ ] 逻辑提交（Conventional Commits，`-s` + `Executed-by:` footer），未 push。

```bash
# 5) editorPanel 未改：从基线提交与当前工作区各抽出 editorPanel 函数块（到下一个顶层 func 之前），逐字节比对
git show 7d193fea:pkg/tui/memory_panel.go | awk '/^func \(m \*memoryPanel\) editorPanel\(\)/{f=1} f && /^func / && !/editorPanel\(\)/{exit} f' > /tmp/mem_panel_editorpanel_base.txt
awk '/^func \(m \*memoryPanel\) editorPanel\(\)/{f=1} f && /^func / && !/editorPanel\(\)/{exit} f' pkg/tui/memory_panel.go > /tmp/mem_panel_editorpanel_now.txt
wc -l < /tmp/mem_panel_editorpanel_base.txt; wc -l < /tmp/mem_panel_editorpanel_now.txt
if [ "$(wc -l < /tmp/mem_panel_editorpanel_now.txt)" -ge 20 ] \
  && cmp -s /tmp/mem_panel_editorpanel_base.txt /tmp/mem_panel_editorpanel_now.txt; then echo "editorPanel_same=0"; else echo "editorPanel_same=1"; fi

# 6) 越界检查：基线以来所有改动（已提交 + 未提交）减去允许清单，剩下的必须为空
git diff --name-only 7d193fea \
  | grep -v -E '^(pkg/tui/memory_panel\.go|pkg/tui/memory_panel_test\.go|pkg/tui/chat_slash\.go)$' \
  | grep -v -E '^(pkg/memory/recall\.go|pkg/memory/recall_test\.go|pkg/tui/recall_panel\.go|pkg/tui/recall_panel_test\.go|frontend/src/lib/memoryRecall\.ts|frontend/src/components/chat/MemoryRecallPopover\.test\.ts|plans/README\.md|pkg/tui/render\.go)$' \
  > /tmp/mem_panel_boundary.txt; wc -l < /tmp/mem_panel_boundary.txt; cat /tmp/mem_panel_boundary.txt
# 6b) 未跟踪的新建源文件（git diff 看不见它们）：必须 0 个
git ls-files --others --exclude-standard -- pkg frontend editors | wc -l
```

## STOP conditions

1. Step 0 的任一 grep 计数/内容与期望不符（尤其 `Current state` 摘录与三文件实际内容对不上，或任一步 FIND 块在目标文件里匹配次数不是 1）——内容漂移，停止并报告。
2. 契约符号不存在：`pkg/tui/channels.go` 的 `MemoryLibrary.ListMemoryFiles(scope string)`、`pkg/memory/files.go` 的 `FileListQuery{Sort, Desc}`/`MemoryListMaxPage`/`FilePage`、`pkg/tui/memory_panel.go` 的 `rawKeyLeft`/`rawKeyRight`/`rawKeyHome`/`rawKeyEnd`（`overlays.go:5099` 起）、`caretIndexForClick`、`multilineLineStart`、`multilineLineEnd`、`onFieldBar`、`panelField.textCol`、`IsViewportMode`、`sessionEnv`/`state.OpenStateForTest`/`memory.NewStore`。
3. 需要修改 Out of scope 文件才能让测试通过：尤其是 `pkg/tui/render.go`（例如给 `panelField` 加方法）、`pkg/tui/chat_slash_test.go`、`pkg/tui/channels.go` 的 `MemoryLibrary` 接口（加 page 参数）、`pkg/memory/files.go` 的排序/分页默认值、`pkg/tui/memory_panel.go` 的 `editorPanel`。
4. 架构门禁 `TestTestFilesCorrespondToProductionFiles` / `TestFileNamesHaveAtMostTwoUnderscores` / `fanOutBudgets` / 分层规则 / SQL 快照或 schema 迁移约束要求超出本计划契约（本计划不新建文件、不新增包级 import、不涉及 SQL/schema；若被要求改预算表或白名单，停下报告）。
5. Step 1 的红态不是测试失败（`build failed` / `no tests to run`），或失败测试名/数量不是那 14 条（12 个新测试 + 2 个既有 scroll click 测试）；或同一 Verify 修复一次后第二次仍失败 —— 停止并附两次完整输出。
6. 回归失败点落在非本计划改动的 peer 文件/包上（例如 617 正在改的 `pkg/tui/render.go`、624 正在改的 `pkg/tui/chat_slash_test.go`、625 正在改的 `pkg/tui/recall_panel_test.go`）——原样上报，不修、不回退、不绕过。
7. 若 `TestMemoriesPanelClickOnTailStaysExactWhenScrolled` / `TestMemoriesPanelClickAfterScrollResolvesVisibleRow` 在本计划 Step 4 后仍失败，或需要改它们的断言才能过——停止并报告（它们钉住的「未知窗口拒绝 body 命中 / tail 命中精确」是必须保持的既有契约，Owner decisions 9 的改法就是为它定的）。

## Maintenance notes

- **性能**：`ListMemoryFiles` 现在对 N 个文件发起 `ceil(N/50)` 次 `FileService.List`，每次 `List` 都 `WalkDir` 整个记忆根并给该页 ≤50 行读 `Preview`（每次 ~最多 32 KiB/行）；tab 切换/保存/reset 各一次 `refresh()` 会对两个 scope 各走一遍。对话层面这是用户手动动作（非热路径），典型 N 为几个到几十个文件 → 1 次 List；N>50 时多一次 WalkDir，可接受。若以后 N 很大，正确的收敛点是把 page 参数加到 `MemoryLibrary` 接口（改 `channels.go`，本计划不在 scope，见延后项）。`panelMessages`/命中登记只多出 O(1) 条命中。
- **资源/并发**：无新 goroutine、无锁、无文件句柄泄漏（`FileService.List` 关闭自己的文件）；`listAllMemoryFiles` 循环终止条件三选一必停（见 Owner decisions 2），目录在翻页期间增删不会死循环（`answer.Page != page` 或 `len(all.Files) >= Total` 必然触发）。`placeFieldClick` 只做整数计算。
- **健壮性**：`newNoteKey` 的 `m.caret` 不变式（`0 <= caret <= len([]rune(noteTitle))`）由各分支维持：`activateListRow` 进 New note 时 `caret=0`、`openEditor` 重置 `caret`、`discardKey` 清 `caret`；`rawKeyRight`/`rawKeyEnd` 夹到 `len([]rune)`。点击坐标越界（列超过字段文本宽度）由 `caretIndexForClick` 收到行尾，不 panic（`TestMemoriesPanelFieldClickPlacesCaret` 钉住）。`saveEditor` 刷新失败（列表里找不到保存的文件）回列表而不是拿旧 `m.row` 冒充。`errMsg` 优先保证同屏不会自相矛盾。
- **跨平台**：改动全在 `pkg/tui`（纯 Go、无 build tag、无路径假设）；测试里 `os.Chtimes` 在 Windows/macOS/Linux 都更新 mtime（`UpdatedAt` 来源），`filepath.Join` 在测试里拼接实际路径。`SelectMemoryLibrary` 的 `IsViewportMode()` 在 Windows 的 `canGateTerminalReads=false` 平台语义一致（只读渲染器状态）。
- **reviewer 必查点**：① `ListMemoryFiles` 只改 `chat_slash.go` 一处，面板不自己翻页、`MemoryLibrary` 接口没动；② 翻页终止条件三条且不重复追加被夹页的行；③ `saveEditor` 两处光标/详情分支没有用旧 `m.row`、也没有 `cursor = -1`；④ `openDetail` 没被改（保存后的 `Saved` 仍留在详情上），`activateListRow`/`switchTab` 才清 `notice`；⑤ 命中登记顺序（每行 `addSelectable`/`text` 后立刻 `b.hit`，`discardPanel` 两行各配一条）；⑥ `reset` 单击=立即执行（与原型 `tui-reset-choose` 的 `chooseTuiReset` 一致）；⑦ `memoryClickAction` 的 tail/body 判定来自 `p.hits` 与 `len(p.body)`，未知窗口仍拒绝 body 命中（既有测试不改而绿）；⑧ `editorPanel` 与 `render.go` 零改动；⑨ 12 个新测试都是断言红。
- **刻意延后的事项**：
  - `MemoryLibrary.ListMemoryFiles(scope)` 没有 page 参数导致实现必须一次拉全量；若以后列表页变大或文件数上千，应把分页下推到面板（接口加 page），那要动 `channels.go` 与 617/624 的边界，不在本计划。
  - `editorPanel` 的 head/body 拆行问题（F23）留给计划 623。
  - `memory_panel.go` 里 `detailPanel`/`confirmPanel`/`newNotePanel` 的字段光标点击也只按 `p.field` 通用处理（`placeFieldClick` 已覆盖编辑器与新笔记两屏；其它屏没有 `p.field`，`onFieldBar` 返回 false 提前退出，不会误吞点击）。
  - 617 合入后 `panelHitsAt` 不再把窗口下方隐藏行映射到 scroll note/tail 行；本计划 Owner decisions 9 把 `memoryClickAction` 的 body/tail 判定改成直接看 `p.hits` 的 `hit.line >= len(p.body)`，不依赖 617，两者独立成立、合在一起也成立（617 合入后 `memoryClickAction` 的行为只会更少歧义）。
- **回滚**：回退本提交即可；无状态库/数据/协议变更，不改任何持久化内容或记忆文件格式。

## 评审记录

### 起草 dry-run 自验（作者实跑）

- **基线树与隔离树**：公共基线 `/private/tmp/memory-plans-gen/base/w1-src`（与主检出 `pkg/tui/memory_panel.go`、`pkg/tui/memory_panel_test.go`、`pkg/tui/chat_slash.go` 逐字节相同）；专属树
  `python3 /tmp/memory-plans-gen/mktree.py /tmp/memory-plans-gen/scratch/a616 --from-tree /private/tmp/memory-plans-gen/base/w1-src --go`
  （`realpath` → `/private/tmp/memory-plans-gen/scratch/a616`；`pkg/gateway/dist` 已按主控广播的命令 `cp -R .../pkg/gateway/dist/.` 补齐真实构建产物）。以下命令都在该树根执行，并前置
  `export PKG_CONFIG_PATH="$TREE/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`、`FOREBRAIN_HOME="$TREE/.home"`、`GOTMPDIR="$TREE/.gotmp"`、`CGO_ENABLED=1`。
- **红态（`--upto-block 2`，只应用测试块）**：
  - `python3 /tmp/memory-plans-gen/replay.py --plan .../plans/616-tui-memory-panel-input-list-hit.md --tree /private/tmp/memory-plans-gen/scratch/a616 --upto-block 2` → `OK 616-tui-memory-panel-input-list-hit.md: edits=2 new_files=0 files=pkg/tui/memory_panel_test.go`
  - `Commands you will need` 第 2 条 → `exit=1`，`grep -c '^--- FAIL:'` = `14`，`--- PASS:` = `0`，`no tests to run` = `0`（**断言红，非编译红**）。14 条 `--- FAIL:`：`TestMemoriesPanelClickAfterScrollResolvesVisibleRow`、`TestMemoriesPanelClickOnTailStaysExactWhenScrolled`（都在 `memoryPanelClickFixture` 的 `should have 60 item(s), but has 50` 处）+ 12 个新测试。12 个新测试的失败原文关键行：
    - `TestMemoriesPanelNewNoteTitleEditsAndMovesByRune`：`Not equal: expected: "部署" actual: "\xe9署\x83\xa8"` / `Messages: a title typed in Chinese stays valid text`
    - `TestMemoriesPanelNewNoteTitleTypingClearsRefusal`：`Should be empty, but was Enter a title.` / `Messages: typing again drops the refusal the last Enter earned`
    - `TestChatSessionListMemoryFilesServesEveryPageNewestFirst`：`should have 60 item(s), but has 50` / `Messages: a scope past one page is still served whole`
    - `TestMemoriesPanelListServesEveryFileAndNewNoteLandsOnCursor`：`should have 60 item(s), but has 50` / `Messages: every file in the scope is reachable in the list`
    - `TestMemoriesPanelListHitsCoverLabelAndPreview`：`"" does not contain "MEMORY.md"` / `Messages: the label row is the first region`
    - `TestMemoriesPanelResetHitsCoverLabelAndDesc`：`"[2]" should have 2 item(s), but has 1` / `Messages: option "This project's memories": label and description are both clickable`
    - `TestMemoriesPanelDiscardHitsChooseTheRowTheyName`：`Should be true` / `Messages: Keep editing carries its own click region`
    - `TestMemoriesPanelDiscardUnknownActionLeavesTheQuestionOpen`：`Not equal: expected: 6 actual: 1`（`fire("discard:elsewhere")` 把屏切到了 detail）
    - `TestMemoriesPanelFieldClickPlacesCaret`：`Not equal: expected: 1 actual: 0` / `Messages: the click on the second rune's first cell places the caret before it`
    - `TestMemoriesPanelSaveRefreshesTheDetailFacts`：`Not equal: expected: 16 actual: 6` / `Messages: the detail shows the size the file has now`
    - `TestMemoriesPanelMessagesBelongToTheScreenThatSetThem`：`Should be empty, but was Saved MEMORY.md` / `Messages: opening another file drops the previous file's notice`
    - `TestMemoriesPanelNeedsInteractiveTerminalWhenNotViewport`：`Not equal: expected: "/memories needs an interactive terminal to open its panel" actual: "read |0: file already closed"`
- **中间态核对（逐步回放，验证各 Step 的 Verify 数字）**：
  - `--upto-block 3`（Step 2 后）：`-run '^TestChatSessionListMemoryFilesServesEveryPageNewestFirst$|^TestChatSession'` → `exit=0`，`PASS=11`，`FAIL=0`，`no tests to run=0`（1 个新测试 + 10 个既有 `TestChatSession*`）。
  - `--upto-block 4`（Step 3 后）：`-run '^TestMemoriesPanelClickAfterScrollResolvesVisibleRow$|^TestMemoriesPanelClickOnTailStaysExactWhenScrolled$'` → `exit=0`，`PASS=2`，`FAIL=0`，`no tests to run=0`；同一状态下 `TestMemoriesPanelListServesEveryFileAndNewNoteLandsOnCursor` 仍红在 `Not equal: expected: -1 actual: 0`（`m.indexOfFile("notes/not-in-the-listing.md")`，Step 4 块 7 修掉）——与 Step 3 的 Verify 预期一致。
- **绿态（干净树全量回放）**：把三个文件从基线树还原后 `python3 /tmp/memory-plans-gen/replay.py --plan .../plans/616-tui-memory-panel-input-list-hit.md --tree /private/tmp/memory-plans-gen/scratch/a616` → `OK 616-tui-memory-panel-input-list-hit.md: edits=19 new_files=0 files=pkg/tui/chat_slash.go,pkg/tui/memory_panel.go,pkg/tui/memory_panel_test.go`。
  - 焦点（`Commands you will need` 第 1 条）→ `exit=0`，`--- PASS:` = `12`，`--- FAIL:` = `0`，`no tests to run` = `0`（12 个新测试名逐条 PASS）。
  - 回归（第 3 条 `-run '^TestMemoriesPanel|^TestChatSession|^TestSlashPanel'`）→ `exit=0`，`--- PASS:` = `35`（23 个既有 + 12 个新），`--- FAIL:` = `0`，`no tests to run` = `0`；包结果 `ok github.com/forebrain-harness/forebrain-harness/pkg/tui 3.397s`。
  - `gofmt -l pkg/tui/memory_panel.go pkg/tui/memory_panel_test.go pkg/tui/chat_slash.go` → 无输出；`go vet -tags fts5 ./pkg/tui` → `vet_exit=0`。
  - 架构门禁（第 4 条，已补 `pkg/gateway/dist`）→ `ok github.com/forebrain-harness/forebrain-harness/pkg/architecture 5.723s`（`exit=0`）。
- **反证（mutation，两次，均在绿态副本 `pkg/tui/memory_panel.go` 上做，随后从备份恢复并 `cmp -s` 确认与绿态逐字节一致）**：
  1. 把 `newNoteKey` 的 `rawKeyRune` 分支从 `runes := []rune(m.noteTitle); m.noteTitle = string(runes[:m.caret]) + string(key.r) + string(runes[m.caret:])` 改回 byte 切片 `m.noteTitle = m.noteTitle[:m.caret] + string(key.r) + m.noteTitle[m.caret:]` → 复跑 12 个焦点测试：`mut_exit=1`，`--- FAIL:` = `1` — `TestMemoriesPanelNewNoteTitleEditsAndMovesByRune`（`Not equal: expected: "部署" actual: "\xe9署\x83\xa8"`）。
  2. 把 `indexOfFile` 的 `return -1` 改回 `return 0` → 复跑 `TestMemoriesPanelListServesEveryFileAndNewNoteLandsOnCursor$|^TestMemoriesPanelNewNoteTitleEditsAndMovesByRune$`：`mut_exit=1`，`--- FAIL:` = `1` — `TestMemoriesPanelListServesEveryFileAndNewNoteLandsOnCursor`（`Not equal: expected: -1 actual: 0`）。
- **起草中发现并纳入 Owner decisions 9 的交互**：绿态中间态（块 17 的 label+preview 双命中 + 旧 `memoryClickAction` 位移判据，其余块已应用）实跑 `TestMemoriesPanelClickOnTailStaysExactWhenScrolled` → `--- FAIL`，`Not equal: expected: 0 actual: 1` / `Messages: a body hit on an unknown window is refused`。原因是同一 action（`open:i`）在 label/preview 两行各有一条后，「+1 窗口位移仍落在同一行且 action 相同」会命中 preview 行而被判成 tail 稳定命中，未知窗口下放行了 body 命中。按 Owner decisions 9 把 `memoryClickAction` 改成按 `p.hits` 的 `hit.line >= len(p.body)` 分 body/tail 后，既有 scroll-click 两个测试全绿（不改它们的断言）。
- **测试片段三问自检**：① helper 签名实读——`newFakeMemoryLibrary(t) (*fakeMemoryLibrary, memory.Root, memory.Root)`、`writeMemoryTestFile(t, root, rel, content)`、`memoryPanelWithLibrary(t, lib)`（`memory_panel_test.go:31/129/220`）；`sessionEnv{Home, SQL, MemoryStore, Runner}.session()`（`chat_session_test.go:1614`）与 `state.OpenStateForTest`/`memory.NewStore`/`run.Runner{Deps: &run.Deps{...}}` 照抄同文件 `:501-515`；`parsedKey{kind, r, text}`（`overlays.go:5133`）、`newRawSelector(in, renderer)`（`overlays.go:4435`）、`rawSelector{renderer, mu, composer}` 构造照抄 `memory_panel_test.go:560-567`、`setForcedTermSize`（`render_test.go:2078`）；新测试只用 `memory_panel_test.go` 既有的 13 个 import，**没有改 import 块**；② 触发前置真实——fake 用真 `memory.FileService` 读写 `t.TempDir()` 下的真记忆根，F24 真会话测试建真 state 库 + 真 `ChatSession`（`sessionEnv.session()`），`os.Chtimes` 定序用的是 `collectMemoryFiles` 读取的 `ModTime().Unix()`；F31 用真 `os.Pipe`（关闭两端让缺守卫时的读循环立刻读到错误，不挂死、无 goroutine 泄漏）；③ 无 mount/stub 顶掉被测对象——fake 只替身库（调真 `FileService`），面板逻辑（`newNoteKey`/`saveEditor`/`fire`/`placeClick`/`panelMessages`/`listPanel`/`resetPanel`/`discardPanel`）全是生产代码；F26 点击测试用真 `panelBuilder`/`slashPanel.layout` 产出的 `p.hits` 与 `placeClick`。
- **未跑项及原因**：`go test ./...` 全仓全量（超范围且耗时，主控统一跑）；`pkg/tui` 全包全量（~4 分钟，本计划只跑 35 个 /memories 面板 + ChatSession + SlashPanel 用例与 12 个新用例）；真实终端手工运行 `/memories`（命中/光标/保存行为已由渲染层 + `placeClick` + 真 `FileService` 覆盖）；Windows 真机（纯 Go 逻辑，无平台分支；macOS arm64 实跑）；`chat_slash_test.go`（39 个测试不在本计划回归列表内——`ListMemoryFiles` 在其中没有调用，0 命中；**未跑**该文件全量，主控可另跑 `-run '^TestChatSession'`（10 个，已含在本计划回归里）或全量 `pkg/tui`）。
- **最终交稿前回放**：写完本记录后在全新树 `b616` 重建并全量回放，与绿态树 `a616` 的三个文件逐字节 `cmp` 一致，焦点 `-run` 复跑 `PASS=12 FAIL=0 NOTEST=0`。

（后续冷读评审记录由 reviewer/advisor 追加）

### 修订记录（第 1 轮评审后）

第 1 轮评审结论 REVISE（3 MAJOR + 2 MINOR）。本轮处理 **CR616-01 / 02 / 04 / 05**；**CR616-03** 按主控裁定由计划 617 侧修订闭环（跨计划注释计数冲突）——本计划未改 617，块 15 的 `memoryClickAction` 旧注释文本保持原样。

- **CR616-01（MAJOR，F32 两条真实路径仍假绿）**：
  - 生产修法（块 8 `saveEditor`）：两处写入成功后先 `m.errMsg = ""` 再 `m.refresh()`；已有文件分支只在 `m.errMsg == ""` 且 `indexOfFile(m.editingRel) >= 0` 时设 `m.notice = "Saved " + m.editingRel` 并 `m.openDetail(m.files[m.tab][idx])`，否则 `m.screen = memoryScreenList` + `m.clampCursor()`（保留刷新错误、不设 notice、不调 `openDetail`）；新笔记分支同样只在 `m.errMsg == ""` 且命中时 `m.cursor = idx`，否则 `m.clampCursor()`。Owner decisions 5/6 同步写死这条契约。
  - 断言补在既有 F32 测试函数内（**不新增测试函数**，仍 12 个新测试 / 35 回归）：块 1 追加夹具 `failingListLibrary`（包 `*fakeMemoryLibrary`，`fail=true` 时 `ListMemoryFiles` 返回 `fmt.Errorf("listing unavailable")`，其余调用照旧走真 `FileService`）与 `memoryPanelWithFailingList`；
    - `TestMemoriesPanelSaveRefreshesTheDetailFacts` 第二段：`failer.fail = true` 下保存 `"before and after"` → `screen == memoryScreenList`（修复前 `detail`）、`errMsg == "listing unavailable"`（修复前 `""`）、`notice == ""`（修复前 `"Saved MEMORY.md"`）、`m.row.SizeBytes == 6`（旧事实不得冒充现在的文件）；
    - `TestMemoriesPanelMessagesBelongToTheScreenThatSetThem` 第二段：空内容 `saveEditor()` 被拒（`errMsg == "Write some content."`，留在 new-note 屏）→ 填 `"ok"` 再保存 → `screen == list`、`errMsg == ""`（修复前仍挂旧拒绝）、`notice == "Saved "+rel`、`cursor == 0` 且 `files[0][cursor].Path == rel`、`panelMessages` 只画 1 行 `"Saved "+rel`（修复前被旧错误盖掉）。
  - 绿态实测（新隔离树 `r616`）：焦点 `exit=0`、`--- PASS:` = `12`、`--- FAIL:` = `0`。
  - 反证 ①（把已有文件分支的 `m.errMsg = ""` 与 `m.errMsg == "" &&` 守卫改回旧逻辑）：`TestMemoriesPanelSaveRefreshesTheDetailFacts` `--- FAIL`，`Not equal: expected: 0 actual: 1` / `Messages: an unread listing sends the save back to the list, not the detail`；同批另一测试 `--- PASS`。
  - 反证 ②（把新笔记分支的 `m.errMsg = ""` 与条件改回旧逻辑）：`TestMemoriesPanelMessagesBelongToTheScreenThatSetThem` `--- FAIL`，`Should be empty, but was Write some content.` / `Messages: the save that follows a refusal drops the refusal`；另一测试 `--- PASS`。
  - 两次反证后都从备份 `cmp -s` 恢复绿态文件；红/绿计数不变（红 `--- FAIL:` = 14、PASS = 0；绿焦点 12/12、回归 35/35）。
- **CR616-02（MAJOR，Done 的 git diff 判据与豁免自相矛盾）**：删掉原 `git diff --name-only 7d193fea -- <含豁免路径>` 要求空 与 `memoryDetailLineCap` 计数那两条，改为 `## Done criteria` 末尾可照抄的 6）/6b）命令：`git diff --name-only 7d193fea` 减去**允许清单**（3 个 In scope 文件 + 6 个 Excerpt 文件 + `plans/README.md` + 617 的 `pkg/tui/render.go`）后必须 0 行；6b）`git ls-files --others --exclude-standard -- pkg frontend editors` 必须 0 个（补上 `git diff` 看不见的未跟踪新建文件）。命令比的是工作区对基线提交，**未提交与已提交两种状态判同一份结果**，不再有已提交/未提交两套写法。
- **CR616-04（MINOR，`editorPanel` 未改判据钉错符号）**：改为函数块逐字比对（Done criteria 第 5 条）：`git show 7d193fea:pkg/tui/memory_panel.go` 与工作区各自 awk 抽出 `func (m *memoryPanel) editorPanel()` 到下一个顶层 `func ` 之前的完整文本，`cmp -s` 判相同；`wc -l` 必须 ≥ 20（防两侧都抽空假绿）。
- **CR616-05（MINOR，Owner decision 10 计数不准）**：改为「`renderer == nil`（`newRawSelector(r, nil)`）不触发守卫：走 `driveMemoryPanel` 的 4 个既有 memory panel 管道测试（`memory_panel_test.go:381/403/424/456` 的 4 处调用）以及全部 11 个既有 `TestMemoriesPanel*` 测试照旧全绿」。其它 11 表述（`Current state` / `Scope` / `Test plan` 三处）复核无误、未动。
- **本轮实跑（新隔离树 `python3 /tmp/memory-plans-gen/mktree.py /tmp/memory-plans-gen/scratch/r616 --from-tree /private/tmp/memory-plans-gen/base/w1-src --go`）**：
  - `replay.py --list-blocks` → **19 块**（块 1–2 为测试块、块 1 目标 `pkg/tui/memory_panel_test.go`）；目标文件只有 `pkg/tui/memory_panel.go`、`pkg/tui/memory_panel_test.go`、`pkg/tui/chat_slash.go`（⊆ 3 个 In scope）。
  - 红态 `--upto-block 2`：`exit=1`，`--- FAIL:` = `14`，`--- PASS:` = `0`，`no tests to run` = `0`，`build failed` = `0`。
  - 绿态（干净副本全量 19 块）：`OK ...: edits=19 new_files=0 files=pkg/tui/chat_slash.go,pkg/tui/memory_panel.go,pkg/tui/memory_panel_test.go`；焦点 `exit=0`、`--- PASS:` = `12`、`FAIL` = `0`、`no tests to run` = `0`；回归 `-run '^TestMemoriesPanel|^TestChatSession|^TestSlashPanel'` → `exit=0`、`--- PASS:` = `35`、`FAIL` = `0`、`no tests to run` = `0`（`ok github.com/forebrain-harness/forebrain-harness/pkg/tui 3.910s`）；`gofmt -l`（3 文件）无输出；`go vet -tags fts5 ./pkg/tui` → `vet_rc=0`；`go test -tags fts5 ./pkg/architecture -count=1` → `ok .../pkg/architecture 2.722s`。
  - Done criteria 的 grep 计数在绿态树复核全对：`func listAllMemoryFiles`=1、`return listAllMemoryFiles(memoryFileService, fileScope)`=1、`Page: 1, PageSize: memory.MemoryListMaxPage`=0、`return listAllMemoryFiles(memory.FileService{}, fileScope)`=1、`m.noteTitle[:m.caret]`=0、`^\treturn 0$`=0、`m.openDetail(m.row)`=0、`m.cursor = m.indexOfFile(rel)`=0、`discard:keep`=1、`discard:discard`=1、`placeFieldClick`=3、`IsViewportMode`=1、`func memoryClickAction(p slashPanel, placed []panelHit, line, col int, trust bool) string`=1（`-F`）、`shifted`=0。
  - Done criteria 第 5/6/6b 条在 `/tmp` 临时 git 仓库 `/private/tmp/memory-plans-gen/scratch/g616` 实测（`git init` + 基线文件提交 + `git tag 7d193fea`，**绝不碰主仓**）：
    - ①616 改动未提交 + Excerpt 6 文件 + `plans/README.md` + 617 `pkg/tui/render.go` 同在树上 → `editorPanel` 两侧各 `36` 行、`editorPanel_same=0`、边界 `0` 行、未跟踪 `0` 个；
    - ②616 已提交（Excerpt 仍未提交）→ 同上三项全过；
    - ③616、617 `pkg/tui/render.go`、Excerpt 全部已提交 → 同上三项全过；
    - 反证：把 `editorPanel` 里 `b.subtitle("Saves to " + ...)` 改一个空格 → `editorPanel_same=1`；改 `pkg/tui/chat_slash_test.go` 与 `pkg/memory/files.go` → 边界命令列出这两行（2 行）；新增未跟踪 `pkg/tui/rogue_extra_file.go` → 6b）计数 `1`。
  - 环境说明：本轮数次遇到 `/tmp` 数据卷写满（`link: ... no space left on device`，报 `build failed` 而非断言红）；清理了 `$TMPDIR` 下更早遗留的 `go-build*` 编译临时目录与 12-17/12-20 的 forebrain 临时运行目录后重跑通过。**未**跑 `go clean -cache`、未改 `GOCACHE`、未删 `/tmp/memory-plans-gen/base/` 与 `replay.py`/`mktree.py`/`plans.json`。

（第 1 轮评审后的修订已完成并自验，等待 reviewer / advisor 复核闭环。）

### 第 1 轮评审结论与闭环（独立冷读评审 → 修订 → 闭环复核）

- **第 1 轮冷读评审**：`VERDICT: REVISE`（CR616-01 MAJOR：`saveEditor` 刷新失败仍 `openDetail` 清 `errMsg` 显旧行、旧 `errMsg` 盖掉新 `notice`；CR616-02 MAJOR：Done 越界 diff 判据与豁免矛盾；CR616-03 MAJOR 跨计划：块 15 删 `memory_panel.go` 的 `panelHitsAt` 旧注释 → 与 617 Step 0 跨文件计数期望 1 冲突，移交 617 修；CR616-04 MINOR：`editorPanel` 未改判据用 `memoryDetailLineCap` 钉不住；CR616-05 MINOR：Owner decision 10 管道测试计数不准）。评审实测红 14 FAIL、绿 12 PASS / 回归 35 PASS、mutation 2 组、Done git 判据三态。
- **修订**：块 8 `saveEditor` 两处写入成功后清 `m.errMsg` 再 `refresh()`，仅刷新无错且 `indexOfFile >= 0` 才 `notice`+`openDetail`/设 `cursor`，否则回列表 + `clampCursor()`；块 1 增 `failingListLibrary` 夹具，在既有 F32 测试内补两大类断言（不新增测试函数，保持 12/35）；Done 改 `editorPanel` awk 抽取 36 行 `cmp -s` 判据、边界白名单 diff（3 In scope + 6 Excerpt + README + 616 三文件 + 617 render.go）与未跟踪文件判据 6b；Owner decision 10 改「4 个管道 + 11 个 `TestMemoriesPanel*`」；CR616-03 由 617 修订闭环。
- **闭环复核（新独立评审员）**：`VERDICT: APPROVE`，**CR616-01/02/04/05 全部 CLOSED，无新 finding**；CR616-03 确认 616 块 15 保持原样且与 617 修订两态兼容（跨文件 `panelHitsAt` 计数基线 1 / 616 后 0）。实跑：19 块/K_red=2；红 `--upto-block 2` 14 FAIL（非编译红）；绿 12 PASS + 回归 35 PASS；`gofmt` 空、`go vet` exit 0、`./pkg/architecture` ok；两组 mutation（刷新失败分支回旧 `openDetail` → 1 FAIL；新笔记删 `m.errMsg=""` → 1 FAIL）；Done 5/6/6b 在临时 git 仓库四态全过、越界改文件/未跟踪文件判红；`editorPanel` 比对 36 行 `editorPanel_same=0`、加空格 mutation → 1；`^func Test` 仅追加 12 个新测试无其它变动。
- **评审轮次**：full round = 1（第 1 轮 REVISE），闭环复核 1 次（不计新 full round），最终 `APPROVE`。未跑项：`go test ./pkg/tui` 全包（约 4 分钟，超评审范围；计划未跑项已声明）、617+616 合并态全包（617 侧已证两态）、Windows 真机等。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。12 条焦点 12 PASS、回归 35 PASS、`pkg/architecture` `ok 3.221s`；10 条源码断言全中（`listAllMemoryFiles` 1 且两处调用点各 1、旧单页 `Page: 1, PageSize: …` = 0、`m.noteTitle[:m.caret]` = 0、`^	return 0$` = 0、`discard:keep` / `discard:discard` 各 1、`placeFieldClick` = 3、`IsViewportMode` = 1、`shifted` = 0）；`editorPanel` 函数块逐字节相同（36 行）；无未跟踪新文件。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-616-tui-memory-panel`，提交 `04019821`（`fix(tui): serve the whole /memories listing and fix its panel input, hits and state`）。
- **收口**：ff-only 落 dev `04019821`（未 push）；worktree/分支已删。
