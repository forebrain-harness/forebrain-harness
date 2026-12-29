# Plan 623: TUI /memories 编辑器改为有界窗口上下文，不把屏幕撑爆（F23）

- **Generated and delivered by**: qkey/deepseek-flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (第 1 轮冷读 APPROVE；CR623-01/02/03 文档级 MINOR 已修)

> **Executor instructions**: 按 `## Steps` 顺序逐步执行，每个 Step 末尾的 `**Verify**` 必须亲自跑并核对预期计数（`--- PASS:` / `--- FAIL:` 行数、`no tests to run` 为 0、退出码 0）；遇到 `## STOP conditions` 里任何一条立即停止并在报告里附上原始输出，不要自行发挥或扩大改动。只允许修改 `## Scope` 的两个文件；不要改 `plans/README.md`、不要改本计划文件（状态由 reviewer 维护）。所有 `go test` 都在派发给你的 worktree 根执行，带 `-tags fts5`、`CGO_ENABLED=1`、`FOREBRAIN_HOME` 指向临时目录。

> **Drift check (run first)**: 在 worktree 根跑
>
> ```bash
> git status --porcelain -- pkg/tui/memory_panel.go pkg/tui/memory_panel_test.go
> ```
>
> 干净 worktree 应无输出（若派发方要求留工作区不提交则已提交后也应无输出）。随后逐段核对 `## Current state` 里 `pkg/tui/memory_panel.go` 的四段逐字摘录（`memoryDetailLineCap` 常量、`memoryPanel` 结构体编辑器字段、`openEditor`/`editorDirty`、`editorPanel` 整函数）。本计划的 `In scope` 两个文件**已包含前置计划 616 的 19 块改动**（`editorPanel` 在含 616 的基线里位于 `pkg/tui/memory_panel.go:949`，函数体与 616 前一致）；`616` 合入后的函数位置移动、以及主树工作区里未提交的「Recall 未引用 Excerpt 单行改多行」修复（只碰 `pkg/memory/recall.go`、`pkg/tui/recall_panel.go`、`frontend/src/lib/memoryRecall.ts` 及各自测试）都属**预期**，不是漂移。只有「本计划直接要改的代码块摘录与 `## Current state` 对不上」才触发 `STOP 1`，「前置计划 616 的契约符号缺失（`memoryDetailLineCap`、`m.editorPanel()` 返回 `p.field`、`memoryPanelClickFixture`/`memoryPanelWithLibrary` 等测试 helper）」触发 `STOP 2`。

## Status

- **Priority**: P0
- **Effort**: M
- **Risk**: MED — 只改编辑器 head 的渲染窗口（一个常量 + 一段 head 组装），不碰保存、`m.value`、点击映射与面板壳；风险在 616 已钉死的编辑器/点击/提示语义必须原样，验证面是 5 个新测试 + `TestMemoriesPanel*`/`TestSlashPanel*` 回归 + 整帧绘制。
- **Depends on**: `plans/616-tui-memory-panel-input-list-hit.md`（已 APPROVE，最终 19 块已回放进基线树，改的就是本计划 In scope 的两个文件）
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树 = w1-src + 616 最终 19 块；主树工作区另有未提交的「Recall 未引用 Excerpt 单行改多行」修复，不触及本计划 In scope 文件）

## Owner decisions

本批已定死的契约（执行器不得改成二选一）：

1. **head 上下文窗口 N = 2 行**：新增同文件常量 `const memoryEditorHeadLineCap = 2`（放在既有 `memoryDetailLineCap` 旁边）。head 只保留*紧邻光标行上方*的最后 2 个完整行；光标行上方的行数 ≤ 2 时不出现任何省略指示。
2. **省略指示行（逐字定稿）**：光标行上方有 k > 2 行时，head 在 title 之后、被保留的两行之前插入**恰好一行**：
   - 英文逐字模板：`… %d more line%s above`，`%d` = `k - 2`（被省略的行数），复数后缀复用本文件既有 `memoryPluralSuffix(hidden)`（1 → `… 1 more line above`；46 → `… 46 more lines above`）。
   - 样式：`&panelHintStyle`（与 `detailPanel` 的 `… %d more lines — Edit reads the whole file`、`panelScrollNote` 的 `↑/↓ N more` 同一「提示语」视觉层，与文件正文区分）。
   - 不写「how to」、不暴露内部字段/键名、不用中点 `·`、不用 emoji。
   - head 因此恒 ≤ 1（title）+ 1（指示行）+ 2（上下文行）= 4 个逻辑行（已有文件编辑器屏）；新建笔记屏（`editingRel == ""`）另有既有的 `Saves to …` subtitle 一行，head ≤ 5 行（窗口只约束上下文行，subtitle 不计入）。
3. **body 不裁剪**：光标行下方的所有完整行照旧全部进 `body`，由 `slashPanel.layout` 的既有 `room` 窗口 + `panelScrollNote`（`↑ N more` / `↓ N more`）唯一负责窗口化与计数——不另造第二套 body 窗口、不改计数口径。测试必须证明这套窗口在大文件下把面板高度约束在终端分给它的行数内，且计数等于真实剩余行数。
4. **光标行永远是 `p.field`**，`p.field.cursor == m.caret - multilineLineStart(m.value, m.caret)` 保持不变；`↑/↓/Home/End/Enter/Backspace` 等既有键语义不变，窗口随 caret 重画（不新增键、不新增滚动状态）。
5. **只改渲染，绝不截断文本**：`m.value`、`m.baseline`、`saveEditor()` 写入磁盘的内容与 `memory_editor` 窗口无关，任何长度下都不变。
6. **边界行为**：空文件 / 单行 / 光标行上方恰好 2 行 / 3 行 / 光标在最后一行行尾 / 超过一屏宽的单行，契约固定为：空文件与单行 head = `[title]`；恰好 2 行 head = `[title, 上面 2 行]`；3 行 head = `[title, "… 1 more line above", 上面第 2 行, 上面第 1 行]`。

## Why this matters

`/memories` 的编辑器把「光标行上方的**全部**行」钉在面板 head 里，而面板 head 不是滚动窗口：一个几十行的记忆文件（`MEMORY.md` 很容易长到几十上百行）在 80x24 终端上会画出 57 行面板、59 行的整帧，把对话记录压到 1 行、把光标所在行和底部 `ctrl+s to save esc to go back` 提示挤出屏幕之外，人连自己在编辑哪一行都看不到。改成有界窗口后，head 恒为 title + 一行省略计数 + 2 行上下文，光标行、输入条、滚动计数与底部提示在 24 行终端上也全部可见；被折叠的行数被如实写出，随 caret 上移逐行「回卷」，保存文本一字不变。

## Root cause and evidence

因果链（行号按基线树 `pkg/tui/memory_panel.go:949` 的 `func (m *memoryPanel) editorPanel() slashPanel` 位置）：

1. **触发**：打开一个 N 行文件进入编辑器（`detailPanel` 的 `Edit` → `fireDetailAction` → `openEditor` 把 caret 放在文本末尾），或把 caret 移到文件中后部。
2. **head 无界堆叠**：`pkg/tui/memory_panel.go:962-967` 取 `start := multilineLineStart(m.value, m.caret)`，然后 `for _, line := range strings.Split(string(m.value[:start-1]), "\n") { b.subtitle(line) }` —— 光标行上方**每一行**都变成一条 head `panelLine`（`b.subtitle` → `pkg/tui/render.go:9140-9142` 直接 append 到 `b.head`，没有任何上限）。
3. **layout 只给 body 窗口**：`pkg/tui/render.go:8609` `func (p slashPanel) layout(width, rows, top int, follow bool) panelLayout` 先把整个 head 展开进 `out.lines`（`:8614-8616`），再展开 field bar（`:8617-8625`），然后 `:8699` 才做
   `room := maxInt(1, rows-len(out.lines)-1-len(hint)-len(tailLines))`。
   head 的行数直接从 `rows` 里扣，`room` 被 clamp 到 1，真正被窗口化的只有 `body`（`:8710-8716`）；`layout.lines` 的总长 = head + 5 + room + 1(滚动计数) + 1(hint)，可以远大于 `rows`。
4. **整帧被撑爆**：`m.render()`（`pkg/tui/memory_panel.go:752-754`）→ `s.showPanel`（`pkg/tui/overlays.go:5843-5851`）。在 viewport 模式下 `pkg/tui/reducer.go:5695-5714`：
   `layout := r.overlayPanel.layout(contentWidth, slashPanelHeight(height)-1, r.overlayScrollOffset, r.overlayFocusPending)`，
   `lines := append([]string{overlaySeparatorLine(contentWidth)}, selfContainedRows(layout.lines)...)`，
   `composer = composerBlock{lines: lines, cursorRow: layout.caretRow + 1, cursorCol: layout.caretCol}`，`composerHeight = len(composer.lines)`；
   `pkg/tui/reducer.go:5894-5897` `bodyHeight := height - composerHeight`，`bodyHeight < 1` 时夹到 1（对话区被压成 1 行）；
   `pkg/tui/reducer.go:5984` `rows := make([]string, bodyHeight+composerHeight)` —— 帧比终端还长；
   `pkg/tui/reducer.go:6112-6144` 逐行写 `rows[bodyHeight+i]`，没有裁切；
   `pkg/tui/reducer.go:5975` 光标目标行 `desiredRow = bodyHeight + composer.cursorRow + 1` 落到终端行数之外。
5. **症状**：光标行（`p.field`）与其下的 body 窗口、滚动计数、底部 hint 全部落在终端的 24 行之外；屏幕上只剩文件开头的 head 行；对话记录只剩 1 行；硬件光标无法落在自己的行上。

**复现（作者在 `/tmp` 隔离树实跑，基线树 = 616 交接树）**：60 行文件 `line 01 .. line 60`，`width=80, height=24`。

- 探针 A（caret 停在 `line 49` 行尾、`line 50` 成为 body 首行）：`len(p.head) = 49`（title + `line 01 .. line 48`）、`len(p.body) = 11`、`rows = slashPanelHeight(24) - 1 = 11`；`p.layout(78, 11, 0, true)` → `len(layout.lines) = 57`、`caretRow = 51`、`top = 0`、`maxTop = 10`，输入条落在 layout 第 50..52 行，body 窗口 1 行（`line 50`）+ `↓ 10 more` + hint；真实绘制（`newComposerRenderer(t, 80, 24)` + `BeginComposerOverlay` + `SetOverlayPanel(p, false, true)` + `paintViewportLocked`）→ `vpBodyHeight = 1`、`len(vpPainted) = 59`（终端只有 24 行）、`vpCursor.row = -1`，`vpPainted` 的前 24 行只有分隔线 + `MEMORY.md` + `line 01 .. line 21`，`caret line visible on the 24-row screen = false`。
- 探针 B（= 本计划测试夹具：caret 在 `line 50` 首字符）：`len(p.head) = 50`、`len(p.body) = 10`、`p.field.text = "line 50 of the memory file"`；`p.layout(78, 11, 0, true)` → `len(layout.lines) = 58`、`caretRow = 52`、`top = 0`、`maxTop = 9`，layout 第 55/56/57 行是 `line 51 of the memory file` / `↓ 9 more` / `ctrl+s to save esc to go back`；同一夹具的红态绘制断言为 `len(vpPainted) = 60`（终端 24 行）。

计划自带测试的红态跑在 `## 评审记录` 的 dry-run 段（`--upto-block 1`）复现同一个缺陷，并给出 80x24 下的真实数字（120x40 的布局期望只在绿态验证过：`TestMemoriesPanelEditorLayoutFitsTheTerminal` 的第二组表项）。

## Current state

`pkg/tui/memory_panel.go` 是 `/memories` 面板：列表、详情、编辑器、新建笔记、重置与确认屏都在这一个文件里；`pkg/tui/memory_panel_test.go` 是它 26 个既有测试与 fake 库（其中 22 个 `TestMemoriesPanel*`、2 个 `TestSlashPanel*`、2 个 `TestChatSession*`）。以下摘录均为基线树实读（616 已合入后的状态）。

`pkg/tui/memory_panel.go:32-35` —— 详情屏行数上限常量（本计划新常量的落脚点）：

```go
// memoryDetailLineCap is how many numbered content lines a detail view draws.
// A memory file is a document, not a log; a scope whose core file grew past
// this many lines is opened in the editor to read the rest.
const memoryDetailLineCap = 200
```

`pkg/tui/memory_panel.go:70-78` —— 编辑器状态（只读参考，本计划不改结构体）：

```go
	// editor state: the caret position and the text it stands in, and the
	// baseline the dirty check compares against.
	value    []rune
	caret    int
	baseline string
	// editingRel is the file being edited, empty for a new note.
	editingRel string
	// noteTitle is the staged title of the note being written.
	noteTitle string
```

`pkg/tui/memory_panel.go:298-306` —— 编辑器打开与脏检查（本计划不动）：

```go
// openEditor puts text in the editor with its caret at the end.
func (m *memoryPanel) openEditor(text string) {
	m.value = []rune(text)
	m.caret = len(m.value)
	m.baseline = text
	m.screen = memoryScreenEditor
}

func (m *memoryPanel) editorDirty() bool { return string(m.value) != m.baseline }
```

`pkg/tui/memory_panel.go:946-978` —— 要改的整函数（基线树 `:946` 是注释起点，`:949` 是 `func` 行）：

```go
// editorPanel lays the multiline editor out the way every editor here does:
// the lines above the caret pinned in the head, the caret's line the field,
// the lines below riding the body.
func (m *memoryPanel) editorPanel() slashPanel {
	b := newPanelBuilder()
	if m.editingRel == "" {
		b.title("New note")
		b.subtitle("Saves to " + memoryScopeLabel(m.scope()))
	} else {
		title := memoryShortPath(m.editingRel)
		if m.row.Core {
			title += " " + panelAccentStyle.Render("[core]")
		}
		b.title(title)
	}
	m.panelMessages(b)
	start := multilineLineStart(m.value, m.caret)
	if start > 0 {
		for _, line := range strings.Split(string(m.value[:start-1]), "\n") {
			b.subtitle(line)
		}
	}
	end := multilineLineEnd(m.value, m.caret)
	if end < len(m.value) {
		for _, line := range strings.Split(string(m.value[end+1:]), "\n") {
			b.text(panelIndent, line, nil)
		}
	}
	b.hint(memoryEditorHint)
	p := b.panel()
	p.field = &panelField{text: m.value[start:end], cursor: m.caret - start}
	return p
}
```

`pkg/tui/memory_panel.go:980-981` —— 编辑器页脚（既有常量，不改）：

```go
// memoryEditorHint is the editor's footer, word for word from the prototype.
const memoryEditorHint = "ctrl+s to save esc to go back"
```

`pkg/tui/memory_panel.go:1017-1022` —— 复用的单复数 helper（本计划直接调用它写省略指示行）：

```go
func memoryPluralSuffix(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
```

`pkg/tui/overlays.go:6410-6430` —— 在本文件内已有、编辑器用的行边界 helper（不改）：

```go
// multilineLineStart is the index the caret's line begins at: just past the
// previous newline, or the text's own start.
func multilineLineStart(value []rune, cursor int) int {
	for i := cursor - 1; i >= 0; i-- {
		if value[i] == '\n' {
			return i + 1
		}
	}
	return 0
}

// multilineLineEnd is the index the caret's line ends at: the newline that
// closes it, or the text's own end.
func multilineLineEnd(value []rune, cursor int) int {
	for i := cursor; i < len(value); i++ {
		if value[i] == '\n' {
			return i
		}
	}
	return len(value)
}
```

`pkg/tui/render.go:8516-8540`（`slashPanel` 与 `panelBuilder` 的接口）、`:8573-8591`（`headRows`/`fieldRow`）、`:8609-8626` 与 `:8699-8719`（`layout` 的 head/field/room/滚动计数）、`:9072-9095`（`panelBuilder` 结构）、`:9134-9147`（`title`/`subtitle`/`text`）——本计划**不改** `render.go`，只依赖这些既有行为。关键摘录：

```go
// panelLayout ...
	room := maxInt(1, rows-len(out.lines)-1-len(hint)-len(tailLines))
	out.maxTop = maxInt(0, len(body)-room)
	...
	out.top = clampInt(top, 0, out.maxTop)
	shown := body[out.top:min(out.top+room, len(body))]
	out.lines = append(out.lines, shown...)
	out.hits = panelHitsAt(p.hits, rowStart, headLines, out.top, tailRowStart, tailStart(room))
	for i := len(shown); i < room; i++ {
		out.lines = append(out.lines, "")
	}
	out.lines = append(out.lines, panelScrollNote(out.top, len(body)-out.top-len(shown)))
	out.lines = append(out.lines, tailLines...)
	out.lines = append(out.lines, hint...)
	return out
```

```go
// subtitle adds a plain row to the pinned head, under the title.
func (b *panelBuilder) subtitle(text string) {
	b.head = append(b.head, panelLine{lead: panelIndent, text: text})
}
```

`pkg/tui/render.go:8924-8936` —— body 窗口的既有滚动计数（`↑ N more` / `↓ N more`，本计划不另造）：

```go
func panelScrollNote(above, below int) string {
	parts := make([]string, 0, 2)
	if above > 0 {
		parts = append(parts, fmt.Sprintf("↑ %d more", above))
	}
	if below > 0 {
		parts = append(parts, fmt.Sprintf("↓ %d more", below))
	}
	...
	return panelIndent + panelHintStyle.Render(strings.Join(parts, " "))
}
```

`pkg/tui/recall_panel.go:425-429` —— 同包先例：面板直接往 `b.head` append 一条带样式的 `panelLine`（本计划沿用同一写法，不新增 `panelBuilder` 方法）：

```go
	b.head = append(b.head,
		panelLine{},
		panelLine{lead: panelIndent, text: entry.Path},
		panelLine{lead: panelIndent, text: recallDetailMeta(st.recall, entry), prelaid: true},
	)
```

`pkg/tui/memory_panel.go:908-931` —— 同类先例：详情屏的超长提示行（`… %d more lines — Edit reads the whole file`，`&panelHintStyle`，本计划省略指示行与它同一风格层）：

```go
	if lines := strings.Split(strings.TrimRight(m.content, "\n"), "\n"); m.content != "" && len(lines) > 0 {
		shown := lines
		if len(shown) > memoryDetailLineCap {
			shown = shown[:memoryDetailLineCap]
			b.text(panelIndent, fmt.Sprintf("… %d more lines — Edit reads the whole file", len(lines)-memoryDetailLineCap), &panelHintStyle)
		}
```

**现有测试 helper（本计划新测试直接复用，均已实读签名）**：

- `pkg/tui/memory_panel_test.go:222` `func memoryPanelWithLibrary(t *testing.T, lib *fakeMemoryLibrary) *memoryPanel` —— 建面板并 `refresh()`。
- `pkg/tui/memory_panel_test.go:36` `func newFakeMemoryLibrary(t *testing.T) (*fakeMemoryLibrary, memory.Root, memory.Root)` —— 真实临时库（`FileService`），返回 global/project 两个根。
- `pkg/tui/memory_panel_test.go:131` `func writeMemoryTestFile(t *testing.T, root memory.Root, rel, content string)` —— 写文件进临时库。
- `pkg/tui/memory_panel_test.go:553` `func memoryPanelClickFixture(t *testing.T, top int) (*memoryPanel, *Renderer, func())` —— 建 120x40 渲染器 + `m.sel`（照着它在本计划里建 `memoryEditorFixture`，但用 `NewRenderer` + `viewportMode/overlayActive` 以便不同终端尺寸各自 `setForcedTermSize`）。
- `pkg/tui/render_test.go:2081` `func setForcedTermSize(width, height int)`（`0, 0` 复原）。
- `pkg/tui/reducer_test.go:3823` `func newComposerRenderer(t *testing.T, width, height int) *Renderer` —— 带 `EnableViewportMode` 与 `t.Cleanup` 的真实绘制渲染器。
- `pkg/tui/chat_session_test.go:1230` `func stripANSI(s string) string` —— 去 SGR。
- 既有编辑器测试（本计划必须保持全绿、行为不变）：`TestMemoriesPanelEditorCtrlSSaves`、`TestMemoriesPanelEditorEscDirtyAsksBeforeDiscard`、`TestMemoriesPanelFieldClickPlacesCaret`（3 行文本，caret 在最后一行 → 上方恰好 2 行，**正好等于新窗口**，head 行数与 `fieldRow` 点击映射都不变）、`TestMemoriesPanelHintsMatchPrototype`、`TestSlashPanelLayoutUnchangedWithoutTail`、`TestSlashPanelTailIsFixedAndHittable`。

**项目约定**：`gofmt` 干净；Conventional Commits（`fix(tui): ...`）+ `git commit -s` + footer `Executed-by: qkey/deepseek-flash@max`；UI 文案英文、不用中点 `·`、不暴露内部字段/键名/JSON；测试文件名最多 2 个下划线（本计划不新建文件）；跨平台路径（测试只用 `t.TempDir()` 与 `root.MemoryRoot`，不写死 `/Users/...`）。

## Commands you will need

在派发的工作树（`${WORKTREE}`，形如 `.worktrees/<name>`）根执行；先准备：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export FOREBRAIN_HOME="$(mktemp -d)"
```

| Purpose | Command | Expected on success |
| --- | --- | --- |
| 格式检查 | `gofmt -l pkg/tui/memory_panel.go pkg/tui/memory_panel_test.go` | 无输出（exit 0） |
| 静态检查 | `go vet -tags fts5 ./pkg/tui` | exit 0，无输出 |
| 新测试（精确锚定） | 见下方 fenced 块 1 | `--- PASS:` 恰 5 行、`--- FAIL:` 0 行、exit 0 |
| 编辑器回归 | 见下方 fenced 块 2 | `--- PASS:` 恰 29 行、`--- FAIL:` 0 行、exit 0 |
| 架构门禁 | `go test -tags fts5 ./pkg/architecture -count=1` | `ok  github.com/forebrain-harness/forebrain-harness/pkg/architecture` |
| 漂移检查 | `git status --porcelain -- pkg/tui/memory_panel.go pkg/tui/memory_panel_test.go` | 提交后无输出；执行中只有这两个文件的 ` M` 两行 |

```bash
# 1) 本计划新增的 5 个测试（Step 1 红态、Step 2 绿态都用这一条）
go test -tags fts5 ./pkg/tui -run '^TestMemoriesPanelEditorHeadKeepsTheLinesAboveTheCaret$|^TestMemoriesPanelEditorHeadBoundaryCases$|^TestMemoriesPanelEditorWindowFollowsTheCaret$|^TestMemoriesPanelEditorLayoutFitsTheTerminal$|^TestMemoriesPanelEditorPaintKeepsTheCaretOnScreen$' -count=1 -v > /tmp/plan623-new.log 2>&1
echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan623-new.log; grep -c '^--- FAIL:' /tmp/plan623-new.log; grep -c 'no tests to run' /tmp/plan623-new.log
```

```bash
# 2) 编辑器/面板壳回归（616 与 587 的既有语义）
go test -tags fts5 ./pkg/tui -run '^TestMemoriesPanel|^TestSlashPanel' -count=1 -v > /tmp/plan623-reg.log 2>&1
echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan623-reg.log; grep -c '^--- FAIL:' /tmp/plan623-reg.log; grep -c 'no tests to run' /tmp/plan623-reg.log
```

```bash
# 3) 只有工作区改动、无未跟踪文件残留（提交前）
git status --porcelain -- pkg/tui/memory_panel.go pkg/tui/memory_panel_test.go
```

```bash
# 4) 提交（逻辑单元一个提交即可；永不 push）
git add pkg/tui/memory_panel.go pkg/tui/memory_panel_test.go
git commit -s -F - <<'MSG'
fix(tui): bound the /memories editor head to a window around the caret

The editor pinned every line above the caret in the panel head, and a
panel head is not a scrolling window: a 60-line file laid out 57 rows for
an 11-row panel, painted a 59-row frame on a 24-row terminal and pushed
the caret's own line, the body window and the hint off the screen.

The head now keeps the two lines nearest the caret plus one row naming
the lines it left out; the body keeps every line below the caret for the
layout's own window, and the saved text is untouched.

Executed-by: qkey/deepseek-flash@max
MSG
```

## Scope

**In scope**（只许修改这些文件）：

- `pkg/tui/memory_panel.go`
- `pkg/tui/memory_panel_test.go`

**Out of scope**（不要碰）：

- `plans/README.md` 与本计划文件 `plans/623-tui-memory-editor-windowed-head.md`（状态由 reviewer 维护）。
- `pkg/tui/render.go`（`slashPanel.layout` / `panelBuilder` / `panelScrollNote` / `fieldRow` 一律不改：窗口机制与滚动计数必须复用它们）；`pkg/tui/overlays.go`（`showPanel`、`multilineLineStart/End`、`multilineEditorPanel`）；`pkg/tui/reducer.go`（整帧绘制）；`pkg/tui/recall_panel.go`（611/626 的召回面，以及主树未提交的 Excerpt 修复所在文件）。
- `plans/616-tui-memory-panel-input-list-hit.md` 已钉死的契约：`memoryPanel` 结构体字段与语义、`memoryEditorHint`/`memoryListHint`/`memoryDetailHint` 逐字文案、列表/详情/新建/重置/确认各屏的 body/tail/hit 结构、`placeClick`/`placeFieldClick`/`memoryClickAction` 的点击解析、`panelMessages` 的 notice/err 优先级、`memoryDetailLineCap = 200` 与其 `… N more lines — Edit reads the whole file` 文案。
- 其它 `pkg/tui` 文件与所有其它包（含 `pkg/memory`、`pkg/gateway`、前端与 VS Code webview）。同型但不在本计划范围的问题：`pkg/tui/overlays.go` 的 `multilineEditorPanel`（审批/提问的多行编辑器）同样把所有光标上方行塞进 head——见 `## Maintenance notes`，不在本计划修。

## Git workflow

在派发方提供的 worktree（形如 `.worktrees/<name>`）内工作，不要自己创建 worktree、不要切分支。一个逻辑单元、一个提交：`fix(tui): ...`（Conventional Commits），用 `git commit -s`（DCO）并带 footer `Executed-by: qkey/deepseek-flash@max`；提交信息须通过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式校验。**永不 push、永不 merge 到用户分支**。若派发简报要求留工作区不提交，则按简报执行（此时 `## Done criteria` 里按 `git status --porcelain -- <两个文件>` 恰好两行 ` M` 判定）。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

在工作树根执行，逐条核对输出（这些计数已在基线树实跑）：

```bash
grep -c '^func (m \*memoryPanel) editorPanel() slashPanel {' pkg/tui/memory_panel.go      # 1
grep -c '^const memoryDetailLineCap = 200$' pkg/tui/memory_panel.go                       # 1
grep -c 'strings.Split(string(m.value\[:start-1\]), "\\n")' pkg/tui/memory_panel.go         # 1
grep -c 'memoryEditorHeadLineCap' pkg/tui/memory_panel.go                                 # 0
grep -n 'func (m \*memoryPanel) editorPanel' pkg/tui/memory_panel.go                      # 949（参考行号）
grep -c '^func TestMemoriesPanel' pkg/tui/memory_panel_test.go                            # 22
grep -c '^func TestSlashPanel' pkg/tui/memory_panel_test.go                               # 2
grep -c 'memoryEditorText\|memoryEditorLineStart' pkg/tui/memory_panel_test.go            # 0
```

前置计划 616 契约符号仍在（每条都应为 1）：

```bash
grep -c '^func memoryPanelWithLibrary' pkg/tui/memory_panel_test.go     # 1
grep -c '^func writeMemoryTestFile' pkg/tui/memory_panel_test.go        # 1
grep -c '^func newComposerRenderer' pkg/tui/reducer_test.go             # 1
grep -c '^func setForcedTermSize' pkg/tui/render_test.go                # 1
grep -c '^func stripANSI(' pkg/tui/chat_session_test.go                 # 1
```

并把 `## Current state` 的四段 `pkg/tui/memory_panel.go` 摘录（`memoryDetailLineCap`、`memoryPanel` 编辑器字段、`openEditor`/`editorDirty`、`editorPanel` 整函数）逐字对照树里的文件。任何**内容**不符（不是行号移动）→ `STOP 1`；任一前置契约符号缺失 → `STOP 2`。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

在 `pkg/tui/memory_panel_test.go` 末尾的 `TestMemoriesPanelNeedsInteractiveTerminalWhenNotViewport` 之后追加 5 个测试 + 2 个 helper（不改任何既有测试）。**本步结束后累计补丁块数 = 1（K_red = 1）**。

<!-- EDIT pkg/tui/memory_panel_test.go -->
Find:
```go
	content, readErr := lib.ReadMemoryFile(memoryScopeProject, "MEMORY.md")
	require.NoError(t, readErr)
	require.Equal(t, "# project", content.Content, "the refused panel never touched the library")
	require.Empty(t, lib.resets)
}
```
Replace:
```go
	content, readErr := lib.ReadMemoryFile(memoryScopeProject, "MEMORY.md")
	require.NoError(t, readErr)
	require.Equal(t, "# project", content.Content, "the refused panel never touched the library")
	require.Empty(t, lib.resets)
}

// --- plan 623: the editor's head is a bounded window ------------------------

// memoryEditorText is a file of lines, one "line NN of the memory file" per
// line, numbered from 01: long enough that the editor's head has to choose
// what it pins above the caret.
func memoryEditorText(lines int) string {
	parts := make([]string, lines)
	for i := range parts {
		parts[i] = fmt.Sprintf("line %02d of the memory file", i+1)
	}
	return strings.Join(parts, "\n")
}

// memoryEditorLineStart is the index the 1-based line's first rune sits at,
// or the text's own end past the last line.
func memoryEditorLineStart(value []rune, line int) int {
	n := 1
	for i, r := range value {
		if r == '\n' {
			n++
			if n == line {
				return i + 1
			}
		}
	}
	return len(value)
}

// memoryEditorFixture opens a 60-line file in the editor with the caret on
// the first rune of line 50 and a live renderer behind the panel, so a test
// can lay the editor out at any terminal size.
func memoryEditorFixture(t *testing.T) *memoryPanel {
	t.Helper()
	lib, _, project := newFakeMemoryLibrary(t)
	writeMemoryTestFile(t, project, "MEMORY.md", memoryEditorText(60))
	m := memoryPanelWithLibrary(t, lib)
	m.openDetail(m.files[0][0])
	m.fireDetailAction("Edit")
	m.caret = memoryEditorLineStart(m.value, 50)
	renderer := NewRenderer(&strings.Builder{}, &strings.Builder{})
	renderer.viewportMode = true
	renderer.overlayActive = true
	m.sel = &rawSelector{renderer: renderer, mu: renderer.Mu(), composer: renderer}
	return m
}

// TestMemoriesPanelEditorHeadKeepsTheLinesAboveTheCaret pins the editor's
// head as a bounded window: the title, one row naming the lines it left out,
// and the two lines nearest the caret — never the whole file above it.
func TestMemoriesPanelEditorHeadKeepsTheLinesAboveTheCaret(t *testing.T) {
	text := memoryEditorText(60)
	m := memoryEditorFixture(t)

	p := m.editorPanel()
	require.Len(t, p.head, 4, "the head is the title, the omitted-lines row and the two lines above the caret")
	require.Contains(t, stripANSI(p.head[0].text), "MEMORY.md", "the title leads the head")
	require.Equal(t, "… 47 more lines above", p.head[1].text)
	require.Same(t, &panelHintStyle, p.head[1].style, "the omitted-lines row reads as a hint, not as file content")
	require.Equal(t, "line 48 of the memory file", p.head[2].text)
	require.Equal(t, "line 49 of the memory file", p.head[3].text)

	require.NotNil(t, p.field, "the caret's own line is the field")
	require.Equal(t, "line 50 of the memory file", string(p.field.text))
	require.Equal(t, 0, p.field.cursor, "the caret keeps its column inside the line it stands on")

	require.Len(t, p.body, 10, "every line below the caret still rides the body")
	require.Equal(t, "line 51 of the memory file", p.body[0].text)
	require.Equal(t, "line 60 of the memory file", p.body[9].text)
	require.Equal(t, text, string(m.value), "the head window never cuts the text the editor saves")
}

// TestMemoriesPanelEditorHeadBoundaryCases pins the head window at its edges:
// an empty file, a single line, exactly the capped lines above the caret, one
// line past the cap, and one line longer than a screen is wide.
func TestMemoriesPanelEditorHeadBoundaryCases(t *testing.T) {
	huge := strings.Repeat("x", 500)
	cases := []struct {
		name      string
		value     string
		caret     int
		wantHead  []string
		wantField string
		wantBody  int
	}{
		{
			name:      "empty file",
			value:     "",
			caret:     0,
			wantHead:  nil,
			wantField: "",
			wantBody:  0,
		},
		{
			name:      "single line",
			value:     "only line",
			caret:     len("only line"),
			wantHead:  nil,
			wantField: "only line",
			wantBody:  0,
		},
		{
			name:      "exactly the capped lines above",
			value:     "one\ntwo\nthree",
			caret:     len("one\ntwo\n"),
			wantHead:  []string{"one", "two"},
			wantField: "three",
			wantBody:  0,
		},
		{
			name:      "one line past the cap",
			value:     "one\ntwo\nthree\nfour",
			caret:     len("one\ntwo\nthree\n"),
			wantHead:  []string{"… 1 more line above", "two", "three"},
			wantField: "four",
			wantBody:  0,
		},
		{
			name:      "caret at the end of the last line",
			value:     "one\ntwo\nthree",
			caret:     len("one\ntwo\nthree"),
			wantHead:  []string{"one", "two"},
			wantField: "three",
			wantBody:  0,
		},
		{
			name:      "one line longer than the screen",
			value:     huge,
			caret:     len(huge),
			wantHead:  nil,
			wantField: huge,
			wantBody:  0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := &memoryPanel{lib: &fakeMemoryLibrary{}, editingRel: "MEMORY.md"}
			m.screen = memoryScreenDetail
			m.openEditor(tc.value)
			m.caret = tc.caret

			p := m.editorPanel()
			require.Len(t, p.head, 1+len(tc.wantHead), "the head is the title plus the windowed lines above the caret")
			for i, want := range tc.wantHead {
				require.Equal(t, want, p.head[i+1].text)
			}
			require.NotNil(t, p.field)
			require.Equal(t, tc.wantField, string(p.field.text))
			require.Equal(t, tc.caret-multilineLineStart(m.value, tc.caret), p.field.cursor)
			require.Len(t, p.body, tc.wantBody)
			require.Equal(t, tc.value, string(m.value), "no case cuts the editor's text")
		})
	}
}

// TestMemoriesPanelEditorWindowFollowsTheCaret pins the window against the
// caret's own keys: moving up pulls one line back out of the omitted count,
// moving down folds it away again, Home and End leave the window alone, and a
// newline typed before the caret line keeps the caret on its own line.
func TestMemoriesPanelEditorWindowFollowsTheCaret(t *testing.T) {
	m := memoryEditorFixture(t)

	m.editorKey(parsedKey{kind: rawKeyUp})
	p := m.editorPanel()
	require.Len(t, p.head, 4)
	require.Equal(t, "… 46 more lines above", p.head[1].text)
	require.Equal(t, "line 47 of the memory file", p.head[2].text)
	require.Equal(t, "line 48 of the memory file", p.head[3].text)
	require.Equal(t, "line 49 of the memory file", string(p.field.text))
	require.Equal(t, 0, p.field.cursor)
	require.Len(t, p.body, 11)

	m.editorKey(parsedKey{kind: rawKeyEnd})
	p = m.editorPanel()
	require.Equal(t, "line 49 of the memory file", string(p.field.text))
	require.Equal(t, len("line 49 of the memory file"), p.field.cursor, "End moves the caret inside the line, not the window")
	require.Equal(t, "… 46 more lines above", p.head[1].text)

	m.editorKey(parsedKey{kind: rawKeyHome})
	require.Equal(t, 0, m.editorPanel().field.cursor)

	m.editorKey(parsedKey{kind: rawKeyDown})
	p = m.editorPanel()
	require.Equal(t, "line 50 of the memory file", string(p.field.text))
	require.Equal(t, "… 47 more lines above", p.head[1].text)
	require.Equal(t, "line 48 of the memory file", p.head[2].text)
	require.Equal(t, "line 49 of the memory file", p.head[3].text)
	require.Len(t, p.body, 10)

	// A newline typed at the head of line 50 makes that blank line the line
	// above the caret: the window shows it as context, and the caret stands at
	// the head of the line it was on.
	m.editorKey(parsedKey{kind: rawKeyEnter})
	p = m.editorPanel()
	require.Equal(t, "line 50 of the memory file", string(p.field.text))
	require.Equal(t, 0, p.field.cursor)
	require.Equal(t, "… 48 more lines above", p.head[1].text)
	require.Equal(t, "line 49 of the memory file", p.head[2].text)
	require.Equal(t, "", p.head[3].text, "the blank line just typed is the nearest line above the caret")
	require.Equal(t, strings.Replace(memoryEditorText(60), "line 50 of the memory file", "\nline 50 of the memory file", 1), string(m.value))
	require.Len(t, p.body, 10, "the lines below the caret are the lines it was followed by")
}

// TestMemoriesPanelEditorLayoutFitsTheTerminal pins the panel's laid-out
// height against the room the terminal gives it: the bounded head leaves the
// caret's row, the field bar, the body window's scroll note and the hint all
// inside the panel, and the body's note counts the lines the window left out.
func TestMemoriesPanelEditorLayoutFitsTheTerminal(t *testing.T) {
	defer setForcedTermSize(0, 0)
	for _, tc := range []struct {
		width, height int
		wantRows      int
		wantLines     int
		wantLastBody  string
		wantNote      string
	}{
		{80, 24, 11, 12, "line 51 of the memory file", "↓ 9 more"},
		{120, 40, 19, 19, "line 58 of the memory file", "↓ 2 more"},
	} {
		setForcedTermSize(tc.width, tc.height)
		m := memoryEditorFixture(t)
		require.Equal(t, tc.wantRows, m.sel.panelRows(), "the panel's room at %dx%d", tc.width, tc.height)

		p := m.editorPanel()
		layout := p.layout(m.sel.panelWidth(), tc.wantRows, 0, true)
		require.Len(t, layout.lines, tc.wantLines, "the panel fits the room at %dx%d", tc.width, tc.height)
		require.LessOrEqual(t, len(layout.lines), tc.wantRows+1)

		require.Equal(t, 6, layout.caretRow, "the caret's row sits under the title and the three head rows")
		require.Less(t, layout.caretRow, tc.wantRows, "the caret's row is inside the panel's room")

		plain := make([]string, len(layout.lines))
		for i, line := range layout.lines {
			plain[i] = stripANSI(line)
		}
		require.Contains(t, plain[0], "MEMORY.md")
		require.Contains(t, plain[1], "… 47 more lines above")
		require.Equal(t, "  line 48 of the memory file", plain[2])
		require.Equal(t, "  line 49 of the memory file", plain[3])
		require.Contains(t, plain[layout.caretRow], "line 50 of the memory file")
		require.Equal(t, "  "+tc.wantLastBody, plain[len(plain)-3])
		require.Equal(t, "  "+tc.wantNote, plain[len(plain)-2])
		require.Equal(t, "  "+memoryEditorHint, plain[len(plain)-1])
	}
}

// TestMemoriesPanelEditorPaintKeepsTheCaretOnScreen pins the defect against a
// real paint: a long file's editor used to lay its whole head out above the
// field, so the frame ran far past the terminal's rows, the transcript lost
// its room and the caret's line was never painted.
func TestMemoriesPanelEditorPaintKeepsTheCaretOnScreen(t *testing.T) {
	const width, height = 80, 24
	r := newComposerRenderer(t, width, height)
	m := memoryEditorFixture(t)
	m.sel = &rawSelector{renderer: r, mu: r.Mu(), composer: r}

	r.BeginComposerOverlay()
	r.SetOverlayPanel(m.editorPanel(), false, true)
	r.mu.Lock()
	r.paintViewportLocked()
	painted := append([]string(nil), r.vpPainted...)
	bodyHeight := r.vpBodyHeight
	caretRow, caretShown := r.cursorScreenRow, r.cursorShown
	r.mu.Unlock()

	require.GreaterOrEqual(t, bodyHeight, 1, "the transcript keeps its own rows under the editor")
	require.LessOrEqual(t, len(painted), height, "the frame the editor paints fits the terminal")
	require.True(t, caretShown, "the editor's caret is on screen")
	require.Greater(t, caretRow, 0)
	require.LessOrEqual(t, caretRow, height)
	require.Contains(t, stripANSI(painted[caretRow-1]), "line 50 of the memory file",
		"the caret stands on the row its own line is painted on")
	require.Contains(t, stripANSI(painted[len(painted)-1]), memoryEditorHint, "the hint is on the screen's last row")
	r.EndOverlay()
}
```

**Verify**（本步预期**红**，且是真实断言失败、不是编译失败也不是 `no tests to run`）：

```bash
go test -tags fts5 ./pkg/tui -run '^TestMemoriesPanelEditorHeadKeepsTheLinesAboveTheCaret$|^TestMemoriesPanelEditorHeadBoundaryCases$|^TestMemoriesPanelEditorWindowFollowsTheCaret$|^TestMemoriesPanelEditorLayoutFitsTheTerminal$|^TestMemoriesPanelEditorPaintKeepsTheCaretOnScreen$' -count=1 -v > /tmp/plan623-red.log 2>&1
echo "exit=$?"                     # 非 0
grep -c '^--- FAIL:' /tmp/plan623-red.log    # 恰 5
grep -c '^--- PASS:' /tmp/plan623-red.log    # 0
grep -c 'no tests to run' /tmp/plan623-red.log   # 0
grep -c '\[build failed\]' /tmp/plan623-red.log  # 0
```

5 条失败测试名与首要失败断言（基线树实跑原文，见 `## 评审记录` 的红态记录）：

- `TestMemoriesPanelEditorHeadKeepsTheLinesAboveTheCaret`：`require.Len(p.head, 4, "the head is the title, the omitted-lines row and the two lines above the caret")` → `should have 4 item(s), but has 50`；
- `TestMemoriesPanelEditorHeadBoundaryCases`（子测试 `one_line_past_the_cap`）：`expected: "… 1 more line above", actual: "one"`；
- `TestMemoriesPanelEditorWindowFollowsTheCaret`：`require.Len(p.head, 4)`（`rawKeyUp` 之后）→ `should have 4 item(s), but has 49`；
- `TestMemoriesPanelEditorLayoutFitsTheTerminal`：`require.Len(layout.lines, 12, "the panel fits the room at 80x24")` → `should have 12 item(s), but has 58`；
- `TestMemoriesPanelEditorPaintKeepsTheCaretOnScreen`：`require.LessOrEqual(len(painted), height, "the frame the editor paints fits the terminal")` → `"60" is not less than or equal to "24"`。

确认全红后再进 Step 2；若出现编译失败或 `no tests to run` → `STOP 4`。

### Step 2: 编辑器 head 改为有界窗口（生产代码，2 个 EDIT 块，累计 K = 3）

先加常量（紧贴 `memoryDetailLineCap`），再改 `editorPanel` 的 head 组装与注释。两块都在 `pkg/tui/memory_panel.go`，顺序不可颠倒（第二块直接用第一块的常量）。

块 2（本步第 1 块，累计第 2 块）：

<!-- EDIT pkg/tui/memory_panel.go -->
Find:
```go
// memoryDetailLineCap is how many numbered content lines a detail view draws.
// A memory file is a document, not a log; a scope whose core file grew past
// this many lines is opened in the editor to read the rest.
const memoryDetailLineCap = 200
```
Replace:
```go
// memoryDetailLineCap is how many numbered content lines a detail view draws.
// A memory file is a document, not a log; a scope whose core file grew past
// this many lines is opened in the editor to read the rest.
const memoryDetailLineCap = 200

// memoryEditorHeadLineCap is how many complete lines above the caret's own
// line the editor pins in its head. A panel's head is not a scrolling window:
// it is redrawn above the field on every keystroke, so a long file would push
// the caret's line off the screen. The two lines nearest the caret are the
// context a person reads while editing; the lines above them are named by one
// omitted-lines row and come back into view as the caret moves up.
const memoryEditorHeadLineCap = 2
```

块 3（本步第 2 块，累计第 3 块 = K_total）：改 `editorPanel` 的注释与 head 组装；body、hint、`p.field` 一字不动。

<!-- EDIT pkg/tui/memory_panel.go -->
Find:
```go
// editorPanel lays the multiline editor out the way every editor here does:
// the lines above the caret pinned in the head, the caret's line the field,
// the lines below riding the body.
func (m *memoryPanel) editorPanel() slashPanel {
	b := newPanelBuilder()
	if m.editingRel == "" {
		b.title("New note")
		b.subtitle("Saves to " + memoryScopeLabel(m.scope()))
	} else {
		title := memoryShortPath(m.editingRel)
		if m.row.Core {
			title += " " + panelAccentStyle.Render("[core]")
		}
		b.title(title)
	}
	m.panelMessages(b)
	start := multilineLineStart(m.value, m.caret)
	if start > 0 {
		for _, line := range strings.Split(string(m.value[:start-1]), "\n") {
			b.subtitle(line)
		}
	}
	end := multilineLineEnd(m.value, m.caret)
```
Replace:
```go
// editorPanel lays the multiline editor out the way every editor here does:
// the lines above the caret pinned in the head, the caret's line the field,
// the lines below riding the body. The head is a bounded window — only the
// memoryEditorHeadLineCap lines nearest the caret stay pinned, under one row
// naming the lines it left out — so the caret's own line stays on screen
// whatever the file's length. The window is the head's alone: the body keeps
// every line below the caret for the layout's own scroll window, and the text
// the editor saves is never cut.
func (m *memoryPanel) editorPanel() slashPanel {
	b := newPanelBuilder()
	if m.editingRel == "" {
		b.title("New note")
		b.subtitle("Saves to " + memoryScopeLabel(m.scope()))
	} else {
		title := memoryShortPath(m.editingRel)
		if m.row.Core {
			title += " " + panelAccentStyle.Render("[core]")
		}
		b.title(title)
	}
	m.panelMessages(b)
	start := multilineLineStart(m.value, m.caret)
	if start > 0 {
		above := strings.Split(string(m.value[:start-1]), "\n")
		if len(above) > memoryEditorHeadLineCap {
			hidden := len(above) - memoryEditorHeadLineCap
			b.head = append(b.head, panelLine{
				lead:  panelIndent,
				text:  fmt.Sprintf("… %d more line%s above", hidden, memoryPluralSuffix(hidden)),
				style: &panelHintStyle,
			})
			above = above[hidden:]
		}
		for _, line := range above {
			b.subtitle(line)
		}
	}
	end := multilineLineEnd(m.value, m.caret)
```

**Verify**（绿）：

```bash
gofmt -l pkg/tui/memory_panel.go pkg/tui/memory_panel_test.go          # 无输出
go vet -tags fts5 ./pkg/tui                                            # exit 0
go test -tags fts5 ./pkg/tui -run '^TestMemoriesPanelEditorHeadKeepsTheLinesAboveTheCaret$|^TestMemoriesPanelEditorHeadBoundaryCases$|^TestMemoriesPanelEditorWindowFollowsTheCaret$|^TestMemoriesPanelEditorLayoutFitsTheTerminal$|^TestMemoriesPanelEditorPaintKeepsTheCaretOnScreen$' -count=1 -v > /tmp/plan623-new.log 2>&1
echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan623-new.log   # 恰 5
grep -c '^--- FAIL:' /tmp/plan623-new.log                   # 0
grep -c 'no tests to run' /tmp/plan623-new.log              # 0
go test -tags fts5 ./pkg/tui -run '^TestMemoriesPanel|^TestSlashPanel' -count=1 -v > /tmp/plan623-reg.log 2>&1
echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan623-reg.log   # 恰 29
grep -c '^--- FAIL:' /tmp/plan623-reg.log                   # 0
go test -tags fts5 ./pkg/architecture -count=1              # ok .../pkg/architecture
```

同一 Verify 修复一次后第二次仍失败 → `STOP 5`；回归失败落在非本计划改动的 peer 文件上 → `STOP 6`。

## Test plan

新增（都在 `pkg/tui/memory_panel_test.go`，见 Step 1 的块）：

1. `TestMemoriesPanelEditorHeadKeepsTheLinesAboveTheCaret` —— 缺陷回归（60 行文件、caret 在 `line 50` 行首）：head 恰 4 行（title / `… 47 more lines above`（`&panelHintStyle`）/ `line 48` / `line 49`）；`p.field.text == "line 50 of the memory file"`、`field.cursor == 0`；body 是 `line 51 .. line 60` 共 10 行；`string(m.value)` 与原文逐字相同（窗口不截断保存文本）。参照 `TestMemoriesPanelDetailCoreHasNoDelete` 的面板字段断言写法与 `TestMemoriesPanelFieldClickPlacesCaret` 的编辑器夹具写法。
2. `TestMemoriesPanelEditorHeadBoundaryCases` —— 边界表（子测试）：空文件（head 只有 title，field 空）、单行、光标行上方恰好 2 行（无指示行）、上方 3 行（`… 1 more line above`，验证 `memoryPluralSuffix`）、caret 在最后一行行尾、超过一屏宽的 500 字符单行（head 仍只有 title，field 原文给全，不截断）。每条都断言 `p.field.cursor == caret - multilineLineStart(...)` 与 `string(m.value)` 不变。
3. `TestMemoriesPanelEditorWindowFollowsTheCaret` —— 窗口随 caret 走：`rawKeyUp`（`… 46 more lines above` + `line 47`/`line 48`，field `line 49`，body 11 行）、`rawKeyEnd`（只动行内列，head 不动）、`rawKeyHome`、`rawKeyDown`（回到 `… 47 more lines above`，body 10 行）、`rawKeyEnter`（在 `line 50` 行首插入换行：新空行成为 caret 上方最近的行，head 为 `… 48 more lines above` / `line 49` / `""`，caret 仍在自己那一行行首，`m.value` 恰为插入一个 `\n` 后的全文）。
4. `TestMemoriesPanelEditorLayoutFitsTheTerminal` —— 布局契约两个终端尺寸：80x24（`panelRows()==11`，`len(layout.lines)==12`、`caretRow==6<11`、body 窗口 1 行 `line 51` + `↓ 9 more` + hint）与 120x40（`panelRows()==19`，`len(layout.lines)==19`、`caretRow==6<19`、body 窗口 8 行到 `line 58` + `↓ 2 more` + hint）；同时钉住 head 的 4 行在 layout 里的顺序与文本（`plain[0..3]`）。证明「body 不裁剪 + `layout` 既有窗口」已把面板高度约束在终端分给它的行数内，且计数等于真实剩余行数（`60 - 50 = 10` → 1 显示 + 9 隐藏；8 显示 + 2 隐藏）。
5. `TestMemoriesPanelEditorPaintKeepsTheCaretOnScreen` —— 真实整帧绘制回归（`newComposerRenderer(t, 80, 24)` + `BeginComposerOverlay` + `SetOverlayPanel(p, false, true)` + `paintViewportLocked`）：`vpBodyHeight >= 1`（对话区不被压空）、`len(vpPainted) <= 24`（帧不超屏）、`cursorShown` 且 `1 <= cursorScreenRow <= 24`、`vpPainted[cursorScreenRow-1]` 含 `"line 50 of the memory file"`、最后一行含 `memoryEditorHint`。

既有回归（必须保持全绿，不改）：

- `go test -tags fts5 ./pkg/tui -run '^TestMemoriesPanel|^TestSlashPanel' -count=1 -v` → 29 个 `--- PASS:`、0 个 `--- FAIL:`（22 个既有 `TestMemoriesPanel*` + 2 个 `TestSlashPanel*` + 5 个新增；其中 `TestMemoriesPanelFieldClickPlacesCaret` 的 3 行文本 caret 在最后一行 = 上方恰好 2 行，head 行数与 `fieldRow` 映射保持不变，`TestMemoriesPanelHintsMatchPrototype` 的 `editorPanel().hint` 保持逐字）。
- `go test -tags fts5 ./pkg/architecture -count=1` → ok（本计划不新增文件、不新增 import）。
- `gofmt -l` 无输出；`go vet -tags fts5 ./pkg/tui` 无输出。

## Done criteria

- [ ] `git status --porcelain -- pkg/tui/memory_panel.go pkg/tui/memory_panel_test.go` 只输出这两行改动（提交后无输出；若简报要求留工作区，则恰好两行 ` M`），且 `git status --porcelain -- .` 不出现其它文件。
- [ ] `gofmt -l pkg/tui/memory_panel.go pkg/tui/memory_panel_test.go` 无输出。
- [ ] `go vet -tags fts5 ./pkg/tui` 退出码 0。
- [ ] 新测试绿：下方命令 `grep -c '^--- PASS:'` 恰为 5、`grep -c '^--- FAIL:'` 为 0、`grep -c 'no tests to run'` 为 0、退出码 0。
- [ ] 回归绿：下方命令 `grep -c '^--- PASS:'` 恰为 29、`grep -c '^--- FAIL:'` 为 0、退出码 0。
- [ ] 架构门禁绿：`go test -tags fts5 ./pkg/architecture -count=1` 输出 `ok`。
- [ ] 契约落位（在最终树实跑）：`grep -c 'memoryEditorHeadLineCap' pkg/tui/memory_panel.go` 为 5；`grep -c 'more line%s above' pkg/tui/memory_panel.go` 为 1；`grep -c '^const memoryEditorHeadLineCap = 2$' pkg/tui/memory_panel.go` 为 1。
- [ ] 测试落位：`grep -c '^func TestMemoriesPanelEditorHead\|^func TestMemoriesPanelEditorWindow\|^func TestMemoriesPanelEditorLayout\|^func TestMemoriesPanelEditorPaint' pkg/tui/memory_panel_test.go` 为 5；`grep -c '^func TestMemoriesPanel' pkg/tui/memory_panel_test.go` 为 27（22 既有 + 5 新增）。
- [ ] 未加新文件、未加新 import：`git diff --stat -- pkg/tui/memory_panel.go pkg/tui/memory_panel_test.go` 只有这两个文件；`git diff -U0 -- pkg/tui/memory_panel.go | grep -c '^+[[:space:]]*"'` 为 0（diff 里没有新增 import 行）。
- [ ] 提交（或按简报留工作区）：`git log -1 --format='%s%n%b'` 主题形如 `fix(tui): ...`，正文含 footer `Executed-by: qkey/deepseek-flash@max`，且 `scripts/check-commit-message.sh` 通过（若仓库无该脚本则跳过并在报告注明）。

```bash
go test -tags fts5 ./pkg/tui -run '^TestMemoriesPanelEditorHeadKeepsTheLinesAboveTheCaret$|^TestMemoriesPanelEditorHeadBoundaryCases$|^TestMemoriesPanelEditorWindowFollowsTheCaret$|^TestMemoriesPanelEditorLayoutFitsTheTerminal$|^TestMemoriesPanelEditorPaintKeepsTheCaretOnScreen$' -count=1 -v > /tmp/plan623-new.log 2>&1
echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan623-new.log; grep -c '^--- FAIL:' /tmp/plan623-new.log; grep -c 'no tests to run' /tmp/plan623-new.log
go test -tags fts5 ./pkg/tui -run '^TestMemoriesPanel|^TestSlashPanel' -count=1 -v > /tmp/plan623-reg.log 2>&1
echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan623-reg.log; grep -c '^--- FAIL:' /tmp/plan623-reg.log; grep -c 'no tests to run' /tmp/plan623-reg.log
```

```bash
grep -c 'memoryEditorHeadLineCap' pkg/tui/memory_panel.go
grep -c 'more line%s above' pkg/tui/memory_panel.go
grep -c '^const memoryEditorHeadLineCap = 2$' pkg/tui/memory_panel.go
grep -c '^func TestMemoriesPanelEditorHead\|^func TestMemoriesPanelEditorWindow\|^func TestMemoriesPanelEditorLayout\|^func TestMemoriesPanelEditorPaint' pkg/tui/memory_panel_test.go
grep -c '^func TestMemoriesPanel' pkg/tui/memory_panel_test.go
```

## STOP conditions

1. Step 0 的摘录锚点与 `## Current state` 的**内容**不符（`memoryDetailLineCap` 常量、`memoryPanel` 编辑器字段、`openEditor`/`editorDirty`、`editorPanel` 函数体任一段对不上；只允许行号移动、只允许 616 已注明的预期状态）。
2. 前置计划 616 的契约符号缺失：`grep -c '^func memoryPanelWithLibrary'`/`^func writeMemoryTestFile`/`^func newComposerRenderer`/`^func setForcedTermSize`/`^func stripANSI(` 任一不为 1，或 `m.editorPanel()` 不再把光标行放进 `p.field`。
3. 实现本契约需要改 `## Scope` 之外的文件（例如必须动 `pkg/tui/render.go` 的 `slashPanel.layout`、`panelBuilder`、`pkg/tui/overlays.go` 的 `showPanel`、`pkg/tui/reducer.go` 的整帧绘制）；不要偷偷改，停下报告并说明为什么清单不够。
4. Step 1 的 Verify 不是「真实断言失败」：退出码虽非 0，但日志里是 `[build failed]`/编译错误、或出现 `no tests to run`、或 5 个测试没有全部 `--- FAIL:`（`grep -c '^--- FAIL:'` 不等于 5）。
5. 同一 Verify 修复一次后第二次仍失败：停止并附上两次完整输出（含 `exit=` 与 `grep -c` 计数）。
6. 回归失败点落在本计划没改的 peer 文件上（例如 `TestSlashPanelLayoutUnchangedWithoutTail`、`TestMemoriesPanelDetailCoreHasNoDelete` 之类被其它计划改动的行为）：原样上报，不修、不回退、不绕过。
7. 架构门禁 `./pkg/architecture` 失败（fan-out/分层/文件名/import 分组/SQL 快照任何一条）：本计划不新增文件与 import，失败说明基线或契约已被改变，停下报告。
8. 发现要改状态库结构、SQL 字面量或 schema 迁移才能实现（本计划纯渲染，正常不会触发）：绝不擅自加列/加表/改迁移，停下报告。
9. 发现 `TestMemoriesPanelFieldClickPlacesCaret` 或 `TestMemoriesPanelHintsMatchPrototype` 的红是**语义变化**而不是行号/夹具：停下报告（不许改既有测试去迁就本改动）。

## Maintenance notes

- **性能**：`editorPanel()` 每次按键仍按 `strings.Split` 读一遍光标行上方的文本（O(上方行数)），与改前相同；新增工作只是 `len(above)` 比较与一次切片，无新增分配级别。head 行数固定 ≤ 4，`layout` 的 head 展开从 O(N) 降到 O(1)（60 行文件从 58 行输出降到 12 行）；同尺寸下整帧从 60 行降到 24 行（= 终端行数）。
- **内存/资源**：body 仍把光标行下方全部行交给 `layout`（每帧按宽度折行），与改前一致；没有新的 goroutine、文件句柄或缓存。窗口是纯函数，不持有状态，回滚风险极低。
- **无界输入**：行数维度已有界（head ≤ 4 逻辑行，新建笔记屏 ≤ 5）。**剩余限制**：① 单行超长时 `panelLine` 仍会按宽度折行（所有面板 head 的既有行为，`multilineEditorPanel` 同样如此），且 `panelField` 不横向滚动——实测（80x24，把一条长行紧贴 caret 上方）：200 字符 → headRows=5、painted 24 贴合；500 字符 → headRows=9、painted 24、`vpBodyHeight=6`；**1400 字符 → headRows=21、layout 29 行、`len(vpPainted)=31 > 24`、`cursorScreenRow=26`（caret 再次落屏外）**；即 ≳1.1 KB 的单逻辑行即可把整帧顶出 24 行终端。本计划不改（需宽度感知的省略或横向滚动，另立计划）；② 终端矮于 ~24 行时（固定地板 head 4 + 输入条 4 + hint 1 与 `room := maxInt(1, …)` 下限）面板在任何 <~24 行终端都比 `panelRows` 高；实测 h=24 painted=24、h=20/16 贴着终端、h=12 painted=14（超 2 行）——属既有行为，本计划未放大。
- **跨平台**：只改字符串与切片，无路径、无 locale、无时间格式；Windows/macOS/Linux 的终端宽度计算走既有 `displayLineWidth`。省略指示行含 `…`（非 ASCII），与同文件既有 `… %d more lines — Edit reads the whole file` 一致，字体处理同层；无新字形（`↑/↓` 已在本面板用过）。
- **与 616/611/626 的边界**：不改 616 的字段/文案/点击契约；`p.head` 新增一行会移动 `fieldRow`（`headRows + 2`），但 `fieldRow`、`onFieldBar`、`placeFieldClick` 都是从同一个 `slashPanel` 现算的，点击映射逐行自洽（`TestMemoriesPanelFieldClickPlacesCaret` 固定住 3 行文本这一恰好等于新窗口的场景）。召回面板与 611（重置水位线）/626（文档与死包装清理）都不碰本文件；`pkg/tui/overlays.go` 的 `multilineEditorPanel`（/config textarea 与提问编辑器）有同一「head 全量堆叠」问题——**刻意延后**：它不在本计划 In scope，修它会与审批/提问面板的既有测试和文案一并变动，需要单独计划。
- **reviewer 必查点**：`… %d more line%s above` 是否与 `memoryPluralSuffix` 配合（`… 1 more line above`）、`&panelHintStyle` 是否真的落在了 `b.head` 那一行、body 是否仍全量（没被顺手裁掉）、`m.value` 未被窗口影响、`layout` 的 `caretRow` 断言在 24/40 行两种尺寸下都过。
- **回滚**：单提交，`git revert` 即可；回滚后编辑器恢复把光标上方全部行塞进 head 的旧行为，无数据迁移、无状态遗留。

## 评审记录

### 起草 dry-run 自验（作者实跑）

**基线树与专属树**：基线 `/private/tmp/memory-plans-gen/base/for-623`（= w1-src + 616 最终 19 块）；作者用
`python3 /tmp/memory-plans-gen/mktree.py /tmp/dry-623 --from-tree /private/tmp/memory-plans-gen/base/for-623 --go` 建红态树，用 `/tmp/dry-623b` 建绿态树（同样命令）。所有测试在 `/private/tmp/dry-623*` 里跑，`PKG_CONFIG_PATH="$TREE/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`、`FOREBRAIN_HOME="$TREE/.home"`、`GOTMPDIR="$TREE/.gotmp"`、`CGO_ENABLED=1`、`-tags fts5`，共享默认 `GOCACHE`；跑完已删除 `/private/tmp/mech-623`、`/private/tmp/dry-623`、`/private/tmp/dry-623b`。主检出只读（仅 `read_file`/`grep`）。

**回放命令与结果**

```bash
python3 /tmp/memory-plans-gen/replay.py --plan <计划> --tree /tmp --list-blocks
# 1: edit pkg/tui/memory_panel_test.go | content, readErr := lib.ReadMemoryFile(memoryScopeProject, "MEMORY.md"
# 2: edit pkg/tui/memory_panel.go      | // memoryDetailLineCap is how many numbered content lines a detail vie
# 3: edit pkg/tui/memory_panel.go      | // editorPanel lays the multiline editor out the way every editor here

python3 /tmp/memory-plans-gen/replay.py --plan <计划> --tree /tmp/dry-623 --upto-block 1
# OK 623-tui-memory-editor-windowed-head.md: edits=1 new_files=0 files=pkg/tui/memory_panel_test.go

python3 /tmp/memory-plans-gen/replay.py --plan <计划> --tree /tmp/dry-623b
# OK 623-tui-memory-editor-windowed-head.md: edits=3 new_files=0 files=pkg/tui/memory_panel.go,pkg/tui/memory_panel_test.go
```

**红态（`--upto-block 1`，即 K_red = 1）**：`go test -tags fts5 ./pkg/tui -run '<5 个新测试名精确锚定>' -count=1 -v`
→ `exit=1`、`grep -c '^--- PASS:' = 0`、`grep -c '^--- FAIL:' = 5`、`no tests to run = 0`、`[build failed] = 0`（真实断言失败，非编译失败）。失败原文：

- `TestMemoriesPanelEditorHeadKeepsTheLinesAboveTheCaret`：`memory_panel_test.go:1160 … head 列表 should have 4 item(s), but has 50`（head 是 title + `line 01 .. line 49`）；
- `TestMemoriesPanelEditorHeadBoundaryCases/one_line_past_the_cap`：`memory_panel_test.go:1249 … expected: "… 1 more line above", actual: "one"`（该表里另外 5 个子测试在基线上本就通过：它们的 head 行数未超过旧行为，属预期）；
- `TestMemoriesPanelEditorWindowFollowsTheCaret`：`memory_panel_test.go:1269 … should have 4 item(s), but has 49`（`rawKeyUp` 后 head 是 title + `line 01 .. line 48`）；
- `TestMemoriesPanelEditorLayoutFitsTheTerminal`：`memory_panel_test.go:1330 … should have 12 item(s), but has 58`（80x24：head 50 + 空白/输入条 5 + body 窗口 1 + 滚动计数 1 + hint 1）；
- `TestMemoriesPanelEditorPaintKeepsTheCaretOnScreen`：`memory_panel_test.go:1371 … "60" is not less than or equal to "24"`（整帧 60 行画在 24 行终端上）。

**绿态（全量 3 块，K_total = 3）**

- `gofmt -l pkg/tui/memory_panel.go pkg/tui/memory_panel_test.go` → 无输出；
- `go vet -tags fts5 ./pkg/tui` → `exit=0`，无输出；
- 新测试：`--- PASS:` 恰 5、`--- FAIL:` 0、`no tests to run` 0、`exit=0`（5 个测试名：`TestMemoriesPanelEditorHeadKeepsTheLinesAboveTheCaret`、`TestMemoriesPanelEditorHeadBoundaryCases`（6 个子测试）、`TestMemoriesPanelEditorWindowFollowsTheCaret`、`TestMemoriesPanelEditorLayoutFitsTheTerminal`、`TestMemoriesPanelEditorPaintKeepsTheCaretOnScreen`）；
- 回归 `-run '^TestMemoriesPanel|^TestSlashPanel'` → `exit=0`、`--- PASS:` 恰 29（22 个既有 `TestMemoriesPanel*` + 2 个 `TestSlashPanel*` + 5 个新增）、`--- FAIL:` 0、`no tests to run` 0；
- `go test -tags fts5 ./pkg/architecture -count=1` → `ok github.com/forebrain-harness/forebrain-harness/pkg/architecture`；
- Done criteria 的 grep 计数在绿态树实跑：`memoryEditorHeadLineCap` = 5、`more line%s above` = 1、`^const memoryEditorHeadLineCap = 2$` = 1、4 个新测试名前缀 = 5、`^func TestMemoriesPanel` = 27、`git diff -U0` 的新增行里 import 行 = 0。

**反证（mutation，均在 `/tmp/dry-623b` 副本上改生产文件、跑 5 个新测试、随后用备份恢复并 `diff` 确认 0 行差异）**

1. **去掉 head 上限**（把 `if len(above) > memoryEditorHeadLineCap {` 改成 `if false {`）→ 5 个测试全部 `--- FAIL:`（`should have 4 item(s), but has 50` / `expected "… 1 more line above", actual "one"` / `should have 4 item(s), but has 49` / `should have 12 item(s), but has 58` / `"60" is not less than or equal to "24"`），与红态一致；
2. **去掉省略指示行、保留切片**（删掉 `b.head = append(b.head, panelLine{…})` 那 5 行，只留 `above = above[hidden:]`）→ 4 个 FAIL（`HeadKeeps`、`HeadBoundaryCases`、`WindowFollows`、`Layout`），`Paint` 仍 PASS —— 因为面板高度已受约束，这条 mutation 只被断言 head 内容的测试抓住，说明指示行不是「顺手加」的装饰而是被钉住的契约；
3. **去掉 body 行**（删掉 `if end < len(m.value) { … }` 整段）→ 3 个 FAIL（`HeadKeeps` 的 `p.body` 长度、`WindowFollows` 的 body 长度、`Layout` 的 `plain[len-3]`），`HeadBoundaryCases`（该表 body 都为空）与 `Paint` 仍 PASS —— 说明「body 不裁剪」被单独钉住。

**测试片段三问自检**

- helper 签名实读：`newFakeMemoryLibrary(t) (*fakeMemoryLibrary, memory.Root, memory.Root)`、`memoryPanelWithLibrary(t, lib) *memoryPanel`、`writeMemoryTestFile(t, root, rel, content)`、`setForcedTermSize(w, h)`（`0,0` 复原）、`newComposerRenderer(t, w, h) *Renderer`（自带 `EnableViewportMode` 与 `t.Cleanup`）、`stripANSI(s) string`、`m.fireDetailAction("Edit")`/`m.openEditor(text)`/`m.editorKey(parsedKey{kind: rawKey…})` 均为同包既有符号（`grep -c` 各为 1）；
- fake/触发前置：`memoryEditorFixture` 用真实临时库（`FileService`）写 60 行 `MEMORY.md` 再走真实路径 `openDetail → fireDetailAction("Edit") → editorPanel()`，不塞假面板；`m.sel` 的 `Renderer` 是真实 `NewRenderer`（`viewportMode`/`overlayActive` 与既有 `memoryPanelClickFixture` 同型），`Paint` 测试改用 `newComposerRenderer` 走真实绘制；
- mount/stub 默认值：新测试不依赖任何默认终端尺寸（`Layout` 与 `Paint` 各显式 `setForcedTermSize`/`newComposerRenderer` 并 `defer` 还原，其余测试只用 `editorPanel()` 的纯函数结果）；`memoryEditorFixture` 的 `renderer` 不是 stub，未被任何断言之外的逻辑顶掉；`p.field` 的 `style` 断言用 `require.Same(t, &panelHintStyle, …)` 而不是渲染后的字符串比较（避免 SGR 噪声）。

**未跑项及原因**：`go test ./pkg/tui`（整包、非 `-run` 过滤）与全仓 `./...` 未跑——耗时超出单条 < 3 分钟预算，且 `pkg/tui` 的解析/绘制共享路径变动只落在 `/memories` 面板的 head 组装；Windows/Linux 真机未跑（纯函数与字符串逻辑，无平台分支）；真实终端（tmux）拖动手动验证未跑——`Paint` 测试已用真实 `paintViewportLocked` + `vpPainted`/`cursorScreenRow` 给出字节级的整帧证据，交互路径（按键 → `editorKey` → `editorPanel`）由 `WindowFollowsTheCaret` 覆盖。

（后续冷读评审记录由 reviewer/advisor 追加）

### 第 1 轮独立冷读评审（VERDICT: APPROVE）

- **独立评审员（未参与起草）**：`VERDICT: APPROVE`，无 BLOCKER/MAJOR。实跑：3 块（1 测试 + 2 生产，K_red=1/K_total=3）目标 ⊆ 2 In scope；红 `--upto-block 1` exit=1 `--- FAIL:`=5 / PASS=0 / no tests=0 / 无 build failed（首断言原文与计划逐条一致）；全量 3 块绿 `--- PASS:`=5 / FAIL=0；回归 `-run '^TestMemoriesPanel|^TestSlashPanel'` 29 PASS / 0 FAIL；额外整包 `./pkg/tui` ok（236s）；`gofmt` 空、`go vet` exit 0、`./pkg/architecture` ok（2.8s）。
- **实现与 mutation**：`diff -u` 仅 +25/−2（`memoryEditorHeadLineCap = 2` 常量 + `editorPanel` head 组装；body/hint/field 一字未改、无新 import）；reviewer 探针边界验证 head/cursor/body（首行/第 2 行/第 3 行/文件末尾/空/单/2/3 行）；整帧实测 80x24 painted=24、caretScreenRow=19、`vpBodyHeight=11`；120x40 `↓ 2 more` 等与手算一致；mutation 4 组（`if len(above) > cap` → false 5 FAIL；cap 2→3 4 FAIL；删 `panelHintStyle` 1 FAIL；另有去指示行/去 body 循环）均按预期红；10k 行文件 100× `editorPanel()` 158–212ms（≈1.6–2.1ms/键），`layout` 由 10k 行降到 12 行。Done grep 全中（`memoryEditorHeadLineCap`=5、`more line%s above`=1、`^func TestMemoriesPanel`=27 等）；STOP 1..9 闭合；无 `/Users/` 硬编码执行命令；`overlays.go` 的 `multilineEditorPanel` 同型缺陷已在 Out of scope/Maintenance 记为延后（属给定 F23 范围之外）。
- **评审新增 MINOR（CR623-01/02/03，文档级，已全部修净）**：① CR623-01 新建笔记屏 head 含既有 `Saves to …` subtitle → 不变量按屏拆写（已有文件 ≤ 4、新笔记 ≤ 5；窗口只约束上下文行）；② CR623-02 Maintenance「无界输入 ①」补量化实测阈值（≳1.1 KB 单逻辑行在 80x24 下 headRows=21/painted=31/cursorScreenRow=26，caret 可再次落屏外，另立计划）；③ CR623-03 Maintenance「无界输入 ②」改为「固定地板 + room 下限使任何 <~24 行终端都高于 panelRows；实测 h=12 painted=14，属既有、未放大」。
- **评审轮次**：full round = 1（首次冷读直接 APPROVE），无需闭环轮；3 条文档级 MINOR 已随收口编辑修净（不改任何回放块、不改红/绿数字）。未跑项：Windows/Linux 真机、真实终端 tmux 手动验证（`Paint` 测试已用真实 `paintViewportLocked`）、全仓 `./...`。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。5 条新测试 5 PASS、回归 29 PASS、`pkg/architecture` `ok 2.689s`；5 条 grep 门全中（`memoryEditorHeadLineCap` 5、`more line%s above` 1、`^const memoryEditorHeadLineCap = 2$` 1、新测试 5、`^func TestMemoriesPanel` 27）；diff 无新增 import。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-623-memory-editor-head`，提交 `91eb5fab`（`fix(tui): bound the /memories editor head to a window around the caret`）。
- **收口**：ff-only 落 dev `91eb5fab`（未 push）；worktree/分支已删。
- **流程补记**：本轮 reviewer 的合并命令一度漏执行（dev 停在 `2303c8b3`、worktree/分支仍在），下一轮开工前按 `git worktree list` / `git branch --list` 发现并补齐 ff-only + 清理。
