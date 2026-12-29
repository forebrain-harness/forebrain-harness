# Plan 617: 修复 `panelHitsAt` 把窗口下方的面板命中映射到滚动提示/尾部/提示行（F25）

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (round 1 REVISE → 修订 → 独立闭环评审 APPROVE)

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in the "STOP conditions" section occurs, stop and report — do not
> improvise. Do not edit `plans/README.md` or this plan file (the reviewer
> maintains their status).
>
> **Drift check (run first)**: `git status --porcelain -- pkg/tui/render.go pkg/tui/render_test.go`
> and read `pkg/tui/render.go`'s `func panelHitsAt` (its doc comment and body)
> plus its four call sites, and `pkg/tui/render_test.go`'s
> `TestWrapPanelWordsFoldsAtSpacesAndBreaksOnlyLongTokens` ending and import
> block, against `Current state` below (line numbers may move; the quoted text
> must match). A clean worktree that lacks the main tree's uncommitted Excerpt
> fix (`pkg/memory/recall.go`, `pkg/tui/recall_panel.go`,
> `frontend/src/lib/memoryRecall.ts` and their tests) is **expected** — this
> plan touches none of those files. Your worktree's starting HEAD is whatever
> `git rev-parse HEAD` printed in Step 0 item 1: it may be `7d193fea` or a later
> commit (e.g. `3d6939ce`), and anything already committed before it is neither
> drift nor an out-of-scope change — the Done boundary check is measured from
> that recorded SHA, not from `7d193fea`. Content mismatch → STOP 1.

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW（只改一个纯函数 `panelHitsAt` 的 body 命中判定，加一条「窗口下界」过滤；不改签名、不改 4 个调用点、不改布局、不写库、不迁移；回滚 = 回退提交）
- **Depends on**: none
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树含简报说明的前置补丁）

## Owner decisions（本计划已定死的契约，不给执行器留二选一）

1. **窗口下界由已有的 `tailStart` 推导，不改 `panelHitsAt` 签名**：`panelHitsAt(hits, rowStart, headLines, top, tailRowStart, tailStart)` 保持 6 个参数不变（4 个调用点全部在 `pkg/tui/render.go` 内，一个字不改）。在函数内算 `room := tailStart - headLines - 1`，body 命中判定由 `start < top` 收紧为 `start < top || start >= top+room` → 丢弃。四类调用点的推导与证明见 `Root cause and evidence` 末段与 `Current state`。
2. **只裁 body 命中，不裁 tail 命中**：`hit.line >= len(rowStart)` 的 tail 分支保持原样（tail 固定不滚，永远映射到 `tailStart + tailRowStart[index]`）。
3. **本计划不动 `pkg/tui/memory_panel.go`（计划 616 的 In scope），对 616 的两种合入状态都成立**：① 若 616 已同步合入同一 worktree，`memoryClickAction` 已按 `p.hits` 的 `hit.line >= len(p.body)` 分 body/tail（616 的 Owner decision 9），「一行窗口位移」启发式与那句旧注释已一并删除——本计划与它并存，无需再改任何东西；② 若只有本计划合入，`memory_panel.go` 仍是基线原样（旧注释 + 「一行窗口位移」启发式在本修复下照常正确：`layout.hits` 只会少掉窗口外的错位命中，tail 命中精度不变；评审已实证仅合入 617 时 `./pkg/tui` 全包绿）——无需另行清理。两种状态下的动作相同：**不要改** `memory_panel.go` / `memory_panel_test.go`，也不要给它们加兼容分支（见 Maintenance notes 的延后项）。
4. **不在本计划修 `rows <= 0` 分支的 tail 命中偏移**：作者在 `/tmp` 树实跑探针发现 `layout` 的 `rows <= 0` 分支（不固定高度的测试排版）把 `tailStart(len(body)+1)` 传给 `panelHitsAt`，比实际 tail 起始行（`headLines+len(body)+1`）多 1，tail 命中会落到 hint 行（探针：`rows=0` 布局第 8 行是 `New note`，而 `hit line=9 text="  esc to close"`）。这是与本发现 F25 无关的既有缺陷（那条路径没有窗口，也不在召回/记忆面板的真实绘制里），本计划不动它，只在维护说明留一行。
5. **测试放进 `pkg/tui/render_test.go`，不新建 `pkg/tui/panel_hits_test.go`**（偏离派发简报的固定文件清单，已在交付报告里向主控请示确认）：架构门禁 `TestTestFilesCorrespondToProductionFiles`（`pkg/architecture/cache_test.go:1585`）要求「声明了 Test 函数的 `X_test.go` 必须与 `X.go` 并排」；作者在干净 `/tmp` 树上新增 `pkg/tui/panel_hits_test.go` 实跑 `./pkg/architecture` 得到原文失败：`pkg/tui/panel_hits_test.go has no panel_hits.go beside it`。`pkg/tui/render_test.go` 正是本计划 In scope 文件 `pkg/tui/render.go` 的配对测试文件（仓库现状：`render.go` 的 264 个测试全在这里）。若主控坚持新建 `panel_hits_test.go`，必须同时新增生产文件 `pkg/tui/panel_hits.go`（把 `panelHitsAt` 搬出 `render.go`），那超出本计划契约 → 按 STOP 1/3 停下报告，**不要**自作主张新建生产文件。

## Why this matters

滚动列表的面板（回忆 recap 列表/引用详情、`/memories` 管理面板）把「屏幕上哪一行是哪个可点区域」交给 `panelHitsAt`。只要 body 比可见窗口长、且滚动不在最底，窗口下方的隐藏行的命中就会被映射到布局里 `headLines+room` 及之后的行——那是**滚动提示行**（`↑ N more ↓ M more`）、**固定尾部行**（`Actions` / `New note` / `Reset memory` / `Edit` 等）和**底部提示行**。用户点「↓ 21 more」这种提示文字、点面板最底下的快捷键提示，可能打开一个根本不在屏幕上的记忆文件（或对隐藏的引用行触发动作）；而点真正的 tail 行时还有隐藏 body 命中和它抢同一行。修后命中区域与屏幕上画出来的行严格一一对应：可见行可点、窗口外的行一格也不点得到。

## Root cause and evidence（发现编号 F25）

**因果链（基线 `7d193fea`，全部在 `pkg/tui/render.go`）**

1. `layout`（`func (p slashPanel) layout(...)`，`rows > 0` 分支）：`room := maxInt(1, rows-len(out.lines)-1-len(hint)-len(tailLines))`；body 窗口是 `shown := body[out.top:min(out.top+room, len(body))]`，随后 `out.lines` 依次追加 `shown`、补齐空行到 `room` 行、一行滚动提示（`panelScrollNote`，空串也占一行）、`tailLines`、`hint`。`tailStart := func(room int) int { return headLines + room + 1 }`。
2. 同一分支把命中映射交给 `out.hits = panelHitsAt(p.hits, rowStart, headLines, out.top, tailRowStart, tailStart(room))`。
3. `panelHitsAt` 对 body 命中（`hit.line < len(rowStart)`）只做了上界之外的一侧过滤：`start := rowStart[hit.line]; if start < top { continue }`，然后无条件 `placed.line = headLines + start - top`。当某行的首布局行 `start >= top+room`（该行在窗口下方）时，`placed.line >= headLines + room`：第 1 个隐藏行落在滚动提示行（`headLines+room`），再往下逐行落在 `tailLines`、`hint` 上，甚至超出 `len(out.lines)`。
4. `layoutSideBySide`（回忆面板的分栏：Cited 左、Source 右）同样在 `rows <= 0` 与 `rows > 0` 两处调用 `panelHitsAt`，窗口下方隐藏行有同样症状。`shownScreen.overlayHitAt`（`reducer.go:8155`）只是按 `line/col` 遍历 `overlayHits`（= `layout.hits`），所以它返回的是错位命中。

**复现（作者在 `/tmp` 隔离树实跑，基线 `render.go` 未改；本计划 Step 1 的红态是同一复现的机械版）**

- 回忆列表 30 条、`width=120,height=40`（`rows = slashPanelHeight(40)-1 = 19`）、`overlayScrollOffset=5`：`layout.lines` 第 17 行是 `"  ↑ 5 more ↓ 13 more"`、第 18 行是 `"  ↑/↓ to navigate enter to open esc to close"`；`layout.hits` 里却有 `hit line=17 action="recall-entry:17"`、`hit line=18 action="recall-entry:18"`；`r.liveScreenLocked().overlayHitAt(17, 0)` 返回 `"recall-entry:17"`。修后这两行 `overlayHitAt` 为 `""`，`HandleMouse` 点击它们 `click.panelAction == ""`。
- `/memories` 列表（20 个空内容文件 = 20 个单行 body 行、`rows=19`、`top=0`）：`layout.lines` 第 14 行是 `"  ↓ 8 more"`，`layout.hits` 里 `hit line=14 action="open:12"` 正好落在它上面，还有 `open:13..open:19` 落到第 15..21 行（其中第 16/17 行与 tail 的 `new`/`reset` 命中同行重叠）。修后第 14 行没有命中，隐藏行不再出现在 `hits` 里（120 行 body 的 60 文件场景同理）。
- 同一现象在 `pkg/tui/memory_panel.go:601-607` 的注释里被承认（`memoryClickAction` 的「一行窗口位移」变通就是为了分辨这种「body 命中与 tail 命中落在同一行」的错位）——这是**基线 `7d193fea` 实读的原始证据**；计划 616 合入后该段注释与位移启发式一并删除（见 Owner decision 3），与本计划的证据链无关。

**竞争解释与排除**

- 「`top`/`room` 算错了？」——不是：`out.top = clampInt(top, 0, out.maxTop)`、`maxTop = maxInt(0, len(body)-room)`，`shown` 取的正是 `[out.top, out.top+room)`，屏幕上画出的行数也对（探针：`rows=12` 时窗口 8 行 + 1 滚动提示 + 2 tail + 1 hint = 12 行）。错只在命中映射没做下界过滤。
- 「tail 命中映射错？」——`rows > 0` 的 tail 命中映射是对的（探针 `rows=12`：`hit line=10` 对应第 10 行 `"New note"`）；`rows <= 0` 分支的 tail 命中多 1 是另一处既有缺陷（Owner decisions 4），与本发现的因果链无关，本计划不动。
- 「`overlayHitAt` / `memoryClickAction` 自己有 bug？」——它们只吃 `layout.hits`；修复点只在 `panelHitsAt`（命中表的唯一生成处）。

**下界公式证明（4 个调用点逐一核对，见 `Current state` 摘录）**

| 调用点 | 传入 `tailStart` | 推导 `room = tailStart-headLines-1` | 效果 |
|---|---|---|---|
| `layout` `rows > 0` | `tailStart(room)` = `headLines+room+1` | 恰为真实 `room` | 精确裁掉 `start >= top+room` 的行 ✓ |
| `layout` `rows <= 0` | `tailStart(len(body)+1)` = `headLines+len(body)+2` | `len(body)+1` | 所有 `start`（最大 `len(body)-1`）都 `< top+room` → 不裁（整段 body 都画出来了，没有窗口）✓ |
| `layoutSideBySide` `rows > 0` | `headLines+room+1` | 恰为真实 `room` | 精确裁掉窗口下方行 ✓ |
| `layoutSideBySide` `rows <= 0` | `headLines+room+1`（`room = maxInt(len(sideBody), len(body))`） | 恰为真实 `room` ≥ `len(body)` | 所有 `start < room` → 不裁（无窗口）✓ |

## Current state

目标文件角色：`pkg/tui/render.go` 是 TUI 的渲染与面板布局（`slashPanel` / `panelBuilder` / `layout` / `layoutSideBySide` / `panelHitsAt` 都在这里）；`pkg/tui/render_test.go` 是它唯一的配对测试文件（264 个测试）。以下全部是作者在基线树 `7d193fea` 上实读的逐字摘录。

- `pkg/tui/render.go`（`func panelHitsAt`，约 `:8883-8920`，本计划**只改这一段**）：
  ```go
  // panelHitsAt places the panel's hits in the laid-out panel's own lines: the
  // body row a hit is on becomes the line that row starts at, and a hit the
  // scroll took out of view is dropped. A hit past the last body row is on the
  // fixed tail — tailRowStart holds each tail row's offset inside the tail's
  // own lines and tailStart the line the tail begins at — and is always
  // placed, the tail never scrolling out of view.
  func panelHitsAt(hits []panelHit, rowStart []int, headLines, top int, tailRowStart []int, tailStart int) []panelHit {
  	if len(hits) == 0 {
  		return nil
  	}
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
  		if start < top {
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
- `pkg/tui/render.go` 的 4 个调用点（逐字，本计划**不改**）：
  - `layout`，`rows <= 0` 分支：`out.hits = panelHitsAt(p.hits, rowStart, headLines, 0, tailRowStart, tailStart(len(body)+1))`
  - `layout`，`rows > 0` 分支：`out.hits = panelHitsAt(p.hits, rowStart, headLines, out.top, tailRowStart, tailStart(room))`
  - `layoutSideBySide`，`rows <= 0` 分支：`out.hits = panelHitsAt(hits, rowStart, headLines, 0, tailRowStart, headLines+room+1)`
  - `layoutSideBySide`，`rows > 0` 分支：`out.hits = panelHitsAt(hits, rowStart, headLines, out.top, tailRowStart, headLines+room+1)`
- `pkg/tui/render.go` 的窗口与 tail 起始行定义（逐字）：
  - `tailStart := func(room int) int {\n\t\treturn headLines + room + 1\n\t}`
  - `layout` `rows > 0`：`room := maxInt(1, rows-len(out.lines)-1-len(hint)-len(tailLines))`；布局顺序为 `out.lines` 追加 `shown` → 补空到 `room` 行 → `panelScrollNote(...)`（1 行）→ `tailLines` → `hint`。
  - `layout` `rows <= 0`：`out.lines = append(out.lines, body...)`、`out.lines = append(out.lines, "")`、`out.lines = append(out.lines, tailLines...)`、`out.lines = append(out.lines, hint...)`（tail 实际首行 = `headLines+len(body)+1`，传参 = `headLines+len(body)+2`，多 1，既有缺陷不修）。
  - `layoutSideBySide` `rows > 0`：`room := maxInt(1, rows-headLines-1-len(hint)-len(tailLines))`；`rows <= 0`：`room := maxInt(len(sideBody), len(body))`。
- `panelBuilder` 的命中登记（`pkg/tui/render.go`，实读）：`hit(col, width int, action string)` 记 `panelHit{line: len(b.body) - 1, ...}`；`tailHit(col, width int, action string)` 记 `panelHit{line: len(b.body) + len(b.tail) - 1, ...}`（超过 `len(rowStart)` 的部分即 tail）；`panel()` 返回 `slashPanel{head: b.head, body: b.body, side: b.side, tail: b.tail, ...}`。
- 新测试用到的既有 helper / 类型（实读，均在同包 `_test.go` 或生产文件里，可直接用）：
  - `pkg/tui/render_test.go:2057` `func TestWrapPanelWordsFoldsAtSpacesAndBreaksOnlyLongTokens(t *testing.T)`（其后紧跟 `setForcedTermSize` 定义；本计划把新测试插在这两者之间）
  - `pkg/tui/render_test.go` 的 import 块（`llm` 之后是 `peer`，**没有** `memory`）；`fmt`、`strings`、`testing`、`require` 与 `github.com/stretchr/testify/require` 已在
  - `pkg/tui/recall_panel_test.go:102` `func recallPanelFor(recall *memory.MemoryRecall, detail int) *uiPanel`
  - `pkg/tui/plan_drawer_test.go:526` `func newPlanDrawerScreen(t *testing.T, width, height int) *Renderer`
  - `pkg/tui/reducer_test.go:8506` `func repaintPeerPanelScreen(r *Renderer)`
  - `pkg/tui/reducer_test.go` 的 `TestOverlayHitClickReportsThePanelAction`：真实绘制 + `r.ViewportSelectStart(col, row)` + `r.HandleMouse(inputEvent{kind: inputEventMouseRelease, mouseCol: col, mouseRow: row})` → `click.panelAction` 的样板；其中 `row := r.vpBodyHeight + 1 + hit.line`
  - `pkg/tui/render.go:5044` `func (r *Renderer) SetOverlayPanel(p slashPanel, top, follow bool)`；`pkg/tui/render.go:879` `layoutTermWidth`；`pkg/tui/reducer.go:8241` `liveScreenLocked() shownScreen`；`pkg/tui/reducer.go:8155` `shownScreen.overlayHitAt(line, col int) string`；`pkg/tui/reducer.go:7478` `HandleMouse`；`pkg/tui/reducer.go:8518` `ViewportSelectStart`；`pkg/tui/render.go:8283` `slashPanelHeight(termH int) int { return termH / 2 }`；`pkg/tui/render.go:71` `viewportRightPadding = 2`
  - `pkg/tui/recall_panel.go:32` `memoryRecallEntryAction = "recall-entry:"`
  - `stripANSI`（`pkg/tui/chat_session_test.go:1230`）、`stripANSIAll`（`pkg/tui/config_panel_test.go:2831`）、`setForcedTermSize`（`pkg/tui/render_test.go`）都可用
- 架构门禁（实读）：`pkg/architecture/cache_test.go:1585` `TestTestFilesCorrespondToProductionFiles`（声明 Test 的 `X_test.go` 必须与 `X.go` 并排；作者实跑干净树上新增 `pkg/tui/panel_hits_test.go` 得到 `pkg/tui/panel_hits_test.go has no panel_hits.go beside it`）、`:1560` `TestFileNamesHaveAtMostTwoUnderscores`。
- 项目约定：`gofmt` 必须干净；Conventional Commits（`git commit -s` + `Executed-by:` footer）；文案不用中点 `·`；本改动是纯内存布局计算，无路径/无 I/O/无 SQL，Windows/macOS/Linux 行为一致。

## Commands you will need

在 worktree 根目录执行；先 `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`（若派发方已给等价环境按派发方为准），所有 `go test` 带 `CGO_ENABLED=1`、`-tags fts5`、`-count=1`、`FOREBRAIN_HOME="$(mktemp -d)"`。

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l pkg/tui/render.go pkg/tui/render_test.go` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` | exit 0，无输出 |
| 焦点测试（4 个新测试） | 下方代码块第 1 条 | exit 0，`grep -c '^--- PASS:'` 恰 4、`grep -c '^--- FAIL:'` 0、`grep -c 'no tests to run'` 0 |
| 红态（Step 1 后、生产未修） | 下方代码块第 2 条 | exit 非 0，`--- FAIL:` 恰 4、`no tests to run` 0（断言红，非编译红） |
| 回归（面板/overlay/回忆面板 58 个既有 + 4 个新 = 62） | 下方代码块第 3 条 | exit 0，`--- PASS:` 恰 62、`--- FAIL:` 0、`no tests to run` 0 |
| 架构门禁 | 下方代码块第 4 条 | `arch_exit=0`，且 `grep -E '^ok[[:space:]]+github.com/forebrain-harness/forebrain-harness/pkg/architecture' /tmp/plan617_arch.log \| wc -l` = `1` |

```bash
# 1) 焦点：4 个新测试
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestPanelHitsAtDropsRowsOutsideTheWindow$|^TestPanelHitsAtDropsAFoldedRowByItsFirstLine$|^TestPanelLayoutHidesBodyHitsLeftBelowTheWindow$|^TestMemoryRecallScrollNoteAndHintCarryNoClick$' -count=1 -v > /tmp/panel_hits_focus.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/panel_hits_focus.log; grep -c '^--- FAIL:' /tmp/panel_hits_focus.log; grep -c 'no tests to run' /tmp/panel_hits_focus.log

# 2) 红态（Step 1 的 2 个测试块已就位、生产未修）：4 个用例都应 FAIL
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestPanelHitsAtDropsRowsOutsideTheWindow$|^TestPanelHitsAtDropsAFoldedRowByItsFirstLine$|^TestPanelLayoutHidesBodyHitsLeftBelowTheWindow$|^TestMemoryRecallScrollNoteAndHintCarryNoClick$' -count=1 -v > /tmp/panel_hits_red.log 2>&1; echo "exit=$?"; grep -c '^--- FAIL:' /tmp/panel_hits_red.log; grep -c 'no tests to run' /tmp/panel_hits_red.log

# 3) 回归：面板/overlay/回忆面板（58 个既有 + 4 个新 = 62 个顶层用例）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestPanel|^TestSlashPanel|^TestMemoriesPanel|^TestMemoryRecall|^TestOverlayHitClickReportsThePanelAction$|^TestHandleMouseAppliesThePanelAction$|^TestPeerTreePanel|^TestSessionAnchorPanel$' -count=1 -v > /tmp/panel_hits_regress.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/panel_hits_regress.log; grep -c '^--- FAIL:' /tmp/panel_hits_regress.log; grep -c 'no tests to run' /tmp/panel_hits_regress.log

# 4) 架构门禁（机器判据：退出码 + 包结果行计数；`ok` 与包路径之间是空白字符，不要写字面 \t）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 > /tmp/plan617_arch.log 2>&1; echo "arch_exit=$?"; grep -E '^ok[[:space:]]+github.com/forebrain-harness/forebrain-harness/pkg/architecture' /tmp/plan617_arch.log | wc -l
```

`pkg/architecture` 的 fresh worktree 准备：若 `pkg/gateway/dist` 只有被跟踪的 `.gitkeep`，`TestWebBuildLoadsNoExternalAsset` 会以 `no documents were read under .../pkg/gateway/dist` 失败——这是树缺构建产物的环境现象，与本计划改动无关；按派发方要求先从主检出复制产物（**强制覆盖 `.gitkeep`**）：

```bash
cp -R "${MAIN_CHECKOUT}/pkg/gateway/dist/." pkg/gateway/dist/
```

（`MAIN_CHECKOUT` 为派发方告知的主检出路径，命令里不要写死 `/Users/...`；若派发方未给该变量，则如实记录该条因 dist 未构建失败、其余全绿，不要改测试、不要改 `pkg/gateway`。）

## Scope

**In scope**（只许修改这些文件）：
- `pkg/tui/render.go`：**只改** `func panelHitsAt`（doc comment + 函数体里 `room` 计算与命中判定两处）；4 个调用点、`layout`、`layoutSideBySide`、`panelScrollNote` 以及文件里其它任何东西都不动。
- `pkg/tui/render_test.go`：import 块加 1 行 `memory`；在 `TestWrapPanelWordsFoldsAtSpacesAndBreaksOnlyLongTokens` 与 `setForcedTermSize` 之间追加 4 个测试函数 + 1 个 helper（`recallScrollOverflow`）；其余 264 个既有测试一个字不动。

> **清单偏离说明**：派发简报的固定 In scope 写的是 `pkg/tui/panel_hits_test.go`（新建），但架构门禁 `TestTestFilesCorrespondToProductionFiles`（`pkg/architecture/cache_test.go:1585`）拒绝没有同名生产文件的测试文件（实跑失败原文：`pkg/tui/panel_hits_test.go has no panel_hits.go beside it`）。本计划把测试放进 `pkg/tui/render_test.go`（In scope 文件 `render.go` 的配对测试文件），已在交付报告中请主控确认这一清单调整；若主控要求保留 `panel_hits_test.go`，见 Owner decision 5 与 STOP conditions。

**Out of scope**（不要碰，哪怕看起来相关）：
- `plans/README.md` 与本计划文件（由 reviewer 维护）。
- `pkg/tui/panel_hits_test.go`：**不要创建**（架构门禁会红，见上）。
- `pkg/tui/memory_panel.go`、`pkg/tui/memory_panel_test.go`、`pkg/tui/chat_slash.go`（**计划 616** 的 In scope；含 `memoryClickAction` 与它的注释）。
- `pkg/tui/recall_panel.go`、`pkg/tui/recall_panel_test.go`（**计划 625 / 628**）；`pkg/tui/overlays.go`、`pkg/tui/reducer.go`、`pkg/tui/channels.go`、`pkg/tui/commands.go`、`pkg/tui/plan_drawer_test.go`。
- `pkg/tui/render.go` 里 `panelHitsAt` 之外的任何代码（尤其 4 个调用点与 `layout` / `layoutSideBySide` 的 `room`、`tailStart` 定义——本计划靠现有传参推导窗口下界，不改布局）。
- `pkg/architecture/**`（门禁只读不改，不改预算表、不改白名单）、`pkg/memory/**`、`pkg/gateway/**`、`frontend/**`、`editors/**`。
- 任何「顺手」修 `rows <= 0` 分支 tail 命中偏移（Owner decisions 4）、任何签名改动、任何新 helper 文件。

## Git workflow

在派发方提供的 worktree（形如 `.worktrees/<name>`）内工作，不要自己创建 worktree。按逻辑单元提交（Conventional Commits，例如 `fix(tui): clip panel hits to the visible body window`），提交用 `git commit -s`（DCO）并带 footer `Executed-by: <你的 UI footer 模型显示名>@<effort>`（必须能通过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。**永不 push、永不 merge 到用户分支**。若派发简报要求留工作区不提交则按简报执行。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

在 worktree 根执行：

```bash
git rev-parse HEAD > /tmp/plan617_start_sha
cat /tmp/plan617_start_sha
git status --porcelain -- pkg/tui/render.go pkg/tui/render_test.go
grep -c '^func panelHitsAt' pkg/tui/render.go
grep -c 'panelHitsAt(' pkg/tui/render.go
grep -rn 'panelHitsAt' --include=*.go pkg | grep -v '^pkg/tui/render.go' | wc -l
grep -c 'start < top' pkg/tui/render.go
grep -c '^func TestWrapPanelWordsFoldsAtSpacesAndBreaksOnlyLongTokens' pkg/tui/render_test.go
grep -c '"github.com/forebrain-harness/forebrain-harness/pkg/memory"' pkg/tui/render_test.go
grep -rnE 'func TestPanelHitsAt|func TestPanelLayoutHidesBodyHitsLeftBelowTheWindow|func TestMemoryRecallScrollNoteAndHintCarryNoClick' pkg/tui/ | wc -l
grep -c 'func newPlanDrawerScreen(' pkg/tui/plan_drawer_test.go
grep -c 'func repaintPeerPanelScreen(' pkg/tui/reducer_test.go
grep -c 'func recallPanelFor(' pkg/tui/recall_panel_test.go
grep -c 'func stripANSIAll(' pkg/tui/config_panel_test.go
grep -c 'func stripANSI(' pkg/tui/chat_session_test.go
grep -c 'func (r \*Renderer) SetOverlayPanel' pkg/tui/render.go
grep -c 'func (s shownScreen) overlayHitAt' pkg/tui/reducer.go
ls pkg/tui/panel_hits_test.go
```

在基线 `7d193fea` 实跑过的期望输出：
- `git rev-parse HEAD > /tmp/plan617_start_sha; cat /tmp/plan617_start_sha` → 40 位 commit SHA，**这就是「起点 HEAD」，`Done criteria` 代码块第 5 条的越界检查拿它当基准**。`/tmp/plan617_start_sha` 只在动手前写这一次，之后重跑 Step 0 用 `cat` 核对、**不要覆盖**（执行器 worktree 的起点 HEAD 不必等于 `7d193fea` 或 `3d6939ce`，起点之前已提交的改动不算越界）。
- `git status --porcelain -- pkg/tui/render.go pkg/tui/render_test.go` → 无输出（干净）。
- `grep -c '^func panelHitsAt' pkg/tui/render.go` → `1`。
- `grep -c 'panelHitsAt(' pkg/tui/render.go` → `5`（1 个定义 + 4 个调用点）。
- `grep -rn 'panelHitsAt' --include=*.go pkg | grep -v '^pkg/tui/render.go' | wc -l` → `1` 或 `0`（两态都正常：`1` = 基线状态，`pkg/tui/memory_panel.go` 的注释里仍提一句 `panelHitsAt drops`，不是调用点；`0` = 计划 616 已合入、那句旧注释已删；**`2` 及以上**说明有新的引用/调用点出现 → STOP 1）。
- `grep -c 'start < top' pkg/tui/render.go` → `1`（`panelHitsAt` 里唯一那处）。
- `grep -c '^func TestWrapPanelWordsFoldsAtSpacesAndBreaksOnlyLongTokens' pkg/tui/render_test.go` → `1`。
- `grep -c '"github.com/forebrain-harness/forebrain-harness/pkg/memory"' pkg/tui/render_test.go` → `0`（新测试要加的 import 还不存在）。
- 第 8 条 → `0`（新测试名全仓无重名）。
- `newPlanDrawerScreen` / `repaintPeerPanelScreen` / `recallPanelFor` / `stripANSIAll` / `stripANSI` / `SetOverlayPanel` / `overlayHitAt` 各 → `1`。
- `ls pkg/tui/panel_hits_test.go` → `No such file or directory`（该文件按 Owner decisions 5 不创建）。
- 再逐字核对 `pkg/tui/render.go` 的 `func panelHitsAt`（注释 + 函数体）与 4 个调用点、`pkg/tui/render_test.go` 的 import 块与 `TestWrapPanelWordsFoldsAtSpacesAndBreaksOnlyLongTokens` 结尾与 `Current state` 摘录一致。内容不符 → STOP 1。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

两个 EDIT 块，都只改 `pkg/tui/render_test.go`。

**块 1** —— import 块加 `memory`（按 gofmt 字母序落在 `llm` 与 `peer` 之间）：

<!-- EDIT pkg/tui/render_test.go -->
Find:
```go
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/peer"
```
Replace:
```go
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/peer"
```

**块 2** —— 在 `TestWrapPanelWordsFoldsAtSpacesAndBreaksOnlyLongTokens` 结尾与 `setForcedTermSize` 的注释之间插入 4 个测试与 1 个 recall 夹具 helper（`Find` 锚在 `wrapPanelWords` 测试的循环结尾 + `setForcedTermSize` 注释首行，全文唯一）：

<!-- EDIT pkg/tui/render_test.go -->
Find:
```go
	for _, tc := range cases {
		got := wrapPanelWords(tc.text, tc.width)
		if !slices.Equal(got, tc.want) {
			t.Fatalf("wrapPanelWords(%q, %d) = %q, want %q", tc.text, tc.width, got, tc.want)
		}
	}
}

// setForcedTermSize pins the terminal size tests render at; (0, 0) clears it.
```
Replace:
```go
	for _, tc := range cases {
		got := wrapPanelWords(tc.text, tc.width)
		if !slices.Equal(got, tc.want) {
			t.Fatalf("wrapPanelWords(%q, %d) = %q, want %q", tc.text, tc.width, got, tc.want)
		}
	}
}

// TestPanelHitsAtDropsRowsOutsideTheWindow pins the window's two edges: a row
// scrolled out above the window keeps no hit, a row left below it keeps none
// either (its line would land on the scroll note or the tail), and a row
// inside the window keeps the action it was marked with.
func TestPanelHitsAtDropsRowsOutsideTheWindow(t *testing.T) {
	// Five body rows, one line each; the fixed tail holds one row.
	rowStart := []int{0, 1, 2, 3, 4}
	hits := []panelHit{
		{line: 0, col: 0, width: 10, action: "row-0"},
		{line: 1, col: 0, width: 10, action: "row-1"},
		{line: 2, col: 0, width: 10, action: "row-2"},
		{line: 3, col: 0, width: 10, action: "row-3"},
		{line: 4, col: 0, width: 10, action: "row-4"},
		{line: 5, col: 0, width: 10, action: "tail-0"},
	}
	// Two head lines and a window showing body rows 1 and 2 (top=1, room=2,
	// so the tail starts at line 2+2+1=5): the scroll note sits on line 4 and
	// the tail on line 5.
	require.Equal(t, []panelHit{
		{line: 2, col: 0, width: 10, action: "row-1"},
		{line: 3, col: 0, width: 10, action: "row-2"},
		{line: 5, col: 0, width: 10, action: "tail-0"},
	}, panelHitsAt(hits, rowStart, 2, 1, []int{0}, 5),
		"only the rows the window shows keep their hit, and the tail hit stays on the tail")
}

// TestPanelHitsAtDropsAFoldedRowByItsFirstLine pins the lower edge on the
// first line of a row: a folded row is reached by its first line, so a row
// whose first line is the first line past the window keeps no hit even while
// some of its folded lines still sit inside the window.
func TestPanelHitsAtDropsAFoldedRowByItsFirstLine(t *testing.T) {
	// Row 0 folds over lines 0..2, row 1 starts on line 3 and folds over two
	// lines (3..4), row 2 starts on line 5, and row 3 starts on line 9, past
	// the window.
	rowStart := []int{0, 3, 5, 9}
	hits := []panelHit{
		{line: 0, col: 0, width: 4, action: "row-0"},
		{line: 1, col: 0, width: 4, action: "row-1"},
		{line: 2, col: 0, width: 4, action: "row-2"},
		{line: 3, col: 0, width: 4, action: "row-3"},
	}
	// One head line, top=3, three body lines on screen (tail starts at
	// 1+3+1=5): row 0 is above the window, rows 1 and 2 are inside it, and
	// row 3 is left below it.
	require.Equal(t, []panelHit{
		{line: 1, col: 0, width: 4, action: "row-1"},
		{line: 3, col: 0, width: 4, action: "row-2"},
	}, panelHitsAt(hits, rowStart, 1, 3, nil, 5))
	// The same body one line further down (top=4): row 1's first line is now
	// above the window, so the row keeps no hit even though its second line is
	// on screen; row 2 starts inside the window and stays.
	require.Equal(t, []panelHit{
		{line: 2, col: 0, width: 4, action: "row-2"},
	}, panelHitsAt(hits, rowStart, 1, 4, nil, 5))
}

// TestPanelLayoutHidesBodyHitsLeftBelowTheWindow lays a scrolling panel with a
// fixed tail out at a middle scroll: every hit lands on the line its own row
// is drawn on — no body hit reaches the scroll note, the tail or the hint —
// and every row the window shows carries one.
func TestPanelLayoutHidesBodyHitsLeftBelowTheWindow(t *testing.T) {
	b := newPanelBuilder()
	for i := 0; i < 20; i++ {
		action := "row-" + string(rune('a'+i))
		b.selectable(i == 0, "", action)
		b.hit(0, 4096, action)
	}
	b.tailLine(panelLine{lead: panelIndent, text: "Actions", style: &panelAccentStyle})
	b.tailSelectable(false, "New note")
	b.tailHit(0, 4096, "new")
	b.hint("esc to close")
	p := b.panel()

	const width, rows, top = 60, 12, 5
	layout := p.layout(width, rows, top, false)
	require.Len(t, layout.lines, rows)
	plain := stripANSIAll(layout.lines)
	require.Contains(t, plain[len(plain)-1], "esc to close")

	bodyLines := 0
	for _, line := range plain {
		if strings.Contains(line, "row-") {
			bodyLines++
		}
	}
	require.Positive(t, bodyLines)

	bodyHits := 0
	for _, hit := range layout.hits {
		require.GreaterOrEqual(t, hit.line, 0)
		require.Less(t, hit.line, len(layout.lines),
			"the hit %q lands on line %d, past the panel's %d lines", hit.action, hit.line, len(layout.lines))
		if hit.action == "new" {
			require.Contains(t, plain[hit.line], "New note", "the tail hit stays on the tail row it was marked on")
			continue
		}
		bodyHits++
		require.Contains(t, plain[hit.line], hit.action,
			"the hit %q sits on line %d, which draws %q", hit.action, hit.line, plain[hit.line])
	}
	require.Equal(t, bodyLines, bodyHits,
		"every body row the window shows is clickable, and no row the scroll hid is")
}

// recallScrollOverflow is a recall view with n recalled memories whose list
// rows each stay one line wide at the test's width.
func recallScrollOverflow(n int) *memory.MemoryRecall {
	recalled := make([]memory.RecalledEntry, 0, n)
	for i := 0; i < n; i++ {
		recalled = append(recalled, memory.RecalledEntry{
			ID: fmt.Sprintf("r%d", i), Scope: memory.RecallScopeProject,
			Path:      fmt.Sprintf("notes/2026-12-27T09-00-%02d-note-%02d.md", i, i),
			Kind:      memory.RecallKindNote,
			Source:    memory.RecallSourceRead,
			Tokens:    100 + i,
			FirstSeen: memory.RecallFirstSeen{At: "2026-12-27T09:52:00Z", SessionID: "s-main", Agent: memory.RecallAgentMain},
		})
	}
	return &memory.MemoryRecall{Recalled: recalled, Counts: memory.RecallCounts{Recalled: n}}
}

// TestMemoryRecallScrollNoteAndHintCarryNoClick opens the real recall overlay
// on a list long enough to scroll and lets it settle in the middle: clicking
// the row the scroll note is drawn on or the hint row reports no action —
// neither is a recalled entry — while a row the window shows still opens the
// entry drawn there.
func TestMemoryRecallScrollNoteAndHintCarryNoClick(t *testing.T) {
	const width, height = 120, 40
	r := newPlanDrawerScreen(t, width, height)
	panel := recallPanelFor(recallScrollOverflow(30), -1)
	r.SetOverlayPanel(buildUIPanel(panel, "", r.layoutTermWidth()), false, true)
	r.overlayScrollOffset = 5
	repaintPeerPanelScreen(r)

	rows := slashPanelHeight(height) - 1
	layout := buildUIPanel(panel, "", width).layout(width-viewportRightPadding, rows, 5, false)
	plain := stripANSIAll(layout.lines)
	noteLine := -1
	for i, line := range plain {
		if strings.Contains(line, " more") {
			noteLine = i
		}
	}
	require.NotEqual(t, -1, noteLine, "a scrolled recall list draws its scroll note")
	hintLine := len(plain) - 1
	require.Contains(t, plain[hintLine], "esc to close")
	require.NotEqual(t, noteLine, hintLine)

	screen := r.liveScreenLocked()
	require.Empty(t, screen.overlayHitAt(noteLine, 0), "the scroll note is not a recalled entry")
	require.Empty(t, screen.overlayHitAt(hintLine, 0), "the hint is not a recalled entry")

	// A click on either row reaches no entry either.
	for _, line := range []int{noteLine, hintLine} {
		row := r.vpBodyHeight + 1 + line
		r.ViewportSelectStart(2, row)
		click := r.HandleMouse(inputEvent{kind: inputEventMouseRelease, mouseCol: 2, mouseRow: row})
		require.Equal(t, "", click.panelAction, "line %d (%q) must fire no recall entry", line, plain[line])
	}

	// The rows the window does show stay clickable: a list row's hit opens
	// the entry the paint drew there.
	shown := -1
	for _, hit := range screen.overlayHits {
		if !strings.HasPrefix(hit.action, memoryRecallEntryAction) {
			continue
		}
		if hit.line < 2 || hit.line >= noteLine {
			continue
		}
		require.Equal(t, hit.action, screen.overlayHitAt(hit.line, hit.col),
			"the row on line %d still fires the entry it draws", hit.line)
		shown = hit.line
		break
	}
	require.NotEqual(t, -1, shown, "a row inside the window is still clickable")
}

// setForcedTermSize pins the terminal size tests render at; (0, 0) clears it.
```

**本步结束后累计补丁块数 = 2**（`replay.py --plan <本计划> --tree <干净副本> --upto-block 2` 即红态）。

**Verify**（红态，预期失败）：
```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestPanelHitsAtDropsRowsOutsideTheWindow$|^TestPanelHitsAtDropsAFoldedRowByItsFirstLine$|^TestPanelLayoutHidesBodyHitsLeftBelowTheWindow$|^TestMemoryRecallScrollNoteAndHintCarryNoClick$' -count=1 -v > /tmp/panel_hits_red.log 2>&1; echo "exit=$?"; grep -c '^--- FAIL:' /tmp/panel_hits_red.log; grep -c 'no tests to run' /tmp/panel_hits_red.log
```
期望：`exit=1`，`--- FAIL:` = `4`，`no tests to run` = `0`，且**编译通过**、4 条失败都是断言失败（原文见评审记录）：`TestPanelHitsAtDropsRowsOutsideTheWindow` 的 `actual` 多出 `row-3`（line 4，滚动提示行）与 `row-4`（line 5，tail 行）；`TestPanelHitsAtDropsAFoldedRowByItsFirstLine` 的 `actual` 多出 `row-3`；`TestPanelLayoutHidesBodyHitsLeftBelowTheWindow` 报 `"  ↑ 5 more ↓ 8 more" does not contain "row-m"`（命中落在滚动提示行）；`TestMemoryRecallScrollNoteAndHintCarryNoClick` 报 `Should be empty, but was recall-entry:17`。若出现 `build failed` 或失败数不是 4 → STOP 5。

### Step 2: 修 `panelHitsAt`（只裁窗口下方的 body 命中）

一个 EDIT 块，只改 `pkg/tui/render.go` 的 `func panelHitsAt`（doc comment 说明下界由 `tailStart` 推导；函数体加 `room := tailStart - headLines - 1`，命中判定改为 `start < top || start >= top+room`）。4 个调用点、`layout`、`layoutSideBySide` 一律不动：

<!-- EDIT pkg/tui/render.go -->
Find:
```go
// panelHitsAt places the panel's hits in the laid-out panel's own lines: the
// body row a hit is on becomes the line that row starts at, and a hit the
// scroll took out of view is dropped. A hit past the last body row is on the
// fixed tail — tailRowStart holds each tail row's offset inside the tail's
// own lines and tailStart the line the tail begins at — and is always
// placed, the tail never scrolling out of view.
func panelHitsAt(hits []panelHit, rowStart []int, headLines, top int, tailRowStart []int, tailStart int) []panelHit {
	if len(hits) == 0 {
		return nil
	}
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
		if start < top {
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
Replace:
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

**本步结束后累计补丁块数 = 3**（全量回放）。

**Verify**：
1. 焦点测试（`Commands you will need` 第 1 条）：`exit=0`、`grep -c '^--- PASS:'` = `4`、`grep -c '^--- FAIL:'` = `0`、`grep -c 'no tests to run'` = `0`，4 个测试名逐条 `--- PASS:`：`TestPanelHitsAtDropsRowsOutsideTheWindow`、`TestPanelHitsAtDropsAFoldedRowByItsFirstLine`、`TestPanelLayoutHidesBodyHitsLeftBelowTheWindow`、`TestMemoryRecallScrollNoteAndHintCarryNoClick`。
2. 回归（第 3 条）：`exit=0`、`--- PASS:` = `62`、`--- FAIL:` = `0`、`no tests to run` = `0`（58 个既有面板/overlay/回忆面板用例 + 4 个新用例）。
3. `gofmt -l pkg/tui/render.go pkg/tui/render_test.go` → 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` → exit 0。
4. 架构门禁（第 4 条，先做 `cp -R "${MAIN_CHECKOUT}/pkg/gateway/dist/." pkg/gateway/dist/`）→ `arch_exit=0`，且 `grep -E '^ok[[:space:]]+github.com/forebrain-harness/forebrain-harness/pkg/architecture' /tmp/plan617_arch.log | wc -l` = `1`。

## Test plan

新增 4 个测试（全部在 `pkg/tui/render_test.go`，参照既有 `TestOverlayHitClickReportsThePanelAction` 的真实绘制+鼠标路径与 `TestMemoryRecallPanelSourceStaysPinnedWhenCitedScrolls` 的 recall 面板夹具模式）：

| 测试 | 覆盖 |
|---|---|
| `TestPanelHitsAtDropsRowsOutsideTheWindow`（新） | 缺陷回归 + 边界：直接调 `panelHitsAt`（headLines=2、top=1、tailStart=5 → room=2）；上方行（start 0 < top）丢弃、窗口内两行保留并映射到第 2/3 行、紧贴窗口下方的 `row-3`（本会落在第 4 行滚动提示）与 `row-4`（本会落在第 5 行 tail）丢弃、tail 命中照常映射到 `tailStart+0 = 5`。修复前 `actual` 含 `row-3`、`row-4` 两条多出来的命中。 |
| `TestPanelHitsAtDropsAFoldedRowByItsFirstLine`（新） | 边界：折叠行按首行判定——`rowStart=[0,3,5,9]`；window 覆盖 [3,6) 时行 1（首行 3）、行 2（首行 5）在窗内、行 0 在上方、行 3（首行 9）在下方被丢；window 下移一行（top=4）时行 1 首行落到窗口上方（即使它的第二行仍在窗内）不再可点。修复前两处 `actual` 都多出窗口下方的 `row-3`。 |
| `TestPanelLayoutHidesBodyHitsLeftBelowTheWindow`（新） | 缺陷回归 + 真实布局（含固定 tail 命中）：20 行 body + 1 个 tail 命中，`layout(60, 12, top=5, false)` 中部滚动；断言每个命中都在 `len(layout.lines)` 之内、落在自己那行文字上（body 命中行含同名 `row-x`、tail 命中行含 `New note`），且 body 命中数 == 窗口里画出的 body 行数（滚动提示/tail/hint 都没有 body 命中，隐藏行一个不剩）。修复前 `hit "row-m" sits on line 8, which draws "  ↑ 5 more ↓ 8 more"`。 |
| `TestMemoryRecallScrollNoteAndHintCarryNoClick`（新） | 缺陷回归 + 端到端真实点击路径：`newPlanDrawerScreen(120, 40)` + `recallPanelFor(recallScrollOverflow(30), -1)` + `SetOverlayPanel` + `overlayScrollOffset=5` + 真实重绘；断言 `liveScreenLocked().overlayHitAt(noteLine/hintLine, 0) == ""`，`ViewportSelectStart + HandleMouse` 点击滚动提示行与 hint 行的 `click.panelAction == ""`，而窗口内某条 `recall-entry:` 命中的行 `overlayHitAt` 仍等于该 action。修复前 `Should be empty, but was recall-entry:17`。 |

回归（`Commands you will need` 第 3 条）：`./pkg/tui` 的 58 个既有面板/overlay/回忆面板用例（`^TestPanel|^TestSlashPanel|^TestMemoriesPanel|^TestMemoryRecall|^TestOverlayHitClickReportsThePanelAction$|^TestHandleMouseAppliesThePanelAction$|^TestPeerTreePanel|^TestSessionAnchorPanel$`）——尤其 `TestSlashPanelTailIsFixedAndHittable`、`TestSlashPanelLayoutUnchangedWithoutTail`、`TestMemoryRecallPanelSourceStaysPinnedWhenCitedScrolls`（分栏 rows>0 的 `panelHitsAt` 调用点）、`TestMemoriesPanelClickAfterScrollResolvesVisibleRow`、`TestMemoriesPanelClickOnTailStaysExactWhenScrolled`（`memory_panel.go` 的 `placeClick` 读 `layout.hits`）。加架构门禁 `./pkg/architecture`。预期全绿（62 PASS / 0 FAIL）。

## Done criteria

每条都在 worktree 根、路径限定、作者已在 `/tmp` 树实跑核过：

- [ ] `gofmt -l pkg/tui/render.go pkg/tui/render_test.go` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` exit 0。
- [ ] 焦点（`Commands you will need` 第 1 条）→ `exit=0`，`grep -c '^--- PASS:' /tmp/panel_hits_focus.log` = `4`，`grep -c '^--- FAIL:'` = `0`，`grep -c 'no tests to run'` = `0`，且 4 个测试名 `TestPanelHitsAtDropsRowsOutsideTheWindow`、`TestPanelHitsAtDropsAFoldedRowByItsFirstLine`、`TestPanelLayoutHidesBodyHitsLeftBelowTheWindow`、`TestMemoryRecallScrollNoteAndHintCarryNoClick` 各有一行 `--- PASS:`。
- [ ] 回归（第 3 条）→ `exit=0`，`grep -c '^--- PASS:' /tmp/panel_hits_regress.log` = `62`，`grep -c '^--- FAIL:'` = `0`，`grep -c 'no tests to run'` = `0`。若同一 worktree 已合入计划 616，它的面板用例会被这条 `^TestMemoriesPanel` 一并选中，`--- PASS:` 会等于 62 + 616 新增的同前缀用例数（按 616 的 Test plan 逐个核对名字）：两态判据都是 `--- FAIL:` = `0`、`no tests to run` = `0`、本计划 4 个新测试名各有一行 `--- PASS:`，并把实际 PASS 数写进报告。
- [ ] 架构门禁（第 4 条，先 `cp -R "${MAIN_CHECKOUT}/pkg/gateway/dist/." pkg/gateway/dist/`）→ `arch_exit=0`，`grep -E '^ok[[:space:]]+github.com/forebrain-harness/forebrain-harness/pkg/architecture' /tmp/plan617_arch.log | wc -l` = `1`。
- [ ] `grep -c 'start < top || start >= top+room' pkg/tui/render.go` → `1`；`grep -c 'room := tailStart - headLines - 1' pkg/tui/render.go` → `1`；`grep -c 'start < top' pkg/tui/render.go` → `1`（旧的单独 `start < top` 分支已被替换，只剩新条件里的那次出现）；`grep -c '^func panelHitsAt' pkg/tui/render.go` → `1`；`grep -c 'panelHitsAt(' pkg/tui/render.go` → `5`（签名与 4 个调用点未变）。
- [ ] `grep -c '^func TestPanelHitsAtDropsRowsOutsideTheWindow\|^func TestPanelHitsAtDropsAFoldedRowByItsFirstLine\|^func TestPanelLayoutHidesBodyHitsLeftBelowTheWindow\|^func TestMemoryRecallScrollNoteAndHintCarryNoClick' pkg/tui/render_test.go` → `4`；`grep -c '^func recallScrollOverflow' pkg/tui/render_test.go` → `1`；`grep -c '"github.com/forebrain-harness/forebrain-harness/pkg/memory"' pkg/tui/render_test.go` → `1`；`test ! -e pkg/tui/panel_hits_test.go`（不新建该文件）。
- [ ] `git status --porcelain -- pkg/tui/render.go pkg/tui/render_test.go` 只列出这两个路径（提交后为空）；越界检查（允许清单过滤后必须为空）——下方 `Done criteria` 代码块第 5 条 → `wc -l` = `0`、`cat` 无内容。允许项只有三类：本计划 In scope 的 2 个文件；主树预存的 Excerpt 修复（`pkg/memory/recall.go`、`pkg/memory/recall_test.go`、`pkg/tui/recall_panel.go`、`pkg/tui/recall_panel_test.go`、`frontend/src/lib/memoryRecall.ts`、`frontend/src/components/chat/MemoryRecallPopover.test.ts`）与 `plans/README.md`；计划 616 的 3 个 In scope 文件（`pkg/tui/memory_panel.go`、`pkg/tui/memory_panel_test.go`、`pkg/tui/chat_slash.go`，只用于 616 已同步合入同一 worktree 的情形）。**其它任何路径被改动都判红**（含 `pkg/tui/overlays.go`、`pkg/gateway/**`、`pkg/architecture/**`、`frontend/**` 与 `editors/**` 的其它文件、本计划文件）。命令比的是**相对 Step 0 记录的 `START_SHA`** 的三段 diff（`$START_SHA..HEAD` 已提交 + 工作区未提交 + 已暂存）：起点 HEAD 之前就已提交的改动（例如起点含 TPS 类改动时 `editors/vscode/src/sessionState.ts`、`frontend/src/composables/useChatStream.ts`、`pkg/architecture/testdata/sqlite_sql_snapshot.json`、`pkg/tui/reducer.go` 之类）**不会**被误判成越界，也不会把本计划的越界改动藏成假绿。
- [ ] 未跟踪文件：`git status --porcelain -uall -- pkg/tui | grep -c '^??'` → `0`（本计划不新建任何文件）。
- [ ] 逻辑提交（Conventional Commits，`-s` + `Executed-by:` footer），未 push。

```bash
# 5) 越界检查：Step 0 记录的 START_SHA 以来的全部改动（已提交 + 未提交 + 已暂存）减去允许清单，剩下的必须为空
START_SHA=$(cat /tmp/plan617_start_sha 2>/dev/null); echo "START_SHA=$START_SHA"; echo "HEAD=$(git rev-parse HEAD)"
test -n "$START_SHA" || echo "FATAL: /tmp/plan617_start_sha 缺失，本条的 0 行结果无效——先回 Step 0 第 1 条补记"
{ git diff --name-only "$START_SHA" HEAD; git diff --name-only; git diff --name-only --cached; } | sort -u \
  | grep -v -E '^(pkg/tui/render\.go|pkg/tui/render_test\.go)$' \
  | grep -v -E '^(pkg/tui/memory_panel\.go|pkg/tui/memory_panel_test\.go|pkg/tui/chat_slash\.go)$' \
  | grep -v -E '^(pkg/memory/recall\.go|pkg/memory/recall_test\.go|pkg/tui/recall_panel\.go|pkg/tui/recall_panel_test\.go|frontend/src/lib/memoryRecall\.ts|frontend/src/components/chat/MemoryRecallPopover\.test\.ts|plans/README\.md)$' \
  > /tmp/plan617_boundary.txt
wc -l < /tmp/plan617_boundary.txt; cat /tmp/plan617_boundary.txt
```

`START_SHA` 为空说明 Step 0 的第 1 条被跳过：回到 Step 0 补记，**不要**拿 `7d193fea` 或别的 commit 顶替。第 5 条要求先完成逻辑提交（`$START_SHA..HEAD` 才有内容）；若尚未提交，前两段 diff 仍会覆盖工作区里的改动。

## STOP conditions

1. Step 0 的任一 grep 计数/内容与期望不符（尤其 `func panelHitsAt` 的注释/函数体、4 个调用点、`room`/`tailStart` 定义，或 `pkg/tui/render_test.go` 的 import 块/`TestWrapPanelWordsFoldsAtSpacesAndBreaksOnlyLongTokens` 结尾与 `Current state` 摘录对不上）——内容漂移，停止并报告。唯一允许的两态项是跨文件 `panelHitsAt` 计数：`1`（计划 616 未合入、`pkg/tui/memory_panel.go` 里仍有那句旧注释）或 `0`（616 已合入删掉该注释）都不算不符；`2` 及以上才停。
2. `pkg/tui/render.go` 里已经出现 `start >= top+room` 或 `room := tailStart - headLines - 1`（说明本计划已被别人做过），或 `pkg/tui/recall_panel_test.go` 的 `recallPanelFor`、`pkg/tui/plan_drawer_test.go` 的 `newPlanDrawerScreen`、`pkg/tui/reducer_test.go` 的 `repaintPeerPanelScreen`、`pkg/tui/render.go` 的 `panelHitsAt`/`SetOverlayPanel`/`slashPanelHeight`、`pkg/tui/reducer.go` 的 `overlayHitAt`/`liveScreenLocked`/`HandleMouse`/`ViewportSelectStart`、`pkg/tui/recall_panel.go` 的 `memoryRecallEntryAction` 这些契约符号不存在。
3. 需要修改 `pkg/tui/render.go` 的 4 个调用点或 `layout`/`layoutSideBySide`（即现有 `tailStart` 传参推不出窗口下界）、或需要新建 `pkg/tui/panel_hits.go`/`pkg/tui/panel_hits_test.go`、或需要改任何 Out of scope 文件才能让测试通过。
4. 架构门禁 `TestTestFilesCorrespondToProductionFiles` / `TestFileNamesHaveAtMostTwoUnderscores` / `fanOutBudgets` / 分层规则 / SQL 快照或 schema 迁移约束要求超出本计划契约（本计划不涉及 SQL/schema、不新增包级 import；若被要求改预算表或白名单，停下报告）。
5. Step 1 的红态不是测试失败（`build failed` / `no tests to run`），或失败测试名/数量不是 `TestPanelHitsAtDropsRowsOutsideTheWindow`、`TestPanelHitsAtDropsAFoldedRowByItsFirstLine`、`TestPanelLayoutHidesBodyHitsLeftBelowTheWindow`、`TestMemoryRecallScrollNoteAndHintCarryNoClick` 这 4 条；或同一 Verify 修复一次后第二次仍失败 —— 停止并附两次完整输出。
6. 回归失败点落在非本计划改动的 peer 文件/包上（例如 616 正在改的 `pkg/tui/memory_panel_test.go`、625 正在改的 `pkg/tui/recall_panel_test.go`）——原样上报，不修、不回退、不绕过。
7. `Find` 锚在目标文件里匹配次数不是 1（`render_test.go` 的 import 两行、`wrapPanelWords` 结尾+`setForcedTermSize` 注释首行、`render.go` 的整段 `panelHitsAt`）；或 Step 0 发现 `pkg/tui/render_test.go` 已有人新增了 `memory` import / 同名测试。

## Maintenance notes

- **性能**：`panelHitsAt` 每次排版对每个命中多一次整数比较与一次减法的常量计算（`room` 一行），无分配变化（`out` 的容量不变），无新增 I/O；面板每帧最多几十个命中，O(hits)。
- **资源/并发**：纯函数、无共享状态、无 goroutine、无锁；`layout` 的 `room`/`tailStart` 语义不变，`hits` 只少不多（窗口外的错位命中全部消失）。对计划 616 两态都成立：616 未合入时 `memoryClickAction` 的「一行窗口位移」启发式仍能正常解析 tail 命中与窗口内 body 命中（仅合入本计划的 `./pkg/tui` 实测全绿）；616 已合入时 `memoryClickAction` 已按 `p.hits` 的 `hit.line >= len(p.body)` 分 body/tail、没有位移启发式，只吃 `layout.hits` 里剩下的正确命中。
- **健壮性**：`room <= 0` 退化情形（`tailStart <= headLines+1`，真实布局不可达：rows>0 的 `room` 至少 1，rows<=0 的分支 `room >= len(body)`）下 `start >= top+room` 会把 body 命中全部丢弃，不会 panic 也不会把命中映射到越界行；无窗口（`rows <= 0`）布局下 body 命中数量与修前一致（被推导出的 `room` 覆盖全部 `rowStart`）。
- **跨平台**：纯内存布局与整数运算，无路径/无 I/O/无 build tag，Windows/macOS/Linux 行为一致。
- **reviewer 必查点**：① 只改了 `panelHitsAt` 一个函数（签名与 4 个调用点零改动）；② 下界公式 `tailStart - headLines - 1` 与 `Current state` 的 4 个调用点推导表一致、`rows <= 0` 两类布局没有被误裁；③ `tail` 分支未动；④ 4 个新测试是断言红（不是编译红），且 `TestMemoryRecallScrollNoteAndHintCarryNoClick` 走的是真实绘制+鼠标路径；⑤ 没有新建 `panel_hits_test.go`（架构门禁），`render_test.go` 除新增 1 个 import、4 个测试与 1 个 helper 外无改动；⑥ 没有顺手改 `memory_panel.go`、`recall_panel.go` 或 `render.go` 其它部分。
- **刻意延后的事项**：
  - `pkg/tui/memory_panel.go` 里 `memoryClickAction` 的文档注释（基线 `:594-607`，含「panelHitsAt drops the hits the scroll took out of view above the window but not those left below it」一句）与「一行窗口位移」启发式：**若 616 同步合入**，两者由 616 的 Owner decision 9 一并删除（改为按 `p.hits` 的 `hit.line >= len(p.body)` 分 body/tail），本计划不留旧话；**若只有本计划合入**，那句注释在事实层面变成旧话，但启发式在本修复下仍正确工作（评审已实证 617 单独合入时 `./pkg/tui` 全包 ok），不需要另行清理——该文件属计划 616 的 In scope，本计划一个字不动。两态的动作相同：不动 `memory_panel.go` / `memory_panel_test.go`，也不加兼容分支。
  - `layout` 的 `rows <= 0` 分支 `panelHitsAt(..., tailStart(len(body)+1))` 比实际 tail 起始行多 1（既有缺陷，探针实证 `rows=0` 的 tail 命中落在 hint 行）；与本发现 F25 无关（那条路径没有窗口），不在本计划修，建议单独立项。
- **回滚**：回退本提交即可；无状态库/数据/协议变更，不改任何持久化内容。

## 评审记录

### 起草 dry-run 自验（作者实跑）

- **基线树与隔离树**：公共基线 `/private/tmp/memory-plans-gen/base/w1-src`（与主检出 `pkg/tui/render.go`、`pkg/tui/render_test.go` 逐字节相同）；专属树
  `python3 /tmp/memory-plans-gen/mktree.py /tmp/memory-plans-gen/scratch/a617 --from-tree /private/tmp/memory-plans-gen/base/w1-src --go`
  （`realpath` → `/private/tmp/memory-plans-gen/scratch/a617`）。以下命令都在该树根执行，并前置
  `export PKG_CONFIG_PATH="$TREE/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`、`FOREBRAIN_HOME="$TREE/.home"`、`GOTMPDIR="$TREE/.gotmp"`、`CGO_ENABLED=1`。
- **架构门禁实测（决定了 Owner decisions 5 的测试位置）**：先把 4 个新测试写成 `pkg/tui/panel_hits_test.go` 跑 `go test -tags fts5 ./pkg/architecture -count=1` → `exit=1`，原文失败 `pkg/tui/panel_hits_test.go has no panel_hits.go beside it`（`TestTestFilesCorrespondToProductionFiles`）；把同一批测试挪进 `pkg/tui/render_test.go` 后该包 `ok github.com/forebrain-harness/forebrain-harness/pkg/architecture 9.542s`（`exit=0`）。（该树 `pkg/gateway/dist` 已按主控广播的命令从主检出 `cp -R .../pkg/gateway/dist/.` 补齐真实构建产物。）
- **红态（`--upto-block 2`，只应用测试块）**：
  - `python3 /tmp/memory-plans-gen/replay.py --plan .../plans/617-panel-hits-below-window-clip.md --tree /private/tmp/memory-plans-gen/scratch/a617 --upto-block 2` → `OK 617-panel-hits-below-window-clip.md: edits=2 new_files=0 files=pkg/tui/render_test.go`
  - 焦点 `-run`（`Commands you will need` 第 2 条）→ `exit=1`，`grep -c '^--- FAIL:'` = `4`，`grep -c '^--- PASS:'` = `0`，`grep -c 'no tests to run'` = `0`（**断言红，非编译红**）。失败原文关键行：
    - `render_test.go:2095:` `Not equal` / `Messages: only the rows the window shows keep their hit, and the tail hit stays on the tail` → `--- FAIL: TestPanelHitsAtDropsRowsOutsideTheWindow`（`actual` 比 expected 多出 `{line:4, action:"row-3"}` 与 `{line:5, action:"row-4"}`：前者落在滚动提示行、后者落在 tail 行）
    - `render_test.go:2121:` `Not equal`（`actual` 多出窗口下方的 `row-3`）→ `--- FAIL: TestPanelHitsAtDropsAFoldedRowByItsFirstLine`
    - `render_test.go:2174:` `"  ↑ 5 more ↓ 8 more" does not contain "row-m"` / `Messages: the hit "row-m" sits on line 8, which draws "  ↑ 5 more ↓ 8 more"` → `--- FAIL: TestPanelLayoutHidesBodyHitsLeftBelowTheWindow`
    - `render_test.go:2226:` `Should be empty, but was recall-entry:17` / `Messages: the scroll note is not a recalled entry` → `--- FAIL: TestMemoryRecallScrollNoteAndHintCarryNoClick`
- **绿态（干净树全量回放）**：把两文件从基线树还原后 `python3 /tmp/memory-plans-gen/replay.py --plan .../plans/617-panel-hits-below-window-clip.md --tree /private/tmp/memory-plans-gen/scratch/a617` → `OK 617-panel-hits-below-window-clip.md: edits=3 new_files=0 files=pkg/tui/render.go,pkg/tui/render_test.go`。
  - 焦点 `-run`（第 1 条）→ `exit=0`，`--- PASS:` = `4`，`--- FAIL:` = `0`，`no tests to run` = `0`：`TestPanelHitsAtDropsRowsOutsideTheWindow`、`TestPanelHitsAtDropsAFoldedRowByItsFirstLine`、`TestPanelLayoutHidesBodyHitsLeftBelowTheWindow`、`TestMemoryRecallScrollNoteAndHintCarryNoClick`；包结果 `ok github.com/forebrain-harness/forebrain-harness/pkg/tui 1.9s`。
  - 回归（第 3 条）→ `exit=0`，`--- PASS:` = `62`（58 个既有 + 4 个新），`--- FAIL:` = `0`，`no tests to run` = `0`；包结果 `ok .../pkg/tui 4.351s`。
  - `gofmt -l pkg/tui/render.go pkg/tui/render_test.go` → 无输出；`go vet -tags fts5 ./pkg/tui` → `vet_exit=0`。
  - 架构门禁（第 4 条）→ `ok github.com/forebrain-harness/forebrain-harness/pkg/architecture 9.542s`（`exit=0`）。
- **反证（mutation）**：在绿态副本 `pkg/tui/render.go` 把 `room := tailStart - headLines - 1` 改成 `room := tailStart - headLines`（下界多放 1 行），复跑同一条焦点 `-run`：`mut_exit=1`，`--- FAIL:` = `3` — `TestPanelHitsAtDropsRowsOutsideTheWindow`（`Not equal`）、`TestPanelLayoutHidesBodyHitsLeftBelowTheWindow`（`"  ↑ 5 more ↓ 8 more" does not contain "row-m"`）、`TestMemoryRecallScrollNoteAndHintCarryNoClick`（`Should be empty, but was recall-entry:17`）；`TestPanelHitsAtDropsAFoldedRowByItsFirstLine` 不覆盖紧贴下界多 1 行的情形故保持绿。随后从备份恢复并 `cmp -s` 确认与绿态 `render.go` 逐字节一致（`restored`）。
- **测试片段三问自检**：① helper 签名实读——`recallPanelFor(recall, detail) *uiPanel`（`recall_panel_test.go:102`）、`newPlanDrawerScreen(t, width, height) *Renderer`（`plan_drawer_test.go:526`）、`repaintPeerPanelScreen(r)`（`reducer_test.go:8506`）、`r.SetOverlayPanel(p, top, follow)`（`render.go:5044`）、`shownScreen.overlayHitAt(line, col)`（`reducer.go:8155`）、`r.ViewportSelectStart(col,row)`（`reducer.go:8518`）、`r.HandleMouse(inputEvent{...}).panelAction`（`reducer_test.go:8957` 的 `TestOverlayHitClickReportsThePanelAction` 同形）、`slashPanelHeight(termH)=termH/2`、`viewportRightPadding=2`、`memoryRecallEntryAction`（`recall_panel.go:32`）、`stripANSIAll`（`config_panel_test.go:2831`）；新测试只用 `render_test.go` 已有的 `fmt/strings/testing/require` 加一个新增的 `memory` import；② 触发前置真实——两个直接调用走真实 `panelHitsAt`，布局用例走真实 `panelBuilder` + `slashPanel.layout(60, 12, 5, false)`，回忆用例走 `newPlanDrawerScreen` 的真实绘制（`paintViewportLocked` 把 `layout.hits` 写进 `vpOverlayHits`，`liveScreenLocked()` 读回，`HandleMouse` 按 `vpBodyHeight+1+line` 的真实屏幕坐标命中）；③ 无 mount/stub 顶掉被测对象——没有假 renderer/假 layout，`recallPanelFor` 只装回忆视图数据，渲染与鼠标路径全是生产代码。
- **未跑项及原因**：`go test ./...` 全仓全量（超范围且耗时，主控统一跑）；`pkg/tui` 全包全量（~4 分钟，本计划只跑 62 个面板/overlay/回忆面板用例 + 4 个新用例）；Windows 真机（纯内存布局，无平台分支；macOS arm64 实跑）；真实终端手工点击（命中路径已由 `HandleMouse` 真实绘制用例覆盖）。
- **最终交稿前回放**：写完本记录后，在全新树 `b617` 重建并全量回放（`replay.py` → `edits=3 new_files=0 files=pkg/tui/render.go,pkg/tui/render_test.go`），与绿态树 `a617` 的 `pkg/tui/render.go`、`pkg/tui/render_test.go` 逐字节 `cmp` 一致（`render.go SAME`、`render_test.go SAME`；同一份文件下焦点 `-run` 即 a617 的 `PASS=4 FAIL=0 NOTEST=0`）。

### 修订记录（第 1 轮评审后）

评审结论 REVISE（1 MAJOR + 2 MINOR + 跨计划 1 条），4 条已修净；**三个回放块的内容一字未改**（块数仍 3、`K_red` 仍 2），改动只在 Step 0 / Done / STOP / Maintenance / Owner decisions 的措辞与命令。

- **CR617-01（MAJOR，Done 越界检查假红）**：原 Done 用 `git diff --name-only 7d193fea -- <含豁免路径的 pathspec>` 要求为空，可是起点之前已有提交改动（TPS 类）、主树还有 Excerpt 未提交改动 → 执行器拿到 worktree 后必假红。改法：Step 0 第 1 条先 `git rev-parse HEAD > /tmp/plan617_start_sha` 记下起点；Done 新增代码块第 5 条改为三段 diff（`$START_SHA..HEAD` 已提交 + 工作区未提交 + 已暂存）做白名单过滤（本计划 In scope 2 文件 / Excerpt 6 文件 + `plans/README.md` / 616 的 3 个 In scope 文件），其它任何路径出现即红；`START_SHA` 缺失时打印 `FATAL` 行（不再静默绿）。另加一条未跟踪文件判据。实测（临时 git clone `/Volumes/ORICO/plan617/git`，脚本 `/tmp/plan617_git_scenarios.sh`，日志 `/tmp/plan617_git_scenarios.log`，Done 第 5 条从计划正文逐字抽出执行）：
  - S1 纯 `7d193fea` 起点 + 提交 617 两文件 → `wc -l` = `0`；未提交改 `pkg/tui/overlays.go` → `1`（`pkg/tui/overlays.go`）；把它提交进本分支后仍 `1`。
  - S2 `7d193fea` 起点 + Excerpt 7 文件（含 `plans/README.md`）未提交 + 只提交 617 两文件 → `0`；同一状态下旧判据输出 6 个 Excerpt 路径（假红复现）；Excerpt 也一并提交后仍 `0`；再改 `pkg/tui/commands.go` → `1`。
  - S3 起点 `HEAD=3d6939ce`（已含 TPS 提交）+ 提交 617 两文件 → `START_SHA=3d6939cee19b…`、`0`；同一状态下旧判据输出 `editors/vscode/src/sessionState.ts`、`frontend/src/composables/useChatStream.ts`、`pkg/architecture/testdata/sqlite_sql_snapshot.json`、`pkg/tui/reducer.go`（评审指出的 4 文件假红，复现）；改 `pkg/architecture/cache_test.go` → `1`。
  - S4 在 S3 上叠加 616 的 3 个 In scope 文件（`memory_panel.go`、`chat_slash.go` 提交、`memory_panel_test.go` 留未提交）→ `0`；再改 `pkg/memory/files.go` → `1`。
  - S5 `/tmp/plan617_start_sha` 缺失 → 打印 `START_SHA=`、`FATAL: …` 与 git `fatal: ambiguous argument ''`（不再看起来是绿的）。
  - S6 `git status --porcelain -uall -- pkg/tui | grep -c '^??'` → 未新建文件 `0`；新建 `pkg/tui/panel_hits_test.go` 后 `1`。
- **CR617-02（MINOR，对 616 的描述自相矛盾）**：Owner decision 3、Root cause 末条、Maintenance「资源/并发」与「刻意延后的事项」统一改成两态表述——**616 同步合入**时，`memoryClickAction` 的位移启发式与那句旧注释由 616 的 Owner decision 9 一并删除（本计划不留旧话）；**只合入 617** 时旧启发式在本修复下仍正确工作（评审已实证 617 单独合入时 `./pkg/tui` 全包绿），无需另行清理。两态动作相同：不动 `memory_panel.go` / `memory_panel_test.go`。同时把清单偏离说明里的「见 Owner decisions 4/5」收窄为「见 Owner decision 5」（decision 4 是无关的 `rows<=0` tail 偏移）。
- **CR617-03（MINOR，架构门禁字面 `ok \t` 假红）**：`Commands you will need` 第 4 条改成机器判据（`arch_exit` + `grep -E '^ok[[:space:]]+github.com/…/pkg/architecture'` 计数），Commands 表格、Step 2 Verify 第 4 条与 Done 第 4 条同步改。实测：`arch_exit=0`，新版计数 = `1`；旧字面判据 `grep -c '^ok \tgithub.com/forebrain-harness/forebrain-harness/pkg/architecture'` = `0`（确证原写法必假红），日志里真实行是 `ok` + 两个空格 + TAB + 包路径。
- **CR616-03（跨计划 MAJOR）**：Step 0 的跨文件 `panelHitsAt` 计数由「必须 = 1」改为 `0` 或 `1`（`0` = 616 已合入、`memory_panel.go` 那句旧注释已删；`1` = 616 未合入仍有一句；`>= 2` 才 STOP 1），STOP 1 措辞同步；Owner decision 3 改为两态（见上一条）。全文其余依赖 `memory_panel.go` 旧内容的说明（`shifted` / 位移启发式 / `:594-607` 注释）都改成基线实读标注或两态表述。

**（修订后）复跑证据**（树 `/Volumes/ORICO/plan617/tree`，`mktree.py … --from-tree /private/tmp/memory-plans-gen/base/w1-src --go`；本机数据卷当时只剩约 0.5 GiB，链接直接 `errno=28`，故验证树与 `TMPDIR`/`GOTMPDIR` 放外置卷，`GOCACHE` 仍用默认共享缓存）：

- `--list-blocks`：3 块（`render_test.go` ×2、`render.go` ×1），目标文件 ⊆ In scope 2 文件。
- `--upto-block 2` → `edits=2 new_files=0 files=pkg/tui/render_test.go`；焦点 `-run` → `exit=1`、`--- FAIL:` = `4`、`--- PASS:` = `0`、`no tests to run` = `0`、无 `build failed`；失败原文：`render_test.go:2095`（`Not equal`）、`:2121`（`Not equal`）、`:2174`（`"  ↑ 5 more ↓ 8 more" does not contain "row-m"`）、`:2226`（`Should be empty, but was recall-entry:17`）。
- 全量回放 → `edits=3 new_files=0 files=pkg/tui/render.go,pkg/tui/render_test.go`；焦点 → `exit=0`、`--- PASS:` = `4`、`--- FAIL:` = `0`、`no tests to run` = `0`；回归 → `exit=0`、`--- PASS:` = `62`、`--- FAIL:` = `0`、`no tests to run` = `0`；`gofmt -l pkg/tui/render.go pkg/tui/render_test.go` 无输出；架构门禁 `arch_exit=0`、包结果行计数 = `1`。
- Done 第 5/6 条 grep 计数实跑：`start < top || start >= top+room` = `1`、`room := tailStart - headLines - 1` = `1`、`start < top` = `1`、`^func panelHitsAt` = `1`、`panelHitsAt(` = `5`、4 个测试函数合计 = `4`、`^func recallScrollOverflow` = `1`、`pkg/memory` import = `1`、`pkg/tui/panel_hits_test.go` 不存在。
- 未跑：`go test ./...` 全仓全量（主控统一跑）；约 4 分钟的 `./pkg/tui` 全包（本轮是纯文本修订，沿用评审「617 单独合入 `./pkg/tui` 全包绿」的结论）；Windows 真机。
- 上述验证树与临时 git 仓库跑完即删（`/Volumes/ORICO/plan617` 已不存在），只留在 `/tmp/plan617_*.log` 与脚本 `/tmp/plan617_git_scenarios.sh` 的文本证据。

（后续冷读评审记录由 reviewer/advisor 追加）

### 第 1 轮评审结论与闭环（独立冷读评审 → 修订 → 闭环复核）

- **第 1 轮冷读评审**：`VERDICT: REVISE`，3 条 finding（CR617-01 MAJOR：Done 第 7 条以 `7d193fea` 跨豁免路径判空，在带 Excerpt 未提交改动或 HEAD=3d6939ce 的树上必假红；CR617-02 MINOR：Maintenance 对 616 保留位移启发式的描述与实际矛盾 + `:186` 引用收窄；CR617-03 MINOR：架构门禁期望字面 `ok \t` 假红）外加跨计划 **CR616-03**（616 块 15 删 `memory_panel.go` 的 `panelHitsAt` 旧注释会让 617 Step 0 的跨文件计数期望 1 假停）。评审实测红 4 FAIL、绿焦点 4 PASS + 回归 62 PASS、mutation 3 组、617 单独 `./pkg/tui` 全包 ok。
- **修订**：3 个回放块内容未改；Step 0 记录 `START_SHA`；Done 第 5/7 条改为相对 `START_SHA` 的白名单 diff（允许 In scope 两文件 + Excerpt 6 文件 + README + 616 三文件；其余出现即红）并补未跟踪文件判据；架构门禁改 `grep -E '^ok[[:space:]]+github.com/…/pkg/architecture'` 计数 1；Step 0 跨文件 `panelHitsAt` 计数改 0 或 1 皆可（≥2 才 STOP 1）；Owner decision 3 / Maintenance 两态表述、`:186` 收窄为 Owner decision 5。
- **闭环复核（新独立评审员，未参与起草/修订）**：`VERDICT: APPROVE`，**CR617-01 / CR617-02 / CR617-03 / CR616-03 全部 CLOSED**。实跑证据：合成 git 仓库 S1–S6 场景（纯 7d193fea、Excerpt 未提交、HEAD=3d6939ce、叠加 616 三文件）新判据全判 0，改 `overlays.go`/`commands.go`/`cache_test.go`/`files.go` 或新建未跟踪文件全判红；缺 `START_SHA` 非静默；架构 `grep -E` 计数 1、旧字面 0；跨文件计数基线 1、616 先合入后 0；`replay.py --list-blocks` 3 块/K_red=2；红 4 FAIL、绿 4 PASS + 回归 62 PASS；mutation `room` 少减 1 → 3 FAIL 钉住；617 单独全包 `./pkg/tui` ok（261s）；`gofmt`/`go vet`/架构门禁通过；STOP 1–7 闭合；无 `/Users/` 硬编码或 `git stash`。
- **评审轮次**：full round = 1（第 1 轮 REVISE），闭环复核 1 次（不计新 full round），最终 `APPROVE`。未跑项：全仓 `go test ./...`、Windows/Linux 真机、真实终端手工点击（已由 `HandleMouse` 真实绘制用例覆盖）。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。4 条焦点全 PASS（逐名核过）、回归 74 PASS（计划允许「616 已合入」态，实际数已记录）、`pkg/architecture` 1 条 ok；5 条源码断言全中（新条件 1、`room := tailStart - headLines - 1` 1、旧 `start < top` 仅剩条件里那次 1、`^func panelHitsAt` 1、`panelHitsAt(` 5）。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-617-panel-hits-clip`，提交 `b1feb552`（`fix(tui): clip panel hits to the visible body window`）。
- **收口**：ff-only 落 dev `b1feb552`（未 push）；worktree/分支已删。
- **执行插曲**：执行器在 Step 1 之后断流（worktree 里仅测试文件未提交）；reviewer 按实际状态用 `subagent_continue` 续跑而非重派，随后按序完成 Step 2、Done 判据与提交。
