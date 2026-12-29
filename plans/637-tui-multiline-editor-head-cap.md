# Plan 637: 多行编辑器 multilineEditorPanel 的 head 改为有界窗口（F23 同族既有缺陷，623 相邻报告）

- **Generated and delivered by**: qkey/deepseek-flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (round 1 REVISE → 作者修订 → focused 闭环评审 APPROVE；CR637-01..03 全部 CLOSED)

> **Executor instructions**: 按 `## Steps` 顺序逐步执行，每个 Step 末尾的 `**Verify**` 必须亲自跑并核对预期计数（`--- PASS:` / `--- FAIL:` 行数、`no tests to run` 为 0、退出码）。遇到 `## STOP conditions` 里任何一条立即停止并在报告里附上原始输出，不要自行发挥、不要顺手清理别处。只允许修改 `## Scope` 的两个文件；不要改 `plans/README.md`、不要改本计划文件（状态由 reviewer 维护）。所有 `go test` 都在派发给你的 worktree 根执行，带 `-tags fts5`、`CGO_ENABLED=1`、`FOREBRAIN_HOME` 指向临时目录。
>
> **Drift check (run first)**: 在 worktree 根跑
>
> ```bash
> git status --porcelain -- pkg/tui/overlays.go pkg/tui/overlays_test.go
> ```
>
> 干净 worktree 应无输出。随后逐段核对 `## Current state` 里 `pkg/tui/overlays.go` 的 `func multilineEditorPanel`（doc 注释 + 签名 + head 组装那 9 行）与 `pkg/tui/overlays_test.go` 末尾 `TestApprovalTitleWithCanonicalPermissionToolName` 的最后 5 行（追加锚点）。**`Depends on` 的 623 已是基线状态**：`pkg/tui/memory_panel.go` 里 `const memoryEditorHeadLineCap = 2` 与 `… %d more line%s above` 那行（本计划照它的契约做，但**不改** `memory_panel.go`）、以及 616 对 `memory_panel.go`/`memory_panel_test.go` 的改动都在基线里，属**预期**，不是漂移。行号会随它们移动，只有「本计划直接要改的代码块摘录与 `## Current state` 对不上」才触发 `STOP 1`；「`memoryEditorHeadLineCap` 或那句 `… %d more line%s above` 不在 `pkg/tui/memory_panel.go`」→ `STOP 2`（契约符号缺失）。

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW（只改 `multilineEditorPanel` 里 head 的组装：把一个无界 `for` 换成「常量上限 + 一行省略提示」；不改 `p.field`、不改 body、不改 hint、不改点击映射、不改 `multilineLineStart/End`、不改任何其它面板；回滚 = 回退提交）
- **Depends on**: `plans/623-tui-memory-editor-windowed-head.md`（F23 的修复，已在基线；它把同一契约落在 `/memories` 编辑器上，本计划把同型契约落到 `/config` 的多行编辑器上。文件不重叠：623 改 `pkg/tui/memory_panel.go`，本计划改 `pkg/tui/overlays.go`）
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树 post-633 已含 605–633 全部最终块，含 623）

## Owner decisions（本计划已定死的契约，不给执行器留二选一）

1. **head 上下文窗口 N = 2 行**：在 `pkg/tui/overlays.go` 新增同文件常量 `const multilineEditorHeadLineCap = 2`（放在 `func multilineEditorPanel` 的 doc 注释之上）。光标行上方只保留*紧邻光标行*的最后 2 个完整行；上方行数 ≤ 2 时不出现任何省略指示。
2. **省略指示行（逐字定稿，与 623 一字不差）**：光标行上方有 k > 2 行时，head 在 title 之后、被保留的两行之前插入**恰好一行** `… %d more line%s above`，`%d` = `k - 2`；复数后缀**复用 `pkg/tui/commands.go:2969` 的 `pluralSuffix(hidden)`**（`pluralSuffix` 与本文件已存在的 `memoryPluralSuffix` 逐行同义，都是「1 → 空串，其它 → s」；用通用的那个，不新建第三个 helper，也不改 `memory_panel.go`）。样式 `&panelHintStyle`、缩进 `panelIndent`（与 623 的 `memoryPanel.editorPanel` 完全一致）。不写 how-to、不暴露内部字段/键名、不用中点 `·`、不用 emoji。
3. **head 的 chrome 顺序不变**：`Chrome`（或 `pickerHead` 的 title）→ 省略指示行（仅 k > 2 时）→ 保留的上下文行 → `opts.Label`。`opts.Help` 仍在 body（`b.text(panelIndent, opts.Help, &panelHintStyle)`），`hint` 不变。
4. **body 不裁剪、文本不截断**：光标行下方的所有行照旧全部进 `body`，由 `slashPanel.layout` 的既有 `room` 窗口 + `panelScrollNote`（`↓ N more`）唯一负责窗口化与计数；`multilineEditorPanel` 返回的 `p.field.text` 与 `inputMultiline` 交回去的 `InputResult.Text` 一字不改。
5. **光标行永远是 `p.field`**，`p.field = &panelField{text: value[start:end], cursor: cursor - start}` 保持不变；按键语义（`↑/↓/Home/End/Enter/Backspace/Delete` 等）不变，窗口随 cursor 重画，不新增键、不新增滚动状态。
6. **坐标不需要任何改动**（作者已核查，见 `Root cause and evidence` 末段）：field 的行号由 `p.fieldRow(width, rows) = p.headRows(width) + 2`（`pkg/tui/render.go:8595-8600`）动态算出，点击判定走同一函数（`pkg/tui/overlays.go:5868` `onFieldBar`）；`layout.caretRow` 也是按 `len(out.lines)` 现算。所以 head 变短后输入条与光标自动上移，**不存在硬编码偏移**，本计划不动任何坐标代码。
7. **不新建文件、不新增依赖、不改 `memory_panel.go`、不改 `render.go`、无 SQL/schema**；新增的只有 `overlays.go` 里 1 个常量 + 1 段 head 组装，以及 `overlays_test.go` 里 4 个测试函数与 2 个测试夹具 helper。

## Why this matters

`/config` 的多行字段（`prompt`、`system_prompt`、`description`：`pkg/tui/config_panel_schema.go:276/468/474/533/534/603`）打开的就是这个编辑器。它把光标上方的**每一行**都钉进面板 head，而 head 不是滚动窗口：编辑一个 200 行的 system prompt 时，面板要画 201 行 head + 4 行输入条 + …，在 80x24 的终端上把**光标所在行、它下面的行、滚动计数和底部 `ctrl+enter to save …` 提示**全部挤出屏幕——人看不见自己在写哪一行，也看不见自己在输入什么。改成有界窗口后，head 恒为 title + 一行省略计数 + 2 行上下文（+ 1 行 `New value` label），**head 的逻辑行数不再随文本的行数增长**，光标行、滚动计数与底部提示在**行数意义上**留在屏幕上；被折叠的行数如实写出，随光标上移逐行回卷，保存的文本一字不变。（边界如实说明：单行内被软换行的长段落仍按**显示行**计入 head——`panelLine.rows(width)` 会把它折成多行，本计划按逻辑行取窗口、不按显示行剪裁，与 623 的边界一致；见 `Maintenance notes` 的延后项。）

## Root cause and evidence（F23 同族）

**因果链（基线 `pkg/tui/overlays.go` / `pkg/tui/render.go`）**

1. **触发**：`rawSelector.InputActions`（`overlays.go:6303`）在 `opts.Multiline` 时走 `inputMultiline`（`:6317`）；`/config` 的 `editorOptions`（`pkg/tui/config_panel.go:1266-1277`）给 `prompt` / `system_prompt` / `description` 这些字段设 `Multiline: true`。文本一到（`defaultValue` 就是字段现值，光标落在末尾 `cursor := len(value)`，`:6323-6324`），循环每按一个键都 `s.showPanel(panel())`（`:6384`），`panel()` 就是 `multilineEditorPanel(label, value, cursor, s.escHint(), opts)`（`:6326`）。
2. **head 无界堆叠**：`overlays.go:6444-6451` 取 `start := multilineLineStart(value, cursor)`，然后 `for _, line := range strings.Split(string(value[:start-1]), "\n") { b.subtitle(line) }` —— 光标行上方**每一行**都变成一条 head `panelLine`（`b.subtitle` → `render.go:9168-9170` 直接 append 到 `b.head`，没有上限）。
3. **layout 只给 body 窗口**：`render.go:8618` `func (p slashPanel) layout(...)` 先把整个 head 展开进 `out.lines`（`:8623-8625`），再展开 field bar（`:8626-8634`，其中 `out.caretRow = len(out.lines)+1`），`room := maxInt(1, rows-len(out.lines)-1-len(hint)-len(tailLines))`（`:8708`）被 clamp 到 1，真正被窗口化的只有 body（`:8719-8727`）；`layout.lines` 的总长可以远大于 `rows`。
4. **整帧被撑爆**：`inputMultiline` 每次按键 `s.showPanel(panel())`（`overlays.go:6328` / `:6384`）→ 视口模式 `showPanel`（`overlays.go:5847-5849` 的 `s.renderer.SetOverlayPanel(p, false, true)`）→ `render.go`/`input.go` 的画笔取面板布局，`pkg/tui/reducer.go:5698` `layout := r.overlayPanel.layout(contentWidth, slashPanelHeight(height)-1, r.overlayScrollOffset, r.overlayFocusPending)`、`:5714` `composerHeight = len(composer.lines)`（= 面板行数，无裁切）、`:5894` `bodyHeight := height - composerHeight`（被夹到 1）。终端 24 行而 `composerHeight` 39 行时，输入条与底部提示都在终端的行数之外，硬件光标目标行 `bodyHeight + composer.cursorRow + 1` 落到屏幕外。
5. **症状**：编辑长文本时，屏幕上只剩下文件开头那一大堆 head 行；光标行、下方行、滚动计数与 `ctrl+enter to save …` 提示全部不可见。

**复现（作者在 `/tmp` 隔离树实跑，基线 `overlays.go` 未改）**

探针：`value` = 30 行 `line 01 of the prompt` … `line 30 of the prompt`，`cursor = len(value)`（末尾），`opts = ActionOptions{Page: true, Keys: configChoiceKeys, Label: configEditorLabel, Help: "Instructions for the model.", Multiline: true}`，`p := multilineEditorPanel("Prompt", value, cursor, "esc to cancel", opts)`，`p.layout(78, 11, 0, true)`：

```
head=31 body=1 field="line 30 of the prompt" hint="ctrl+enter to save enter for a new line esc to cancel"
  HEAD[0] = "Prompt"
  HEAD[1] = "line 01 of the prompt"
  ... （HEAD[2] .. HEAD[29] 逐行照抄 line 02 .. line 29）
  HEAD[30] = "New value"
layout lines=39 caretRow=33 top=0 maxTop=0
  LAYOUT[0] = "  Prompt"
  LAYOUT[1..29] = "  line 01 of the prompt" .. "  line 29 of the prompt"
  LAYOUT[30] = "  New value"
  LAYOUT[31] = ""
  LAYOUT[32] = "                    （输入条上 padded row）"
  LAYOUT[33] = "    ›  line 30 of the prompt  …"
  LAYOUT[34] = "                    （输入条下 padded row）"
  LAYOUT[35] = ""
  LAYOUT[36] = "  Instructions for the model."
  LAYOUT[37] = ""
  LAYOUT[38] = "  ctrl+enter to save enter for a new line esc to cancel"
```

`len(p.head) = 31`、`len(layout.lines) = 39`、`caretRow = 33`，而终端高度只有 24 行、面板的行数预算 `slashPanelHeight(24)-1 = 11` —— 光标行（第 33 行）与底部提示（第 38 行）都在屏幕之外。修后同一输入：`head = 5`（`Prompt` / `… 27 more lines above` / `line 28…` / `line 29…` / `New value`）、`layout.lines = 13`、`caretRow = 7`（都在 11 行预算内），本计划新增的测试把这两组数字钉住。

第二个探针（证明「窗口不截断保存文本」）：`pickerKeys(t, keyUp+keyUp+keyUp+"\n").InputActions("", <30 行文本>, opts)` → `res.OK=true`、`res.Text` 与原文逐字节相同（`len=659`），基线如此、修后亦如此（`TestMultilineEditorKeysKeepTheWholeText`）。

**竞争解释与排除**

- 「是 `layout` 的 head 展开有 bug？」——不是：head 展开是对的，`headRows`/`fieldRow` 也都按 head 实际行数动态算（`render.go:8583-8600`）；错的是 head 里塞了多少行。
- 「是 `room` clamp 到 1 的锅？」——不是：`room` 只裁 body；623 已把同一契约落在 `/memories` 编辑器上并保留 `room` 语义不变，本计划沿用。
- 「是标签/帮助行被错放？」——不是：`opts.Label` → head（`overlays.go:6458-6460`）、`opts.Help` → body（`:6461-6463`）是 350 号计划定下的 /config 编辑器版式，探针 `LAYOUT[30] = "  New value"`、`LAYOUT[36] = "  Instructions for the model."` 与之一致；本计划不动这两处。
- 「审批/提问也用这个编辑器？」——不是：`multilineEditorPanel` 只有 `inputMultiline` 一个调用点（`grep -rn 'multilineEditorPanel(' --include=*.go pkg` = 2 行：1 个定义 + 1 个调用），而 `Multiline: true` 只由 `pkg/tui/config_panel.go:1272` 的 `editorOptions` 设置。审批/提问面板不是本缺陷的宿主，本计划也不碰它们。

**坐标核查结论（为什么本计划不改任何点击/滚动代码）**

- `pkg/tui/render.go:8583-8600`：`headRows(width)` 逐条累加 `l.rows(width)`；`fieldRow(width, rows) = headRows(width) + 2`；`fieldBar(width, rows)` 取其上下各一行。点击判定 `onFieldBar`（`overlays.go:5868-5871`）与 `placeFieldCaret`（`:5875-5881`）都调用同一函数，随 head 收缩自动上移。
- `pkg/tui/render.go:8626-8634`：`out.caretRow = len(out.lines) + 1` 也由当前 `out.lines` 现算。
- `inputMultiline` 本身不注册 `placeCaret`（只有 `input`/`selectRich` 等走 `withCaretPlacer`），所以多行编辑器里鼠标点击不移动光标是**既有行为**，与本缺陷无关（见 Maintenance notes 的延后项）。
- `overlays.go` 里没有任何写死的行号常量参与这个面板的定位（`grep -n 'multilineEditorPanel' overlays.go` 只有定义与调用两处）。

## Current state

目标文件角色：`pkg/tui/overlays.go` 是 TUI 的原始模式交互层（rawSelector、面板构建助手、`editorPanel`/`multilineEditorPanel` 等多行/单行编辑器、审批与提问面板、鼠标分发）；`pkg/tui/overlays_test.go` 是它唯一的配对测试文件（10581 行；含 `pickerKeys` 假终端夹具与 `keyUp`/`keyDown`/`keyEnter` 常量）。以下全部是作者在基线树 post-633 上实读的逐字摘录。

- `pkg/tui/overlays.go` —— **本计划唯一要改的函数**（约 `:6432-6473`，`func multilineEditorPanel`）：

```go
// multilineEditorPanel lays the multiline editor out: the question in the
// head, the lines above the caret under it, the caret's line as the field, the
// lines below as the body, and the keys that answer it. It is the same page
// chrome, help and key wording as the one-line editor, shared with the /config
// panel's textarea (plan 350).
func multilineEditorPanel(title string, value []rune, cursor int, esc string, opts ActionOptions) slashPanel {
	b := newPanelBuilder()
	if opts.Chrome != nil {
		b.chrome(opts.Chrome)
	} else {
		pickerHead(b, title)
	}
	start := multilineLineStart(value, cursor)
	if start > 0 {
		// Every finished line above the caret, the newline that closed the
		// last of them aside.
		for _, line := range strings.Split(string(value[:start-1]), "\n") {
			b.subtitle(line)
		}
	}
	end := multilineLineEnd(value, cursor)
	if end < len(value) {
		for _, line := range strings.Split(string(value[end+1:]), "\n") {
			b.text(panelIndent, line, nil)
		}
	}
	if opts.Label != "" {
		b.subtitle(opts.Label)
	}
	if opts.Help != "" {
		b.text(panelIndent, opts.Help, &panelHintStyle)
	}
	hint := "Ctrl+Enter to save" + footerActionKeys(opts.FooterActions) + " Enter for a new line " + esc
	if opts.Keys != nil {
		hint = "Ctrl+Enter to " + opts.Keys.Enter + footerActionKeys(opts.FooterActions) +
			" Enter for a new line Esc to " + opts.Keys.Esc
	}
	b.hint(hint)
	p := b.panel()
	p.field = &panelField{text: value[start:end], cursor: cursor - start}
	return p
}
```

- `pkg/tui/overlays.go` —— 唯一调用点与它外层的键循环（只读参考，本计划不改；`:6310-6328`）：

```go
// inputMultiline is the editor a multiline setting opens (plan 328 D2, the
// prototype's textarea): plain Enter starts a new line and Ctrl+Enter — the
// LF every terminal this panel runs in sends for it — saves; Esc leaves with
// nothing, and the footer's actions keep their own keys. The whole text stays
// on screen: the lines above the caret are pinned in the head, the caret's
// own line is the field, the lines below ride the body. The saved text is
// handed over untrimmed — a prompt's whitespace is part of it.
func (s *rawSelector) inputMultiline(label string, defaultValue string, opts ActionOptions) (InputResult, error) {
	release, err := s.acquireComposerInput()
	if err != nil {
		return InputResult{}, err
	}
	defer release()
	value := []rune(defaultValue)
	cursor := len(value)
	panel := func() slashPanel {
		return multilineEditorPanel(label, value, cursor, s.escHint(), opts)
	}
	s.showPanel(panel())
```

- `pkg/tui/memory_panel.go` —— **623 的契约参照**（只读，本计划不改，逐字；本计划照它做）。常量（`:36-43`）：

```go
// memoryEditorHeadLineCap is how many complete lines above the caret's own
// line the editor pins in its head. A panel's head is not a scrolling window:
// it is redrawn above the field on every keystroke, so a long file would push
// the caret's line off the screen. The two lines nearest the caret are the
// context a person reads while editing; the lines above them are named by one
// omitted-lines row and come back into view as the caret moves up.
const memoryEditorHeadLineCap = 2
```

  以及 `func (m *memoryPanel) editorPanel()`（`:962`）里的 head 组装（`:975-989`）：

```go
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
```

  以及常量 `const memoryEditorHeadLineCap = 2`（在 `pkg/tui/memory_panel.go`，`grep -c '^const memoryEditorHeadLineCap'` = 1）与 `func memoryPluralSuffix(n int) string`（`memory_panel.go:1040`，与 `pkg/tui/commands.go:2969` 的 `func pluralSuffix(n int) string` 逐行同义）。本计划在 `overlays.go` 里用 `pluralSuffix(hidden)`。

- 新测试用到的既有辅助（实读，同包可直接用）：`pkg/tui/render.go:9168` `func (b *panelBuilder) subtitle(text string)`（append `panelLine{lead: panelIndent, text: text}` 到 `b.head`）；`pkg/tui/overlays.go:5819` `func pickerHead(b *panelBuilder, label string)`；`pkg/tui/render.go` 的 `headRows(width)` / `fieldRow(width, rows)`；`pkg/tui/overlays.go:6412` `func multilineLineStart(value []rune, cursor int) int`；`pkg/tui/overlays.go:6303` `func (s *rawSelector) InputActions(...)`；`pkg/tui/overlays_test.go:2530` `func pickerKeys(t *testing.T, keys string) *rawSelector` 与 `:2522-2526` 的 `keyUp = "\x1b[A"`、`keyDown = "\x1b[B"`、`keyEnter = "\r"`（多行保存键是 `"\n"`，见 `TestEditorDefaultActionEchoesDefaultIntoField`）；`stripANSI`（`pkg/tui/chat_session_test.go`）、`stripANSIAll`（`pkg/tui/config_panel_test.go`）；`configChoiceKeys`（`pkg/tui/config_panel.go:408`）、`configEditorLabel`（`config_panel.go:2094`，`"New value"`）；`panelHintStyle`、`panelIndent`（`pkg/tui/render.go`）。
- `pkg/tui/overlays_test.go` —— **追加锚点**（文件末尾 `TestApprovalTitleWithCanonicalPermissionToolName` 的最后 5 行，全文唯一）：

```go
		if got := approvalTitle(req); got != tc.title {
			t.Errorf("approvalTitle(%s) = %q, want %q", tc.tool, got, tc.title)
		}
	}
}
```

- `overlays_test.go` 的 import 块已含 `fmt`、`strings`、`testing`、`github.com/stretchr/testify/require`（**不需要改 import**）。
- 既有测试：`TestEditorDefaultActionEchoesDefaultIntoField`（`overlays_test.go:2816`，唯一用 `Multiline: true` 的既有测试，只断言 `InputResult.Text`，不看面板行数，本计划不动它、它也不受影响）。
- 项目约定：`gofmt` 必须干净；提交走 Conventional Commits（`git commit -s` + `Executed-by:` footer）；文案不用中点 `·`；英文文案逐字定稿（`… %d more line%s above`）；本改动是纯内存布局计算，无 I/O、无 SQL、无路径，Windows/macOS/Linux 行为一致。

## Commands you will need

在 worktree 根目录执行；先 `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`（若派发方已给等价环境按派发方为准），所有 `go test` 带 `CGO_ENABLED=1`、`-tags fts5`、`-count=1`、`FOREBRAIN_HOME="$(mktemp -d)"`。

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l pkg/tui/overlays.go pkg/tui/overlays_test.go` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` | exit 0，无输出 |
| 焦点（4 个新测试） | 下方代码块第 1 条 | exit 0，`--- PASS:` 恰 4、`--- FAIL:` 0、`no tests to run` 0 |
| 红态（Step 1 后、生产未修） | 下方代码块第 2 条 | exit 非 0，`--- FAIL:` 恰 3、`--- PASS:` 恰 1、`no tests to run` 0（断言红，非编译红） |
| 回归（编辑器 / config 面板 / 审批面板 247 个） | 下方代码块第 3 条 | exit 0，`--- PASS:` 恰 247、`--- FAIL:` 0、`no tests to run` 0 |
| 架构门禁 | 下方代码块第 4 条 | `arch_exit=0`，且包结果行计数 = `1` |

```bash
# 1) 焦点：4 个新测试
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestMultilineEditorHeadKeepsTheLinesAboveTheCaret$|^TestMultilineEditorHeadBoundaryCases$|^TestMultilineEditorLayoutKeepsTheCaretAndHintOnScreen$|^TestMultilineEditorKeysKeepTheWholeText$' -count=1 -v > /tmp/plan637_focus.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan637_focus.log; grep -c '^--- FAIL:' /tmp/plan637_focus.log; grep -c 'no tests to run' /tmp/plan637_focus.log

# 2) 红态（Step 1 的测试块已就位、生产未修）：3 个应 FAIL，Text 原样那条应 PASS
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestMultilineEditorHeadKeepsTheLinesAboveTheCaret$|^TestMultilineEditorHeadBoundaryCases$|^TestMultilineEditorLayoutKeepsTheCaretAndHintOnScreen$|^TestMultilineEditorKeysKeepTheWholeText$' -count=1 -v > /tmp/plan637_red.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan637_red.log; grep -c '^--- FAIL:' /tmp/plan637_red.log; grep -c 'no tests to run' /tmp/plan637_red.log

# 3) 回归：编辑器 / config 面板 / 审批面板
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestMultilineEditor|^TestEditor|^TestConfigPanel|^TestApproval' -count=1 -v > /tmp/plan637_regress.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan637_regress.log; grep -c '^--- FAIL:' /tmp/plan637_regress.log; grep -c 'no tests to run' /tmp/plan637_regress.log

# 4) 架构门禁（退出码 + 包结果行计数；`ok` 与包路径之间是空白字符，不要写字面 \t）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 > /tmp/plan637_arch.log 2>&1; echo "arch_exit=$?"; grep -E '^ok[[:space:]]+github.com/forebrain-harness/forebrain-harness/pkg/architecture' /tmp/plan637_arch.log | wc -l
```

`pkg/architecture` 的 fresh worktree 准备：若 `pkg/gateway/dist` 只有被跟踪的 `.gitkeep`，`TestWebBuildLoadsNoExternalAsset` 会以 `no documents were read under .../pkg/gateway/dist` 失败——这是树缺构建产物的环境现象，与本计划改动无关；按派发方要求先从主检出复制产物（**强制覆盖 `.gitkeep`**）：

```bash
cp -R "${MAIN_CHECKOUT}/pkg/gateway/dist/." pkg/gateway/dist/
```

（`MAIN_CHECKOUT` 为派发方告知的主检出路径，命令里不要写死 `/Users/...`；若派发方未给该变量，则如实记录该条因 dist 未构建失败、其余全绿，不要改测试、不要改 `pkg/gateway`。）

## Scope

**In scope**（只许修改这些文件）：
- `pkg/tui/overlays.go`：在 `func multilineEditorPanel` 的 doc 注释之上加 `const multilineEditorHeadLineCap = 2`；更新该函数的 doc 注释（说明 head 是有界窗口）；把 `if start > 0 { for _, line := range … { b.subtitle(line) } }` 换成「省略指示行 + 只保留最后 `multilineEditorHeadLineCap` 行」。函数的其余部分（`end`/`body`、`opts.Label`、`opts.Help`、`hint`、`p.field`）与文件里任何别的函数一个字不动。
- `pkg/tui/overlays_test.go`：在文件末尾（`TestApprovalTitleWithCanonicalPermissionToolName` 之后）追加 4 个测试函数（`TestMultilineEditorHeadKeepsTheLinesAboveTheCaret`、`TestMultilineEditorHeadBoundaryCases`、`TestMultilineEditorLayoutKeepsTheCaretAndHintOnScreen`、`TestMultilineEditorKeysKeepTheWholeText`）与 2 个测试夹具 helper（`multilineEditorOpts`、`multilineEditorLines`）；import 块与既有测试一个字不动。

**Out of scope**（不要碰，哪怕看起来相关）：
- `plans/README.md` 与本计划文件（由 reviewer 维护）。
- `pkg/tui/memory_panel.go`、`pkg/tui/memory_panel_test.go`（**计划 616 / 623** 的 In scope；含 `memoryEditorHeadLineCap`、`memoryPluralSuffix`、`memoryPanel.editorPanel`）——本计划只在 `overlays.go` 里照同一契约实现，**不改它们、不去合并两处 helper**。
- `pkg/tui/render.go`、`pkg/tui/render_test.go`（**计划 617 / 625 / 636**）、`pkg/tui/recall_panel.go`、`pkg/tui/recall_panel_test.go`、`pkg/tui/run.go`、`pkg/tui/reducer.go`、`pkg/tui/config_panel.go`、`pkg/tui/config_panel_schema.go`、`pkg/tui/commands.go`（`pluralSuffix` 只读复用）。
- `overlays.go` 里 `multilineEditorPanel` 之外的任何代码：`editorPanel`（单行编辑器）、`input`/`inputMultiline` 的键循环、`showPanel`、`multilineMove`/`multilineLineStart`/`multilineLineEnd`、`dispatchMouse`/`onFieldBar`/`placeFieldCaret`、审批与提问面板、`/config` 页面 chrome。
- 新建任何文件、改 `pkg/architecture/**`、改 `pkg/memory/**`、`pkg/gateway/**`、`frontend/**`、`editors/**`。
- 任何「顺手」给多行编辑器加鼠标定位（`withCaretPlacer`）、加滚动态或改 `layout` 的 `room` clamp（见 Maintenance notes 的延后项）。

## Git workflow

在派发方提供的 worktree（形如 `.worktrees/<name>`）内工作，不要自己创建 worktree。本计划工作量小，一个提交即可：`fix(tui): bound the multiline editor's head window`（Conventional Commits，`git commit -s` 带 DCO 签名，并带 footer `Executed-by: <你的 UI footer 模型显示名>@<effort>`；必须能通过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。**永不 push、永不 merge 到用户分支**。若派发简报要求留工作区不提交则按简报执行。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

在 worktree 根执行：

```bash
git rev-parse HEAD > /tmp/plan637_start_sha
cat /tmp/plan637_start_sha
git status --porcelain -- pkg/tui/overlays.go pkg/tui/overlays_test.go
grep -c '^func multilineEditorPanel(' pkg/tui/overlays.go
grep -c 'multilineEditorPanel(' pkg/tui/overlays.go
grep -rn 'multilineEditorPanel(' --include=*.go pkg | wc -l
grep -c 'multilineEditorHeadLineCap' pkg/tui/overlays.go
grep -c 'Every finished line above the caret' pkg/tui/overlays.go
grep -c '^const memoryEditorHeadLineCap' pkg/tui/memory_panel.go
grep -c 'more line%s above' pkg/tui/memory_panel.go
grep -c '^func pluralSuffix(' pkg/tui/commands.go
grep -c 'func (b \*panelBuilder) subtitle(' pkg/tui/render.go
grep -c '^func pickerHead(' pkg/tui/overlays.go
grep -c '^func pickerKeys(' pkg/tui/overlays_test.go
grep -c '^func (s \*rawSelector) InputActions' pkg/tui/overlays.go
grep -c '^func (s \*rawSelector) inputMultiline' pkg/tui/overlays.go
grep -c 'configEditorLabel = "New value"' pkg/tui/config_panel.go
grep -rn '^func TestMultilineEditor' --include=*_test.go pkg/tui | wc -l
grep -c '^func stripANSI(' pkg/tui/chat_session_test.go
grep -c '^func stripANSIAll(' pkg/tui/config_panel_test.go
```

在基线树 post-633 实跑过的期望输出：

- `git rev-parse HEAD > /tmp/plan637_start_sha; cat /tmp/plan637_start_sha` → 40 位 commit SHA，**这就是「起点 HEAD」，`Done criteria` 第 6 条拿它当基准**；只在动手前写这一次，之后重跑 Step 0 用 `cat` 核对、不要覆盖。
- `git status --porcelain -- pkg/tui/overlays.go pkg/tui/overlays_test.go` → 无输出（干净）。
- `grep -c '^func multilineEditorPanel(' pkg/tui/overlays.go` → `1`；`grep -c 'multilineEditorPanel(' pkg/tui/overlays.go` → `2`（定义 + `inputMultiline` 的调用）；`grep -rn … | wc -l` → `2`（全仓只有这两处；出现第 3 处 → STOP 1，说明有新的调用点要看）。
- `grep -c 'multilineEditorHeadLineCap' pkg/tui/overlays.go` → `0`（本计划新增的常量还不存在）。
- `grep -c 'Every finished line above the caret' pkg/tui/overlays.go` → `1`（要替换的那段循环的注释）。
- `grep -c '^const memoryEditorHeadLineCap' pkg/tui/memory_panel.go` → `1`；`grep -c 'more line%s above' pkg/tui/memory_panel.go` → `1`（623 契约参照在，否则 STOP 2）。
- `grep -c '^func pluralSuffix(' pkg/tui/commands.go` → `1`（复用的复数 helper）。
- `grep -c 'func (b \*panelBuilder) subtitle(' pkg/tui/render.go` → `1`；`grep -c '^func pickerHead(' pkg/tui/overlays.go` → `1`；`grep -c '^func pickerKeys(' pkg/tui/overlays_test.go` → `1`；`grep -c '^func (s \*rawSelector) InputActions' pkg/tui/overlays.go` → `1`；`grep -c '^func (s \*rawSelector) inputMultiline' pkg/tui/overlays.go` → `1`；`grep -c 'configEditorLabel = "New value"' pkg/tui/config_panel.go` → `1`。
- `grep -rn '^func TestMultilineEditor' --include=*_test.go pkg/tui | wc -l` → `0`（4 个新测试名全仓不存在）。
- `grep -c '^func stripANSI(' pkg/tui/chat_session_test.go` → `1`；`grep -c '^func stripANSIAll(' pkg/tui/config_panel_test.go` → `1`。
- 再逐字核对 `pkg/tui/overlays.go` 的 `func multilineEditorPanel`（doc + 签名 + 整个函数体）与 `pkg/tui/overlays_test.go` 末尾 5 行（追加锚点）与 `## Current state` 摘录一致。内容不符 → `STOP 1`。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

一个 EDIT 块，只改 `pkg/tui/overlays_test.go`：在文件末尾（`TestApprovalTitleWithCanonicalPermissionToolName` 之后）追加 2 个夹具 helper 与 4 个测试。

<!-- EDIT pkg/tui/overlays_test.go -->
Find:
```go
		if got := approvalTitle(req); got != tc.title {
			t.Errorf("approvalTitle(%s) = %q, want %q", tc.tool, got, tc.title)
		}
	}
}
```
Replace:
```go
		if got := approvalTitle(req); got != tc.title {
			t.Errorf("approvalTitle(%s) = %q, want %q", tc.tool, got, tc.title)
		}
	}
}

// multilineEditorOpts are the options a /config multiline field opens its
// editor with: the page's own key words, the "New value" label above the box
// and the setting's help sentence under it. The tab bar (Chrome) is left nil
// so the editor draws its own title.
func multilineEditorOpts() ActionOptions {
	return ActionOptions{
		Page:      true,
		Keys:      configChoiceKeys,
		Label:     configEditorLabel,
		Help:      "Instructions for the model.",
		Multiline: true,
	}
}

func multilineEditorLines(n int) string {
	lines := make([]string, n)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %02d of the prompt", i+1)
	}
	return strings.Join(lines, "\n")
}

// TestMultilineEditorHeadKeepsTheLinesAboveTheCaret pins the multiline
// editor's head as a bounded window — the same contract the /memories editor
// follows (plan 623): the title, one row naming the lines it left out, the two
// lines nearest the caret, then the label the page draws above the box. The
// caret's own line stays the field and every line below it stays in the body.
func TestMultilineEditorHeadKeepsTheLinesAboveTheCaret(t *testing.T) {
	text := multilineEditorLines(30)
	value := []rune(text)
	p := multilineEditorPanel("Prompt", value, len(value), "esc to cancel", multilineEditorOpts())

	require.Len(t, p.head, 5, "the head is the title, the omitted-lines row, the two lines above the caret and the label")
	require.Equal(t, "Prompt", stripANSI(p.head[0].text))
	require.Equal(t, "… 27 more lines above", p.head[1].text)
	require.Same(t, &panelHintStyle, p.head[1].style, "the omitted-lines row reads as a hint, not as content")
	require.Equal(t, "line 28 of the prompt", p.head[2].text)
	require.Equal(t, "line 29 of the prompt", p.head[3].text)
	require.Equal(t, configEditorLabel, p.head[4].text, "the label stays the last head row, as it was")

	require.NotNil(t, p.field, "the caret's own line is the field")
	require.Equal(t, "line 30 of the prompt", string(p.field.text))
	require.Equal(t, len("line 30 of the prompt"), p.field.cursor, "the caret keeps its column inside the line it stands on")
	require.Len(t, p.body, 1, "the help sentence is the only body row here: no line sits below the caret")
	require.Equal(t, "Instructions for the model.", p.body[0].text)
	require.Equal(t, "ctrl+enter to save enter for a new line esc to cancel", p.hint)
}

// TestMultilineEditorHeadBoundaryCases pins the head window at its edges: an
// empty value, one line, exactly the capped lines above the caret, one line
// past the cap, the caret at a line's end, the caret in the middle of the text
// with lines below it, and a long text whose caret stands far below its start
// with lines below it as well — the window and the body at once.
func TestMultilineEditorHeadBoundaryCases(t *testing.T) {
	cases := []struct {
		name      string
		value     string
		cursor    int
		wantHead  []string
		wantField string
		wantBelow []string
	}{
		{
			name:      "empty value",
			value:     "",
			cursor:    0,
			wantHead:  []string{"Prompt", configEditorLabel},
			wantField: "",
			wantBelow: nil,
		},
		{
			name:      "single line",
			value:     "only line",
			cursor:    len("only line"),
			wantHead:  []string{"Prompt", configEditorLabel},
			wantField: "only line",
			wantBelow: nil,
		},
		{
			name:      "exactly the capped lines above",
			value:     "one\ntwo\nthree",
			cursor:    len("one\ntwo\n"),
			wantHead:  []string{"Prompt", "one", "two", configEditorLabel},
			wantField: "three",
			wantBelow: nil,
		},
		{
			name:      "one line past the cap",
			value:     "one\ntwo\nthree\nfour",
			cursor:    len("one\ntwo\nthree\n"),
			wantHead:  []string{"Prompt", "… 1 more line above", "two", "three", configEditorLabel},
			wantField: "four",
			wantBelow: nil,
		},
		{
			name:      "caret at the head of the 20th line of a 30 line text",
			value:     multilineEditorLines(30),
			cursor:    strings.Index(multilineEditorLines(30), "line 20 of the prompt"),
			wantHead:  []string{"Prompt", "… 17 more lines above", "line 18 of the prompt", "line 19 of the prompt", configEditorLabel},
			wantField: "line 20 of the prompt",
			wantBelow: strings.Split(multilineEditorLines(30), "\n")[20:],
		},
		{
			name:      "caret at the end of the last line",
			value:     "one\ntwo\nthree",
			cursor:    len("one\ntwo\nthree"),
			wantHead:  []string{"Prompt", "one", "two", configEditorLabel},
			wantField: "three",
			wantBelow: nil,
		},
		{
			name:      "caret on a middle line",
			value:     "one\ntwo\nthree\nfour",
			cursor:    len("one\ntwo"),
			wantHead:  []string{"Prompt", "one", configEditorLabel},
			wantField: "two",
			wantBelow: []string{"three", "four"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			value := []rune(tc.value)
			p := multilineEditorPanel("Prompt", value, tc.cursor, "esc to cancel", multilineEditorOpts())

			require.Len(t, p.head, len(tc.wantHead), "the head is the title, the windowed lines above the caret and the label")
			for i, want := range tc.wantHead {
				require.Equal(t, want, p.head[i].text)
			}
			require.NotNil(t, p.field)
			require.Equal(t, tc.wantField, string(p.field.text))
			require.Equal(t, tc.cursor-multilineLineStart(value, tc.cursor), p.field.cursor)
			require.Equal(t, tc.value, string(value), "no case cuts the text the editor saves")

			want := append(append([]string{}, tc.wantBelow...), "Instructions for the model.")
			got := make([]string, 0, len(p.body))
			for _, line := range p.body {
				got = append(got, line.text)
			}
			require.Equal(t, want, got, "every line below the caret still rides the body")
		})
	}
}

// TestMultilineEditorLayoutKeepsTheCaretAndHintOnScreen pins the panel the
// editor lays out: with the head windowed, the caret's row and the footer sit
// inside the room the terminal gives the panel, the panel's height stops
// growing with the text, and the body's own window counts the lines below the
// caret that it left out.
func TestMultilineEditorLayoutKeepsTheCaretAndHintOnScreen(t *testing.T) {
	const width, rows = 78, 11
	for _, tc := range []struct {
		name          string
		lines         int
		caretAt       int
		wantHead      []string
		wantCaretRow  int
		wantCaretText string
		wantLines     int
		wantBodyFirst string
		wantBodyLast  string
		wantNote      string
	}{
		{
			name:    "caret at the end of a 30 line text",
			lines:   30,
			caretAt: -1, // the caret stands at the very end of the text
			wantHead: []string{"Prompt", "… 27 more lines above", "line 28 of the prompt",
				"line 29 of the prompt", configEditorLabel},
			wantCaretRow:  7,
			wantCaretText: "line 30 of the prompt",
			wantLines:     13,
		},
		{
			name:    "caret at the end of a 200 line text",
			lines:   200,
			caretAt: -1,
			wantHead: []string{"Prompt", "… 197 more lines above", "line 198 of the prompt",
				"line 199 of the prompt", configEditorLabel},
			wantCaretRow:  7,
			wantCaretText: "line 200 of the prompt",
			wantLines:     13,
		},
		{
			name:     "caret at the start of a 30 line text",
			lines:    30,
			caretAt:  0,
			wantHead: []string{"Prompt", configEditorLabel},
			// head 2, the blank row, the bar's three rows and the blank row
			// above the body put the field's text on row 4.
			wantCaretRow:  4,
			wantCaretText: "line 01 of the prompt",
			wantLines:     11,
			wantBodyFirst: "line 02 of the prompt",
			wantBodyLast:  "line 03 of the prompt",
			wantNote:      "↓ 28 more",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value := []rune(multilineEditorLines(tc.lines))
			cursor := len(value)
			if tc.caretAt >= 0 {
				cursor = tc.caretAt
			}
			p := multilineEditorPanel("Prompt", value, cursor, "esc to cancel", multilineEditorOpts())
			require.Len(t, p.head, len(tc.wantHead))
			for i, want := range tc.wantHead {
				require.Equal(t, want, p.head[i].text)
			}

			layout := p.layout(width, rows, 0, true)
			require.Len(t, layout.lines, tc.wantLines, "the panel's height stops growing with the text")
			require.Equal(t, tc.wantCaretRow, layout.caretRow, "the caret's row sits right under the bounded head")
			require.Less(t, layout.caretRow, rows, "the caret's row is inside the room the terminal gives the panel")

			plain := stripANSIAll(layout.lines)
			require.Contains(t, plain[layout.caretRow], tc.wantCaretText)
			require.Contains(t, plain[len(plain)-1], "ctrl+enter to save", "the footer stays inside the panel")
			if tc.wantBodyFirst != "" {
				require.Contains(t, plain[layout.caretRow+3], tc.wantBodyFirst, "the body window opens on the line below the caret")
				require.Contains(t, plain[len(plain)-3], tc.wantBodyLast, "and shows the body rows the room holds")
				require.Equal(t, tc.wantNote, strings.TrimSpace(plain[len(plain)-2]), "the note counts the lines still below")
			}
		})
	}
}

// TestMultilineEditorKeysKeepTheWholeText drives the real editor: ↑↑↑ moves
// the caret up three lines and Ctrl+Enter saves — the text handed back is the
// whole text, byte for byte, whatever the head's window left out of view.
func TestMultilineEditorKeysKeepTheWholeText(t *testing.T) {
	text := multilineEditorLines(30)
	res, err := pickerKeys(t, keyUp+keyUp+keyUp+"\n").InputActions("", text, multilineEditorOpts())
	require.NoError(t, err)
	require.True(t, res.OK)
	require.Equal(t, text, res.Text, "the window folds lines out of view, never out of the saved text")
}
```

**Verify**（预期红）：跑 `Commands you will need` 代码块第 2 条，期望 `exit=1`、`--- PASS:` = `1`、`--- FAIL:` = `3`、`no tests to run` = `0`；3 条失败必须是断言失败（不是编译错、不是 no tests）：
- `TestMultilineEditorHeadKeepsTheLinesAboveTheCaret`：`should have 5 item(s), but has 31`（`require.Len(t, p.head, 5, …)`）
- `TestMultilineEditorHeadBoundaryCases`：**两个子用例红**——
  - `one_line_past_the_cap`：`Not equal: expected: "… 1 more line above" / actual: "one"`
  - `caret_at_the_head_of_the_20th_line_of_a_30_line_text`：`should have 5 item(s), but has 21`（title + 19 行 + label）
- `TestMultilineEditorLayoutKeepsTheCaretAndHintOnScreen`：30 行与 200 行两个子用例以 `should have 5 item(s), but has 31` / `but has 201` 失败；第三个子用例 `caret_at_the_start_of_a_30_line_text` 在红态也 PASS（光标在文本开头时没有「上方的行」，窗口不会改变它，它钉的是 body 窗口与 `↓ N more` 计数口径）

`TestMultilineEditorKeysKeepTheWholeText` 在红态就应 PASS（基线也不截断文本，它是「窗口不许动保存文本」的钉子）。
本步结束后累计补丁块数 = **1**（`replay.py --upto-block 1` 即红态）。

### Step 2: 修生产代码（`multilineEditorPanel` 的有界 head 窗口）

一个 EDIT 块，只改 `pkg/tui/overlays.go`。

<!-- EDIT pkg/tui/overlays.go -->
Find:
```go
// multilineEditorPanel lays the multiline editor out: the question in the
// head, the lines above the caret under it, the caret's line as the field, the
// lines below as the body, and the keys that answer it. It is the same page
// chrome, help and key wording as the one-line editor, shared with the /config
// panel's textarea (plan 350).
func multilineEditorPanel(title string, value []rune, cursor int, esc string, opts ActionOptions) slashPanel {
	b := newPanelBuilder()
	if opts.Chrome != nil {
		b.chrome(opts.Chrome)
	} else {
		pickerHead(b, title)
	}
	start := multilineLineStart(value, cursor)
	if start > 0 {
		// Every finished line above the caret, the newline that closed the
		// last of them aside.
		for _, line := range strings.Split(string(value[:start-1]), "\n") {
			b.subtitle(line)
		}
	}
```
Replace:
```go
// multilineEditorHeadLineCap is how many finished lines above the caret the
// multiline editor keeps pinned in its head: the ones nearest the caret. The
// head is not a scrolling window, so the lines beyond the cap are counted on
// one row instead of pushing the caret's own line off the screen.
const multilineEditorHeadLineCap = 2

// multilineEditorPanel lays the multiline editor out: the question in the
// head, the lines above the caret under it, the caret's line as the field, the
// lines below as the body, and the keys that answer it. It is the same page
// chrome, help and key wording as the one-line editor, shared with the /config
// panel's textarea (plan 350). The head is a bounded window — only the
// multilineEditorHeadLineCap lines nearest the caret stay pinned, under one
// row naming the lines it left out — so the caret's line keeps its place on
// screen whatever the text's length. The window is the head's alone: the body
// keeps every line below the caret for the layout's own scroll window, and the
// text the editor hands back is never cut.
func multilineEditorPanel(title string, value []rune, cursor int, esc string, opts ActionOptions) slashPanel {
	b := newPanelBuilder()
	if opts.Chrome != nil {
		b.chrome(opts.Chrome)
	} else {
		pickerHead(b, title)
	}
	start := multilineLineStart(value, cursor)
	if start > 0 {
		// The finished lines above the caret, the newline that closed the last
		// of them aside; only those nearest the caret stay pinned.
		above := strings.Split(string(value[:start-1]), "\n")
		if len(above) > multilineEditorHeadLineCap {
			hidden := len(above) - multilineEditorHeadLineCap
			b.head = append(b.head, panelLine{
				lead:  panelIndent,
				text:  fmt.Sprintf("… %d more line%s above", hidden, pluralSuffix(hidden)),
				style: &panelHintStyle,
			})
			above = above[hidden:]
		}
		for _, line := range above {
			b.subtitle(line)
		}
	}
```

**Verify**：
1. `gofmt -l pkg/tui/overlays.go pkg/tui/overlays_test.go` → 无输出。
2. `Commands you will need` 代码块第 1 条（焦点）→ `exit=0`、`--- PASS:` = `4`、`--- FAIL:` = `0`、`no tests to run` = `0`。
3. `Commands you will need` 代码块第 3 条（回归）→ `exit=0`、`--- PASS:` = `247`、`--- FAIL:` = `0`、`no tests to run` = `0`。
4. `CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` → exit 0、无输出。
5. `Commands you will need` 代码块第 4 条（架构门禁）→ `arch_exit=0`、包结果行计数 = `1`（fresh worktree 缺 `pkg/gateway/dist` 时按上面说明先复制产物）。
6. `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1`（整包，作者实测约 4–5 分钟；若时间紧至少完成上面 1–5 并在报告里如实写明未跑整包）→ `ok`，无 `--- FAIL:`。

本步结束后累计补丁块数 = **2**（`K_total`）。

## Test plan

**新增测试（都在 `pkg/tui/overlays_test.go`）**

| 测试 | 覆盖 |
|---|---|
| `TestMultilineEditorHeadKeepsTheLinesAboveTheCaret` | 缺陷回归（F23 同族）：30 行文本、光标在末尾 → `head` 恰 5 行（title / `… 27 more lines above`（`&panelHintStyle`）/ `line 28…` / `line 29…` / `New value`）；`p.field` 是光标那一行且 `cursor` 是列内偏移；`body` 只剩 help 一行；`hint` 逐字不变。 |
| `TestMultilineEditorHeadBoundaryCases` | 表驱动边界（7 例）：空值、单行、**恰 2 行**在光标上方（不出现提示行）、**3 行**（`… 1 more line above`，复数不带 s）、**30 行文本且光标停在 `line 20` 行首**（`… 17 more lines above` + 上下文 `line 18`/`line 19` + 标签 + `body` = `line 21`…`line 30` 与 help：窗口与 body 同时存在，钉住 `above = above[hidden:]` 的回卷方向）、光标在末行行尾、光标在中间行（下方两行进 body）。每例都断言 head 文本序列、`field.text`、`field.cursor == cursor - multilineLineStart(...)`、输入文本未被改动、`body` 逐行等于「光标下方各行 + help 行」。 |
| `TestMultilineEditorLayoutKeepsTheCaretAndHintOnScreen` | 真实排版（`p.layout(78, 11, 0, true)`，`rows = slashPanelHeight(24)-1`）：30 行与 200 行文本的面板**都是 13 行**（高度不再随文本增长）、`caretRow = 7 < 11`、光标那一行的文本在屏幕上、最后一行是 `ctrl+enter to save …` 提示；第三例光标在文本开头（head 无上下文）时面板 11 行、`caretRow = 4`，body 窗口按 `room` 显示 `line 02/03` 并写出 `↓ 28 more`（证明 body 仍由 layout 的唯一窗口负责计数）。 |
| `TestMultilineEditorKeysKeepTheWholeText` | 端到端真实按键：`pickerKeys(t, keyUp+keyUp+keyUp+"\n")` → `InputActions("", <30 行>, Multiline: true)` → `res.OK` 且 `res.Text` 与原文逐字节相同（窗口只折叠显示、不截断保存）。 |

**参照的现有测试模式**（实读自基线）：`TestMemoriesPanelEditorHeadKeepsTheLinesAboveTheCaret`、`TestMemoriesPanelEditorHeadBoundaryCases`、`TestMemoriesPanelEditorWindowFollowsTheCaret`、`TestMemoriesPanelEditorLayoutFitsTheTerminal`（`pkg/tui/memory_panel_test.go`，623 的 F23 测试：同样的 `require.Len(t, p.head, …)` + `require.Same(t, &panelHintStyle, …)` + `p.layout(width, rows, 0, true)` + `stripANSI` 逐行断言）；`TestEditorDefaultActionEchoesDefaultIntoField`（`overlays_test.go:2816`，`pickerKeys(...).InputActions(..., ActionOptions{Multiline: true})` 的端到端口径）。

**回归包与预期**：`./pkg/tui` 的 `^TestMultilineEditor|^TestEditor|^TestConfigPanel|^TestApproval`（作者实跑 `--- PASS:` = 247、`--- FAIL:` = 0）；`./pkg/architecture` 全绿；整包 `./pkg/tui` 绿（见 Step 2 Verify 第 6 条）。

## Done criteria

- [ ] `git status --porcelain -- pkg/tui/overlays.go pkg/tui/overlays_test.go` 只列出这两个文件（`M` 两行；无新建/删除其它文件）。
- [ ] `grep -c '^const multilineEditorHeadLineCap = 2' pkg/tui/overlays.go` = `1`；`grep -c 'more line%s above' pkg/tui/overlays.go` = `1`；`grep -c 'Every finished line above the caret' pkg/tui/overlays.go` = `0`。
- [ ] `grep -c 'multilineEditorPanel(' pkg/tui/overlays.go` = `2`（定义 + 唯一调用点，调用点一字未改）。
- [ ] `git diff -U0 -- pkg/tui/overlays.go | grep -c '^@@'` = **`3`**，且三块恰好是这三处（作者在回放后的树上用 `diff -U0` 实测的 hunk 头逐字如下）：
  - `@@ -6431,0 +6432,6 @@` —— `multilineEditorHeadLineCap` 常量与它的 4 行注释（纯插入，在函数 doc 注释之前）
  - `@@ -6436 +6442,6 @@` —— `multilineEditorPanel` 的 doc 注释改写（1 行换成 7 行）
  - `@@ -6446,3 +6457,13 @@` —— `if start > 0` 里 head 组装那一段（改写 + 插入）
  - 除此之外 `pkg/tui/overlays.go` **零其它 hunk**：`git diff -U0 -- pkg/tui/overlays.go | grep '^@@' | grep -vc '^@@ -64[0-9][0-9]'` = `0`（三个 hunk 的行号都落在 `multilineEditorPanel` 所在区间；若你的 worktree 起点 HEAD 与本计划基线不同，行号会整体平移，此时按「hunk 数 = 3、三块分别是常量块 / doc 注释块 / head 组装块、`multilineEditorPanel` 之外零 hunk」核对，不要因为行号不同判失败）
- [ ] `grep -c '^func TestMultilineEditorHeadKeepsTheLinesAboveTheCaret\|^func TestMultilineEditorHeadBoundaryCases\|^func TestMultilineEditorLayoutKeepsTheCaretAndHintOnScreen\|^func TestMultilineEditorKeysKeepTheWholeText' pkg/tui/overlays_test.go` = `4`。
- [ ] 作者改动只在这两个文件内、落在本计划起点 HEAD 之后：`git diff --name-only $(cat /tmp/plan637_start_sha) -- . | sort` 的结果是 `pkg/tui/overlays.go` 与 `pkg/tui/overlays_test.go` 两行。
- [ ] 焦点 4 个新测试绿：`-run '^TestMultilineEditorHeadKeepsTheLinesAboveTheCaret$|^TestMultilineEditorHeadBoundaryCases$|^TestMultilineEditorLayoutKeepsTheCaretAndHintOnScreen$|^TestMultilineEditorKeysKeepTheWholeText$'` → exit 0、`--- PASS:` = 4、`--- FAIL:` = 0、`no tests to run` = 0。
- [ ] `gofmt -l pkg/tui/overlays.go pkg/tui/overlays_test.go` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` exit 0 且无输出。
- [ ] 回归：`-run '^TestMultilineEditor|^TestEditor|^TestConfigPanel|^TestApproval'` → exit 0、`--- PASS:` = 247、`--- FAIL:` = 0、`no tests to run` = 0。
- [ ] 架构门禁：`go test -tags fts5 ./pkg/architecture -count=1` → exit 0 且 `grep -E '^ok[[:space:]]+github\.com/forebrain-harness/forebrain-harness/pkg/architecture'` 命中 1 行。
- [ ] `grep -c 'memoryEditorHeadLineCap' pkg/tui/memory_panel.go` = `5`、`git diff --name-only $(cat /tmp/plan637_start_sha) -- pkg/tui/memory_panel.go pkg/tui/memory_panel_test.go pkg/tui/render.go` 为空（没碰 Out of scope 的这三个文件）。
- [ ] 提交已按 `## Git workflow` 落在一个提交里（`git log -1 --format='%B' $(git rev-parse HEAD)` 含 `Executed-by: <你的 UI footer 模型显示名>@<effort>`（与执行器 UI footer 一致）与 `Signed-off-by:`），且未 push。

## STOP conditions

1. Step 0 的逐字摘录与 `## Current state` 不符（内容漂移，不是行号移动），或 `grep -c 'Every finished line above the caret' pkg/tui/overlays.go` 不是 `1`，或 `multilineEditorPanel(` 全仓出现 3 处及以上（有新的调用点）。
2. 前置计划 623 的契约符号不在：`pkg/tui/memory_panel.go` 里没有 `const memoryEditorHeadLineCap = 2`，或没有 `… %d more line%s above` 那句文案，或没有 `func memoryPluralSuffix(`；或 `pkg/tui/commands.go` 里没有 `func pluralSuffix(`。
3. 需要修改 Out of scope 文件才能让测试通过（例如要改 `pkg/tui/memory_panel.go` 去共享 helper、要改 `pkg/tui/render.go` 的 `room` clamp、要新建文件）→ 停下报告。
4. 实现时发现 `multilineEditorPanel` 之外有硬编码的 head 行偏移（例如某个点击/光标计算按固定行号算 field 行）→ 停下报告，不要自行扩大改动（作者已核查 `fieldRow`/`headRows`/`caretRow` 均为动态，见 `Root cause and evidence` 末段）。
5. `./pkg/architecture` 门禁要求超出本计划契约的改动（改预算表、改白名单、加文件、动 SQL 快照或 schema 迁移）→ 停下报告。
6. Step 2 的任一条 Verify 修一次后第二次仍失败 → 停下并附两次完整输出。
7. 回归失败点落在本计划没碰的文件/测试上（例如 `config_panel_test.go`、`memory_panel_test.go` 里的其它断言）→ 原样上报，不修、不回退、不绕过。
8. 红态跑出「编译失败」或 `no tests to run`（而不是上面三种断言失败）→ 停下报告，先修测试块，不要先改生产代码。

## Maintenance notes

- **与 623 的边界**：623 已把「head 有界窗口」的契约落在 `/memories` 编辑器（`pkg/tui/memory_panel.go` 的 `editorPanel`）；本计划把同一契约落在 `/config` 的多行编辑器（`pkg/tui/overlays.go` 的 `multilineEditorPanel`）。两处文案、缩进、样式、上限（2 行）逐字一致，但**各自实现一份**——合并成一个共享 helper 需要同时改两个文件，超出本计划 In scope；而且 `memoryPluralSuffix`（`memory_panel.go:1040`）与 `pluralSuffix`（`commands.go:2969`）本来就是两份同义实现（既有清单，见下）。reviewer 若要求收敛，应另开计划（见延后项）。
- **刻意延后**：① `memoryPluralSuffix` 与 `pluralSuffix` 两份同义实现的收敛（既有冗余，本计划只在 `overlays.go` 里用通用的那个，不删任何一份）；② `pkg/tui/memory_panel.go` 的 `editorPanel` 与 `overlays.go` 的 `multilineEditorPanel` 的 head 窗口合并成一个 helper；③ 给多行编辑器加鼠标点击定位光标（`inputMultiline` 现在不注册 `placeCaret`，点击移动光标是 `input`/`selectRich` 才有的行为，属另一件事）；④ `layout` 的 `room` clamp 到 1 时面板仍可能超出 `rows`（head + 4 行输入条不计入 `room`，作者实测 78x11 时面板 13 行）：同 623 的现状，改它要动 `layout`，不在本计划；⑤ **按 `rows(width)` 的显示行剪裁 head**（长段落单行软换行后仍会把 head 撑高）：要改 `render.go` 的 head 展开或加一个公共的 head 窗口 helper，并同时覆盖 `memory_panel.go` 与 `overlays.go` 两处编辑器——另开计划，本计划按逻辑行取窗口（与 623 同一契约边界）。
- **非功能**：`multilineEditorPanel` 每次按键重算一次 head，`strings.Split` 的规模与光标上方行数成正比（与基线相同，未变差）；新增的是 `len(above)` 比较与一次 `append`。零 I/O、无并发、无超时/取消路径、无内存泄漏面（面板对象每帧重建，与基线一致）；无 SQL/查询；行为与平台无关（不涉及路径）。**内存/耗时**：head 从 O(文本**行数**) 条 `panelLine` 降到常量条（≤ 1 title + 1 省略行 + 2 上下文行 + 1 label），`layout` 拼接的 `out.lines` 也随之少掉绝大多数行——大文本下每帧少画几十上百行，实际**比基线更省**。**不成立的方向如实说明**：这只压「按逻辑行计的 head 行数」；若单行本身很长，`panelLine.rows(width)` 会把它折成多行，折出来的显示行仍全部计入 head（评审探针：两条 ~1452 字符的段落 → `head = 4` 条逻辑行，但 `headRows = 44`、`layout.lines = 52`、`caretRow = 46`，预算 11；一行 40 字符在 width 20 下 `headRows = 6`，省略行自己也会折 2 行）。按 `rows(width)` 的显示行剪裁要动 `render.go` 的 head 展开并同时改 `memory_panel.go`，是与 623 契约分叉的另一件事，列入延后项（见上）。
- **UX**：省略行与 623 逐字一致（`… N more line(s) above`）；该句与 623 一样只有英文一种文案（TUI 面板文案在仓库里不分支中文），所以不需要额外的 zh 版本；不用中点 `·`、不暴露内部字段；光标上移一行，省略计数减一、上下文多回卷一行（`above = above[hidden:]`），因此「窗口跟着光标走」是连续的。
- **回滚**：`git revert` 本计划的单个提交即可（1 个常量 + 一段 head 组装 + 4 个测试），无数据/状态影响。
- **reviewer 必查点**：省略行是否与 623 的文案/样式/上限逐字一致；`opts.Label`（head）与 `opts.Help`（body）位置是否未变；`p.field` 的 `text`/`cursor` 是否未变；测试是否既钉 head 内容又钉真实排版高度（`13` 行）与 `caretRow`；是否真的没碰 `memory_panel.go`/`render.go`。

## 评审记录

### 起草 dry-run 自验（作者实跑）

**基线树**：作者用 `python3 /tmp/memory-plans-gen/mktree.py /tmp/p637/tree --from-tree /private/tmp/memory-plans-gen/base/post-633 --go` 建的隔离树 `/private/tmp/p637/tree`（含 605–633 全部最终块，含 623）；主检出只读。测试环境前缀：`PKG_CONFIG_PATH="$TREE/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`、`FOREBRAIN_HOME=…`、`GOTMPDIR=…`、`CGO_ENABLED=1`。

**回放命令与结果**：`python3 /tmp/memory-plans-gen/replay.py --plan <plans/637-…md> --tree /private/tmp/p637/tree --list-blocks` → 2 个块（1：`pkg/tui/overlays_test.go` 测试追加；2：`pkg/tui/overlays.go` 生产）。整段回放后 `gofmt -l pkg/tui/overlays.go pkg/tui/overlays_test.go` 无输出。

**红态验证（`--upto-block 1`）**：`-run '^TestMultilineEditorHeadKeepsTheLinesAboveTheCaret$|^TestMultilineEditorHeadBoundaryCases$|^TestMultilineEditorLayoutKeepsTheCaretAndHintOnScreen$|^TestMultilineEditorKeysKeepTheWholeText$' -count=1 -v` → `exit=1`、`--- PASS:` = 1、`--- FAIL:` = 3、`no tests to run` = 0。失败断言原文（节选）：

```
--- FAIL: TestMultilineEditorHeadKeepsTheLinesAboveTheCaret (0.00s)
    overlays_test.go:10615:
        Error:      "[{… Prompt …} {line 01 of the prompt <nil> …} …]" should have 5 item(s), but has 31
        Test:       TestMultilineEditorHeadKeepsTheLinesAboveTheCaret
        Messages:   the head is the title, the omitted-lines row, the two lines above the caret and the label
--- FAIL: TestMultilineEditorHeadBoundaryCases (0.00s)
    --- PASS: TestMultilineEditorHeadBoundaryCases/empty_value (0.00s)
    --- PASS: TestMultilineEditorHeadBoundaryCases/single_line (0.00s)
    --- PASS: TestMultilineEditorHeadBoundaryCases/exactly_the_capped_lines_above (0.00s)
    --- FAIL: TestMultilineEditorHeadBoundaryCases/one_line_past_the_cap (0.00s)
        Error:      Not equal:
                    expected: "… 1 more line above"
                    actual  : "one"
    --- FAIL: TestMultilineEditorHeadBoundaryCases/caret_at_the_head_of_the_20th_line_of_a_30_line_text (0.00s)
        Error:      "[{… Prompt …} {line 01 of the prompt <nil> …} …]" should have 5 item(s), but has 21
        Test:       TestMultilineEditorHeadBoundaryCases/caret_at_the_head_of_the_20th_line_of_a_30_line_text
        Messages:   the head is the title, the windowed lines above the caret and the label
    --- PASS: TestMultilineEditorHeadBoundaryCases/caret_at_the_end_of_the_last_line (0.00s)
    --- PASS: TestMultilineEditorHeadBoundaryCases/caret_on_a_middle_line (0.00s)
--- FAIL: TestMultilineEditorLayoutKeepsTheCaretAndHintOnScreen (0.00s)
    --- FAIL: TestMultilineEditorLayoutKeepsTheCaretAndHintOnScreen/caret_at_the_end_of_a_30_line_text (0.00s)
    --- FAIL: TestMultilineEditorLayoutKeepsTheCaretAndHintOnScreen/caret_at_the_end_of_a_200_line_text (0.00s)
    --- PASS: TestMultilineEditorLayoutKeepsTheCaretAndHintOnScreen/caret_at_the_start_of_a_30_line_text (0.00s)
--- PASS: TestMultilineEditorKeysKeepTheWholeText (0.05s)
```

（`caret_at_the_start_of_a_30_line_text` 红/绿两态都 PASS：光标在文本开头时 head 没有「上方的行」，窗口不改变它，该子用例钉的是 body 窗口 + `↓ 28 more` 计数与「面板 11 行 = `rows`」这一边。）

**绿态验证（整段回放后）**：焦点同上 → `exit=0`、`--- PASS:` = 4、`--- FAIL:` = 0、`no tests to run` = 0（4 个测试名逐一 PASS；边界表 7 个子用例与排版 3 个子用例全 PASS，`grep -c '^    --- PASS:'` = 10）；回归 `-run '^TestMultilineEditor|^TestEditor|^TestConfigPanel|^TestApproval'` → `exit=0`、`--- PASS:` = 247、`--- FAIL:` = 0、`no tests to run` = 0；`gofmt -l` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` exit 0 无输出；`./pkg/architecture` → `arch_exit=0`、包结果行计数 = 1；整包 `./pkg/tui -count=1` 见下「实跑记录」。

**反证（mutation，3 组，都在 `/private/tmp/p637b/tree` 上改后恢复）**：
1. 把守卫整段拆掉（删掉 `if len(above) > multilineEditorHeadLineCap { … }` 那段、直接 `for _, line := range above { b.subtitle(line) }`，即回到基线行为）→ `exit=1`，`--- FAIL:` 3：`TestMultilineEditorHeadKeepsTheLinesAboveTheCaret`、`TestMultilineEditorHeadBoundaryCases`（`one_line_past_the_cap` 与 `caret_at_the_head_of_the_20th_line_of_a_30_line_text` 两个子用例红：`expected: "… 1 more line above"` / `actual: "one"` 与 `should have 5 item(s), but has 21`）、`TestMultilineEditorLayoutKeepsTheCaretAndHintOnScreen`（30/200 行两个子用例红），`TestMultilineEditorKeysKeepTheWholeText` 与 `caret_at_the_start_of_a_30_line_text` 仍 PASS —— 与 Step 1 的红态逐一吻合。
2. 只把复数 helper 改坏（`fmt.Sprintf("… %d more line%s above", hidden, pluralSuffix(hidden))` → `fmt.Sprintf("… %d more lines above", hidden)`，永远带 s）→ `exit=1`，只有 `TestMultilineEditorHeadBoundaryCases/one_line_past_the_cap` 转红（`expected: "… 1 more line above"` / `actual: "… 1 more lines above"`），其余 3 个测试与其余子用例保持 PASS —— 证明单复数规则被逐字钉住。
3. 只把**回卷方向**改坏（`above = above[hidden:]` → `above = above[:multilineEditorHeadLineCap]`，保留最上面 2 行而不是最近 2 行）→ `exit=1`，`--- FAIL:` 3；新加的 `caret_at_the_head_of_the_20th_line_of_a_30_line_text` 以 `expected: "line 18 of the prompt"` / `actual: "line 01 of the prompt"` 转红（`TestMultilineEditorHeadKeepsTheLinesAboveTheCaret` 与 `one_line_past_the_cap` 同为 `expected "two"` / `actual "one"` 之类）——证明新用例钉住的正是「保留最近 2 行」的方向。

**测试片段三问自检**：
- helper 签名实读：`multilineEditorPanel(title string, value []rune, cursor int, esc string, opts ActionOptions) slashPanel`；`pickerKeys(t, keys string) *rawSelector`；`(*rawSelector).InputActions(label, defaultValue string, opts ActionOptions) (InputResult, error)`；`stripANSI`/`stripANSIAll`；`configChoiceKeys`/`configEditorLabel`/`panelHintStyle`/`panelIndent`/`multilineLineStart`。全部在基线实读并在 `/tmp` 树编译通过；`overlays_test.go` 已 import `fmt`/`strings`/`require`，无需改 import。
- fake / 触发前置：`multilineEditorPanel` 是纯函数，直接构造 `[]rune` 与 cursor 即可；端到端那例用 `pickerKeys` 的管道假终端（既有夹具，`TestEditorDefaultActionEchoesDefaultIntoField` 同款），按键序列 `↑↑↑` + `\n`（Ctrl+Enter 的 LF，多行保存键）。
- 夹具默认值不顶掉被测对象：没有 `setForcedTermSize`、不挂 renderer；`multilineEditorOpts()` 里 `Chrome` 故意留 nil 让编辑器走 `pickerHead(b, title)`（否则 head 首行会是 /config 的 tab bar，断言 `p.head[0].text == "Prompt"` 就不成立）；`Help` 非空保证 body 恒有一行，`wantBelow` 断言时把 help 行算在被测对象之后。
- 未把猜测当根因：`head=31 / layout lines=39 / caretRow=33` 与 `LAYOUT[0..38]` 是基线树实跑探针输出，`overlays.go:6444-6451` 的无界 `for` 与 `render.go:8708` 的 `room` clamp、`reducer.go:5698/5714/5894` 的整帧链条都逐段实读。

**未跑项及原因**：真实终端里的按键交互与整帧绘制（`input.go` 的 tty 循环 / `reducer.go` 的 `paintViewportLocked`）——本计划断言停在 `multilineEditorPanel` 的返回值与 `layout.lines`/`caretRow` 上，端到端只到 `InputActions`；Windows 真机；`go test ./...` 全仓（只跑 `./pkg/tui` 整包 + `./pkg/architecture`）；`-race`（改动无并发语义）。

**实跑记录（第 1 轮修订后在 `/private/tmp/p637b/tree` 上整段回放后的绿态；起草首轮跑在 `/private/tmp/p637/tree`，同一基线）**：
- 焦点 4 个新测试：`exit=0`、`--- PASS:` = 4、`--- FAIL:` = 0、`no tests to run` = 0（缩进子用例 `^    --- PASS:` = 10）。
- 回归 `-run '^TestMultilineEditor|^TestEditor|^TestConfigPanel|^TestApproval'`：`exit=0`、`--- PASS:` = 247、`--- FAIL:` = 0、`no tests to run` = 0。
- `gofmt -l pkg/tui/overlays.go pkg/tui/overlays_test.go`：无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui`：exit 0、无输出。
- `./pkg/architecture`：`arch_exit=0`、`grep -E '^ok[[:space:]]+github\.com/forebrain-harness/forebrain-harness/pkg/architecture'` 计数 = 1。
- `diff -U0`（等价 `git diff -U0 -- pkg/tui/overlays.go`）：hunk 数 = `3`，头分别是 `@@ -6431,0 +6432,6 @@`、`@@ -6436 +6442,6 @@`、`@@ -6446,3 +6457,13 @@`。
- 整包 `./pkg/tui -count=1`：`ok github.com/forebrain-harness/forebrain-harness/pkg/tui 237.191s`（零 `--- FAIL:`；首轮修订前同口径为 `233.702s`）。
- 说明：作者环境曾一次因数据卷写满（`no space left on device`）让 `TestConnectSetupPanelFetchStaysInThePanel` 超时假红，腾出空间后该测试单独重跑 PASS、整包重跑 `ok`（上面即干净重跑结果）。

### 修订记录（第 1 轮评审后）

第 1 轮冷读结论 **REVISE**（1 MAJOR + 2 MINOR），逐条修订如下；所有数字都在 `/private/tmp/p637b/tree`（同一 post-633 基线）上重新实跑得到。

**CR637-01（MAJOR，Done criteria 的 hunk 计数写错）——已修：期望值 `1` → `3`**
- 核实：评审实测正确。作者用 `diff -U0` 对回放后的 `pkg/tui/overlays.go` 实测 hunk 头三行：`@@ -6431,0 +6432,6 @@`（`multilineEditorHeadLineCap` 常量 + 4 行注释，纯插入）、`@@ -6436 +6442,6 @@`（函数 doc 注释改写）、`@@ -6446,3 +6457,13 @@`（`if start > 0` 里的 head 组装）。三块隔着未改的 `func multilineEditorPanel` 签名等行，任何正确实现都压不成 1 个 hunk。
- 修法：Done criteria 第 4 条改成「`git diff -U0 -- pkg/tui/overlays.go | grep -c '^@@'` = `3`」，并把三块各自的 hunk 头与语义逐字写出，另加一条机器判据「`git diff -U0 -- pkg/tui/overlays.go | grep '^@@' | grep -vc '^@@ -64[0-9][0-9]'` = `0`」（`multilineEditorPanel` 之外零 hunk），并注明 worktree 起点不同时按「3 个块分别是常量块 / doc 注释块 / head 组装块 + 函数外零 hunk」核对、不因行号平移判失败。旧值 `1` 已删除。

**CR637-02（MINOR，折行（软换行）下效果断言不成立）——已改文案，代码不动**
- 核实：评审探针对。cap 按逻辑行取窗口，而 head 的每条 `panelLine` 还要过 `rows(width)` 折行：两条 ~1452 字符段落 → `head = 4` 条逻辑行、`headRows = 44`、`layout.lines = 52`、`caretRow = 46`（预算 11）；一行 40 字符在 width 20 下 `headRows = 6`，省略行自己也会折 2 行。按显示行剪裁要动 `render.go` 的 head 展开并与 623 契约分叉，越界，故不改代码。
- 修法：① `## Why this matters` 里「面板高度与文本长度无关，光标行与底部提示永远在屏幕上」改为「**head 的逻辑行数不再随文本的行数增长**，光标行、滚动计数与底部提示在**行数意义上**留在屏幕上」，并补一句「单行内被软换行的长段落仍按**显示行**计入 head，本计划按逻辑行取窗口，与 623 同一边界」；② `## Maintenance notes` 的非功能条目里「head 从 O(行数) 行降到常量行……`out.lines` 也随之从 O(行数) 降到常量」改为「从 O(文本**行数**) 条 `panelLine` 降到常量条（≤ 1 title + 1 省略行 + 2 上下文行 + 1 label）」，并新增一段「**不成立的方向如实说明**」写明折行仍计入 head、附评审探针的数字；③ `## Maintenance notes` 的「刻意延后」新增第 ⑤ 条：「按 `rows(width)` 的显示行剪裁 head —— 要改 `render.go` 的 head 展开或加公共 helper，并同时覆盖 `memory_panel.go` 与 `overlays.go` 两处编辑器，另开计划」。

**CR637-03（MINOR，边界表缺「长文本中段 + marker + 下方正文」用例）——已加一行用例并重跑**
- 修法：块 1 的 `TestMultilineEditorHeadBoundaryCases` 表在 `one_line_past_the_cap` 之后新增第 7 例：
  `name: "caret at the head of the 20th line of a 30 line text"`、`value: multilineEditorLines(30)`、`cursor: strings.Index(multilineEditorLines(30), "line 20 of the prompt")`、`wantHead: {"Prompt", "… 17 more lines above", "line 18 of the prompt", "line 19 of the prompt", configEditorLabel}`、`wantField: "line 20 of the prompt"`、`wantBelow: strings.Split(multilineEditorLines(30), "\n")[20:]`（即 `line 21`…`line 30`，`hidden = 19 - 2 = 17`）；同时把该测试的 doc 注释补上这一例。块 1 的 `Find` 锚点与块 2 一个字未动。
- 实跑核对（数字新旧对照）：
  - 红态（`--upto-block 1`）：仍 `exit=1`、`--- PASS:` = 1、`--- FAIL:` = 3、`no tests to run` = 0（旧值同）；`TestMultilineEditorHeadBoundaryCases` 的失败子用例从 1 个变 2 个，新例断言原文 `should have 5 item(s), but has 21`（旧文档里这一行不存在），Step 1 Verify 与评审记录的红态节选已同步。
  - 绿态焦点：`--- PASS:` = 4、`--- FAIL:` = 0、`no tests to run` = 0（与旧值一致）；缩进子用例 `^    --- PASS:` 从 9 变 **10**（新增 1 例）。边界表用例数 6 → **7**，`## Test plan` 与评审记录已同步写「7 例 / 10 个子用例」。
  - 绿态回归：`-run '^TestMultilineEditor|^TestEditor|^TestConfigPanel|^TestApproval'` 仍 `--- PASS:` = 247、`--- FAIL:` = 0（顶层计数不变，新例是子用例）；`gofmt -l` 仍无输出、`go vet -tags fts5 ./pkg/tui` 仍 exit 0 无输出；`./pkg/architecture` 仍 `arch_exit=0`、包结果行计数 1；整包 `./pkg/tui -count=1` = `ok … 237.191s`（旧值 `233.702s`）。
  - 块数不变：`replay.py --list-blocks` 仍 2 块（1 测试追加、2 生产），`K_red = 1`、`K_total = 2`。
  - mutation 重跑（3 组，见上文）：M1 拆守卫 → 新例随 `one_line_past_the_cap` 一起红（`but has 21`）；M2 复数拼死 → 只有 `one_line_past_the_cap` 红；新增 M3 `above = above[hidden:]` → `above[:multilineEditorHeadLineCap]`（保留最上面 2 行而非最近 2 行）→ 新例以 `expected: "line 18 of the prompt"` / `actual: "line 01 of the prompt"` 红，证明新例钉住了回卷方向。
  - Done criteria 的 grep 计数复核：`grep -c '^func TestMultilineEditorHeadKeepsTheLinesAboveTheCaret\|^func TestMultilineEditorHeadBoundaryCases\|^func TestMultilineEditorLayoutKeepsTheCaretAndHintOnScreen\|^func TestMultilineEditorKeysKeepTheWholeText' pkg/tui/overlays_test.go` 仍 = `4`（新例是表里的一行，不是新函数）；`grep -c '^const multilineEditorHeadLineCap = 2'` = `1`、`grep -c 'more line%s above'` = `1`、`grep -c 'Every finished line above the caret'` = `0`、`grep -c 'multilineEditorPanel('` = `2`、`grep -c 'memoryEditorHeadLineCap' pkg/tui/memory_panel.go` = `5`（均实跑，与旧值一致）。

### 第 1 轮修订 focused 闭环（同一评审员，qkey/deepseek-flash@max）

评审结论：**APPROVE**，CR637-01..03 全部 CLOSED（评审独立在 `/tmp/rv637b` 建树复跑，跑完已删）：

- **CR637-01 CLOSED**：Done criteria 第 4 条改为 `git diff -U0 -- pkg/tui/overlays.go | grep -c '^@@'` = `3` + 三个 hunk 头逐字（`@@ -6431,0 +6432,6 @@` 常量+注释、`@@ -6436 +6442,6 @@` doc 注释、`@@ -6446,3 +6457,13 @@` head 组装）+ 机器判据 `grep '^@@' | grep -vc '^@@ -64[0-9][0-9]'` = `0`（函数外零 hunk）；评审实测 hunk=3、函数外 0，旧值 1 已无残留。
- **CR637-02 CLOSED**：代码未动；`Why this matters` 改为「head 的逻辑行数不再随文本行数增长……在行数意义上留在屏幕上」并显式「单行软换行仍按显示行计入 head，与 623 同边界」；Maintenance 非功能条改为「O(文本行数) → 常量条（≤1+1+2+1）」+「不成立的方向如实说明」（探针 `head=4/headRows=44/layout.lines=52/caretRow=46`，width 20 `headRows=6`）；「刻意延后」新增第 ⑤ 条（按 `rows(width)` 显示行剪裁另开计划同时覆盖 `memory_panel.go` 与 `overlays.go`）；过强断言已删除。
- **CR637-03 CLOSED**：块 1 边界表新增第 7 例 `caret at the head of the 20th line of a 30 line text`（`wantHead` = Prompt + `… 17 more lines above` + line 18/19 + label，`wantField` = line 20，`wantBelow` = lines 21…30）；评审实跑红态该子用例 `should have 5 item(s), but has 21`、绿态缩进子用例 10 PASS、M3（`above[hidden:]`→`above[:cap]`）新例红 `expected "line 18 of the prompt" / actual "line 01 of the prompt"`。

评审复跑：2 块/K_red=1/K_total=2、目标 ⊆ 2 文件、Find 各唯一；红态 `--upto-block 1` exit=1 / PASS=1 / FAIL=3 / 0 no-tests（失败子用例 2 个）；绿态焦点 4 PASS（缩进子用例 10）、回归 247 PASS、`gofmt`/`go vet -tags fts5 ./pkg/tui` 空、`./pkg/architecture` exit 0；Done grep 复核一致（`const`=1、`more line%s above`=1、旧注释=0、`multilineEditorPanel(`=2、`func TestMultilineEditor*`=4、`memoryEditorHeadLineCap`=5）；`memory_panel.go`/`memory_panel_test.go`/`render.go` 与基线逐字节相同。未跑（focused，未扩大）：`./pkg/tui` 整包（作者报 ok 237.191s）、Windows/真机、`-race`。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。4 条新测试 4 PASS、回归 `^TestMultilineEditor|^TestEditor|^TestConfigPanel|^TestApproval` 247 PASS、`pkg/architecture` `ok 2.579s`；grep 门全中（`^const multilineEditorHeadLineCap = 2` 1、`more line%s above` 1、旧注释句 0、`multilineEditorPanel(` 2、`overlays.go` diff 恰 3 个 hunk 且 hunk 头与计划预言逐字相同（`@@ -6431,0 +6432,6 @@` / `@@ -6436 +6442,6 @@` / `@@ -6446,3 +6457,13 @@`）、`memoryEditorHeadLineCap` 在 `memory_panel.go` 仍 5）。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-637-multiline-editor-head`，提交 `cad26750`（`fix(tui): bound the multiline editor's head window`）。
- **收口**：ff-only 落 dev `cad26750`（未 push）；worktree/分支已删。
