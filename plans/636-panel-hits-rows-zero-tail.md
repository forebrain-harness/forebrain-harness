# Plan 636: 修复 panel layout rows<=0 分支 tail 命中偏移一行（既有缺陷，617 相邻报告）

- **Generated and delivered by**: qkey/deepseek-flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (round 1 REVISE → 主控文档级修订 → focused 闭环评审 APPROVE；CR636-01..04 全部 CLOSED)

> **Executor instructions**: 按 `## Steps` 顺序逐步执行，每个 Step 末尾的 `**Verify**` 必须亲自跑并核对预期计数（`--- PASS:` / `--- FAIL:` 行数、`no tests to run` 为 0、退出码）。遇到 `## STOP conditions` 里任何一条立即停止并在报告里附上原始输出，不要自行发挥、不要顺手清理别处。只允许修改 `## Scope` 的两个文件；不要改 `plans/README.md`、不要改本计划文件（状态由 reviewer 维护）。所有 `go test` 都在派发给你的 worktree 根执行，带 `-tags fts5`、`CGO_ENABLED=1`、`FOREBRAIN_HOME` 指向临时目录。
>
> **Drift check (run first)**: 在 worktree 根跑
>
> ```bash
> git status --porcelain -- pkg/tui/render.go pkg/tui/render_test.go
> ```
>
> 干净 worktree 应无输出。随后逐段核对 `## Current state` 里 `pkg/tui/render.go` 的 4 段逐字摘录（`func (p slashPanel) layout` 的 doc 与签名、`headLines`/`tailStart`/`rows <= 0` 分支、`room` 一行、`panelHitsAt` 的注释与函数体、`layoutSideBySide` 的 `rows <= 0` 分支）与 `pkg/tui/render_test.go` 的锚点摘录（`TestPanelLayoutHidesBodyHitsLeftBelowTheWindow` 结尾 + `// recallScrollOverflow` 注释行）。**`Depends on` 的两个计划（617、625）已是基线状态**：617 的 `panelHitsAt` 窗口下界（`room := tailStart - headLines - 1` 与 `start < top || start >= top+room`）和它的 3 个测试、625 对 `render.go` 的 sanitize 改动都已在基线里，属**预期**，不是漂移；行号会随它们移动，只有「本计划直接要改的代码块摘录与 `## Current state` 对不上」才触发 `STOP 1`，「`panelHitsAt` 的签名或 `room := tailStart - headLines - 1` 那行不在」触发 `STOP 2`。从 `7d193fea` 切出的干净 worktree 若缺主树工作区里未提交的其它修复（例如别的会话在 `pkg/tui/recall_panel*.go` 上的改动），也属**预期**——本计划只碰上面两个文件。

## Status

- **Priority**: P2
- **Effort**: S
- **Risk**: LOW（只改 `layout` 的 `rows <= 0` 分支一处传参，外加一行注释；不改 `panelHitsAt`、不改签名、不改 `rows > 0` 路径、不改任何布局行内容与宽度、不写库、不迁移；回滚 = 回退提交）
- **Depends on**: `plans/617-panel-hits-below-window-clip.md`、`plans/625-tui-recall-source-window-and-sanitize.md`（两者都已 APPROVE 并合入基线；前者改的就是本计划 In scope 的 `render.go` / `render_test.go`，其 `panelHitsAt` 窗口语义是本计划的前提）
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树 post-633 已含 617、625 等 605–633 全部最终块）

## Owner decisions（本计划已定死的契约，不给执行器留二选一）

1. **只改一处传参：`layout` 的 `rows <= 0` 分支把 `tailStart(len(body)+1)` 改为 `tailStart(len(body))`**。`tailStart := func(room int) int { return headLines + room + 1 }` 里的 `+1` 就是 body 与 tail 之间那一行空行（`out.lines = append(out.lines, "")`），所以传 `len(body)` 才等于「tail 首行 = `headLines+len(body)+1`」；传 `len(body)+1` 等于把 tail 命中整体上移一行。
2. **只改这一处，`layoutSideBySide` 一个字不动**：作者已实跑探针，`layoutSideBySide` 的 `rows <= 0` 分支传的是 `headLines+room+1`，而 `room := maxInt(len(sideBody), len(body))` 正是 `joinPanelColumns(leftWindow, rightWindow, bodyWidth)` 画出的行数，所以它的 tail 首行就是 `headLines+room+1`，**本来正确**（探针原文见 `Root cause and evidence`）。它的 `rows <= 0` 分支由新增钉子测试 `TestPanelSideBySideRowsZeroKeepsTailHitsOnTheTail` 钉住，防止本计划的修法被误搬过去。
3. **`panelHitsAt` 的签名、语义与 `rows > 0` 路径全部不动**。617 的窗口下界推导 `room := tailStart - headLines - 1` 在本修复后恰好等于 `len(body)`（即「整段 body 都画出来了，没有窗口」），与 `panelHitsAt` 注释里那句「an unpinned layout passes the whole body as its room, where no row lies below the window」**逐字相符**——本修复让代码追上它自己的注释，注释不需要改。
4. **不裁任何 body 命中**：`rows <= 0` 分支会把整段 body 画出来，每个 body 行都必须保留命中。已核实每个 body 行至少渲染一行（`panelLine.rowsStacks` → `chipRows`/`columnRows`/`columnRowsStacked`/`wrapPanelWords` 都至少返回 1 行，`wrapPanelWords` 的空文本由 `if cur != "" || len(lines) == 0` 兜底），所以 `rowStart[i] <= len(body)-1 < room = len(body)`，`start >= top+room` 的裁剪条件在该分支永不成立。新增测试 `TestPanelLayoutRowsZeroKeepsEveryBodyHit` 把这条钉死（含一个折成多行的 body 行）。
5. **测试写在 `pkg/tui/render_test.go`**（617 的三个 F25 测试与 recall 夹具 `recallScrollOverflow` 也在这里，同属 `render.go` 的配对测试文件），插在 `TestPanelLayoutHidesBodyHitsLeftBelowTheWindow` 之后、`// recallScrollOverflow` 注释之前。**不新建 `pkg/tui/panel_hits_test.go`**（架构门禁 `TestTestFilesCorrespondToProductionFiles` 拒绝没有同名生产文件的测试文件，见 617 的 Owner decision 5）。
6. **不新建任何生产文件、不新增依赖、无 SQL/schema 变更、不新增导出符号**；新增的只有 `render_test.go` 里 3 个测试函数（`TestPanelLayoutRowsZeroPlacesTailHitsOnTheTail`、`TestPanelLayoutRowsZeroKeepsEveryBodyHit`、`TestPanelSideBySideRowsZeroKeepsTailHitsOnTheTail`）。

## Why this matters

`layout` 的 `rows <= 0` 分支是「终端没把面板钉进某个高度」时的排版（`rows <= 0` 就整段 body 画出来）。它现在把固定 tail 的命中映射整体上移一行：`New note` 这种 tail 行自己那一行反而点不到，而**它下面那行（底部快捷键提示）**的命中却被当成 `New note`。用户在按布局得到的命中位置点击时，点 `New note` 没反应、点提示行却触发了 tail 的动作。修后命中区域与面板画出来的行严格一一对应，`rows <= 0` 与 `rows > 0` 两条路径的 tail 语义一致；因为改动只有一个实参，任何误伤面都为零。

## Root cause and evidence

**因果链（基线 `pkg/tui/render.go`，行号为基线树 post-633 位置）**

1. `func (p slashPanel) layout(width, rows, top int, follow bool) panelLayout`（`:8618`）先把 head 展开进 `out.lines`（`:8623-8634`，含 field bar 的 4 行），再追加一个空行（`:8635`），然后 **`headLines := len(out.lines)`**（`:8695`）——`headLines` 已经包含 field bar 与那行空行。
2. `:8696-8698` 定义 `tailStart := func(room int) int { return headLines + room + 1 }`：语义是「tail 的第一行 = headLines + 显示出来的 body 行数 + 1 行空行」。
3. `rows <= 0` 分支（`:8699-8706`）按 `body...` → `""` → `tailLines...` → `hint...` 拼接 `out.lines`，因此 **tail 实际首行 = `headLines + len(body) + 1`**；同一分支 `:8704` 却调用 `panelHitsAt(p.hits, rowStart, headLines, 0, tailRowStart, tailStart(len(body)+1))`，即 `headLines + len(body) + 2`，**多 1**。
4. `func panelHitsAt(...)`（`:8913`）对 tail 命中（`hit.line >= len(rowStart)`）无条件写 `placed.line = tailStart + tailRowStart[index]`（`:8929`），于是 tail 每个命中都比它真正的行号大 1：`tailRowStart[index]` 最大的那行（tail 最后一行）落到 `hint` 行上，更靠后的 index 直接越界。
5. **症状**：`rows <= 0` 布局下，点 tail 行（`New note`）无效，点底部提示行（`esc to close`）却命中 `new`。

**复现（作者在 `/tmp` 隔离树实跑，基线 `render.go` 未改）**

探针用 `newPanelBuilder()` 搭一个 3 行 body（`row-a`/`row-b`/`row-c`，每行带 `hit`）+ 2 行 tail（`Actions` 文字行 + `New note` 可选中行，带 `tailHit(0, 4096, "new")`）+ hint `esc to close`，`p.layout(60, 0, 0, false)`，逐行打印 `stripANSIAll(layout.lines)` 与 `layout.hits`：

```
LAYOUT[0] = ""
LAYOUT[1] = "> row-a"
LAYOUT[2] = "  row-b"
LAYOUT[3] = "  row-c"
LAYOUT[4] = ""
LAYOUT[5] = "  Actions"
LAYOUT[6] = "  New note"
LAYOUT[7] = "  esc to close"
HIT line=1 action="row-a" -> "> row-a"
HIT line=2 action="row-b" -> "  row-b"
HIT line=3 action="row-c" -> "  row-c"
HIT line=7 action="new" -> "  esc to close"
len(lines)=8 headRows=0
```

基线：`hit line=7 action="new"` 落在 `"  esc to close"`（`New note` 真正在第 6 行）——与前 617 作者那枚探针（「`rows=0` 布局第 8 行是 `New note`，`hit line=9 text="  esc to close"`」，带 1 行 chrome head 的同型输入）同一个偏移，方向一致。修后 `hit line=6 action="new" -> "  New note"`（本计划 Step 1 的红态与本计划新增测试即把这枚探针钉住）。

**同族站点逐一核查（`layoutSideBySide` 与 `rows > 0` 路径）**

| 站点 | 实际 tail 首行 | 传入 `panelHitsAt` 的 `tailStart` | 结论 |
|---|---|---|---|
| `layout` `rows <= 0`（`:8704`） | `headLines + len(body) + 1` | `tailStart(len(body)+1)` = `headLines+len(body)+2` | **多 1 → 本计划修** |
| `layout` `rows > 0`（`:8721`） | `headLines + room + 1`（`room` 行 body + 1 行 `panelScrollNote`） | `tailStart(room)` = `headLines+room+1` | 正确，不动 |
| `layoutSideBySide` `rows <= 0`（`:8816`） | `headLines + room + 1`（`room = maxInt(len(sideBody), len(body))` = `joinPanelColumns` 的行数） | `headLines+room+1` | 正确，不动（探针实证见下） |
| `layoutSideBySide` `rows > 0`（`:8837`） | `headLines + room + 1` | `headLines+room+1` | 正确，不动 |

`layoutSideBySide` 的 `rows <= 0` 探针原文（3 行 body + 2 行 side，`room = max(3, 2) = 3`；+ 1 行 tail `New note` + hint，`p.layout(80, 0, 0, false)`）：

```
SB-LAYOUT[0] = "  Cited"
SB-LAYOUT[1] = ""
SB-LAYOUT[2] = "> row-a                                    Source"
SB-LAYOUT[3] = "  row-b                                    line one"
SB-LAYOUT[4] = "  row-c                                  "
SB-LAYOUT[5] = ""
SB-LAYOUT[6] = "  New note"
SB-LAYOUT[7] = "  esc to close"
SB-HIT line=6 action="new" -> "  New note"
```

——tail 命中就在 `New note` 那一行，所以 `layoutSideBySide` 没有同类缺陷；它只加一枚钉子测试，防止以后有人把本计划的改法也套到它身上（那反而会引入 bug）。

**竞争解释与排除**

- 「`headLines` 少算了空行？」——不是：`:8635` 的空行在 `headLines` 之前追加，`headLines` 已经含它；`rows <= 0` 分支又追加了一次空行（`:8701`），所以 tail 首行是 `headLines+len(body)+1`。探针 `LAYOUT[4] == ""` 与 `LAYOUT[5] == "  Actions"` 证实。
- 「tail 命中映射公式错？」——不是：`panelHitsAt` 的 `placed.line = tailStart + tailRowStart[index]` 只在 `tailStart` 传错时出错；`rows > 0` 与两个分栏分支都验证正确。
- 「是 617 的窗口裁剪把 tail 命中裁掉了？」——不是：tail 分支在 `hit.line >= len(rowStart)` 时提前 `continue`，不参与 `room` 裁剪；本缺陷在 617 之前就存在（617 的作者报告即发现自这条路径）。

**生产可达性（如实说明）**

`rows <= 0` 不只出现在**测试排版**里：基线 `grep -rn '\.layout(' --include=*.go pkg/tui | grep -v _test.go` 命中 8 处非测试调用（`render.go:7997`、`run.go:7599`、`setup.go:165`、`memory_panel.go:643`、`reducer.go:4989/5067/5698/7110`）。其中 **`pkg/tui/setup.go:165`（`Wizard.printSummary`，被生产路径 `setup.go:73` 调用）对 `layout(..., 0, 0, false)` 无条件传 `rows=0`**（该处只消费 `.lines`，命中表被丢弃，故没有用户可见症状）；其余非测试调用属「极矮终端」路径（`render.go:7997` 的 `rawSelector.pageLines`：`height <= 4` 时 ≤ 0；`run.go:7599`：`slashPanelHeight(termHeightOrDefault())-1 <= 0` 即终端高 ≤ 3；`overlays.go:5861` `panelRows()` 同源）。测试侧大量调用这条路径（`grep -rn '\.layout(.*, 0, ' --include=*_test.go pkg/tui | wc -l` = 62 处调用；去掉 `--include` 含非测试文件时为 64）。本计划仍按 P2 修，因为它是**命中表的错误**（点错区域），且 `render_test.go`/`recall_panel_test.go`/`reducer_test.go`/`run_test.go` 里 5 处断言直接吃 `layout.hits` 的测试都依赖这条路径正确。

## Current state

目标文件角色：`pkg/tui/render.go` 是 TUI 的渲染与面板布局（`panelBuilder`、`slashPanel.layout`、`layoutSideBySide`、`panelHitsAt`、`panelScrollNote` 都在这里）；`pkg/tui/render_test.go` 是它唯一的配对测试文件（`grep -c '^func Test' pkg/tui/render_test.go` = 268，`render.go` 的测试全在这里，含 617 的 3 个 F25 测试）。以下全部是作者在基线树 post-633 上实读的逐字摘录。

- `pkg/tui/render.go` —— `func (p slashPanel) layout(...)` 的 doc 与签名（约 `:8613-8622`，本计划不改）：

```go
// layout lays the panel out at width in rows screen rows: the head, a blank
// row, the body from its row top — moved first, when follow is set, just far
// enough to show the focus whole — padded to fill the room, a row saying how
// much of the body is out of view, and the hint. rows <= 0 lays the whole
// body out, for a terminal the panel is not pinned in.
func (p slashPanel) layout(width, rows, top int, follow bool) panelLayout {
```

- `pkg/tui/render.go` —— **本计划唯一要改的块**（`:8695-8708`，`rows <= 0` 分支 + `room` 一行）：

```go
	headLines := len(out.lines)
	tailStart := func(room int) int {
		return headLines + room + 1
	}
	if rows <= 0 {
		out.lines = append(out.lines, body...)
		out.lines = append(out.lines, "")
		out.lines = append(out.lines, tailLines...)
		out.lines = append(out.lines, hint...)
		out.hits = panelHitsAt(p.hits, rowStart, headLines, 0, tailRowStart, tailStart(len(body)+1))
		return out
	}

	room := maxInt(1, rows-len(out.lines)-1-len(hint)-len(tailLines))
```

- `pkg/tui/render.go` —— `rows > 0` 分支的命中行（`:8721`，**不改**）与它后面的拼接（只读参考）：

```go
	out.hits = panelHitsAt(p.hits, rowStart, headLines, out.top, tailRowStart, tailStart(room))
	for i := len(shown); i < room; i++ {
		out.lines = append(out.lines, "")
	}
	out.lines = append(out.lines, panelScrollNote(out.top, len(body)-out.top-len(shown)))
	out.lines = append(out.lines, tailLines...)
	out.lines = append(out.lines, hint...)
```

- `pkg/tui/render.go` —— `layoutSideBySide` 的 `rows <= 0` 分支（`:8806-8818`，**不改**，只用它的正确行为做钉子）：

```go
	if rows <= 0 {
		room := maxInt(len(sideBody), len(body))
		leftWindow := make([]string, room)
		copy(leftWindow, body)
		rightWindow, sideTop, sideMaxScroll := panelSideWindow(sideBody, sideFocusStart, sideFocusEnd, room, p.side.scroll)
		out.sideTop, out.sideMaxScroll = sideTop, sideMaxScroll
		out.lines = append(out.lines, joinPanelColumns(leftWindow, rightWindow, bodyWidth)...)
		out.lines = append(out.lines, "")
		out.lines = append(out.lines, tailLines...)
		out.lines = append(out.lines, hint...)
		out.hits = panelHitsAt(hits, rowStart, headLines, 0, tailRowStart, headLines+room+1)
		return out
	}
```

- `pkg/tui/render.go` —— `func panelHitsAt`（`:8900-8945`，617 之后的形态，**不改**；本计划靠读它确认 tail 分支的公式）：

```go
// panelHitsAt places the panel's hits in the laid-out panel's own lines: the
// body row a hit is on becomes the line that row starts at, and a hit the
// window does not show is dropped — one the scroll left above it (start <
// top) and one left below it (start >= top+room). The lines under the window
// belong to the scroll note, the fixed tail and the hint: a body row past the
// window's last line must leave no hit on them. room is the window's height so
// far as the layout told it here: the tail starts on the line right after the
// room body lines and the scroll note row, so room is tailStart - headLines -
// 1 (an unpinned layout passes the whole body as its room, where no row lies
// below the window). A hit past the last body row is on the fixed tail —
// tailRowStart holds each tail row's offset inside the tail's own lines and
// tailStart the line the tail begins at — and is always placed, the tail
// never scrolling out of view.
func panelHitsAt(hits []panelHit, rowStart []int, headLines, top int, tailRowStart []int, tailStart int) []panelHit {
	if len(hits) == 0 {
		return nil
	}
	room := tailStart - headLines - 1
	out := make([]panelHit, 0, len(hits))
	for _, hit := range hits {
		if hit.line < 0 {
			continue
		}
		if hit.line >= len(rowStart) {
			index := hit.line - len(rowStart)
			if index >= len(tailRowStart) {
				continue
			}
			placed := hit
			placed.line = tailStart + tailRowStart[index]
			out = append(out, placed)
			continue
		}
		start := rowStart[hit.line]
		if start < top || start >= top+room {
			continue
		}
		placed := hit
		placed.line = headLines + start - top
		out = append(out, placed)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
```

- `pkg/tui/render.go` —— 新测试用到的 `panelBuilder` 方法（只读，实读签名）：

```go
func newPanelBuilder() *panelBuilder { return &panelBuilder{heading: -1} }
func (b *panelBuilder) hit(col, width int, action string)       // panelHit{line: len(b.body) - 1, ...}
func (b *panelBuilder) tailSelectable(selected bool, text string)
func (b *panelBuilder) tailHit(col, width int, action string)   // panelHit{line: len(b.body) + len(b.tail) - 1, ...}
func (b *panelBuilder) tailLine(line panelLine)
func (b *panelBuilder) hint(text string)                        // 存 strings.ToLower(text)
func (b *panelBuilder) selectable(selected bool, lead, text string)
func (b *panelBuilder) panel() slashPanel
func pickerHead(b *panelBuilder, label string)                  // pkg/tui/overlays.go:5819
func (b *panelBuilder) sideText(prefix, text string, style *lipgloss.Style)
```

- `pkg/tui/render_test.go` —— **追加锚点**（`TestPanelLayoutHidesBodyHitsLeftBelowTheWindow` 的结尾 + 下一行的 `recallScrollOverflow` 注释，全文唯一）：

```go
	require.Equal(t, bodyLines, bodyHits,
		"every body row the window shows is clickable, and no row the scroll hid is")
}

// recallScrollOverflow is a recall view with n recalled memories whose list
```

- 既有测试与 helper（实读，同包可直接用，本计划**不改**它们）：`pkg/tui/render_test.go` 的 `TestPanelHitsAtDropsRowsOutsideTheWindow`、`TestPanelHitsAtDropsAFoldedRowByItsFirstLine`、`TestPanelLayoutHidesBodyHitsLeftBelowTheWindow`（617）；`stripANSIAll` 定义在 `pkg/tui/config_panel_test.go`（`grep -c '^func stripANSIAll('` = 1）；`stripANSI` 定义在 `pkg/tui/chat_session_test.go`；`panelIndent`、`panelAccentStyle`、`panelHintStyle` 都在 `pkg/tui/render.go`；`render_test.go` 已 import `strings`、`testing`、`github.com/stretchr/testify/require`，**本计划不需要改 import 块**。
- 项目约定：`gofmt` 必须干净；提交走 Conventional Commits（`git commit -s` + `Executed-by:` footer）；文案不用中点 `·`；本改动是纯内存布局计算，无 I/O、无 SQL、无路径，Windows/macOS/Linux 行为一致。

## Commands you will need

在 worktree 根目录执行；先 `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`（若派发方已给等价环境按派发方为准），所有 `go test` 带 `CGO_ENABLED=1`、`-tags fts5`、`-count=1`、`FOREBRAIN_HOME="$(mktemp -d)"`。

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l pkg/tui/render.go pkg/tui/render_test.go` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` | exit 0，无输出 |
| 焦点（2 个新布局测试 + 分栏钉子） | 下方代码块第 1 条 | exit 0，`--- PASS:` 恰 3、`--- FAIL:` 0、`no tests to run` 0 |
| 红态（Step 1 后、生产未修） | 下方代码块第 2 条 | exit 非 0，`--- FAIL:` 恰 2、`--- PASS:` 恰 1、`no tests to run` 0（断言红，非编译红） |
| 回归（面板/overlay/回忆面板/鼠标点击 97 个） | 下方代码块第 3 条 | exit 0，`--- PASS:` 恰 97、`--- FAIL:` 0、`no tests to run` 0 |
| 架构门禁 | 下方代码块第 4 条 | `arch_exit=0`，且包结果行计数 = 1 |

```bash
# 1) 焦点：3 个新测试（2 个 rows<=0 布局 + 1 个分栏钉子）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestPanelLayoutRowsZeroPlacesTailHitsOnTheTail$|^TestPanelLayoutRowsZeroKeepsEveryBodyHit$|^TestPanelSideBySideRowsZeroKeepsTailHitsOnTheTail$' -count=1 -v > /tmp/plan636_focus.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan636_focus.log; grep -c '^--- FAIL:' /tmp/plan636_focus.log; grep -c 'no tests to run' /tmp/plan636_focus.log

# 2) 红态（Step 1 的测试块已就位、生产未修）：2 个应 FAIL、分栏钉子应 PASS
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestPanelLayoutRowsZeroPlacesTailHitsOnTheTail$|^TestPanelLayoutRowsZeroKeepsEveryBodyHit$|^TestPanelSideBySideRowsZeroKeepsTailHitsOnTheTail$' -count=1 -v > /tmp/plan636_red.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan636_red.log; grep -c '^--- FAIL:' /tmp/plan636_red.log; grep -c 'no tests to run' /tmp/plan636_red.log

# 3) 回归：面板 / overlay / 回忆面板 / 面板点击（617 的口径）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestPanel|^TestSlashPanel|^TestMemoriesPanel|^TestMemoryRecall|^TestOverlayHitClickReportsThePanelAction$|^TestHandleMouseAppliesThePanelAction$|^TestPeerTreePanel|^TestSessionAnchorPanel$' -count=1 -v > /tmp/plan636_regress.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan636_regress.log; grep -c '^--- FAIL:' /tmp/plan636_regress.log; grep -c 'no tests to run' /tmp/plan636_regress.log

# 4) 架构门禁（退出码 + 包结果行计数；`ok` 与包路径之间是空白字符，不要写字面 \t）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 > /tmp/plan636_arch.log 2>&1; echo "arch_exit=$?"; grep -E '^ok[[:space:]]+github.com/forebrain-harness/forebrain-harness/pkg/architecture' /tmp/plan636_arch.log | wc -l
```

`pkg/architecture` 的 fresh worktree 准备：若 `pkg/gateway/dist` 只有被跟踪的 `.gitkeep`，`TestWebBuildLoadsNoExternalAsset` 会以 `no documents were read under .../pkg/gateway/dist` 失败——这是树缺构建产物的环境现象，与本计划改动无关；按派发方要求先从主检出复制产物（**强制覆盖 `.gitkeep`**）：

```bash
cp -R "${MAIN_CHECKOUT}/pkg/gateway/dist/." pkg/gateway/dist/
```

（`MAIN_CHECKOUT` 为派发方告知的主检出路径，命令里不要写死 `/Users/...`；若派发方未给该变量，则如实记录该条因 dist 未构建失败、其余全绿，不要改测试、不要改 `pkg/gateway`。）

## Scope

**In scope**（只许修改这些文件）：
- `pkg/tui/render.go`：**只改** `layout` 的 `rows <= 0` 分支那 1 行 `panelHitsAt(...)` 实参（`tailStart(len(body)+1)` → `tailStart(len(body))`）+ 该分支上方 3 行说明注释。`panelHitsAt`、`layoutSideBySide`、`layout` 的其它分支、`room`/`tailStart` 定义一个字不动。
- `pkg/tui/render_test.go`：在 `TestPanelLayoutHidesBodyHitsLeftBelowTheWindow` 之后、`// recallScrollOverflow` 之前追加 3 个测试函数（`TestPanelLayoutRowsZeroPlacesTailHitsOnTheTail`、`TestPanelLayoutRowsZeroKeepsEveryBodyHit`、`TestPanelSideBySideRowsZeroKeepsTailHitsOnTheTail`）；import 块与其余既有测试一个字不动。

**Out of scope**（不要碰，哪怕看起来相关）：
- `plans/README.md` 与本计划文件（由 reviewer 维护）。
- `pkg/tui/render.go` 里 `layout` 的 `rows <= 0` 分支之外的任何代码：`panelHitsAt`（含它的 doc 注释与 `room := tailStart - headLines - 1`）、`layoutSideBySide`（含它两个 `panelHitsAt` 调用）、`rows > 0` 分支、`panelScrollNote`、`panelBuilder` 的任何方法、`panelLine` 的任何渲染函数。
- `pkg/tui/memory_panel.go`、`pkg/tui/memory_panel_test.go`（**计划 616 / 623**）、`pkg/tui/recall_panel.go`、`pkg/tui/recall_panel_test.go`、`pkg/tui/run.go`（**计划 625 / 628 / 629 / 631**）、`pkg/tui/overlays.go`、`pkg/tui/overlays_test.go`（**计划 637**）、`pkg/tui/reducer.go`、`pkg/tui/config_panel.go`、`pkg/tui/chat_slash.go`。
- 新建任何文件（尤其 `pkg/tui/panel_hits_test.go`，见 Owner decision 5）；改 `pkg/architecture/**`（门禁只读）；改 `pkg/memory/**`、`pkg/gateway/**`、`frontend/**`、`editors/**`。
- 任何「顺手」修其它 `rows <= 0` 相关观感（如 `layoutSideBySide` 把它改成 `tailStart(room)`——那会把一个本来正确的分支改坏）。

## Git workflow

在派发方提供的 worktree（形如 `.worktrees/<name>`）内工作，不要自己创建 worktree。本计划工作量小，一个提交即可：`fix(tui): place unpinned panel tail hits on the tail row`（Conventional Commits，`git commit -s` 带 DCO 签名，并带 footer `Executed-by: <你的 UI footer 模型显示名>@<effort>`；必须能通过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。**永不 push、永不 merge 到用户分支**。若派发简报要求留工作区不提交则按简报执行。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

在 worktree 根执行：

```bash
git rev-parse HEAD > /tmp/plan636_start_sha
cat /tmp/plan636_start_sha
git status --porcelain -- pkg/tui/render.go pkg/tui/render_test.go
grep -c '^func (p slashPanel) layout(' pkg/tui/render.go
grep -c '^func (p slashPanel) layoutSideBySide' pkg/tui/render.go
grep -c '^func panelHitsAt' pkg/tui/render.go
grep -c 'panelHitsAt(' pkg/tui/render.go
grep -c 'tailStart(len(body)+1)' pkg/tui/render.go
grep -c 'tailStart(len(body))' pkg/tui/render.go
grep -c 'tailStart(room)' pkg/tui/render.go
grep -c 'headLines+room+1' pkg/tui/render.go
grep -rn 'panelHitsAt' --include=*.go pkg | grep -v '^pkg/tui/render.go' | wc -l
grep -c '^func TestPanelLayoutHidesBodyHitsLeftBelowTheWindow' pkg/tui/render_test.go
grep -rn '^func TestPanelLayoutRowsZero\|^func TestPanelSideBySideRowsZero' --include=*_test.go pkg/tui | wc -l
grep -c '^func stripANSIAll(' pkg/tui/config_panel_test.go
grep -c '^func (b \*panelBuilder) sideText(' pkg/tui/render.go
```

在基线树 post-633 实跑过的期望输出：

- `git rev-parse HEAD > /tmp/plan636_start_sha; cat /tmp/plan636_start_sha` → 40 位 commit SHA，**这就是「起点 HEAD」，`Done criteria` 第 7 条拿它当基准**；只在动手前写这一次，之后重跑 Step 0 用 `cat` 核对、不要覆盖。
- `git status --porcelain -- pkg/tui/render.go pkg/tui/render_test.go` → 无输出（干净）。
- `grep -c '^func (p slashPanel) layout(' pkg/tui/render.go` → `1`；`^func (p slashPanel) layoutSideBySide` → `1`；`^func panelHitsAt` → `1`。
- `grep -c 'panelHitsAt(' pkg/tui/render.go` → `5`（1 个定义 + 4 个调用点）。
- `grep -c 'tailStart(len(body)+1)' pkg/tui/render.go` → `1`（要改的那一处）；`grep -c 'tailStart(len(body))' pkg/tui/render.go` → `0`（修后才变成 1）。
- `grep -c 'tailStart(room)' pkg/tui/render.go` → `1`（`rows > 0` 分支，本计划不动）。
- `grep -c 'headLines+room+1' pkg/tui/render.go` → `2`（`layoutSideBySide` 的两个调用点）。
- `grep -rn 'panelHitsAt' --include=*.go pkg | grep -v '^pkg/tui/render.go' | wc -l` → `3`（都在 `pkg/tui/render_test.go` 的 617 测试里，是调用不是新定义；出现别的值 → STOP 1）。
- `grep -c '^func TestPanelLayoutHidesBodyHitsLeftBelowTheWindow' pkg/tui/render_test.go` → `1`（本计划追加锚点所在的函数）。
- `grep -rn '^func TestPanelLayoutRowsZero\|^func TestPanelSideBySideRowsZero' --include=*_test.go pkg/tui | wc -l` → `0`（3 个新测试名全仓不存在）。
- `grep -c '^func stripANSIAll(' pkg/tui/config_panel_test.go` → `1`；`grep -c '^func (b \*panelBuilder) sideText(' pkg/tui/render.go` → `1`。
- 再逐字核对 `pkg/tui/render.go` 的 `layout` doc+签名、`headLines`/`tailStart`/`rows <= 0` 分支、`room` 一行、`panelHitsAt` 整函数、`layoutSideBySide` 的 `rows <= 0` 分支，以及 `pkg/tui/render_test.go` 的追加锚点与 `## Current state` 摘录一致。内容不符 → `STOP 1`；`panelHitsAt` 签名不是 6 个参数或没有 `room := tailStart - headLines - 1` 那行 → `STOP 2`。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

一个 EDIT 块，只改 `pkg/tui/render_test.go`：在 `TestPanelLayoutHidesBodyHitsLeftBelowTheWindow` 结尾与 `// recallScrollOverflow` 注释之间插入 3 个测试。

<!-- EDIT pkg/tui/render_test.go -->
Find:
```go
	require.Equal(t, bodyLines, bodyHits,
		"every body row the window shows is clickable, and no row the scroll hid is")
}

// recallScrollOverflow is a recall view with n recalled memories whose list
```
Replace:
```go
	require.Equal(t, bodyLines, bodyHits,
		"every body row the window shows is clickable, and no row the scroll hid is")
}

// TestPanelLayoutRowsZeroPlacesTailHitsOnTheTail pins the unpinned layout's
// (rows <= 0) hit map: the whole body is laid out, then the blank row, the
// fixed tail and the hint, so the tail's hit lands on the row the tail drew
// and never on the hint under it.
func TestPanelLayoutRowsZeroPlacesTailHitsOnTheTail(t *testing.T) {
	b := newPanelBuilder()
	for _, name := range []string{"row-a", "row-b", "row-c"} {
		b.selectable(name == "row-a", "", name)
		b.hit(0, 4096, name)
	}
	b.tailLine(panelLine{lead: panelIndent, text: "Actions", style: &panelAccentStyle})
	b.tailSelectable(false, "New note")
	b.tailHit(0, 4096, "new")
	b.hint("esc to close")
	p := b.panel()

	layout := p.layout(60, 0, 0, false)
	plain := stripANSIAll(layout.lines)
	// The blank row, the three body rows, the blank row before the tail, the
	// tail's two rows and the hint.
	require.Len(t, plain, 8)
	require.Equal(t, "  Actions", plain[5], "the tail starts under the blank row that follows the body")
	require.Equal(t, "  New note", plain[6])
	require.Equal(t, "  esc to close", plain[7])

	lines := map[string]int{}
	for _, hit := range layout.hits {
		require.GreaterOrEqual(t, hit.line, 0)
		require.Less(t, hit.line, len(plain),
			"the hit %q lands on line %d, past the panel's %d lines", hit.action, hit.line, len(plain))
		lines[hit.action] = hit.line
	}
	require.Len(t, lines, 4, "every body row and the tail row keep their hit: %+v", layout.hits)
	require.Equal(t, 1, lines["row-a"])
	require.Equal(t, 2, lines["row-b"])
	require.Equal(t, 3, lines["row-c"])
	require.Equal(t, 6, lines["new"], "the tail hit stays on the tail row it was marked on")
}

// TestPanelLayoutRowsZeroKeepsEveryBodyHit pins the other edge of the same
// branch: with no window every body row is drawn whole, so every body hit
// survives — a row that folded over several lines keeps the line its first
// text line is drawn on, and the tail's hit stays below all of them.
func TestPanelLayoutRowsZeroKeepsEveryBodyHit(t *testing.T) {
	b := newPanelBuilder()
	b.selectable(true, "", "row-a")
	b.hit(0, 4096, "row-a")
	b.selectable(false, "", strings.Repeat("fold ", 30))
	b.hit(0, 4096, "folded")
	b.selectable(false, "", "row-c")
	b.hit(0, 4096, "row-c")
	b.tailSelectable(false, "New note")
	b.tailHit(0, 4096, "new")
	b.hint("esc to close")
	p := b.panel()

	layout := p.layout(40, 0, 0, false)
	plain := stripANSIAll(layout.lines)
	lines := map[string]int{}
	for _, hit := range layout.hits {
		require.GreaterOrEqual(t, hit.line, 0)
		require.Less(t, hit.line, len(plain),
			"the hit %q lands on line %d, past the panel's %d lines", hit.action, hit.line, len(plain))
		lines[hit.action] = hit.line
	}
	require.Len(t, lines, 4, "every body row and the tail row keep their hit: %+v", layout.hits)
	require.Equal(t, 1, lines["row-a"])
	require.Contains(t, plain[lines["folded"]], "fold", "the folded row's hit sits on its first line")
	require.NotContains(t, plain[lines["folded"]-1], "fold", "and on the first of its lines, not a later one")
	require.Greater(t, lines["row-c"], lines["folded"]+1, "the row after the folded one keeps its own line")
	require.Equal(t, len(plain)-2, lines["new"], "the tail hit lands on the tail row, one above the hint")
	require.Contains(t, plain[lines["new"]], "New note")
}

// TestPanelSideBySideRowsZeroKeepsTailHitsOnTheTail pins the same branch of
// the two-pane layout (memory recall's Cited and Source): it already puts the
// tail's hit on the tail row, and the unpinned layout's fix must not move it.
func TestPanelSideBySideRowsZeroKeepsTailHitsOnTheTail(t *testing.T) {
	b := newPanelBuilder()
	pickerHead(b, "Cited")
	b.selectable(true, "", "row-a")
	b.hit(0, 4096, "row-a")
	b.selectable(false, "", "row-b")
	b.hit(0, 4096, "row-b")
	b.sideText(panelIndent, "Source", &panelAccentStyle)
	b.sideText(panelIndent, "line one", nil)
	b.tailSelectable(false, "New note")
	b.tailHit(0, 4096, "new")
	b.hint("esc to close")
	p := b.panel()

	layout := p.layout(80, 0, 0, false)
	plain := stripANSIAll(layout.lines)
	lines := map[string]int{}
	for _, hit := range layout.hits {
		require.GreaterOrEqual(t, hit.line, 0)
		require.Less(t, hit.line, len(plain),
			"the hit %q lands on line %d, past the panel's %d lines", hit.action, hit.line, len(plain))
		lines[hit.action] = hit.line
	}
	require.Len(t, lines, 3, "both body rows and the tail row keep their hit: %+v", layout.hits)
	require.Equal(t, 2, lines["row-a"])
	require.Equal(t, 3, lines["row-b"])
	require.Equal(t, len(plain)-2, lines["new"], "the tail hit lands on the tail row, one above the hint")
	require.Contains(t, plain[lines["new"]], "New note")
}

// recallScrollOverflow is a recall view with n recalled memories whose list
```

**Verify**（预期红）：跑 `Commands you will need` 代码块第 2 条，期望 `exit=1`、`--- PASS:` = `1`、`--- FAIL:` = `2`、`no tests to run` = `0`；失败断言必须是这两条（不是编译错、不是 no tests）：
- `TestPanelLayoutRowsZeroPlacesTailHitsOnTheTail`：`Not equal: expected: 6 / actual: 7`，Messages `the tail hit stays on the tail row it was marked on`
- `TestPanelLayoutRowsZeroKeepsEveryBodyHit`：`Not equal: expected: 9 / actual: 10`，Messages `the tail hit lands on the tail row, one above the hint`

`TestPanelSideBySideRowsZeroKeepsTailHitsOnTheTail` 在红态就应 PASS（分栏分支本来就对，它是钉子）。
本步结束后累计补丁块数 = **1**（`replay.py --upto-block 1` 即红态）。

### Step 2: 修生产代码（`layout` 的 `rows <= 0` 分支传参）

一个 EDIT 块，只改 `pkg/tui/render.go`。

<!-- EDIT pkg/tui/render.go -->
Find:
```go
	if rows <= 0 {
		out.lines = append(out.lines, body...)
		out.lines = append(out.lines, "")
		out.lines = append(out.lines, tailLines...)
		out.lines = append(out.lines, hint...)
		out.hits = panelHitsAt(p.hits, rowStart, headLines, 0, tailRowStart, tailStart(len(body)+1))
		return out
	}
```
Replace:
```go
	if rows <= 0 {
		// The whole body is laid out, so the window's room is the whole body:
		// tailStart already counts the blank row between the body and the
		// tail, and the tail's hits must land on the lines the tail drew.
		out.lines = append(out.lines, body...)
		out.lines = append(out.lines, "")
		out.lines = append(out.lines, tailLines...)
		out.lines = append(out.lines, hint...)
		out.hits = panelHitsAt(p.hits, rowStart, headLines, 0, tailRowStart, tailStart(len(body)))
		return out
	}
```

**Verify**：
1. `gofmt -l pkg/tui/render.go pkg/tui/render_test.go` → 无输出。
2. `Commands you will need` 代码块第 1 条（焦点）→ `exit=0`、`--- PASS:` = `3`、`--- FAIL:` = `0`、`no tests to run` = `0`。
3. `Commands you will need` 代码块第 3 条（回归）→ `exit=0`、`--- FAIL:` = `0`、`no tests to run` = `0`、`--- PASS:` = `97`（作者实跑值；若数字不同先看是否有人在本 worktree 上追加了测试，`--- FAIL:` 必须为 0）。
4. `CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` → exit 0、无输出。
5. `Commands you will need` 代码块第 4 条（架构门禁）→ `arch_exit=0`、包结果行计数 = `1`（fresh worktree 缺 `pkg/gateway/dist` 时按上面说明先复制产物）。
6. `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1`（整包，作者实测约 5 分钟；若时间紧至少完成上面 1–5 并在报告里如实写明未跑整包）→ `ok`，无 `--- FAIL:`。

本步结束后累计补丁块数 = **2**（`K_total`）。

## Test plan

**新增测试（都在 `pkg/tui/render_test.go`）**

| 测试 | 覆盖 |
|---|---|
| `TestPanelLayoutRowsZeroPlacesTailHitsOnTheTail` | 缺陷回归（F25 相邻）：`rows <= 0` 布局下 tail 行（`New note`）的命中必须落在它自己那一行（第 6 行），不得落到下面的 hint（第 7 行）；同时钉住 8 行布局的内容顺序（空行 / 3 行 body / 空行 / `Actions` / `New note` / hint）与 3 个 body 命中各自的行号；并断言每个 `hit.line` 都 `< len(plain)`（旧行为会把 tail 命中推出面板外）。 |
| `TestPanelLayoutRowsZeroKeepsEveryBodyHit` | 反过度修复 + 边界：`rows <= 0` 下整段 body 都画出来了，所以每个 body 行都必须保留命中（4 个命中一个不少：`row-a` / 折成多行的 `folded` / `row-c` / tail `new`）；折行行按**首行**命中（`plain[line]` 含 `fold`、上一行不含）；`row-c` 在折行行之后仍占自己的行；tail 命中在 `len(plain)-2`。这条正是「把 room 算小一点」时先红的守卫。 |
| `TestPanelSideBySideRowsZeroKeepsTailHitsOnTheTail` | 同族站点钉子：`layoutSideBySide` 的 `rows <= 0` 分支（回忆面板的 Cited/Source 分栏）本来就把 tail 命中放在 tail 行上，本计划的修法不得被搬过去破坏它；同时钉住两个 body 命中（第 2、3 行）与 tail 命中（`len(plain)-2`）。 |

**参照的现有测试模式**（都实读自基线）：`TestPanelLayoutHidesBodyHitsLeftBelowTheWindow`（617，`newPanelBuilder()` + `b.selectable`/`b.hit`/`b.tailLine`/`b.tailSelectable`/`b.tailHit`/`b.hint` → `p.layout(...)` → `stripANSIAll` 逐行核对 → 遍历 `layout.hits` 断言 `hit.line` 落在含该动作名的行上）；`TestPanelHitsAtDropsRowsOutsideTheWindow`（617，直接调 `panelHitsAt` 的期望表）。本计划的 3 个测试沿用同一套夹具与断言写法，不引入新 helper。

**回归包与预期**：`./pkg/tui` 的 `^TestPanel|^TestSlashPanel|^TestMemoriesPanel|^TestMemoryRecall|^TestOverlayHitClickReportsThePanelAction$|^TestHandleMouseAppliesThePanelAction$|^TestPeerTreePanel|^TestSessionAnchorPanel$`（作者实跑 `--- PASS:` = 97、`--- FAIL:` = 0）；`./pkg/architecture` 全绿；整包 `./pkg/tui` 绿（见 Step 2 Verify 第 6 条）。

## Done criteria

- [ ] `git status --porcelain -- pkg/tui/render.go pkg/tui/render_test.go` 只列出这两个文件（`M` 两行；无新建/删除其它文件）。
- [ ] `git status --porcelain` 里除这两个文件外没有本计划造成的改动（若 worktree 里另有预存改动，按 `Done criteria` 第 7 条说明，不 revert）。
- [ ] `grep -c 'tailStart(len(body))' pkg/tui/render.go` = `1`，`grep -c 'tailStart(len(body)+1)' pkg/tui/render.go` = `0`。
- [ ] `git diff -- pkg/tui/render.go` 里 `panelHitsAt(` 的 4 个调用点只有 `rows <= 0` 那一处实参变化（`git diff -U0 -- pkg/tui/render.go | grep -c '^[-+].*panelHitsAt('` = `2`，一减一加）。
- [ ] `grep -c '^func TestPanelLayoutRowsZeroPlacesTailHitsOnTheTail\|^func TestPanelLayoutRowsZeroKeepsEveryBodyHit\|^func TestPanelSideBySideRowsZeroKeepsTailHitsOnTheTail' pkg/tui/render_test.go` = `3`。
- [ ] 焦点 3 个新测试绿：`-run '^TestPanelLayoutRowsZeroPlacesTailHitsOnTheTail$|^TestPanelLayoutRowsZeroKeepsEveryBodyHit$|^TestPanelSideBySideRowsZeroKeepsTailHitsOnTheTail$'` → exit 0、`--- PASS:` = 3、`--- FAIL:` = 0、`no tests to run` = 0。
- [ ] 作者改动只在这两个文件内、落在本计划起点 HEAD 之后：`git diff --name-only $(cat /tmp/plan636_start_sha) -- . | sort` 的结果是 `pkg/tui/render.go` 与 `pkg/tui/render_test.go` 两行（若 worktree 起点之前还有其它计划的提交，它们在 `/tmp/plan636_start_sha` 之前，不会出现在这里）。
- [ ] `gofmt -l pkg/tui/render.go pkg/tui/render_test.go` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` exit 0 且无输出。
- [ ] 回归：`-run '^TestPanel|^TestSlashPanel|^TestMemoriesPanel|^TestMemoryRecall|^TestOverlayHitClickReportsThePanelAction$|^TestHandleMouseAppliesThePanelAction$|^TestPeerTreePanel|^TestSessionAnchorPanel$'` → exit 0、`--- FAIL:` = 0、`no tests to run` = 0。
- [ ] 架构门禁：`go test -tags fts5 ./pkg/architecture -count=1` → exit 0 且 `grep -E '^ok[[:space:]]+github\.com/forebrain-harness/forebrain-harness/pkg/architecture'` 命中 1 行。
- [ ] 提交已按 `## Git workflow` 落在一个提交里（`git log -1 --format='%B' $(git rev-parse HEAD)` 含 `Executed-by: <你的 UI footer 模型显示名>@<effort>`（与执行器 UI footer 一致）与 `Signed-off-by:`），且未 push（`git status -sb` 显示 `ahead N`、无 `...origin` 更新）。

## STOP conditions

1. Step 0 的逐字摘录与 `## Current state` 不符（内容漂移，不是行号移动），或 `tailStart(len(body)+1)` 计数不是 `1`。
2. 前置计划（617/625）的契约符号不在：`panelHitsAt` 的签名不是 `(hits []panelHit, rowStart []int, headLines, top int, tailRowStart []int, tailStart int) []panelHit`，或函数体里没有 `room := tailStart - headLines - 1` 与 `if start < top || start >= top+room {`。
3. 需要修改 Out of scope 文件才能让测试通过（例如要改 `panelHitsAt`、要改 `layoutSideBySide`、要新建 `pkg/tui/panel_hits_test.go`）→ 停下报告，不要自行扩大改动。
4. `./pkg/architecture` 门禁要求超出本计划契约的改动（改预算表、改白名单、加文件、动 SQL 快照或 schema 迁移）→ 停下报告。
5. Step 2 的任一条 Verify 修一次后第二次仍失败 → 停下并附两次完整输出。
6. 回归失败点落在本计划没碰的文件/测试上（例如 `recall_panel_test.go`、`reducer_test.go` 里的其它断言）→ 原样上报，不修、不回退、不绕过。
7. 红态跑出「编译失败」或 `no tests to run`（而不是上面两条断言失败）→ 停下报告，先修测试块，不要先改生产代码。

## Maintenance notes

- **与 617 的边界**：617 修的是 `panelHitsAt` 的 **body** 命中窗口下界（`start >= top+room` 丢弃）+ 它的 doc 注释与 4 个测试；本计划修的是 `layout` `rows <= 0` 调用点传错的 **tail** 起始行。两者改的是同一个函数的不同环节，互不重叠：617 之后 `room := tailStart - headLines - 1` 会把本分支的 `room` 算成 `len(body)+1`（比真实 body 长 1），而 tail 行号算错 1；本计划把实参改成 `tailStart(len(body))` 后 `room` 恰为 `len(body)`、tail 行号也恰对。改完后 `panelHitsAt` 注释里那句「an unpinned layout passes the whole body as its room」才第一次字面成立——**不要顺手改那段注释**（它现在是对的）。
- **与 625 的边界**：625 只改 `render.go` 里 sanitize 相关代码与 `recall_panel.go` / `run.go`，不碰 `layout`；本计划不碰 sanitize。两条线在 `render.go` 上区块不重叠。
- **非功能**：纯 `int` 算术 + 一次 `append`，零分配（函数本来就是 `make([]panelHit, 0, len(hits))` 预留容量）、零 I/O、无并发、无超时/取消路径；面板命中数组长度不变（还是命中数），无内存增长；无新增 SQL/查询；行为与平台无关（不涉及路径、终端高度才决定 `rows`）。延迟无影响（`rows <= 0` 分支在测试里大量调用；生产里 `setup.go:165` 无条件传 0（只消费 `.lines`，命中表被丢弃、无用户可见症状），其余非测试调用属极矮终端路径）。
- **回滚**：`git revert` 本计划的单个提交即可（一处实参 + 3 个测试），无数据/状态影响。
- **刻意延后**：`layoutSideBySide` 的 `rows <= 0` 分支**不改**（本来就对）；`panelHitsAt` 的注释与签名不改；`panelHitsAt` 里 `room <= 0` 的退化情形（若将来有人传 `tailStart == headLines+1`）不在本计划加防御（不可达且禁止为不可达状态写防御代码）；`rows <= 0` 生产可达性的「极矮终端」路径（`height <= 4`、终端高 ≤ 3）也不改，那是另一回事（面板在极小终端上的排版策略），先记为观察。
- **reviewer 必查点**：`rows <= 0` 分支的 `tailStart(len(body))` 与 `tailStart` 闭包的 `+1` 是否语义对齐；`layoutSideBySide` 确实没被改动（`git diff -- pkg/tui/render.go` 只一处 `panelHitsAt` 行变化）；3 个新测试是否既钉「tail 命中在自己那行」又钉「body 命中一个不少」；测试是否用 `require` 逐项断言而不是只比 `len`。

## 评审记录

### 起草 dry-run 自验（作者实跑）

**基线树**：作者用 `python3 /tmp/memory-plans-gen/mktree.py /tmp/p636/tree --from-tree /private/tmp/memory-plans-gen/base/post-633 --go` 建的隔离树 `/private/tmp/p636/tree`（含 605–633 全部最终块），所有回放与测试都在该树上；主检出只读。跑测试的环境前缀：`PKG_CONFIG_PATH="$TREE/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`、`FOREBRAIN_HOME=…`、`GOTMPDIR=…`、`CGO_ENABLED=1`。

**回放命令与结果**：`python3 /tmp/memory-plans-gen/replay.py --plan <plans/636-…md> --tree /private/tmp/p636/tree --list-blocks` → 2 个块（1：`pkg/tui/render_test.go` 测试追加；2：`pkg/tui/render.go` 生产）。整段回放后 `gofmt -l pkg/tui/render.go pkg/tui/render_test.go` 无输出。

**红态验证（`--upto-block 1`）**：焦点测试 `-run '^TestPanelLayoutRowsZeroPlacesTailHitsOnTheTail$|^TestPanelLayoutRowsZeroKeepsEveryBodyHit$|^TestPanelSideBySideRowsZeroKeepsTailHitsOnTheTail$' -count=1 -v` → `exit=1`、`--- PASS:` = 1、`--- FAIL:` = 2、`no tests to run` = 0。失败断言原文：

```
--- FAIL: TestPanelLayoutRowsZeroPlacesTailHitsOnTheTail (0.00s)
    render_test.go:2217:
        Error:      Not equal:
                    expected: 6
                    actual  : 7
        Test:       TestPanelLayoutRowsZeroPlacesTailHitsOnTheTail
        Messages:   the tail hit stays on the tail row it was marked on
--- FAIL: TestPanelLayoutRowsZeroKeepsEveryBodyHit (0.00s)
    render_test.go:2251:
        Error:      Not equal:
                    expected: 9
                    actual  : 10
        Test:       TestPanelLayoutRowsZeroKeepsEveryBodyHit
        Messages:   the tail hit lands on the tail row, one above the hint
--- PASS: TestPanelSideBySideRowsZeroKeepsTailHitsOnTheTail (0.00s)
```

**绿态验证（整段回放后）**：焦点同上 → `exit=0`、`--- PASS:` = 3、`--- FAIL:` = 0、`no tests to run` = 0（3 个测试名逐一 PASS）；回归 `-run '^TestPanel|^TestSlashPanel|^TestMemoriesPanel|^TestMemoryRecall|^TestOverlayHitClickReportsThePanelAction$|^TestHandleMouseAppliesThePanelAction$|^TestPeerTreePanel|^TestSessionAnchorPanel$'` → `exit=0`、`--- PASS:` = 97、`--- FAIL:` = 0（数字见下「实跑记录」）；`gofmt -l` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` exit 0 无输出；`./pkg/architecture` 结果见下；整包 `./pkg/tui -count=1` 结果见下。

**反证（mutation，2 组，都在 `/tmp/p636/tree` 上改后恢复）**：
1. 把 `tailStart(len(body))` 改回 `tailStart(len(body)+1)`（即基线缺陷）→ 焦点 `--- FAIL:` = 2（`TestPanelLayoutRowsZeroPlacesTailHitsOnTheTail`、`TestPanelLayoutRowsZeroKeepsEveryBodyHit`），`TestPanelSideBySideRowsZeroKeepsTailHitsOnTheTail` 仍 PASS。
2. 把 `tailStart(len(body))` 改成 `tailStart(len(body)-1)`（过量收窄，room 少 1）→ 焦点 `--- FAIL:` = 2，失败原因是**最后一个 body 行丢了命中**：`"map[new:5 row-a:1 row-b:2]" should have 4 item(s), but has 3`（`TestPanelLayoutRowsZeroPlacesTailHitsOnTheTail`）与 `"map[folded:2 new:8 row-a:1]" should have 4 item(s), but has 3`（`TestPanelLayoutRowsZeroKeepsEveryBodyHit`）——证明 `TestPanelLayoutRowsZeroKeepsEveryBodyHit` 真的守住「body 命中一个不少」这一边。

**测试片段三问自检**：
- helper 签名实读：`newPanelBuilder()`、`selectable(selected bool, lead, text string)`、`hit(col, width int, action string)`、`tailLine(panelLine)`、`tailSelectable(selected bool, text string)`、`tailHit(col, width int, action string)`、`hint(text string)`（存 `strings.ToLower`）、`panel()`、`pickerHead(b, label)`（`overlays.go:5819`）、`sideText(prefix, text, style)`（`render.go:9192`）；`panelIndent` / `panelAccentStyle` 在 `render.go`；`stripANSIAll` 在 `config_panel_test.go`。全部在基线实读并在 `/tmp` 树编译通过。
- fake / 触发前置：无需 fake；`b.panel()` 得到的 `slashPanel` 直接 `layout(width, 0, 0, false)`，`rows=0` 即本缺陷路径（未固定高度）。
- 夹具默认值不顶掉被测对象：测试没有用 `setForcedTermSize`、没有经过 `rawSelector`/renderer；`hint("esc to close")` 已是小写，不会被 `strings.ToLower` 改掉；宽度 60/40/80 下 `Actions`/`New note`/`row-a…c` 都短到不会折行（断言的行号以此为前提，作者已实跑核对）。
- 未把猜测当根因：探针打印的 `LAYOUT[0..7]` 与 `HIT line=7 action="new" -> "  esc to close"` 是基线树实跑输出，`tailStart` 语义由 `:8695-8698` + `:8700-8703` 实读核对。

**未跑项及原因**：Windows/macOS/Linux 三平台实机（纯整数运算，行为一致）；`go test ./...` 全仓（只跑 `./pkg/tui` 整包 + `./pkg/architecture`）；`-race`（未跑，改动无并发语义）。实跑记录见下。

**实跑记录（作者在 `/tmp/p636/tree` 上，整段回放后的绿态）**：
- 焦点 3 个新测试：`exit=0`、`--- PASS:` = 3（`TestPanelLayoutRowsZeroPlacesTailHitsOnTheTail`、`TestPanelLayoutRowsZeroKeepsEveryBodyHit`、`TestPanelSideBySideRowsZeroKeepsTailHitsOnTheTail`）、`--- FAIL:` = 0、`no tests to run` = 0。
- 回归 `-run '^TestPanel|^TestSlashPanel|^TestMemoriesPanel|^TestMemoryRecall|^TestOverlayHitClickReportsThePanelAction$|^TestHandleMouseAppliesThePanelAction$|^TestPeerTreePanel|^TestSessionAnchorPanel$'`：`exit=0`、`--- PASS:` = 97、`--- FAIL:` = 0、`no tests to run` = 0。
- `gofmt -l pkg/tui/render.go pkg/tui/render_test.go`：无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui`：exit 0、无输出。
- `./pkg/architecture`：`arch_exit=0`、`grep -E '^ok[[:space:]]+github\.com/forebrain-harness/forebrain-harness/pkg/architecture'` 计数 = 1（`ok … pkg/architecture 3.026s`）。
- 整包 `./pkg/tui -count=1`：`ok github.com/forebrain-harness/forebrain-harness/pkg/tui 242.701s`（零 `--- FAIL:`）。
- 说明：作者环境曾因数据卷写满（`no space left on device`）让 `TestConnectSetupPanelFetchStaysInThePanel` 超时假红、`go test` 链接失败；腾出空间后该测试单独重跑 PASS、整包重跑 `ok`。另有一次整包假红是作者自己的临时树删掉了 `frontend/src/lib/approvalGates.ts` 导致 `TestEveryBuiltInToolHasAnApprovalTitle` 报 `no such file or directory`（与改动无关，恢复后消失）——执行器不要删 worktree 里的 `frontend/`。

### 修订记录（第 1 轮评审后）

第 1 轮冷读评审结论 **REVISE**（1 MAJOR + 3 MINOR，全为文档级；修法/测试/回放块一字未改，仍 2 块、K_red=1、K_total=2）：

1. **CR636-01（MAJOR，生产可达性写错）**：原文称「`rows <= 0` 只出现在测试排版、生产两处调用都传正数」被基线证伪——`grep -rn '\.layout(' --include=*.go pkg/tui | grep -v _test.go` 有 8 处非测试调用，其中 **`pkg/tui/setup.go:165`（`Wizard.printSummary`，生产路径 `setup.go:73` 调用）无条件传 `rows=0`**（只消费 `.lines`，命中表被丢弃、无用户可见症状）；其余为极矮终端路径（`render.go:7997` `height <= 4`、`run.go:7599` 终端高 ≤ 3、`overlays.go:5861` `panelRows()` 同源）。已按真实调用面重写该段，并同步修正 `## Maintenance notes` 的非功能句。
2. **CR636-02（MINOR，测试调用计数）**：`grep -rn '\.layout(.*, 0, ' --include=*_test.go pkg/tui | wc -l` 基线实测 = **62**（原写 64 是去掉 `--include` 含非测试文件的数）；已改为 62 并注明去掉 `--include` 时为 64。
3. **CR636-03（MINOR，分栏探针括注与输出不符）**：`layoutSideBySide` 的 `rows <= 0` 探针实为 **3 行 body + 2 行 side（room = 3）**（输出 8 行，`SB-LAYOUT[6]="  New note"`），原括注「2 行 body + 2 行 side」有误；已改括注，结论（分栏本来正确、只加钉子）不变。
4. **CR636-04（MINOR，Executed-by 硬编码起草者身份）**：Git workflow 与 Done criteria 两处 `Executed-by: qkey/deepseek-flash@max` 改为 `Executed-by: <你的 UI footer 模型显示名>@<effort>`（与 633/635 对齐；Done 判据写成「与执行器 UI footer 一致」）。

### 第 1 轮修订 focused 闭环（同一评审员，qkey/deepseek-flash@max）

评审结论：**APPROVE**，CR636-01..04 全部 CLOSED（文档级修订未触碰任何回放块/测试/判据，仍 2 块、K_red=1、K_total=2；两个 EDIT 块 Find 在基线各命中 1 次，第 1 轮红/绿/mutation/整包结论继续成立）：

- **CR636-01 CLOSED**：生产可达性段重写为 8 处非测试 `.layout(` 调用（评审复跑逐一对上：`render.go:7997`、`run.go:7599`、`reducer.go:4989/5067/5698/7110`、`memory_panel.go:643`、`setup.go:165`）；`setup.go:165` = `b.panel().layout(maxInt(20, termWidthOrDefault()-viewportRightPadding), 0, 0, false).lines`（字面量 0，只消费 `.lines`）、`setup.go:73` = `w.printSummary(ensureWriter(out))` 生产 onboarding 路径；`render.go:7996` 的 `lines` 为 4 元素 → `height <= 4`；`run.go:7599` 终端高 ≤ 3；`overlays.go:5861 panelRows()` 属实；Maintenance 非功能句与「刻意延后」同步改正，全文无「只在测试里跑」残留。
- **CR636-02 CLOSED**：测试调用计数改为 `--include=*_test.go` = 62、去掉 `--include` = 64（评审两版实跑一致）。
- **CR636-03 CLOSED**：分栏探针括注改为「3 行 body + 2 行 side，`room = max(3, 2) = 3`；+ 1 行 tail `New note` + hint」，与自报 8 行输出（`SB-LAYOUT[6]="  New note"`）自洽。
- **CR636-04 CLOSED**：Git workflow 与 Done criteria 两处改为 `Executed-by: <你的 UI footer 模型显示名>@<effort>`（Done 注明与执行器 UI footer 一致），全文无 `Executed-by: qkey/deepseek-flash@max`。

评审复核：`replay.py --list-blocks` 2 块/目标 ⊆ 2 文件；`:475` 累计 1、`:516` 累计 2 未变；`## Done criteria` 仍 11 条 `- [ ]`；头部 `Review rounds: 1`；修订记录在位；`/Users/` 仅禁令句；STOP 1–7 闭合。本轮未重建 /tmp 树（块字节未变、Find 各命中 1 次，第 1 轮红/绿/mutation/整包 `ok` 0 FAIL 结论沿用）；`git status/rev-parse` 类判据需在真 worktree 跑。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。三条新测试 3 PASS、回归前缀 98 PASS、`pkg/architecture` `ok 2.516s`；grep 门全中（`tailStart(len(body))` 1、`tailStart(len(body)+1)` 0、`panelHitsAt(` 调用点 diff 恰 2 行（一减一加，只改 `rows<=0` 那处实参）、3 个新测试函数）。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-636-panel-hits-rows-zero`，提交 `3537c3a5`（`fix(tui): place unpinned panel tail hits on the tail row`）。
- **收口**：ff-only 落 dev `3537c3a5`（未 push）；worktree/分支已删。
- **计数对账**：回归 97→98，多出的 1 条是 617 合入的 `TestMemoryRecallScrollNoteAndHintCarryNoClick`，零失败。
