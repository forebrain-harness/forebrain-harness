# Plan 541: 终端 `/btw` 面板——在 composer 区域回答旁路提问

- **Generated and delivered by**: zcode-start-plan-global/GLM-5.4@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**: 本计划叠在 `plans/540-btw-side-question-engine.md`
> 之上——先确认 540 已落地（`grep -c 'func (s \*ChatSession) AskSideQuestion'
> pkg/tui/btw_fallback.go` 输出 `1`），再跑
> `git diff --stat d2164956..HEAD -- pkg/tui` 与 `git status --porcelain -- pkg/tui`，
> 并逐条确认下面的内容锚；**行号漂移不算，内容不一致才算 STOP**：
>
> ```bash
> grep -c '	processLog     \*tool.ProcessLogView' pkg/tui/run.go                                        # 实测 1
> grep -c '	case "connect":' pkg/tui/run.go                                                              # 实测 1
> grep -c 'func (panel \*uiPanel) back() bool {' pkg/tui/run.go                                         # 实测 1
> grep -c '		case LSPStatusTickMsg:' pkg/tui/run.go                                                   # 实测 1
> grep -c '		buildProcessesPanel(b, panel)' pkg/tui/render.go                                          # 实测 1
> grep -c '^type LSPStatusTickMsg struct{}$' pkg/tui/notify.go                                          # 实测 1
> ls pkg/tui/btw_panel.go pkg/tui/btw_panel_test.go 2>&1 | grep -c 'No such file'                      # 实测 2（两个新文件都还不存在）
> ```

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED——动的是 TUI 主循环的面板键位与通知分发；面板是在 turn 进行中使用的，所以
  任何阻塞主循环的写法都会让 `/btw` 失去意义。
- **Depends on**: plans/540-btw-side-question-engine.md（引擎的记录、端口与 `ChatSession.AskSideQuestion`）
- **Category**: direction
- **Planned at**: commit `d2164956`（dev），2026-12-19（review 1 后重钉基线）
- **Review 1（2026-12-19）修订**：本屏请求增加独立 ID，收养的在途问题使用引擎 ID；旧 outcome
  不再按问题文本归属；kept outcome 到达时重读引擎记录，不按文本去重；自动重开增加 composer
  与主循环待办门；未保留 outcome 按会话暂存；cut-off 仍走 Markdown；切换问答重置滚动与
  cursor；端口测试关闭 dispatcher、跳过 tick 且不在后台 goroutine `Fatalf`。计划 540 的
  可取消文本回退保留，541 在 idle 与 active-run 同一 dispatcher 上先尝试面板。
  **终审结果见 Review 3。**
- **Review 2（2026-12-19）修订**：不删除 540 的可取消回退，而是在 idle/active-run 同一 dispatcher
  先尝试面板；增加 blocking-slash 活跃门、drain tombstone、空 engine ID 的 request ID 归一化、
  新在途优先规则；离屏测试在同步回调内捕获会话戳。新增 drain 重播、迟 outcome、busy 三条回归，
  总数改为 17。
- **Review 3（2026-12-19，定点实跑 APPROVE）**：最终 540→541 回放下 `-run 'Btw|SideQuestion'`
  **17/17 PASS**，三个 race 用例通过；`./pkg/tui ./pkg/architecture` 全量通过。额外验证无 viewport
  回退仍可取消、通知保持响应、`blockingSlashDepth` 正确复位。
- **原稿 dry run（2026-12-19，`git archive 69b3e3d5` 的干净导出树，零工作区写入；三份计划按文档
  顺序 540 → 541 → 542 回放后一起跑）**：dry run 自己先踩了 Step 5 说的那个坑——加上撤回用例后
  `pkg/tui` 全量先是 `TestReproPasteCJKCursorOffsetVariants` 失败、接着整个包 10 分钟超时，
  根因是面板测试把 `uiPanelActive` 漏给了后面的用例；夹具补上 cleanup 之后通过。`gofmt -l cmd pkg` 空；`go build -tags fts5 ./...`、
  `go vet -tags fts5 ./...` exit 0；`go test -tags fts5 -count=1 ./pkg/tui ./pkg/architecture
  ./cmd/...` 全 ok（`./pkg/tui` 约 4 分钟）。六个红 Case（见 Test plan）各自让点名的用例失败。
  **没有跑的**：需要真实终端与真实模型的手工验证（见 Test plan 末尾）。`cmd/forebrain` 的
  一个用例会比较工作目录的规范形式，导出树要放在 `/private/tmp/...` 这样的规范路径下再跑。

## Why this matters

计划 540 让 `/btw` 在终端上有了引擎的回退路径：没有面板可开时，这一行由引擎以一条系统消息回答。
但那条路径是同步的——`dispatchStreamSlashCommand` → `ExecuteSurfaceSlash` →
`ChatSession.AskSideQuestion` 会在主循环上等模型把答案写完，等待期间屏幕不刷新、Ctrl+C 也得不到
响应；而且答案只是滚进 transcript 的一行文字，看不到之前的提问，不能翻回去，也没有复制和清空。

`/btw` 的用途恰恰是"agent 正在干活的时候插一句"。所以它需要一个不阻塞主循环的面板：提问在
后台发出，transcript 在面板上方继续流式输出，答案落地后面板原地更新；可以翻看更早的问答、复制
答案、清空历史；回答进行中按 Esc 关掉面板就是撤回这条提问，面板被审批卡片挤掉时问题继续跑、
落地再打开。落地之后，终端上 `/btw 问题` 的
体验与 Claude Code 的 `/btw` 面板对齐。

## Claude Code `/btw` 面板的行为（逆向结论，本计划对齐的部分）

来源同计划 540（本机 Claude Code 2.1.322 的内嵌 JS）。

1. 面板显示当前问题、"Answering…"和答案；上方列出最多 5 条更早的提问，再往的只给条数。
2. `[`/`]`（以及 shift+方向键）在问答之间翻；`tab` 循环翻；方向键滚动；`esc` 关闭；
   `c` 复制；`x` 清空历史；`f` 把这条问答带进一个 fork。
3. **回答进行中由用户关闭面板（`esc`、回车、空格、Ctrl+C）就是撤回这条提问**：请求被中止，
   不入历史。面板不是因为用户的关闭而消失时（主对话需要这块区域、组件被卸载），问题交给
   后台继续跑；答案落地后，输入框空闲就自动重开面板，否则排一条通知等本轮结束再开。
4. `/btw` 不带参数重开最后一条（或正在回答的那条）；没有历史时显示用法；正在回答时再问一条
   不会打断，面板切到最新的一条。
5. 面板里没有 fork 过的提示语、确认对话框；关闭面板不会连带取消主对话正在跑的那一轮。

### 有意不同的部分

- **键位沿用本仓库面板的约定**，不照搬 Claude Code 的字母键：`←/→` 翻看较早/较晚的提问，
  `tab` 开关操作页，`enter` 在操作页执行高亮行，`esc` 返回/关闭，`ctrl+c` 直接关闭。本仓库的
  面板（`/status`、`/mcp`、`/processes`）全是这一套，面板里单按字母没有先例。
- **一次一个问题**（计划 540 的引擎决定）：正在回答时再问一条，得到一句"已在回答"的拒绝，
  而不是堆叠后只显示最新一条。
- **不做 `f`（fork）、不做 `x` 之外的快捷字母**：fork 需要三端共用的引擎原语，记在
  Maintenance notes。清空是操作页上的一行。
- **"关闭 = 撤回"照搬，但只有本屏问出的提问才撤得回。** `Esc` 与 `Ctrl+C` 关闭面板时，如果
  面板正在等本屏自己问的那条，请求被取消（`PanelAskSideQuestion` 返回的 cancel）。面板只是
  **收养**的提问——引擎在为别处回答、或本屏的面板被审批卡片挤掉之前问的——没有 cancel 可用，
  关闭只是关闭，答案落地后面板重开。
- **面板被挤掉之后答案落地**：composer 空闲就重开面板；另一个面板开着、或没有 viewport 时，只留
  一条系统消息（答案保留着，`/btw` 可以再读；没被保留的失败提示则整句打印，因为没有别处能再
  看到它）。被撤回的那条什么都不做。不排"本轮结束后再打开"的通知队列——那需要主循环多一套
  延后打开的状态，收益只是省一次 `/btw`。

## Current state

### 两种接管屏幕的方式

终端的本地命令有两种（见 `pkg/tui/run.go` 与 `pkg/tui/overlays.go`）：

- **模态选择器**（`rawSelector`：`Select`、`SelectRich`、`Confirm`、`Input`、`ShowInfo`……）在主
  循环的 goroutine 上自己读键。它开着的时候主循环不消费通知——流式输出的帧要等它关掉才画。
  `/btw` 要在一轮进行中使用，所以不能用它。
- **主循环拥有的面板**（`uiPanel`，`run.go:6800`）：它是 composer 状态，不是模态。键通过主循环
  自己的事件流进来，通知继续流动（上方的 transcript 继续流式输出），审批或提问需要 composer
  区域时面板让位。`/status`、`/mcp`、`/lsp`、`/processes`、`/peers` 都是这样。**本计划照这个
  做。**

`uiPanel` 现在的字段（`run.go:6800-6846`，节选）：

```go
type uiPanel struct {
	kind string // "status" | "mcp" | "lsp" | "peers" | "processes"
	tab  int    // status: 0 = Status, 1 = Usage
	// ...
	processes      []tool.ProcessInfo
	processSession processPanelSession
	processID      int
	processLog     *tool.ProcessLogView
	session        panelSession
	sessionID      string
}
```

开一个面板的样子（`openStatusPanel`，`run.go:6899`）：

```go
func openStatusPanel(state *streamState) bool {
	ps, ok := state.session.(panelSession)
	if !ok || interactiveInputPauseDepth.Load() > 0 {
		return false
	}
	rep, err := ps.PanelStatusReport(state.sessionID)
	if err != nil {
		return false
	}
	setUIPanelActive(true)
	state.panel = &uiPanel{kind: "status", status: &rep, session: ps, sessionID: state.sessionID, top: true}
	return true
}
```

`setUIPanelActive(true)` 让原始输入读取器把方向键、PageUp/PageDown、Enter、Tab 译成面板用的
hotkey，并把打字丢掉——所以面板开着时 composer 收不到字，也就不可能在面板开着时再提交一条
`/btw`。`closeUIPanel`（`run.go:6983`）把面板拆掉并把 composer 区域还给输入框。

### 键、行、绘制

- `handleUIPanelKey`（`run.go:7069`）把一个事件路由进面板：`hotkeyEscapeInterrupt` →
  `panel.back()`（false 关闭）；`hotkeyInterrupt` → 关闭；`hotkeyPanelLeft` → back（`status`
  切 tab）；`hotkeyPanelRight`/`hotkeyPanelTab`；`hotkeyOverlayUp/Down`、`hotkeyPanelPageUp/Down` →
  在 `panelSelectableRows(panel)` 上移动光标，页面没有可选行就 `renderer.ViewportScrollOverlay`；
  `hotkeyPanelAccept` → `panelAccept(panel)`。调用方（`run.go:5698` 与 `:961`）在它返回 true 时
  `drawUIPanel`，false 时 `closeUIPanel`。
- `panelSelectableRows`（`run.go:7472`）返回页面上可用光标到达的行（`panelRow{label, action,
  value}`）；`panelAccept`（`run.go:7208`）按 kind 分派。
- `buildUIPanel`（`pkg/tui/render.go:8637`）按 kind 分派到 `buildXxxPanel(b *panelBuilder, ...)`。
  `panelBuilder` 的方法：`title`、`subtitle`、`text(prefix, text, style)`、`prelaid`（已经排好
  版式、不再折行的行）、`blank`、`group`、`selectable(selected, lead, text)`、`hint`（**会转成
  小写**——owner 2026-11-22：页脚文案一律小写）。宽度：覆盖层把一行排成
  `termWidth - viewportRightPadding` 个 cell，行首的 `panelIndent` 占掉其中两个（
  `buildPeersPanel` 里的算法：`rowWidth := max(1, width-viewportRightPadding-displayLineWidth(panelIndent))`）。
- Markdown：`renderAssistantMarkdownWithWidth(raw, maxWidth, DiffThemeUnknown)` 返回渲染后的文本
  （审批覆盖层里就是这么用的，`pkg/tui/overlays.go:596`）。
- 剪贴板：`(*Renderer).writeClipboard(text)`（`pkg/tui/reducer.go:8641`），异步，带 OSC 52 回退。
- 测试夹具：`panelTestLines(panel, width, spinner)` 返回面板排好的行与 `❯` 所在的行号；
  `assertRowsFit`；`rendererFrameContents(renderer)` 返回渲染器收到的每个 block 的正文
  （`pkg/tui/run_test.go:5668`、`:8646`）。

### 通知

主循环在 `processUINotification`（`run.go:318` 起）里消费 UI 通知，面板相关的几个分支长这样
（`run.go:339`）：

```go
		case LSPStatusTickMsg:
			if state.panel != nil && state.panel.kind == "lsp" {
				state.panel.refreshLSP()
				drawUIPanel(renderer, &state)
			}
			return
```

`ChatSession.notifyUIScoped(sessionID, msg)`（`pkg/tui/chat_session.go:1810`）把一条消息排进
串行的 UI 队列，并盖上会话戳——主循环消费时按当前会话过滤（计划 522 B2）。生产者在任意
goroutine 上调用它都是安全的。`PanelAskSideQuestion` 在一个 goroutine 里等引擎回答，用
`notifyUIScoped` 把结果送回来；这就是"提问在后台、主循环不阻塞"的全部机制。

### slash 分发

`dispatchStreamSlashCommand`（`run.go:1443`）在 `switch cmd` 里先处理终端自己的命令，其余的
交给 `cmds.session.ExecuteSurfaceSlash`。一轮进行中提交的 slash 行走的是
`handleActiveRunSlash`（`run.go:6067`）→ 同一个 `dispatchStreamSlashCommand`。所以把 `btw`
加进这个 `switch`，idle 和 running 两种状态就都覆盖了。批量项目终端的只读闸门
（`batchViewerSlashGate`，`run.go:1386`）在这个 `switch` **之前**执行，`btw` 不在白名单里，
所以在批量查看器里输入 `/btw` 得到只读提示、什么都不会问——不需要改，只需要一条测试钉住。

计划 540 已经给 `ChatSession` 加了 `AskSideQuestion`（引擎回退路径用的同步端口，在它自己的
`pkg/tui/btw_fallback.go` 里）。本计划给 `ChatSession` 加面板的三个端口，放在面板自己的文件
`pkg/tui/btw_panel.go` 里——不碰 `chat_slash*.go`，那两个文件被别的计划来回重排。

### 一条会咬人的规则

终端字符串是英文硬编码（owner 2026-11-15：TUI is English-only），没有 i18n 机制；页脚提示
小写。`pkg/architecture` 的 `TestFileNamesHaveAtMostTwoUnderscores` 管文件名：
`btw_panel.go` / `btw_panel_test.go` 各一个下划线，合法。

## Commands you will need

| Purpose   | Command                  | Expected on success |
|-----------|--------------------------|---------------------|
| Env       | `export FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"` | 无输出；**永远先做这一步** |
| Format    | `gofmt -l pkg/tui` | 不打印任何文件 |
| Vet       | `go vet -tags fts5 ./pkg/tui/` | exit 0，无输出 |
| Full TUI  | `go test -tags fts5 -count=1 ./pkg/tui` | `ok`（约 4 分钟） |
| Guards    | `go test -tags fts5 -count=1 ./pkg/architecture` | `ok` |

```bash
bash -o pipefail -c "go test -tags fts5 -count=1 ./pkg/tui -run 'Btw|SideQuestion' -v | tee /tmp/forebrain-541-tests.log"
```

预期点名用例逐条 `--- PASS`、最后 `ok`，没有 `[no tests to run]`；日志在 `/tmp`，不进仓库。

## Scope

**In scope**（只改这些文件）：

- `pkg/tui/btw_panel.go`（新建）、`pkg/tui/btw_panel_test.go`（新建）
- `pkg/tui/run.go`、`pkg/tui/render.go`、`pkg/tui/notify.go`、`pkg/tui/chat_session.go`
- `plans/README.md`（状态行）

**Out of scope**（不要碰，哪怕看起来相关）：

- `pkg/tui/overlays.go`、`pkg/tui/input_events.go`——不新增 hotkey、不新增模态。面板需要的键
  （方向、Tab、Enter、Esc、Ctrl+C、PageUp/PageDown）读取器已经译好了。
- `pkg/tui/commands.go`——通知的排队与会话过滤是现成的；只有 `tuiTurnState` 的旁路结果
  暂存字段放在 `chat_session.go`。
- `pkg/turn/`、`pkg/run/`、`pkg/process/`、`pkg/gateway/`——面板只调用计划 540 给好的端口。
  面板需要而引擎没有的东西（例如多条在途）出现时，那是 STOP condition。
- 终端忙碌 30 秒的提示、`/btw` 的使用计数——Claude Code 有，这里不做（见 Maintenance notes）。
- `frontend/`、`editors/vscode/`——计划 542。

## Git workflow

- Branch: `feat/541-btw-tui-panel`（从 540 落地之后的分支切出）
- Commit message style: Conventional Commits，例如
  `feat(tui): answer /btw in a panel beside the composer`；正文按 `.gitmessage` 的
  `Why:` / `What:` / `Verification:`（只写真的跑过的命令），`git commit -s`。
- Do NOT push or open a PR unless the operator instructed it.

## Steps

### Step 1: 面板本身

`pkg/tui/btw_panel.go` 是面板的状态、打开/落地的规则、键的行为和绘制，集中在一个文件里。

<!-- BEGIN FILE pkg/tui/btw_panel.go -->
```golang
// The /btw panel (plan 541): a side question asked beside the conversation,
// answered in the composer area while the transcript keeps streaming above it.
// The engine keeps the conversation's side questions (plan 540); this file is
// the terminal's drawing of them and the keys that move through them.
package tui

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// btwPanelTick is how often the panel repaints while an answer is on its way:
// enough for the spinner to move, few enough to cost nothing.
const btwPanelTick = 120 * time.Millisecond

// btwPanelEarlier is how many earlier questions the panel lists above the one
// on screen; the rest are counted.
const btwPanelEarlier = 5

// btwNoticeTombstones bounds the already-drained ids awaiting a late queued
// outcome, matching the engine's 20-exchange in-memory history bound.
const btwNoticeTombstones = 20

// btwRequestSeq gives each question asked by this process a distinct local id;
// it is correlation state, not a session or engine identifier.
var btwRequestSeq atomic.Uint64

// The panel's two pages: the answer, and the rows that act on it.
const (
	btwPageAnswer  = "answer"
	btwPageActions = "actions"
)

// The /btw panel's rows: copy the answer on screen, clear the conversation's
// side questions, and the way back to the answer.
const (
	panelBtwCopy  panelRowAction = "btw-copy"
	panelBtwClear panelRowAction = "btw-clear"
	panelBtwBack  panelRowAction = "btw-back"
)

// btwPanelSession is what a session must expose for the /btw panel: the
// engine's three side-question calls. The read and the clear return at once;
// the question is answered off the main loop and reports back as
// SideQuestionMsg, with SideQuestionTickMsg between while it is being
// answered. Nothing here blocks the main loop.
type btwPanelSession interface {
	PanelSideQuestions(sessionID string) turn.SideQuestionSnapshot
	PanelClearSideQuestions(sessionID string)
	PanelAckSideQuestionNotice(sessionID, outcomeID string) (alreadyDisplayed bool)
	PanelTakeSideQuestionNotices(sessionID string) []turn.SideQuestionOutcome
	// PanelAskSideQuestion asks one side question off the main loop. Its local
	// request id correlates ticks and the outcome even when two successive
	// questions have the same text; cancel withdraws only this request.
	PanelAskSideQuestion(ctx context.Context, sessionID, question string) (requestID string, cancel func())
}

// btwEntry is one question the panel can show.
type btwEntry struct {
	question string
	// id is the engine's in-flight/outcome id when it is known (an adopted
	// question); requestID is this ChatSession's local correlation id.
	id        string
	requestID string
	// answer is the kept answer, or — when notice is set — a sentence about the
	// answer: why the request failed, or that the model asked for a tool.
	answer string
	// pending: the engine is still answering it.
	pending bool
	notice  bool
}

// btwPanelState is the /btw panel's own state.
type btwPanelState struct {
	session   btwPanelSession
	sessionID string
	// exchanges are the conversation's kept side questions, oldest first, as
	// the engine last answered.
	exchanges []turn.SideExchange
	// live is the question that is on screen ahead of the kept ones: the one
	// just asked, or one the engine did not keep. Nil once it is kept.
	live *btwEntry
	// view is the entry on screen, as an index into entries.
	view int
	// notice is one line under the content: a copy's confirmation, a clear's.
	notice string
	// cancel withdraws the question this screen asked, while it is still
	// being answered. Nil for a question adopted from the engine's record —
	// one another screen left, or this one before its panel was replaced:
	// that one is not this panel's to take back, and closing only closes.
	cancel func()
}

// cancelPending withdraws the question on screen while it is still being
// answered and this screen asked it. The engine settles it as cancelled and
// nothing is kept; how it settled still arrives as SideQuestionMsg.
func (st *btwPanelState) cancelPending() {
	if st == nil || st.cancel == nil || st.live == nil || !st.live.pending {
		return
	}
	cancel := st.cancel
	st.cancel = nil
	cancel()
}

// entries is what the panel can show, newest first: the live question, then
// the kept ones.
func (st *btwPanelState) entries() []btwEntry {
	if st == nil {
		return nil
	}
	out := make([]btwEntry, 0, len(st.exchanges)+1)
	if st.live != nil {
		out = append(out, *st.live)
	}
	for i := len(st.exchanges) - 1; i >= 0; i-- {
		out = append(out, btwEntry{question: st.exchanges[i].Question, answer: st.exchanges[i].Answer})
	}
	return out
}

// current is the entry on screen, when there is one.
func (st *btwPanelState) current() (btwEntry, bool) {
	entries := st.entries()
	if st == nil || st.view < 0 || st.view >= len(entries) {
		return btwEntry{}, false
	}
	return entries[st.view], true
}

// step moves the view by delta entries — positive is an earlier question,
// negative a later one — and stays in range. A moved view drops the notice.
func (st *btwPanelState) step(panel *uiPanel, delta int) {
	if st == nil || panel == nil {
		return
	}
	n := len(st.entries())
	if n == 0 {
		st.view = 0
		return
	}
	next := clampInt(st.view+delta, 0, n-1)
	if next != st.view {
		panel.top = true
		panel.cursor = 0
	}
	st.view = next
	st.notice = ""
}

// toggleActions moves between the answer page and the rows that act on it.
func (st *btwPanelState) toggleActions(panel *uiPanel) {
	if st == nil || panel == nil {
		return
	}
	if panel.page == btwPageActions {
		panel.page = btwPageAnswer
		st.notice = ""
	} else {
		panel.page = btwPageActions
	}
	panel.cursor = 0
	panel.top = true
}

// accepts reports whether an outcome belongs to the pending entry. Engine ids
// cover adopted questions; the surface's request id covers one asked here.
// Question text is deliberately not an identity.
func (st *btwPanelState) accepts(requestID string, out turn.SideQuestionOutcome) bool {
	if st == nil || st.live == nil || !st.live.pending {
		return false
	}
	if st.live.id != "" && out.ID != "" && st.live.id == out.ID {
		return true
	}
	return requestID != "" && st.live.requestID == requestID
}

// settle records how the engine settled the live question. The engine records
// a kept answer before reporting it, so the snapshot is the one source of the
// exchange list: identical question/answer pairs are separate exchanges, not
// duplicates to be reconciled by text.
func (st *btwPanelState) settle(requestID string, out turn.SideQuestionOutcome) bool {
	if !st.accepts(requestID, out) {
		return false
	}
	st.cancel = nil
	if out.Kept {
		st.exchanges = append([]turn.SideExchange(nil), st.session.PanelSideQuestions(st.sessionID).Exchanges...)
		st.live = nil
		st.view = 0
		return true
	}
	answer := out.Response
	if answer == "" {
		answer = "The side question was cancelled."
	}
	st.live = &btwEntry{id: out.ID, requestID: requestID, question: out.Question, answer: answer, notice: out.Status != turn.SideQuestionAnswered}
	st.view = 0
	return true
}

// openBtwPanel opens the /btw panel. With a question it starts asking it;
// with none it reopens the conversation's side questions — the one still
// being answered, or the last one kept. reply is a sentence to print instead
// of opening: the usage when there is nothing to show, a refusal when a
// question is already being answered. opened says the panel is on screen.
//
// It does not open while a modal owns the input, and does nothing at all
// when no viewport is on screen: the caller lets the engine answer in text.
func openBtwPanel(ctx context.Context, renderer *Renderer, state *streamState, ps btwPanelSession, question string) (opened bool, reply string) {
	if state == nil || renderer == nil {
		return false, ""
	}
	// An unkept outcome delivered while another conversation was on screen is
	// retained by ChatSession. Reading /btw is the acknowledgement that prints
	// and drains it; a kept answer needs no slot because it is in the snapshot.
	for _, out := range ps.PanelTakeSideQuestionNotices(state.sessionID) {
		renderer.RenderFrame(Frame{Kind: FrameSystem, Title: "btw", Content: sideQuestionLandedLine(out), Final: true})
	}
	if !renderer.viewportMode || interactiveInputPauseDepth.Load() > 0 {
		return false, ""
	}
	snap := ps.PanelSideQuestions(state.sessionID)
	st := &btwPanelState{session: ps, sessionID: state.sessionID, exchanges: append([]turn.SideExchange(nil), snap.Exchanges...)}
	switch {
	case question != "":
		if snap.InFlight != nil {
			return false, turn.SideQuestionBusyReply
		}
		st.live = &btwEntry{question: question, pending: true}
	case snap.InFlight != nil:
		// The question that was left to finish on its own.
		st.live = &btwEntry{id: snap.InFlight.ID, question: snap.InFlight.Question, pending: true}
	case len(snap.Exchanges) > 0:
	default:
		return false, turn.SideQuestionUsage
	}
	setUIPanelActive(true)
	state.panel = &uiPanel{kind: "btw", btw: st, sessionID: state.sessionID, page: btwPageAnswer, top: true}
	drawUIPanel(renderer, state)
	if question != "" {
		st.live.requestID, st.cancel = ps.PanelAskSideQuestion(ctx, state.sessionID, question)
	}
	return true, ""
}

// openBtwPanelFromSlash is the /btw line of the slash dispatcher: the text
// after the command is the question, its inner spacing kept. A session with
// no /btw panel, or a screen that cannot show one, answers false with no
// reply, and the line goes on to the engine.
func openBtwPanelFromSlash(ctx context.Context, renderer *Renderer, state *streamState, line string, toks []string) (opened bool, reply string) {
	if state == nil {
		return false, ""
	}
	ps, ok := state.session.(btwPanelSession)
	if !ok {
		return false, ""
	}
	question := ""
	if len(toks) > 0 && strings.HasPrefix(line, toks[0]) {
		question = strings.TrimSpace(line[len(toks[0]):])
	}
	return openBtwPanel(ctx, renderer, state, ps, question)
}

// btwComposerIdle reports whether reopening a panel would steal work rather
// than present an answer. A panel owns the keyboard and the idle loop defers
// run adoption, continuations and peer turns while one is open, so an empty
// draft alone is not enough: those pending tasks must be clear too. An already
// attached foreground run is safe — the panel is designed to sit above it.
func btwComposerIdle(state *streamState) bool {
	if state == nil || state.panel != nil || state.blockingSlashDepth > 0 || interactiveInputPauseDepth.Load() > 0 ||
		state.agentRosterFocused || state.restoredQueuedSubmissionActive ||
		strings.TrimSpace(state.composer.Text) != "" || strings.TrimSpace(state.composer.DraftText) != "" ||
		len(state.composer.Attachments) > 0 || len(state.composer.PendingPastes) > 0 ||
		state.autoContinueDue != nil || state.autoContinueFor("") != nil || len(state.peerDue) > 0 {
		return false
	}
	if _, waiting := state.nextHeldPeer(); waiting {
		return false
	}
	if state.activeForeground == nil {
		if waiter, ok := state.session.(attachedRunWaiter); ok {
			if _, live := waiter.LiveRunFor(state.sessionID); live {
				return false
			}
		}
	}
	return true
}

// applySideQuestionOutcomeForRequest is what the main loop does when a side
// question lands. Only the matching pending entry settles. An older kept
// outcome may refresh the snapshot behind a newer pending entry, but it never
// closes that entry or gets mistaken for it by question text.
func applySideQuestionOutcomeForRequest(renderer *Renderer, state *streamState, requestID string, out turn.SideQuestionOutcome) {
	if state == nil || renderer == nil {
		return
	}
	ps, _ := state.session.(btwPanelSession)
	if ps != nil && ps.PanelAckSideQuestionNotice(state.sessionID, out.ID) {
		// The person already drained this outcome through /btw before its
		// queued SideQuestionMsg arrived: do not display it a second time.
		return
	}
	if panel := state.panel; panel != nil && panel.kind == "btw" && panel.btw != nil {
		if panel.btw.settle(requestID, out) {
			panel.top = true
			panel.cursor = 0
			drawUIPanel(renderer, state)
			return
		}
		if out.Kept && ps != nil {
			panel.btw.exchanges = append([]turn.SideExchange(nil), ps.PanelSideQuestions(state.sessionID).Exchanges...)
			drawUIPanel(renderer, state)
		}
	}
	// A withdrawn question was taken back by its own panel. It neither reopens
	// nor interrupts whatever question or panel followed it.
	if out.Status == turn.SideQuestionCancelled {
		return
	}
	if state.panel == nil && renderer.viewportMode && btwComposerIdle(state) && ps != nil {
		snap := ps.PanelSideQuestions(state.sessionID)
		if snap.InFlight != nil {
			// A newer question is already running. The late outcome gets its
			// system line, never a live entry that would hide the new question.
			renderer.RenderFrame(Frame{Kind: FrameSystem, Title: "btw", Content: sideQuestionLandedLine(out), Final: true})
			return
		}
		st := &btwPanelState{session: ps, sessionID: state.sessionID, exchanges: append([]turn.SideExchange(nil), snap.Exchanges...)}
		if !out.Kept {
			st.live = &btwEntry{id: out.ID, requestID: requestID, question: out.Question,
				answer: out.Response, notice: out.Status != turn.SideQuestionAnswered}
		}
		setUIPanelActive(true)
		state.panel = &uiPanel{kind: "btw", btw: st, sessionID: state.sessionID, page: btwPageAnswer, top: true}
		drawUIPanel(renderer, state)
		return
	}
	renderer.RenderFrame(Frame{Kind: FrameSystem, Title: "btw", Content: sideQuestionLandedLine(out), Final: true})
}

// sideQuestionLandedLine is the one line a landed question leaves when no
// panel can show it: the answer is kept, so /btw reads it; an answer that was
// not kept is printed in full, or there would be nowhere to read it again.
func sideQuestionLandedLine(out turn.SideQuestionOutcome) string {
	if out.Kept {
		return "Side question answered. Run /btw to read it."
	}
	if out.Response == "" {
		return "The side question was cancelled."
	}
	return "/btw " + out.Question + "\n\n" + out.Response
}

// btwPanelRows is the panel's cursor-addressable rows: none on the answer
// page, where the arrows scroll the answer; on the actions page, a copy when
// there is an answer to copy, a clear when something is kept, and the way back.
func btwPanelRows(panel *uiPanel) []panelRow {
	if panel == nil || panel.page != btwPageActions || panel.btw == nil {
		return nil
	}
	rows := []panelRow{{label: "Back to the answer", action: panelBtwBack}}
	if cur, ok := panel.btw.current(); ok && cur.answer != "" && !cur.pending {
		rows = append([]panelRow{{label: "Copy the answer", action: panelBtwCopy}}, rows...)
	}
	if len(panel.btw.exchanges) > 0 {
		rows = append(rows[:len(rows)-1], panelRow{label: "Clear the side questions", action: panelBtwClear}, rows[len(rows)-1])
	}
	return rows
}

// panelAcceptBtw runs Enter on the /btw panel: the answer page opens the
// actions, and the actions page runs the highlighted row and returns to the
// answer. Copy puts the answer on the clipboard the way a selection's Ctrl+C
// does; clear drops what the conversation kept and leaves a question still
// being answered alone.
func panelAcceptBtw(renderer *Renderer, panel *uiPanel) {
	if panel == nil || panel.btw == nil {
		return
	}
	st := panel.btw
	if panel.page != btwPageActions {
		st.toggleActions(panel)
		return
	}
	rows := btwPanelRows(panel)
	if panel.cursor >= 0 && panel.cursor < len(rows) {
		switch rows[panel.cursor].action {
		case panelBtwCopy:
			if cur, ok := st.current(); ok && renderer != nil {
				renderer.writeClipboard(cur.answer)
				st.notice = "Copied to clipboard"
			}
		case panelBtwClear:
			st.session.PanelClearSideQuestions(st.sessionID)
			st.exchanges = nil
			st.view = 0
			st.notice = "Side questions cleared"
		case panelBtwBack:
			st.notice = ""
		}
	}
	if st.view >= len(st.entries()) {
		st.view = 0
	}
	panel.page = btwPageAnswer
	panel.cursor = 0
	panel.top = true
}

// btwBack is Esc on the /btw panel: the actions page returns to the answer;
// the answer page closes, and a question still being answered is withdrawn —
// closing the panel is taking the question back. A question the panel only
// adopted (nil cancel) keeps running: the panel reopens on it when it lands.
func (panel *uiPanel) btwBack() bool {
	if panel.btw == nil {
		return false
	}
	if panel.page != btwPageActions {
		panel.btw.cancelPending()
		return false
	}
	panel.btw.toggleActions(panel)
	return true
}

// buildBtwPanel is the /btw panel: the earlier questions above the one on
// screen (five at most, the rest counted), that question, its answer — the
// spinner while it is being answered — and on the actions page the rows that
// act on it.
func buildBtwPanel(b *panelBuilder, panel *uiPanel, spinner string, width int) {
	b.title("Side question")
	st := panel.btw
	if st == nil {
		b.text(panelIndent, "Nothing to show", nil)
		b.hint("Esc to close")
		return
	}
	entries := st.entries()
	if st.view >= len(entries) {
		st.view = 0
	}
	cur, ok := st.current()
	if st.view > 0 {
		b.subtitle(fmt.Sprintf("(%d newer)", st.view))
	}
	start := st.view + 1
	if rest := len(entries) - btwPanelEarlier - start; rest > 0 {
		b.subtitle(fmt.Sprintf("(+%d earlier)", rest))
	}
	for i := start; i < len(entries) && i < start+btwPanelEarlier; i++ {
		b.text(panelIndent, "/btw "+entries[i].question, &panelHintStyle)
	}
	b.blank()
	if !ok {
		b.text(panelIndent, "Nothing to show", nil)
	} else {
		b.text(panelIndent, "/btw "+cur.question, &panelTitleStyle)
		b.blank()
		switch {
		case cur.pending:
			b.text(panelIndent, spinner+" Answering…", &panelAccentStyle)
		case cur.notice:
			b.text(panelIndent, cur.answer, &panelWarnStyle)
		default:
			// The overlay lays a row out in termWidth - viewportRightPadding
			// cells and the row's lead takes panelIndent of them.
			rowWidth := max(1, width-viewportRightPadding-displayLineWidth(panelIndent))
			for _, line := range btwAnswerLines(cur.answer, rowWidth) {
				b.prelaid(panelIndent, line)
			}
		}
	}
	if st.notice != "" {
		b.blank()
		b.text(panelIndent, st.notice, &panelHintStyle)
	}
	if panel.page == btwPageActions {
		b.group("Actions")
		for i, row := range btwPanelRows(panel) {
			b.selectable(i == panel.cursor, "", row.label)
		}
		b.hint("↑/↓ to navigate Enter to run Esc to go back")
		return
	}
	hint := "Esc to close"
	if len(entries) > 1 {
		hint += " ←/→ earlier/later"
	}
	if ok && cur.answer != "" && !cur.pending && !cur.notice {
		hint += " Enter for actions PgUp/PgDn to scroll"
	}
	b.hint(hint)
}

// btwAnswerLines is the answer as the transcript would draw it — markdown
// rendered at the panel's width — one row per line and no blank row at
// either end. A row that still runs past the width is kept as it is: the
// layout cuts it.
func btwAnswerLines(answer string, width int) []string {
	if width < 1 {
		width = 1
	}
	text := renderAssistantMarkdownWithWidth(answer, width, DiffThemeUnknown)
	if strings.TrimSpace(text) == "" {
		text = answer
	}
	lines := strings.Split(text, "\n")
	start, end := 0, len(lines)
	for start < end && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	for end > start && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	if start >= end {
		return []string{""}
	}
	return lines[start:end]
}

// ---- The session's three panel ports ----
//
// They are methods on ChatSession in this file on purpose: the slash command
// files beside them are reorganized often (plan 535 split their tests), and a
// port that belongs to the panel should not have to follow.

// PanelSideQuestions is the /btw panel's read of the engine's record.
func (s *ChatSession) PanelSideQuestions(sessionID string) turn.SideQuestionSnapshot {
	if s == nil || s.Core == nil {
		return turn.SideQuestionSnapshot{}
	}
	return s.Core.SideQuestions(sessionID)
}

// PanelClearSideQuestions drops what the conversation kept.
func (s *ChatSession) PanelClearSideQuestions(sessionID string) {
	if s == nil || s.Core == nil {
		return
	}
	s.Core.ClearSideQuestions(sessionID)
}

// PanelAckSideQuestionNotice removes an unkept outcome after the current
// conversation has displayed it. A scoped notification filtered out because
// the reader switched sessions never reaches this acknowledgement.
func (s *ChatSession) PanelAckSideQuestionNotice(sessionID, outcomeID string) bool {
	st := s.peekTUISessionState(sessionID)
	if st == nil || outcomeID == "" {
		return false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	for i, id := range st.sideQuestionNoticeDrained {
		if id == outcomeID {
			st.sideQuestionNoticeDrained = append(st.sideQuestionNoticeDrained[:i], st.sideQuestionNoticeDrained[i+1:]...)
			return true
		}
	}
	for i := range st.sideQuestionNotices {
		if st.sideQuestionNotices[i].ID == outcomeID {
			st.sideQuestionNotices = append(st.sideQuestionNotices[:i], st.sideQuestionNotices[i+1:]...)
			return false
		}
	}
	return false
}

// PanelTakeSideQuestionNotices returns and clears the unkept outcomes whose
// session is being read again. They are printed in full; failures, synthetic
// notices and cut-off text otherwise have no engine history to be recovered.
func (s *ChatSession) PanelTakeSideQuestionNotices(sessionID string) []turn.SideQuestionOutcome {
	st := s.peekTUISessionState(sessionID)
	if st == nil {
		return nil
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	out := append([]turn.SideQuestionOutcome(nil), st.sideQuestionNotices...)
	for _, outcome := range st.sideQuestionNotices {
		if outcome.ID != "" {
			st.sideQuestionNoticeDrained = append(st.sideQuestionNoticeDrained, outcome.ID)
		}
	}
	if len(st.sideQuestionNoticeDrained) > btwNoticeTombstones {
		st.sideQuestionNoticeDrained = append([]string(nil), st.sideQuestionNoticeDrained[len(st.sideQuestionNoticeDrained)-btwNoticeTombstones:]...)
	}
	st.sideQuestionNotices = nil
	return out
}

// PanelAskSideQuestion asks one side question off the main loop and returns
// this surface's request id and what withdraws it. Unkept outcomes are first
// retained on their own tuiTurnState, then announced; if the session filter
// drops that announcement, a later /btw still prints the retained outcome.
func (s *ChatSession) PanelAskSideQuestion(ctx context.Context, sessionID, question string) (string, func()) {
	requestID := fmt.Sprintf("btw-%d", btwRequestSeq.Add(1))
	sid := strings.TrimSpace(sessionID)
	if s == nil || s.Core == nil {
		if s != nil {
			s.notifyUIScoped(sid, SideQuestionMsg{RequestID: requestID, Outcome: turn.SideQuestionOutcome{
				ID: requestID, Status: turn.SideQuestionFailed, Question: question, Response: turn.SideQuestionNoService,
			}})
		}
		return requestID, func() {}
	}
	core := s.Core
	askCtx, cancel := context.WithCancel(ctx)
	go func() {
		defer cancel()
		done := make(chan turn.SideQuestionOutcome, 1)
		go func() { done <- core.AskSideQuestion(askCtx, sid, question) }()
		ticker := time.NewTicker(btwPanelTick)
		defer ticker.Stop()
		for {
			select {
			case out := <-done:
				if out.ID == "" {
					// Busy and pre-board failures have no engine id. The local
					// request id still gives ack/drain exactly one identity.
					out.ID = requestID
				}
				if !out.Kept && out.Status != turn.SideQuestionCancelled {
					st := s.tuiTurnStateFor(sid)
					st.mu.Lock()
					st.sideQuestionNotices = append(st.sideQuestionNotices, out)
					st.mu.Unlock()
				}
				s.notifyUIScoped(sid, SideQuestionMsg{RequestID: requestID, Outcome: out})
				return
			case <-ticker.C:
				s.notifyUIScoped(sid, SideQuestionTickMsg{RequestID: requestID})
			}
		}
	}()
	return requestID, cancel
}
```
<!-- END FILE pkg/tui/btw_panel.go -->

几个要点，review 时对照：

- `btwPanelState` 持有会话自己的一份 `exchanges`（引擎记录的拷贝，最旧在前）和一个 `live`
  条目（刚问的、或引擎没有保留的那条）。`entries()` 把它们排成"最新在前"。
- `openBtwPanel` 在三种情况下**不开**：没有 viewport、有模态占着输入、session 没有面板端口。
  前两种由调用方让这一行落到引擎的文本回退（计划 540）；第三种由
  `openBtwPanelFromSlash` 返回 false。带问题时如果引擎已有一条在途，返回 busy 句。
- `accepts` 只认引擎 ID 或本屏 request ID；`settle` 在 kept outcome 到达时重读快照，**不按
  question/answer 文本去重**（同文问答是合法的两条）。cut-off 的 `answered && !kept` 仍走答案渲染。
- `applySideQuestionOutcomeForRequest` 三个分支：匹配的面板 → 原地更新；面板关着且
  `btwComposerIdle` → 重开；其余 → 一条系统消息。旧 outcome 不会结掉新提问；撤回不重开、不留行。
- `btwPanelState.cancel` 是本屏问出的那条提问的 cancel；`cancelPending` 只在提问仍在回答中
  且 cancel 还没花掉时调用它一次。`btwBack` 在答案页关闭面板前调用它，`Ctrl+C` 那条键也是。
- 答案用 `renderAssistantMarkdownWithWidth` 在面板行的宽度上渲染，每行 `prelaid`；页脚提示
  经 `b.hint` 转小写。
- 文件末尾是 `ChatSession` 的五个面板端口（读、清、ack、take、ask）。它们放在面板自己的
  文件里，不往 `chat_slash.go` 里加：那个文件和
  它的测试正被别的计划重排（计划 535 刚拆过）。`PanelAskSideQuestion` 开一个 goroutine 等引擎
  回答，等待期间每 `btwPanelTick` 发一条 `SideQuestionTickMsg`（让开着的面板重画转圈），结果
  作为 `SideQuestionMsg` 送回；提问跑在 `ctx` 之下的一个自己的 context 上——返回的 cancel 撤回
  这条提问，slash 分发器的 `ctx` 结束（终端退出）也撤回它。它自己不阻塞。

**Verify**:

```bash
gofmt -l pkg/tui        # 这一步会报其它文件里未使用的符号之前先编译失败——先只跑 gofmt
```

这一步单独编译不过（`SideQuestionMsg`、`SideQuestionTickMsg` 还没有定义，`uiPanel` 还没有
`btw` 字段），`go build` 要等 Step 3。只确认 `gofmt -l pkg/tui/btw_panel.go` 不打印任何文件。

### Step 2: 两条通知消息

`pkg/tui/notify.go`，放在 `LSPStatusTickMsg` 之后：

<!-- BEGIN EDIT messages pkg/tui/notify.go -->
**Find**（在 `pkg/tui/notify.go` 中恰好出现一次）：

```golang
// LSPStatusTickMsg tells the main loop a language server's snapshot changed
// while the /lsp panel is open, so the panel repaints in place.
type LSPStatusTickMsg struct{}
```

**Replace with**：

```golang
// LSPStatusTickMsg tells the main loop a language server's snapshot changed
// while the /lsp panel is open, so the panel repaints in place.
type LSPStatusTickMsg struct{}

// SideQuestionMsg tells the main loop a side question (/btw) landed: how the
// engine settled it (plan 541). The panel showing that question takes the
// answer; a closed panel reopens on it when the composer is free.
type SideQuestionMsg struct {
	// RequestID is this ChatSession's identity for the request. It is not the
	// question text: two successive questions may be identical.
	RequestID string
	Outcome   turn.SideQuestionOutcome
}

// SideQuestionTickMsg tells the main loop a side question is still being
// answered, so an open /btw panel repaints its spinner.
type SideQuestionTickMsg struct {
	RequestID string
}
```
<!-- END EDIT messages -->

未保留结果按会话暂存在现有的 `tuiTurnState`（不是单槽、不是全局 map）：

<!-- BEGIN EDIT notice-state pkg/tui/chat_session.go -->
**Find**（在 `pkg/tui/chat_session.go` 中恰好出现一次）：

```golang
	// turnRunID is the run id the engine assigned to this conversation's
	// latest turn. noteTUIRunID records it before any tool or usage event for
	// that run reaches the surface; the canonical records this surface files
	// itself read it to name the run that produced them. It is NOT cleared at
	// the turn boundary: the final delivered-steer drain runs after the
	// dispatch returned and still belongs to that run. releaseTUIRunID
	// compare-and-deletes it once that drain has finished.
	turnRunID string
}
```

**Replace with**：

```golang
	// turnRunID is the run id the engine assigned to this conversation's
	// latest turn. noteTUIRunID records it before any tool or usage event for
	// that run reaches the surface; the canonical records this surface files
	// itself read it to name the run that produced them. It is NOT cleared at
	// the turn boundary: the final delivered-steer drain runs after the
	// dispatch returned and still belongs to that run. releaseTUIRunID
	// compare-and-deletes it once that drain has finished.
	turnRunID string

	// sideQuestionNotices are unkept /btw outcomes not yet displayed in this
	// conversation. Unlike turn-scoped fields they survive the turn and an
	// offscreen session switch until applySideQuestionOutcomeForRequest acks
	// them or openBtwPanel drains them (plan 541).
	sideQuestionNotices []turn.SideQuestionOutcome
	// sideQuestionNoticeDrained is the bounded tombstone list for outcomes
	// drained through /btw before their queued SideQuestionMsg arrives.
	sideQuestionNoticeDrained []string
}
```
<!-- END EDIT notice-state -->

**Verify**: `gofmt -l pkg/tui/notify.go pkg/tui/chat_session.go` → 不打印任何文件。

### Step 3: 接进主循环（`pkg/tui/run.go`）

保留计划 540 的 idle 与 active-run 可取消入口，但让面板先尝试；只有面板打不开
（`opened=false` 且 `reply=""`）才启动后台文本回退。批量只读闸门仍在面板之前：

<!-- BEGIN EDIT panel-first-cancelable pkg/tui/run.go -->
**Find**（在 `pkg/tui/run.go` 中恰好出现一次）：

```golang
	// /compact and the plan-540 text fallback for /btw run on this dispatcher,
	// so the viewer's gate is asked here too rather than only in the shared one.
	// Plan 541 makes this path panel-first before using the same fallback.
	if handled, fallsThrough := batchViewerSlashGate(renderer, state, cmd); handled || fallsThrough {
		return handled, false, ComposerSubmission{}, false
	}

	opCtx, cancel := context.WithCancel(ctx)
```

**Replace with**：

```golang
	// /compact and the plan-540 text fallback for /btw run on this dispatcher,
	// so the viewer's gate is asked here too rather than only in the shared one.
	if handled, fallsThrough := batchViewerSlashGate(renderer, state, cmd); handled || fallsThrough {
		return handled, false, ComposerSubmission{}, false
	}
	if cmd == "btw" {
		// Plan 541 is panel-first on both the idle and active-run entries. If
		// no panel can open, keep plan 540's responsive text fallback below.
		if opened, reply := openBtwPanelFromSlash(ctx, renderer, state, line, fields); opened || reply != "" {
			if reply != "" {
				renderer.RenderFrame(Frame{Kind: FrameSystem, Title: cmd, Content: reply, Final: true})
			}
			return true, false, ComposerSubmission{}, false
		}
	}

	state.blockingSlashDepth++
	defer func() { state.blockingSlashDepth-- }()
	opCtx, cancel := context.WithCancel(ctx)
```
<!-- END EDIT panel-first-cancelable -->

面板字段：

<!-- BEGIN EDIT panel-field pkg/tui/run.go -->
**Find**（在 `pkg/tui/run.go` 中恰好出现一次）：

```golang
	processLog     *tool.ProcessLogView
	session        panelSession
	sessionID      string
}
```

**Replace with**：

```golang
	processLog     *tool.ProcessLogView
	// btw is the /btw panel's own state (plan 541); nil on every other panel.
	btw       *btwPanelState
	session   panelSession
	sessionID string
}
```
<!-- END EDIT panel-field -->

<!-- BEGIN EDIT blocking-slash-state pkg/tui/run.go -->
**Find**（在 `pkg/tui/run.go` 中恰好出现一次）：

```golang
	// panel is the interactive slash panel (/status, /mcp) owned by this
	// loop. It is composer state, not a modal: keys arrive through the same
	// event stream, notifications keep flowing, and the transcript keeps
	// streaming above it.
	panel *uiPanel
```

**Replace with**：

```golang
	// panel is the interactive slash panel (/status, /mcp) owned by this
	// loop. It is composer state, not a modal: keys arrive through the same
	// event stream, notifications keep flowing, and the transcript keeps
	// streaming above it.
	panel *uiPanel
	// blockingSlashDepth is non-zero while /compact or a /btw text fallback
	// owns the alternate input loop. An outcome arriving there must not open a
	// panel whose keys that loop does not route (plan 541).
	blockingSlashDepth int
```
<!-- END EDIT blocking-slash-state -->

slash 分发——放在 `case "connect":` 之前：

<!-- BEGIN EDIT dispatch-case pkg/tui/run.go -->
**Find**（在 `pkg/tui/run.go` 中恰好出现一次）：

```golang
	case "connect":
		_ = cmds.handleConnect(ctx, state.sessionID)
```

**Replace with**：

```golang
	case "btw":
		// /btw is the terminal's side-question panel (plan 541): asked beside
		// the conversation and answered in the composer area, never sent to
		// the model — while a turn runs too, since an active run's slash line
		// goes through this dispatcher. With no panel to open (no viewport, a
		// session without the panel, or a modal owning the input) the line
		// falls through to the engine's text answer (plan 540).
		if opened, reply := openBtwPanelFromSlash(ctx, renderer, state, line, toks); opened || reply != "" {
			if reply != "" {
				renderer.RenderFrame(Frame{Kind: FrameSystem, Title: cmd, Content: reply, Final: true})
			}
			return true, false, ComposerSubmission{}, false
		}
	case "connect":
		_ = cmds.handleConnect(ctx, state.sessionID)
```
<!-- END EDIT dispatch-case -->

键位：方向键在 `/btw` 面板上是翻看，Enter 走面板自己的执行：

<!-- BEGIN EDIT keys-older pkg/tui/run.go -->
**Find**（在 `pkg/tui/run.go` 中恰好出现一次）：

```golang
	case hotkeyPanelLeft:
		if panel.kind == "status" {
			panel.switchTab()
			return true
		}
		panel.back()
		return true
	case hotkeyPanelRight, hotkeyPanelTab:
		if panel.kind == "status" {
			panel.switchTab()
		}
		return true
```

**Replace with**：

```golang
	case hotkeyPanelLeft:
		if panel.kind == "btw" {
			// ← is the earlier question (plan 541).
			panel.btw.step(panel, 1)
			return true
		}
		if panel.kind == "status" {
			panel.switchTab()
			return true
		}
		panel.back()
		return true
	case hotkeyPanelRight, hotkeyPanelTab:
		if panel.kind == "btw" {
			if ev.hotkey == hotkeyPanelTab {
				panel.btw.toggleActions(panel)
			} else {
				// → is the later question.
				panel.btw.step(panel, -1)
			}
			return true
		}
		if panel.kind == "status" {
			panel.switchTab()
		}
		return true
```
<!-- END EDIT keys-older -->

<!-- BEGIN EDIT keys-accept pkg/tui/run.go -->
**Find**（在 `pkg/tui/run.go` 中恰好出现一次）：

```golang
	case hotkeyPanelAccept:
		panelAccept(panel)
		return true
	}
	return true
}
```

**Replace with**：

```golang
	case hotkeyPanelAccept:
		if panel.kind == "btw" {
			panelAcceptBtw(renderer, panel)
			return true
		}
		panelAccept(panel)
		return true
	}
	return true
}
```
<!-- END EDIT keys-accept -->

Ctrl+C——和 Esc 一样，关闭面板时撤回本屏正在等的那条：

<!-- BEGIN EDIT keys-interrupt pkg/tui/run.go -->
**Find**（在 `pkg/tui/run.go` 中恰好出现一次）：

```golang
	case hotkeyInterrupt:
		// Ctrl+C closes outright from any depth.
		return false
```

**Replace with**：

```golang
	case hotkeyInterrupt:
		// Ctrl+C closes outright from any depth. On the /btw panel that takes
		// back a question still being answered (plan 541), as Esc does.
		if panel.kind == "btw" && panel.btw != nil {
			panel.btw.cancelPending()
		}
		return false
```
<!-- END EDIT keys-interrupt -->

Esc：

<!-- BEGIN EDIT back pkg/tui/run.go -->
**Find**（在 `pkg/tui/run.go` 中恰好出现一次）：

```golang
func (panel *uiPanel) back() bool {
	if panel.kind == "processes" {
```

**Replace with**：

```golang
func (panel *uiPanel) back() bool {
	if panel.kind == "btw" {
		return panel.btwBack()
	}
	if panel.kind == "processes" {
```
<!-- END EDIT back -->

通知：

<!-- BEGIN EDIT notifications pkg/tui/run.go -->
**Find**（在 `pkg/tui/run.go` 中恰好出现一次）：

```golang
		case LSPStatusTickMsg:
			if state.panel != nil && state.panel.kind == "lsp" {
				state.panel.refreshLSP()
				drawUIPanel(renderer, &state)
			}
			return
```

**Replace with**：

```golang
		case LSPStatusTickMsg:
			if state.panel != nil && state.panel.kind == "lsp" {
				state.panel.refreshLSP()
				drawUIPanel(renderer, &state)
			}
			return
		case SideQuestionMsg:
			applySideQuestionOutcomeForRequest(renderer, &state, msg.RequestID, msg.Outcome)
			return
		case SideQuestionTickMsg:
			// A tick only repaints a spinner; it cannot settle or reopen anything.
			// An adopted request has no local requestID, so ticks are deliberately
			// not an ownership check (the outcome is).
			if panel := state.panel; panel != nil && panel.kind == "btw" && panel.btw != nil && panel.btw.live != nil && panel.btw.live.pending {
				drawUIPanel(renderer, &state)
			}
			return
```
<!-- END EDIT notifications -->

可选行：

<!-- BEGIN EDIT selectable-rows pkg/tui/run.go -->
**Find**（在 `pkg/tui/run.go` 中恰好出现一次）：

```golang
	if panel.kind == "processes" {
		return processPanelRows(panel)
	}
	if panel.inv == nil {
```

**Replace with**：

```golang
	if panel.kind == "processes" {
		return processPanelRows(panel)
	}
	if panel.kind == "btw" {
		return btwPanelRows(panel)
	}
	if panel.inv == nil {
```
<!-- END EDIT selectable-rows -->

**Verify**:

```bash
gofmt -l pkg/tui                                     # 不打印任何文件
go build -tags fts5 ./pkg/tui/ && go vet -tags fts5 ./pkg/tui/   # exit 0，无输出
```

### Step 4: 绘制分派（`pkg/tui/render.go`）

<!-- BEGIN EDIT build pkg/tui/render.go -->
**Find**（在 `pkg/tui/render.go` 中恰好出现一次）：

```golang
	case "processes":
		buildProcessesPanel(b, panel)
	}
	return b.panel()
}
```

**Replace with**：

```golang
	case "processes":
		buildProcessesPanel(b, panel)
	case "btw":
		buildBtwPanel(b, panel, spinner, width)
	}
	return b.panel()
}
```
<!-- END EDIT build -->

**Verify**: `gofmt -l pkg/tui/render.go` → 不打印任何文件。

### Step 5: 测试

`pkg/tui/btw_panel_test.go`：

<!-- BEGIN FILE pkg/tui/btw_panel_test.go -->
```golang
package tui

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	statepkg "github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// fakeBtwPanelSession answers the /btw panel's three engine calls from a
// mutable snapshot: an ask records the question and marks it in flight — the
// test settles it through the snapshot or a SideQuestionMsg.
type fakeBtwPanelSession struct {
	*fakeSession
	mu      sync.Mutex
	snap    turn.SideQuestionSnapshot
	asks    []string
	cancels int
	clears  int
	notices []turn.SideQuestionOutcome
	drained []string
	liveRun bool
}

func newFakeBtwPanelSession(exchanges ...turn.SideExchange) *fakeBtwPanelSession {
	return &fakeBtwPanelSession{fakeSession: &fakeSession{}, snap: turn.SideQuestionSnapshot{Exchanges: exchanges}}
}

func (f *fakeBtwPanelSession) PanelSideQuestions(string) turn.SideQuestionSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snap
}

func (f *fakeBtwPanelSession) PanelClearSideQuestions(string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clears++
	f.snap.Exchanges = nil
}

func (f *fakeBtwPanelSession) PanelAckSideQuestionNotice(_ string, outcomeID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, id := range f.drained {
		if id == outcomeID {
			f.drained = append(f.drained[:i], f.drained[i+1:]...)
			return true
		}
	}
	for i := range f.notices {
		if f.notices[i].ID == outcomeID {
			f.notices = append(f.notices[:i], f.notices[i+1:]...)
			return false
		}
	}
	return false
}

func (f *fakeBtwPanelSession) PanelTakeSideQuestionNotices(string) []turn.SideQuestionOutcome {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := append([]turn.SideQuestionOutcome(nil), f.notices...)
	for _, outcome := range f.notices {
		f.drained = append(f.drained, outcome.ID)
	}
	f.notices = nil
	return out
}

func (f *fakeBtwPanelSession) PanelAskSideQuestion(_ context.Context, _ string, question string) (string, func()) {
	f.mu.Lock()
	f.asks = append(f.asks, question)
	f.snap.InFlight = &turn.SideQuestionInFlight{ID: "in-flight", Question: question}
	requestID := fmt.Sprintf("request-%d", len(f.asks))
	f.mu.Unlock()
	return requestID, func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.cancels++
		f.snap.InFlight = nil
	}
}

func (f *fakeBtwPanelSession) LiveRunFor(string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return "run-live", f.liveRun
}

func (f *fakeBtwPanelSession) WaitForLiveRun(context.Context, string, string) error { return nil }

func (f *fakeBtwPanelSession) asked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.asks...)
}

// btwTestScreen is a renderer in viewport mode and the stream state a /btw
// panel opens on.
func btwTestScreen(t *testing.T, session Session) (*Renderer, *streamState) {
	t.Helper()
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	state := &streamState{sessionID: "s1", session: session}
	// uiPanelActive is process-wide, and the raw reader of the next test's
	// terminal obeys it: a panel a test leaves open makes that terminal hand
	// its arrows to a panel that is not there and drop what is typed. Every
	// panel test therefore ends with no panel. (Registered after the renderer's
	// own cleanup, so it runs first, while the viewport is still enabled.)
	t.Cleanup(func() { closeUIPanel(renderer, state) })
	return renderer, state
}

// systemFrames are the system frames a renderer was given, in order — what a
// line that lands in the transcript shows.
func systemFrames(renderer *Renderer) []Frame {
	var out []Frame
	for _, block := range renderer.vm.blocks {
		if block.frame.Kind == FrameSystem {
			out = append(out, block.frame)
		}
	}
	return out
}

// btwPanelText is the panel's rows as plain text, run together.
func btwPanelText(panel *uiPanel) string {
	lines, _ := panelTestLines(panel, 100, "⠋")
	return strings.Join(strings.Fields(stripANSI(strings.Join(lines, "\n"))), " ")
}

func kept(n int) []turn.SideExchange {
	out := make([]turn.SideExchange, n)
	for i := range out {
		out[i] = turn.SideExchange{Question: "question " + string(rune('a'+i)), Answer: "answer " + string(rune('a'+i))}
	}
	return out
}

// applyBtwOutcome drives the normal delivery path for the pending entry. The
// stale-outcome tests call applySideQuestionOutcomeForRequest directly with a
// deliberately older request id.
func applyBtwOutcome(renderer *Renderer, state *streamState, out turn.SideQuestionOutcome) {
	requestID := ""
	if state != nil && state.panel != nil && state.panel.kind == "btw" && state.panel.btw != nil && state.panel.btw.live != nil {
		requestID = state.panel.btw.live.requestID
	}
	applySideQuestionOutcomeForRequest(renderer, state, requestID, out)
}

// The panel shows the question with the spinner while it is being answered,
// then the answer; earlier questions sit above, five at most and the rest
// counted; every row fits the width.
func TestBtwPanelShowsTheQuestionItsAnswerAndEarlierOnes(t *testing.T) {
	session := newFakeBtwPanelSession(kept(7)...)
	renderer, state := btwTestScreen(t, session)
	opened, reply := openBtwPanel(context.Background(), renderer, state, session, "why this approach?")
	if !opened || reply != "" {
		t.Fatalf("opened = %v, reply = %q", opened, reply)
	}
	panel := state.panel
	if panel == nil || panel.kind != "btw" || panel.page != btwPageAnswer {
		t.Fatalf("panel = %+v", panel)
	}
	for _, width := range []int{120, 80, 50} {
		lines, focus := panelTestLines(panel, width, "⠋")
		assertRowsFit(t, lines, width)
		joined := strings.Join(strings.Fields(stripANSI(strings.Join(lines, "\n"))), " ")
		for _, want := range []string{
			"Side question",
			"(+2 earlier)",
			"/btw question g", "/btw question f", "/btw question e", "/btw question d", "/btw question c",
			"/btw why this approach?",
			"⠋ Answering…",
			"esc to close ←/→ earlier/later",
		} {
			if !strings.Contains(joined, want) {
				t.Fatalf("width %d: panel missing %q:\n%s", width, want, joined)
			}
		}
		if strings.Contains(joined, "question b") {
			t.Fatalf("width %d: a sixth earlier question is listed:\n%s", width, joined)
		}
		if focus >= 0 {
			t.Fatalf("width %d: the answer page has a selected row:\n%s", width, joined)
		}
	}
	// No action is offered on a question still being answered.
	if rows := panelSelectableRows(panel); len(rows) != 0 {
		t.Fatalf("the answer page offered rows: %+v", rows)
	}

	// The answer lands: the engine records it before reporting the outcome;
	// markdown replaces the spinner, and actions/scroll keys join the hint.
	session.mu.Lock()
	session.snap.InFlight = nil
	session.snap.Exchanges = append(session.snap.Exchanges, turn.SideExchange{Question: "why this approach?", Answer: "It reuses the **cache**.\n\n- one\n- two"})
	session.mu.Unlock()
	applyBtwOutcome(renderer, state, turn.SideQuestionOutcome{
		ID: "o1", Status: turn.SideQuestionAnswered, Question: "why this approach?", Response: "It reuses the **cache**.\n\n- one\n- two", Kept: true,
	})
	if state.panel != panel {
		t.Fatal("the panel showing the question was replaced")
	}
	text := btwPanelText(panel)
	for _, want := range []string{"/btw why this approach?", "It reuses the cache.", "one", "two", "enter for actions pgup/pgdn to scroll", "(+2 earlier)"} {
		if !strings.Contains(text, want) {
			t.Fatalf("answered panel missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Answering") {
		t.Fatalf("the spinner outlived the answer:\n%s", text)
	}
}

// A kept answer that was not shown in a panel is what a bare /btw reopens;
// a question left to finish on its own is adopted; nothing to show is the
// usage; a second question while one is in flight is refused.
func TestOpenBtwPanelReopensAdoptsAndRefuses(t *testing.T) {
	session := newFakeBtwPanelSession()
	renderer, state := btwTestScreen(t, session)

	if opened, reply := openBtwPanel(context.Background(), renderer, state, session, ""); opened || reply != turn.SideQuestionUsage {
		t.Fatalf("bare /btw with nothing to show: opened = %v, reply = %q", opened, reply)
	}
	// No viewport (a pipe, a non-interactive run): neither opened nor a
	// reply, so the line goes on to the engine's text answer.
	plain := NewRenderer(nil, nil)
	if opened, reply := openBtwPanel(context.Background(), plain, state, session, "why?"); opened || reply != "" || len(session.asked()) != 0 {
		t.Fatalf("no viewport: opened = %v, reply = %q asks = %q", opened, reply, session.asked())
	}

	if opened, reply := openBtwPanel(context.Background(), renderer, state, session, "why?"); !opened || reply != "" {
		t.Fatalf("opened = %v, reply = %q", opened, reply)
	}
	if asks := session.asked(); len(asks) != 1 || asks[0] != "why?" {
		t.Fatalf("asks = %q, want the one question", asks)
	}
	// While it is being answered a second question is refused and nothing
	// is asked; a bare /btw adopts the one in flight without asking again.
	if opened, reply := openBtwPanel(context.Background(), renderer, state, session, "and this?"); opened || reply != turn.SideQuestionBusyReply {
		t.Fatalf("second question: opened = %v, reply = %q", opened, reply)
	}
	closeUIPanel(renderer, state)
	if opened, reply := openBtwPanel(context.Background(), renderer, state, session, ""); !opened || reply != "" {
		t.Fatalf("bare /btw while in flight: opened = %v, reply = %q", opened, reply)
	}
	if text := btwPanelText(state.panel); !strings.Contains(text, "/btw why?") || !strings.Contains(text, "Answering…") {
		t.Fatalf("the adopted question is not on screen:\n%s", text)
	}
	if asks := session.asked(); len(asks) != 1 {
		t.Fatalf("adopting asked again: %q", asks)
	}

	// The question landed and was kept while the panel was closed by a
	// modal: a bare /btw shows the answer that was kept.
	closeUIPanel(renderer, state)
	session.mu.Lock()
	session.snap.InFlight = nil
	session.snap.Exchanges = []turn.SideExchange{{Question: "why?", Answer: "because"}}
	session.mu.Unlock()
	if opened, reply := openBtwPanel(context.Background(), renderer, state, session, ""); !opened || reply != "" {
		t.Fatalf("bare /btw with history: opened = %v, reply = %q", opened, reply)
	}
	if text := btwPanelText(state.panel); !strings.Contains(text, "/btw why?") || !strings.Contains(text, "because") || strings.Contains(text, "Answering") {
		t.Fatalf("the kept answer is not on screen:\n%s", text)
	}
}

// ← and → move between the questions; Enter opens the actions and runs the
// highlighted row; Esc walks back and then closes.
func TestBtwPanelKeysBrowseActAndClose(t *testing.T) {
	session := newFakeBtwPanelSession(kept(3)...)
	renderer, state := btwTestScreen(t, session)
	if opened, _ := openBtwPanel(context.Background(), renderer, state, session, ""); !opened {
		t.Fatal("the panel did not open on the kept questions")
	}
	panel := state.panel
	key := func(hotkey inputHotkey) bool {
		return handleUIPanelKey(renderer, state, inputEvent{kind: inputEventHotkey, hotkey: hotkey})
	}
	if text := btwPanelText(panel); !strings.Contains(text, "/btw question c") {
		t.Fatalf("the newest question is not on screen first:\n%s", text)
	}
	panel.top = false
	panel.cursor = 2
	if !key(hotkeyPanelLeft) || panel.btw.view != 1 {
		t.Fatal("← did not move to the earlier question")
	}
	if !panel.top || panel.cursor != 0 {
		t.Fatalf("← kept the previous entry's scroll/cursor: top=%v cursor=%d", panel.top, panel.cursor)
	}
	if text := btwPanelText(panel); !strings.Contains(text, "/btw question b") || !strings.Contains(text, "(1 newer)") {
		t.Fatalf("the second question is not on screen:\n%s", text)
	}
	if !key(hotkeyPanelRight) || panel.btw.view != 0 {
		t.Fatal("→ did not move back")
	}
	if !key(hotkeyPanelRight) || panel.btw.view != 0 {
		t.Fatal("→ past the newest question moved the view")
	}

	// Enter opens the actions: copy, clear, back.
	if !key(hotkeyPanelAccept) || panel.page != btwPageActions {
		t.Fatalf("Enter did not open the actions: page %q", panel.page)
	}
	rows := panelSelectableRows(panel)
	if len(rows) != 3 || rows[0].action != panelBtwCopy || rows[1].action != panelBtwClear || rows[2].action != panelBtwBack {
		t.Fatalf("action rows = %+v", rows)
	}
	if text := btwPanelText(panel); !strings.Contains(text, "Copy the answer") || !strings.Contains(text, "Clear the side questions") || !strings.Contains(text, "esc to go back") {
		t.Fatalf("actions page:\n%s", text)
	}
	// ← on the actions page still browses; Esc returns to the answer.
	if !key(hotkeyPanelLeft) || panel.page != btwPageActions || panel.btw.view != 1 {
		t.Fatal("← on the actions page did not browse")
	}
	if !key(hotkeyEscapeInterrupt) || panel.page != btwPageAnswer {
		t.Fatalf("Esc did not return to the answer: page %q", panel.page)
	}

	// Clear drops what the conversation kept — the engine is told — and
	// leaves nothing to show.
	if !key(hotkeyPanelTab) || panel.page != btwPageActions {
		t.Fatal("Tab did not open the actions")
	}
	panel.cursor = 1
	if !key(hotkeyPanelAccept) || panel.page != btwPageAnswer {
		t.Fatal("Enter on a row did not return to the answer")
	}
	if session.clears != 1 || len(panel.btw.exchanges) != 0 {
		t.Fatalf("clears = %d, kept = %d", session.clears, len(panel.btw.exchanges))
	}
	if text := btwPanelText(panel); !strings.Contains(text, "Side questions cleared") || !strings.Contains(text, "Nothing to show") {
		t.Fatalf("after the clear:\n%s", text)
	}
	// Esc on the answer page closes; Ctrl+C closes outright from any page.
	if key(hotkeyEscapeInterrupt) {
		t.Fatal("Esc on the answer page kept the panel open")
	}
	if !key(hotkeyPanelAccept) {
		t.Fatal("Enter was swallowed")
	}
	if key(hotkeyInterrupt) {
		t.Fatal("Ctrl+C kept the panel open")
	}
}

// A landed question reaches the panel showing it; with the panel closed it
// reopens on the answer; with another panel up, or nowhere to show an answer
// that was not kept, it leaves one system line.
func TestSideQuestionOutcomeReopensAClosedPanelOrLeavesALine(t *testing.T) {
	session := newFakeBtwPanelSession()
	renderer, state := btwTestScreen(t, session)
	answered := turn.SideQuestionOutcome{ID: "o1", Status: turn.SideQuestionAnswered, Question: "why?", Response: "because", Kept: true}

	// Closed while the answer was on its way: it reopens on the answer. The
	// engine records a kept answer before the outcome is reported, the way
	// the snapshot does here; every kept outcome is recorded before delivery.
	if opened, _ := openBtwPanel(context.Background(), renderer, state, session, "why?"); !opened {
		t.Fatal("the panel did not open")
	}
	closeUIPanel(renderer, state)
	session.mu.Lock()
	session.snap.InFlight = nil
	session.snap.Exchanges = []turn.SideExchange{{Question: "why?", Answer: "because"}}
	session.mu.Unlock()
	applyBtwOutcome(renderer, state, answered)
	if state.panel == nil || state.panel.kind != "btw" {
		t.Fatal("the panel did not reopen on the landed answer")
	}
	if text := btwPanelText(state.panel); !strings.Contains(text, "/btw why?") || !strings.Contains(text, "because") || strings.Contains(text, "Answering") {
		t.Fatalf("reopened panel:\n%s", text)
	}
	if len(state.panel.btw.exchanges) != 1 {
		t.Fatalf("the kept answer did not join the exchanges: %+v", state.panel.btw.exchanges)
	}

	// A second kept answer is also already in the record when its outcome
	// arrives. The panel reloads that record rather than de-duplicating text.
	closeUIPanel(renderer, state)
	session.mu.Lock()
	session.snap.Exchanges = append(session.snap.Exchanges, turn.SideExchange{Question: "and later?", Answer: "this too"})
	session.mu.Unlock()
	applyBtwOutcome(renderer, state, turn.SideQuestionOutcome{ID: "o2", Status: turn.SideQuestionAnswered, Question: "and later?", Response: "this too", Kept: true})
	if text := btwPanelText(state.panel); !strings.Contains(text, "/btw and later?") || !strings.Contains(text, "this too") {
		t.Fatalf("reopened on the second kept answer:\n%s", text)
	}
	if ex := state.panel.btw.exchanges; len(ex) != 2 || ex[0].Answer != "because" || ex[1].Answer != "this too" {
		t.Fatalf("exchanges = %+v, want the earlier one then the one that landed, once each", ex)
	}

	// Another panel is up: one line, and the answer stays readable with /btw.
	// A question that failed is not kept, so its sentence is printed in full
	// — there is nowhere else to read it now. A withdrawn one stays silent.
	closeUIPanel(renderer, state)
	setUIPanelActive(true)
	state.panel = &uiPanel{kind: "status"}
	var out bytes.Buffer
	lineRenderer := NewRenderer(&out, &out)
	lineRenderer.EnableViewportMode()
	t.Cleanup(lineRenderer.DisableViewportMode)
	for _, landed := range []turn.SideQuestionOutcome{
		{ID: "o3", Status: turn.SideQuestionAnswered, Question: "later?", Response: "this", Kept: true},
		{ID: "o4", Status: turn.SideQuestionFailed, Question: "oops?", Response: "(API error: provider down)"},
	} {
		applyBtwOutcome(lineRenderer, state, landed)
		if state.panel == nil || state.panel.kind != "status" {
			t.Fatalf("a landed answer replaced the panel that was open: %+v", state.panel)
		}
	}
	frames := systemFrames(lineRenderer)
	if len(frames) != 2 {
		t.Fatalf("system frames = %+v, want one per visible outcome", frames)
	}
	applyBtwOutcome(lineRenderer, state, turn.SideQuestionOutcome{ID: "o5", Status: turn.SideQuestionCancelled, Question: "gone?"})
	if len(systemFrames(lineRenderer)) != 2 {
		t.Fatal("a withdrawn question left a line behind")
	}
	for _, frame := range frames {
		if frame.Title != "btw" || !frame.Final {
			t.Fatalf("frame = %+v, want a final system frame titled btw", frame)
		}
	}
	if frames[0].Content != "Side question answered. Run /btw to read it." {
		t.Fatalf("the kept answer's line = %q", frames[0].Content)
	}
	if frames[1].Content != "/btw oops?\n\n(API error: provider down)" {
		t.Fatalf("the failed question's line = %q", frames[1].Content)
	}
}

// The slash line opens the panel while a turn runs or rests, and falls
// through to the engine when the screen cannot show one.
func TestDispatchBtwOpensThePanelOrFallsThroughToTheEngine(t *testing.T) {
	newSetup := func(session Session) (*commandController, *Renderer, *streamState) {
		renderer, state := btwTestScreen(t, session)
		return newCommandController(session, renderer, &stubSelector{}, nil, ""), renderer, state
	}

	session := newFakeBtwPanelSession()
	cmds, renderer, state := newSetup(session)
	// Drive the production active-run entry point: plan 540's temporary
	// cancellable-text branch must be gone, so the panel gets the line.
	dispatchActiveRunInput(context.Background(), nil, nil, nil, nil, session, renderer, NewTracker(), state, nil,
		inputEvent{kind: inputEventLine, line: "/btw why  this?"}, cmds)
	if state.panel == nil || state.panel.kind != "btw" {
		t.Fatalf("active-run panel = %+v", state.panel)
	}
	if asks := session.asked(); len(asks) != 1 || asks[0] != "why  this?" {
		t.Fatalf("asks = %q, want the question with its spacing", asks)
	}
	// A refusal is a system frame, still handled.
	closeUIPanel(renderer, state)
	var out bytes.Buffer
	refusalRenderer := NewRenderer(&out, &out)
	refusalRenderer.viewportMode = true
	cmds.renderer = refusalRenderer
	handled, _, _, _ := dispatchStreamSlashCommand(context.Background(), cmds, refusalRenderer, NewTracker(), state, "/btw another?", ComposerSubmission{})
	// The viewport folds a long line across its rows, so the sentence is
	// checked by the half of it that stays on one row.
	if !handled || !strings.Contains(stripANSI(out.String()), "A side question is already being answered.") {
		t.Fatalf("a refused question: handled = %v, out = %q", handled, stripANSI(out.String()))
	}

	// No panel on this session: the line is the engine's, unanswered here.
	engineLines := []string{}
	plain := &fakeSession{streamSlashFn: func(_ context.Context, _ string, line string) (SlashOutcome, bool) {
		engineLines = append(engineLines, line)
		return SlashOutcome{Handled: true, Reply: "the engine's answer"}, true
	}}
	cmds, renderer, state = newSetup(plain)
	handled, _, _, _ = dispatchStreamSlashCommand(context.Background(), cmds, renderer, NewTracker(), state, "/btw why?", ComposerSubmission{})
	if !handled || state.panel != nil || len(engineLines) != 1 || engineLines[0] != "/btw why?" {
		t.Fatalf("without the panel: handled = %v, panel = %+v, engine lines = %q", handled, state.panel, engineLines)
	}
}

// batchBtwSession is a /btw panel session in a batch project's terminal: the
// viewer the read-only gate (plan 152) answers.
type batchBtwSession struct {
	*fakeBtwPanelSession
	types map[string]string
}

func (s *batchBtwSession) SessionProjectType(sessionID string) string { return s.types[sessionID] }

// A batch project's terminal is a read-only viewer: /btw is not one of its
// whitelisted commands, so nothing is asked there — the refusal a session
// viewed read-only gets everywhere.
func TestDispatchBtwInABatchViewerIsRefused(t *testing.T) {
	session := &batchBtwSession{
		fakeBtwPanelSession: newFakeBtwPanelSession(),
		types:               map[string]string{"s1": statepkg.ProjectTypeBatch},
	}
	renderer, state := btwTestScreen(t, session)
	cmds := newCommandController(session, renderer, &stubSelector{}, nil, "")
	handled, continueRun, _, _ := dispatchStreamSlashCommand(context.Background(), cmds, renderer, NewTracker(), state, "/btw why?", ComposerSubmission{})
	if !handled || continueRun {
		t.Fatalf("handled = %v continue = %v, want handled", handled, continueRun)
	}
	contents := rendererFrameContents(renderer)
	if len(contents) == 0 || contents[len(contents)-1] != batchReadOnlyNotice {
		t.Fatalf("/btw answered %q, want the read-only notice", contents)
	}
	if asks := session.asked(); len(asks) != 0 || state.panel != nil {
		t.Fatalf("asks = %q panel = %+v, want nothing asked and no panel", asks, state.panel)
	}
}

// Closing the panel takes back a question still being answered: Esc and
// Ctrl+C both withdraw it. A question the panel only adopted — one the engine
// is answering for another screen, or for this one before its panel was
// replaced — is not this panel's to withdraw, and closing only closes. A
// withdrawn question reopens nothing.
func TestBtwPanelClosingWithdrawsAQuestionStillBeingAnswered(t *testing.T) {
	session := newFakeBtwPanelSession()
	renderer, state := btwTestScreen(t, session)
	// The main loop closes the panel when the key handler hands it back.
	key := func(hotkey inputHotkey) bool {
		if handleUIPanelKey(renderer, state, inputEvent{kind: inputEventHotkey, hotkey: hotkey}) {
			drawUIPanel(renderer, state)
			return true
		}
		closeUIPanel(renderer, state)
		return false
	}

	if opened, _ := openBtwPanel(context.Background(), renderer, state, session, "the first?"); !opened {
		t.Fatal("the panel did not open")
	}
	if key(hotkeyEscapeInterrupt) {
		t.Fatal("Esc on the answer page kept the panel open")
	}
	if session.cancels != 1 || state.panel != nil {
		t.Fatalf("cancels = %d, panel = %+v: Esc must withdraw the question and close", session.cancels, state.panel)
	}
	// How the engine settled it arrives afterwards: a withdrawn question with
	// no panel showing it neither reopens nor leaves a line.
	var out bytes.Buffer
	lineRenderer := NewRenderer(&out, &out)
	lineRenderer.EnableViewportMode()
	t.Cleanup(lineRenderer.DisableViewportMode)
	applyBtwOutcome(lineRenderer, state, turn.SideQuestionOutcome{ID: "o1", Status: turn.SideQuestionCancelled, Question: "the first?"})
	if state.panel != nil || len(systemFrames(lineRenderer)) != 0 {
		t.Fatalf("a withdrawn question reopened a panel (%+v) or left a line (%+v)", state.panel, systemFrames(lineRenderer))
	}

	// A question adopted from the record: no cancel of its own, so Esc only
	// closes, and its answer reopens the panel when it lands.
	if opened, _ := openBtwPanel(context.Background(), renderer, state, session, ""); opened || len(session.asks) != 1 {
		t.Fatal("nothing is in flight or kept, so a bare /btw has nothing to open")
	}
	session.mu.Lock()
	session.snap.InFlight = &turn.SideQuestionInFlight{ID: "foreign", Question: "asked elsewhere?"}
	session.mu.Unlock()
	if opened, _ := openBtwPanel(context.Background(), renderer, state, session, ""); !opened {
		t.Fatal("the panel did not adopt the question in flight")
	}
	if key(hotkeyEscapeInterrupt) || session.cancels != 1 || state.panel != nil {
		t.Fatalf("an adopted question: cancels = %d, panel = %+v", session.cancels, state.panel)
	}
	session.mu.Lock()
	session.snap.InFlight = nil
	session.snap.Exchanges = append(session.snap.Exchanges, turn.SideExchange{Question: "asked elsewhere?", Answer: "kept"})
	session.mu.Unlock()
	applyBtwOutcome(renderer, state, turn.SideQuestionOutcome{ID: "foreign", Status: turn.SideQuestionAnswered, Question: "asked elsewhere?", Response: "kept", Kept: true})
	if state.panel == nil || state.panel.kind != "btw" {
		t.Fatal("the landed answer did not reopen the panel")
	}

	// Ctrl+C withdraws too, from the answer page and from the actions page.
	// The engine's record after that landing: the answer kept, nothing in
	// flight.
	session.mu.Lock()
	session.snap.Exchanges = nil
	session.snap.InFlight = nil
	session.mu.Unlock()
	closeUIPanel(renderer, state)
	if opened, _ := openBtwPanel(context.Background(), renderer, state, session, "the second?"); !opened {
		t.Fatal("the panel did not open")
	}
	if !key(hotkeyPanelAccept) || state.panel.page != btwPageActions {
		t.Fatal("Enter did not open the actions")
	}
	if key(hotkeyInterrupt) || session.cancels != 2 || state.panel != nil {
		t.Fatalf("Ctrl+C from the actions page: cancels = %d, panel = %+v", session.cancels, state.panel)
	}
	// Withdrawn once, not twice: the cancel is spent when it is used.
	if opened, _ := openBtwPanel(context.Background(), renderer, state, session, "the third?"); !opened {
		t.Fatal("the panel did not open")
	}
	state.panel.btw.cancelPending()
	state.panel.btw.cancelPending()
	if session.cancels != 3 {
		t.Fatalf("cancels = %d, want the second question's cancel spent once", session.cancels)
	}
}

// A stale outcome cannot settle a newer request with the same text, and two
// identical exchanges both survive because the kept list comes from the
// engine's snapshot rather than question/answer de-duplication.
func TestBtwPanelRejectsAStaleOutcomeAndKeepsIdenticalExchanges(t *testing.T) {
	same := turn.SideExchange{Question: "why?", Answer: "because"}
	session := newFakeBtwPanelSession(same)
	renderer, state := btwTestScreen(t, session)
	if opened, _ := openBtwPanel(context.Background(), renderer, state, session, "why?"); !opened {
		t.Fatal("the first question did not open")
	}
	firstRequest := state.panel.btw.live.requestID
	closeUIPanel(renderer, state) // displacement does not withdraw the request
	session.mu.Lock()
	session.snap.InFlight = nil
	session.mu.Unlock()
	if opened, _ := openBtwPanel(context.Background(), renderer, state, session, "why?"); !opened {
		t.Fatal("the same question asked again did not open")
	}
	secondRequest := state.panel.btw.live.requestID
	if firstRequest == secondRequest {
		t.Fatal("successive questions share a request id")
	}
	applySideQuestionOutcomeForRequest(renderer, state, firstRequest, turn.SideQuestionOutcome{
		ID: "old", Status: turn.SideQuestionFailed, Question: "why?", Response: "old failure",
	})
	if live := state.panel.btw.live; live == nil || !live.pending || live.requestID != secondRequest {
		t.Fatalf("the old outcome settled the new question: %+v", live)
	}
	session.mu.Lock()
	session.snap.Exchanges = []turn.SideExchange{same, same}
	session.snap.InFlight = nil
	session.mu.Unlock()
	applySideQuestionOutcomeForRequest(renderer, state, secondRequest, turn.SideQuestionOutcome{
		ID: "new", Status: turn.SideQuestionAnswered, Question: "why?", Response: "because", Kept: true,
	})
	if state.panel.btw.live != nil || len(state.panel.btw.exchanges) != 2 {
		t.Fatalf("identical exchanges were collapsed: live=%+v exchanges=%+v", state.panel.btw.live, state.panel.btw.exchanges)
	}
}

// An outcome must not steal a draft or postpone the idle loop's own work. A
// run already attached to this loop is the one case where reopening above it
// is safe and intended.
func TestBtwPanelOutcomeDoesNotStealComposerOrDeferWork(t *testing.T) {
	session := newFakeBtwPanelSession()
	renderer, state := btwTestScreen(t, session)
	if opened, _ := openBtwPanel(context.Background(), renderer, state, session, "why?"); !opened {
		t.Fatal("the question did not open")
	}
	requestID := state.panel.btw.live.requestID
	closeUIPanel(renderer, state)
	out := turn.SideQuestionOutcome{ID: "done", Status: turn.SideQuestionAnswered, Question: "why?", Response: "because", Kept: true}
	session.mu.Lock()
	session.snap.InFlight = nil
	session.snap.Exchanges = []turn.SideExchange{{Question: "why?", Answer: "because"}}
	session.mu.Unlock()

	state.composer.DraftText = "unfinished draft"
	applySideQuestionOutcomeForRequest(renderer, state, requestID, out)
	if state.panel != nil {
		t.Fatal("the answer stole a non-empty composer")
	}
	state.composer.DraftText = ""
	state.autoContinueDue = &ComposerSubmission{}
	applySideQuestionOutcomeForRequest(renderer, state, requestID, out)
	if state.panel != nil {
		t.Fatal("the answer deferred a due auto-continuation")
	}
	state.autoContinueDue = nil
	session.liveRun = true
	applySideQuestionOutcomeForRequest(renderer, state, requestID, out)
	if state.panel != nil {
		t.Fatal("the answer prevented adoption of a live conversation run")
	}
	state.blockingSlashDepth = 1
	applySideQuestionOutcomeForRequest(renderer, state, requestID, out)
	if state.panel != nil {
		t.Fatal("the answer opened a panel the blocking-slash input loop cannot drive")
	}
	state.blockingSlashDepth = 0
	state.activeForeground = &foregroundTurn{}
	applySideQuestionOutcomeForRequest(renderer, state, requestID, out)
	if state.panel == nil || state.panel.kind != "btw" {
		t.Fatal("the answer did not reopen above an already attached run")
	}
}

// A cut-off answer is still model answer text, not a one-line synthetic
// notice: markdown and the copy action remain available even though it is not
// kept for the next question.
func TestBtwPanelCutOffAnswerStaysMarkdown(t *testing.T) {
	session := newFakeBtwPanelSession()
	renderer, state := btwTestScreen(t, session)
	if opened, _ := openBtwPanel(context.Background(), renderer, state, session, "long answer?"); !opened {
		t.Fatal("the question did not open")
	}
	applyBtwOutcome(renderer, state, turn.SideQuestionOutcome{
		ID: "cut", Status: turn.SideQuestionAnswered, Question: "long answer?", Response: "cut **short**\n\n- item", Kept: false,
	})
	live := state.panel.btw.live
	if live == nil || live.notice || live.pending {
		t.Fatalf("cut-off entry = %+v", live)
	}
	state.panel.page = btwPageActions
	rows := btwPanelRows(state.panel)
	if len(rows) != 2 || rows[0].action != panelBtwCopy {
		t.Fatalf("cut-off answer lost its copy action: %+v", rows)
	}
}

// An unkept failure delivered while another session is on screen is filtered
// out of that screen but retained on its own conversation until read.
func TestChatSessionBtwPanelRetainsAnOffscreenFailure(t *testing.T) {
	cs := sessionEnv{Home: t.TempDir()}.session()
	t.Cleanup(cs.stopUINotificationDispatcher)
	cs.Core = turn.New(turn.WithSideQuestions(turn.SideQuestionConfig{Ask: func(context.Context, string, string, []turn.SideExchange) (turn.SideQuestionReply, error) {
		return turn.SideQuestionReply{}, fmt.Errorf("provider down")
	}}))
	got := make(chan any, 16)
	cs.PrependUINotify(func(m any) { got <- scopedUINotification(cs, m) })
	cs.SetViewingSession("s2")
	cs.PanelAskSideQuestion(context.Background(), "s1", "why?")
	deadline := time.After(5 * time.Second)
	for {
		select {
		case m := <-got:
			if _, tick := m.(SideQuestionTickMsg); tick {
				continue
			}
			if _, ok := consumeSessionScopedUIMsg(m, "s2"); ok {
				t.Fatal("s1's outcome was allowed to paint on s2")
			}
			notices := cs.PanelTakeSideQuestionNotices("s1")
			if len(notices) != 1 || notices[0].Status != turn.SideQuestionFailed || !strings.Contains(notices[0].Response, "provider down") {
				t.Fatalf("retained notices = %+v", notices)
			}
			if again := cs.PanelTakeSideQuestionNotices("s1"); len(again) != 0 {
				t.Fatalf("notices were not drained: %+v", again)
			}
			return
		case <-deadline:
			t.Fatal("the failed outcome never arrived")
		}
	}
}

// Draining an outcome through /btw acknowledges it before the queued copy
// arrives: the late copy neither reopens a panel nor prints a second line.
func TestBtwPanelDrainedOutcomeIsNotDisplayedTwice(t *testing.T) {
	out := turn.SideQuestionOutcome{ID: "failed-1", Status: turn.SideQuestionFailed, Question: "why?", Response: "provider down"}
	session := newFakeBtwPanelSession()
	session.notices = []turn.SideQuestionOutcome{out}
	renderer, state := btwTestScreen(t, session)
	if opened, reply := openBtwPanel(context.Background(), renderer, state, session, ""); opened || reply != turn.SideQuestionUsage {
		t.Fatalf("opened = %v, reply = %q", opened, reply)
	}
	before := len(systemFrames(renderer))
	applySideQuestionOutcomeForRequest(renderer, state, "request-old", out)
	if state.panel != nil || len(systemFrames(renderer)) != before {
		t.Fatalf("drained outcome displayed twice: panel=%+v frames=%d", state.panel, len(systemFrames(renderer)))
	}
}

// With no panel open, a late outcome must not replace a newer in-flight
// question found in the engine snapshot.
func TestBtwPanelLateOutcomeDoesNotHideNewInflight(t *testing.T) {
	session := newFakeBtwPanelSession()
	session.snap.InFlight = &turn.SideQuestionInFlight{ID: "new", Question: "new?"}
	renderer, state := btwTestScreen(t, session)
	applySideQuestionOutcomeForRequest(renderer, state, "old", turn.SideQuestionOutcome{ID: "old", Status: turn.SideQuestionFailed, Question: "old?", Response: "old failure"})
	if state.panel != nil {
		t.Fatalf("the late outcome opened a panel over the new question: %+v", state.panel)
	}
	frames := systemFrames(renderer)
	if len(frames) != 1 || !strings.Contains(frames[0].Content, "old failure") {
		t.Fatalf("late outcome did not leave its own system line: %+v", frames)
	}
}

// Busy has no engine id. The panel port assigns its local request id, so ack
// removes it once and a later /btw does not replay the refusal.
func TestChatSessionBtwPanelBusyOutcomeIsNotReplayed(t *testing.T) {
	cs := sessionEnv{Home: t.TempDir()}.session()
	t.Cleanup(cs.stopUINotificationDispatcher)
	started := make(chan struct{})
	var once sync.Once
	cs.Core = turn.New(turn.WithSideQuestions(turn.SideQuestionConfig{Ask: func(ctx context.Context, _, _ string, _ []turn.SideExchange) (turn.SideQuestionReply, error) {
		once.Do(func() { close(started) })
		<-ctx.Done()
		return turn.SideQuestionReply{}, ctx.Err()
	}}))
	got := make(chan any, 32)
	cs.PrependUINotify(func(m any) { got <- m })
	_, cancelFirst := cs.PanelAskSideQuestion(context.Background(), "s1", "first?")
	defer cancelFirst()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("the first question never started")
	}
	secondID, _ := cs.PanelAskSideQuestion(context.Background(), "s1", "second?")
	deadline := time.After(5 * time.Second)
	for {
		select {
		case m := <-got:
			msg, ok := m.(SideQuestionMsg)
			if !ok || msg.RequestID != secondID {
				continue
			}
			if msg.Outcome.Status != turn.SideQuestionBusy || msg.Outcome.ID != secondID {
				t.Fatalf("busy outcome = %+v, want id %q", msg.Outcome, secondID)
			}
			renderer := NewRenderer(io.Discard, io.Discard)
			state := &streamState{sessionID: "s1", session: cs}
			applySideQuestionOutcomeForRequest(renderer, state, secondID, msg.Outcome)
			if notices := cs.PanelTakeSideQuestionNotices("s1"); len(notices) != 0 {
				t.Fatalf("busy was replayed: %+v", notices)
			}
			return
		case <-deadline:
			t.Fatal("the busy outcome never arrived")
		}
	}
}

// The session's port is the engine's board: the read and the clear go
// straight to it, and a question asked off the main loop comes back as a
// SideQuestionMsg carrying how the engine settled it.
func TestChatSessionBtwPanelPortTalksToTheEngine(t *testing.T) {
	cs := sessionEnv{Home: t.TempDir()}.session()
	t.Cleanup(cs.stopUINotificationDispatcher)
	// The request honours its context the way the real one does: a withdrawn
	// question reports the cancellation. Errors cross the channel rather than
	// calling Fatal from a background goroutine.
	cs.Core = turn.New(turn.WithSideQuestions(turn.SideQuestionConfig{Ask: func(ctx context.Context, sessionID, question string, _ []turn.SideExchange) (turn.SideQuestionReply, error) {
		if sessionID != "s1" {
			return turn.SideQuestionReply{}, fmt.Errorf("the engine was asked for %q", sessionID)
		}
		if err := ctx.Err(); err != nil {
			return turn.SideQuestionReply{}, err
		}
		return turn.SideQuestionReply{Answer: "a side answer"}, nil
	}}))
	if snap := cs.PanelSideQuestions("s1"); len(snap.Exchanges) != 0 || snap.InFlight != nil {
		t.Fatalf("empty snapshot = %+v", snap)
	}
	got := make(chan any, 16)
	cs.PrependUINotify(func(m any) { got <- m })
	cs.PanelAskSideQuestion(context.Background(), "s1", "why?")

	// settled skips repaint ticks until the outcome arrives, under one
	// deadline shared by every iteration.
	settled := func(what string) turn.SideQuestionOutcome {
		deadline := time.NewTimer(5 * time.Second)
		defer deadline.Stop()
		for {
			select {
			case m := <-got:
				switch msg := m.(type) {
				case SideQuestionTickMsg:
					continue
				case SideQuestionMsg:
					return msg.Outcome
				default:
					t.Fatalf("%s: the UI got %T instead of a side question", what, m)
				}
			case <-deadline.C:
				t.Fatalf("%s never reached the UI", what)
				return turn.SideQuestionOutcome{}
			}
		}
	}
	out := settled("the answered question")
	if out.Status != turn.SideQuestionAnswered || !out.Kept || out.Response != "a side answer" || out.Question != "why?" {
		t.Fatalf("outcome = %+v", out)
	}
	// The engine kept it.
	if snap := cs.PanelSideQuestions("s1"); len(snap.Exchanges) != 1 || snap.Exchanges[0].Answer != "a side answer" {
		t.Fatalf("snapshot after the answer = %+v", snap)
	}
	// The cancel the port returns withdraws the question: the engine settles
	// it as cancelled, keeps nothing, and the UI is told.
	_, cancel := cs.PanelAskSideQuestion(context.Background(), "s1", "take it back?")
	cancel()
	out = settled("the withdrawn question")
	if out.Status != turn.SideQuestionCancelled || out.Kept || out.Question != "take it back?" {
		t.Fatalf("withdrawn outcome = %+v", out)
	}
	if snap := cs.PanelSideQuestions("s1"); len(snap.Exchanges) != 1 || snap.InFlight != nil {
		t.Fatalf("snapshot after the withdraw = %+v, want the one kept answer and nothing in flight", snap)
	}
	// A session with no engine answers nothing and asks nothing; its cancel
	// is a no-op rather than a nil func.
	bare := &ChatSession{}
	_, cancelBare := bare.PanelAskSideQuestion(context.Background(), "s1", "why?")
	cancelBare()
	if snap := bare.PanelSideQuestions("s1"); snap.Exchanges != nil || snap.InFlight != nil {
		t.Fatalf("a session with no engine answered %+v", snap)
	}
}
```
<!-- END FILE pkg/tui/btw_panel_test.go -->

夹具 `fakeBtwPanelSession` 实现五个端口，`ask` 记录问题、把快照标成在途并返回 request ID
与计数的 cancel；测试先写引擎记录，再用 `applyBtwOutcome` 投递 outcome。

`btwTestScreen` 里的那行 `t.Cleanup(func() { closeUIPanel(renderer, state) })` **不是可选的**：
`uiPanelActive` 是进程级的原子量，下一个用例的真终端读入器也听它的。面板测试开着面板结束，
后面用例的方向键就被交给了那个不存在的面板、打字被丢掉——dry run 时 `pkg/tui` 全量先是
`TestReproPasteCJKCursorOffsetVariants` 失败，接着整个包 10 分钟超时，根因就是这里。

**Verify**:

```bash
gofmt -l pkg/tui                                                         # 不打印任何文件
bash -o pipefail -c "go test -tags fts5 -count=1 ./pkg/tui -run 'Btw|SideQuestion' -v | tee /tmp/forebrain-541-tests.log"
go test -race -tags fts5 -count=1 ./pkg/tui -run 'TestChatSessionBtwPanel(RetainsAnOffscreenFailure|PortTalksToTheEngine|BusyOutcomeIsNotReplayed)$'
```

预期 17 个顶层 `--- PASS`（`grep -c '^--- PASS: ' /tmp/forebrain-541-tests.log` 输出 `17`）：
`TestBtwPanelShowsTheQuestionItsAnswerAndEarlierOnes`、
`TestOpenBtwPanelReopensAdoptsAndRefuses`、`TestBtwPanelKeysBrowseActAndClose`、
`TestSideQuestionOutcomeReopensAClosedPanelOrLeavesALine`、
`TestDispatchBtwOpensThePanelOrFallsThroughToTheEngine`、`TestDispatchBtwInABatchViewerIsRefused`、
`TestBtwPanelClosingWithdrawsAQuestionStillBeingAnswered`、`TestBtwPanelRejectsAStaleOutcomeAndKeepsIdenticalExchanges`、
`TestBtwPanelOutcomeDoesNotStealComposerOrDeferWork`、`TestBtwPanelCutOffAnswerStaysMarkdown`、
`TestChatSessionBtwPanelRetainsAnOffscreenFailure`、`TestBtwPanelDrainedOutcomeIsNotDisplayedTwice`、
`TestBtwPanelLateOutcomeDoesNotHideNewInflight`、`TestChatSessionBtwPanelBusyOutcomeIsNotReplayed`、
`TestChatSessionBtwPanelPortTalksToTheEngine`，加上计划 540 的
`TestBtwFallsBackToTheEngineSideQuestionPort` 与 `TestBtwFallbackKeepsNotificationsResponsiveAndCancelsHandler`，
最后 `ok`；三个 race 用例也通过。

### Step 6: 整体门禁

```bash
go build -tags fts5 ./... && go vet -tags fts5 ./... && gofmt -l cmd pkg   # 无输出，exit 0
go test -tags fts5 -count=1 ./pkg/tui ./pkg/architecture
```

`./pkg/tui` 约 4 分钟。不要同时编译别的大型 Go 目标，任何失败都按 STOP conditions 报告。若整个包
**超时**（`panic: test timed out after 10m0s`），先跑
`go test -tags fts5 -count=1 ./pkg/tui -run 'TestBtw.*|TestReproPasteCJKCursorOffsetVariants'`：
它失败说明有面板测试把 `uiPanelActive` 漏给了后面（见 Step 5）。

## Test plan

- 新增测试都在 `pkg/tui/btw_panel_test.go`：
  - **绘制**（`TestBtwPanelShowsTheQuestionItsAnswerAndEarlierOnes`）：问题 + 转圈 + 提示行；
    7 条保留的问答只列 5 条、其余计数；三个宽度下每行不超宽；答案页没有可选行；答案落地后
    markdown 取代转圈、提示行多出 actions 与滚动。
  - **打开的四种结果**（`TestOpenBtwPanelReopensAdoptsAndRefuses`）：没有历史 → 用法；没有
    viewport → 不开也不答（落回引擎）；带问题 → 开并问一次，问题里的空格保留；在途时再问 →
    busy 句且不再问；在途时不带参数 → 收养在途那条、不再问；面板关着时落地 → 不带参数显示保留
    的答案。
  - **键**（`TestBtwPanelKeysBrowseActAndClose`）：`←/→` 翻看及边界；Enter 开操作页，三行
    （复制、清空、返回）；实际切换条目会把滚动和 cursor 归零；Esc 回答案页；Tab 开操作页；
    清空通知引擎并清本地；Esc 关面板；Ctrl+C 从任何页关闭。
  - **不把面板状态漏给后面的用例**：`btwTestScreen` 的 cleanup 关面板。红 Case——去掉那行
    cleanup，任一面板测试后面跟 `TestReproPasteCJKCursorOffsetVariants`（它驱动真终端）即失败：
    "could not reach cursor 2 after 11 left presses"、打字后草稿仍为空。
  - **撤回**（`TestBtwPanelClosingWithdrawsAQuestionStillBeingAnswered`）：Esc 在答案页关闭时
    调用 cancel 一次并关面板；被撤回的 outcome 到达时既不重开也不留消息；收养的提问没有
    cancel，Esc 只关闭，它的答案落地后面板重开；Ctrl+C 从操作页也撤回；cancel 只花一次。
  - **落地**（`TestSideQuestionOutcomeReopensAClosedPanelOrLeavesALine`）：面板关着 → 重开在
    刚落地的答案上；另一个面板开着 → 面板不被替换，保留的与失败的各留一条系统消息，取消不留。
  - **竞态与重复历史**（`TestBtwPanelRejectsAStaleOutcomeAndKeepsIdenticalExchanges`）：同文
    Q1 outcome 不会结掉 Q2；两条完全相同的问答都保留。
  - **不抢主循环**（`TestBtwPanelOutcomeDoesNotStealComposerOrDeferWork`）：有草稿、有待续跑、
    有待接管 run 时不自动重开；已 attach 的 foreground run 上方可以重开。
  - **截断答案**（`TestBtwPanelCutOffAnswerStaysMarkdown`）：`answered && !kept` 不当 notice，
    Markdown 与 copy 保留。
  - **离屏未保留结果**（`TestChatSessionBtwPanelRetainsAnOffscreenFailure`）：s1 的失败在 s2
    被过滤后仍按 s1 暂存，take 一次读完并清空。
  - **迟到与重复 outcome**：`TestBtwPanelDrainedOutcomeIsNotDisplayedTwice` 证明 drain 后原通知
    不二次展示；`TestBtwPanelLateOutcomeDoesNotHideNewInflight` 证明旧结果不遮住新在途；
    `TestChatSessionBtwPanelBusyOutcomeIsNotReplayed` 证明空 engine ID 归一化后 busy 只显示一次。
  - **分发**（`TestDispatchBtwOpensThePanelOrFallsThroughToTheEngine`）：`/btw why  this?`
    开面板并保留双空格；在途时被拒是一条系统消息；session 没有面板端口时这一行原样到引擎。
  - **批量查看器**（`TestDispatchBtwInABatchViewerIsRefused`）：只读提示，没有提问，没有面板。
  - **session 端口**（`TestChatSessionBtwPanelPortTalksToTheEngine`）：真正的
    `ChatSession` + 引擎 board：`PanelAskSideQuestion` 的问题经引擎回答，结果作为
    `SideQuestionMsg` 到达 UI；端口返回的 cancel 撤回下一条提问——引擎判为取消、什么都不留、
    仍然通知 UI；读与清直达引擎；没有引擎的 session 什么都不做，它的 cancel 是空操作。
- 结构上照抄的既有测试：`pkg/tui/run_test.go` 的 `/processes` 面板一组
  （`TestProcessesPanelListLayout`、`TestProcessesPanelDetailLogAndConfirmedStop`）、
  `TestBatchSlashLineOnlyObeysTheWhitelist`、`TestChatSession…` 一类用 `sessionEnv` 夹具的测试。
- 红 Case（原稿已验过的不再重复；**review 1 新增的三项执行时必须实际做一次变异**）：
  把 `accepts` 退回只比较 question → `TestBtwPanelRejectsAStaleOutcomeAndKeepsIdenticalExchanges`
  在旧 outcome 上失败；把 `btwComposerIdle` 改成恒 true →
  `TestBtwPanelOutcomeDoesNotStealComposerOrDeferWork` 在草稿分支失败；把离屏 notice 暂存删掉 →
  `TestChatSessionBtwPanelRetainsAnOffscreenFailure` 取不到结果。既有回归：把重开条件改成恒假 →
  `TestSideQuestionOutcomeReopensAClosedPanelOrLeavesALine` 失败；把分发里的 `openBtwPanelFromSlash` 换成恒不开 →
  `TestDispatchBtwOpensThePanelOrFallsThroughToTheEngine` 失败；让 `btwBack` 在操作页也返回
  false → `TestBtwPanelKeysBrowseActAndClose` 失败；让 Esc 在答案页关闭时不再调用
  `cancelPending` → `TestBtwPanelClosingWithdrawsAQuestionStillBeingAnswered` 失败。
- 验证：`go test -tags fts5 -count=1 ./pkg/tui ./pkg/architecture` 全 ok。
- **手工验证（需要真实终端和模型，dry run 没做）**：起一个会跑一会儿的任务，agent 干活时输入
  `/btw 你为什么先改这个文件`。预期：面板出现在 composer 区域，上方 transcript 继续滚动；转圈
  变成答案；`←` 能翻到更早的问答；Enter → "Copy the answer" 后粘贴得到答案；答案出来后 Esc
  关面板，主对话那一轮照常继续；**在答案到来前 Esc 关掉面板**——这条提问被撤回，之后不会自己
  重开（日志里能看到引擎把它判为取消），主对话那一轮不受影响；再问一条，答案到来前让一张审批
  卡片把面板挤掉，答案落地后面板自己重开；输入 `/btw`（不带参数）重开最后一条；`ctrl+c`
  关面板。

## Done criteria

ALL must hold:

- [ ] `go build -tags fts5 ./...`、`go vet -tags fts5 ./...` exit 0；`gofmt -l cmd pkg` 不打印任何文件
- [ ] `go test -tags fts5 -count=1 ./pkg/tui ./pkg/architecture` 全 ok
- [ ] 上述 pipefail 命令 exit 0，`grep -c '^--- PASS: ' /tmp/forebrain-541-tests.log` **恰好 17**
      （本计划 15 条 + 计划 540 的 2 条），无 `[no tests to run]`；三个 race 用例通过
- [ ] `grep -c 'if cmd == "compact" || cmd == "btw" {' pkg/tui/run.go` 输出 `1`（可取消回退保留）
- [ ] `grep -c 'if cmd == "btw" {' pkg/tui/run.go` 输出 `1`（idle/active 共用面板优先分支）
- [ ] `grep -c 'case "btw":' pkg/tui/run.go` 输出 `1`
- [ ] `grep -c 'case SideQuestionMsg:' pkg/tui/run.go` 输出 `1`
- [ ] `grep -c 'panel.btw.cancelPending()' pkg/tui/run.go` 输出 `1`
- [ ] `grep -c 'buildBtwPanel(b, panel, spinner, width)' pkg/tui/render.go` 输出 `1`
- [ ] `git status --porcelain` 列出的文件都在 Scope 的 In scope 列表里
- [ ] `plans/README.md` 状态行已更新

## STOP conditions

遇到下面任何一种，停下来报告，不要自己想办法：

- Drift check 的前提不成立：计划 540 还没落地（`grep` 没找到 `AskSideQuestion`），或任何一条
  内容锚对不上，或两个新文件已经存在。
- 需要新增一个 `inputHotkey`、改 `pkg/tui/input_events.go` 或 `pkg/tui/overlays.go` 才能让
  面板的键工作——面板只用读取器已经译好的键。
- 需要改 `pkg/turn`、`pkg/run`、`pkg/process`、`pkg/gateway`——面板需要而引擎没有的东西
  （例如一次多条在途、把问答带进分支）属于新的决定。
- 面板开着的时候主循环有任何一处等待（`select` 里等 `SideQuestionMsg`、在主 goroutine 上调用
  `s.Core.AskSideQuestion`）。
- `./pkg/tui` 全量有任何用例失败。
- 任何一步的 Verify 失败两次（第一次可以按计划原文重做一遍；第二次还失败就停）。
- 环境里有一个不是你刚才 `mktemp -d` 出来的 `FOREBRAIN_HOME`：**不要**跑任何 go test，先报告
  （`pkg/tui` 的 `TestMain` 会钉住自己的 home，但别的包不钉）。

## Maintenance notes

- **面板是主循环拥有的，不是模态。** 以后给 `/btw` 加任何交互，都不要引入在主 goroutine 上等待
  的东西；一个 `rawSelector` 调用就会让流式输出停在面板后面。
- **"引擎先记录、后报告"这个顺序**是 `settle` 重读快照的依据（`pkg/turn/side_question.go` 的
  `settle`：先在锁下追加，再返回 outcome）。如果引擎改成先报告后记录，必须先恢复这个顺序；
  不允许回到 question/answer 文本去重。
- **落地后的三种去处**（原地更新 / 重开 / 一条消息）由 `applySideQuestionOutcomeForRequest` 一个函数
  决定；`state.panel` 的 kind 列表（`status`、`mcp`、`lsp`、`peers`、`processes`、`btw`）每加
  一种都要想一遍"它开着时答案落地该怎么办"——现在的答案是统一留给一条系统消息。
- **关闭 = 撤回，只对本屏问出的提问。** `btwPanelState.cancel` 在面板被替换（审批卡片挤掉、
  收养别处的提问）时跟着旧的面板状态一起丢，所以那些提问撤不回，只能等它落地。这是有意的：
  别处问的提问不归这个面板撤。以后若想让被挤掉的本屏提问也能撤回，要把 cancel 存到
  `ChatSession` 上按会话索引，而不是存在面板状态里。
- **`closeUIPanel` 不撤回。** 撤回只发生在用户按键的两条路径上（`btwBack`、`Ctrl+C`）；
  `PanelCloseMsg`（审批需要 composer 区域）走 `closeUIPanel`，提问继续跑。
- **`uiPanelActive` 是进程级的，测试必须自己复位。** 任何开面板的测试都要以 `closeUIPanel`
  （或 `btwTestScreen` 的 cleanup）结束；漏掉的后果不在自己的用例里，而在后面第一个驱动真终端
  的用例里——方向键与打字被吞，甚至整个包挂到超时。以后给别的面板写测试也是同一条。
- **页脚提示会转小写**（`panelBuilder.hint`）；新加的提示写小写或不写大小写都行，测试里按小写
  断言。
- **未保留结果按会话暂存、显示后 ack。** `PanelAskSideQuestion` 先写 `sideQuestionNotices` 再
  通知；当前会话的 `applySideQuestionOutcomeForRequest` 负责 ack，离屏被过滤的消息没有 ack，
  下一次 `/btw` 用 `PanelTakeSideQuestionNotices` 打印并清空。不要改成“通知丢了就连错误一起丢”。
- **评审时盯这几处**：`openBtwPanel` 的三个不开的条件和它们各自的去处；`accepts` 的双 ID；
  `btwComposerIdle` 的草稿与主循环待办；`settle` 的快照重读；
  `sideQuestionLandedLine` 对"保留的 / 没保留的 / 取消的"三种写法；`PanelAskSideQuestion` 的
  goroutine 只通过 `notifyUIScoped` 说话；`btwAnswerLines` 的宽度算法和 `buildPeersPanel` 一致。
- **明确推迟的**：
  - **`f`（把这条问答带进一个 fork 继续对话）**：需要三端共用的引擎原语，和 `/fork` 的 replay
    与会话切换耦合。
  - **忙碌 30 秒且从未用过时提示 `/btw`**（Claude Code 的 spinner tip）：等三端面板都落地后再定。
  - **答案落地时若另一个面板开着，排一条"本轮结束后再打开"的通知**：现在只留一条系统消息。

## Implementation Status

- **Verdict**：**APPROVE**（2026-12-19；评审方在 worktree 复跑全部 done 判据、机械比对全部 6 个
  计划块与 worktree 逐字节一致（0 残差）、读完整个 diff、核对 Maintenance notes 点名的评审点；
  零修订轮）。
- **Worktree**：`.worktrees/exec-541-btw-tui-panel`，分支 `exec-541-btw-tui-panel`，基线 `ea410e95`
  （= 540 落地后的 dev；相对 planned-at `d2164956` 的 `pkg/tui` 差异恰是 540 的 5 个文件，内容锚
  1/1/1/1/1/1、两个新文件不存在、13 个 EDIT Find 按计划顺序各恰好一次），提交 `910898de`
  （6 文件 +1654/−4，DCO `Signed-off-by`），**未 push**。执行器：会话默认模型（GLM-5.4）；
  与 542 并行派发。
- **合并（2026-12-19，按 owner 常设规则主动收口）**：主检出 `git merge --ff-only exec-541-btw-tui-panel`
  进 `dev`（`ea410e95..910898de`）；542 rebase 到其上后 ff 进 dev `feac88c3`；删两个 worktree 后
  `go clean -cache` 并复跑主检出门禁：`go build/vet -tags fts5 ./...` exit 0、`gofmt -l cmd pkg` 空、
  `./pkg/architecture ./pkg/turn` ok、`./pkg/tui ./pkg/run ./pkg/process ./pkg/gateway -run 'Btw|SideQuestion'`
  ok；worktree 与分支已删，**未 push**。
- **范围**：Scope In-scope 列表中的 6 个文件（2 新建 + 4 修改），无其他；worktree
  `git status --porcelain` 空。
- **偏差**：内容零偏差。环境接线按派发（`third_party/*` 软链、`pkg/gateway/dist` 从主检出拷入，均
  gitignored）。执行器报告的一次流程噪音（首次 build/vet 把输出接了 `grep -v`，`PIPESTATUS` 取到
  grep 的退出码）已以落日志重跑澄清，两者 exit 0。
- **计划文本小瑕疵（未改，留作 follow-up）**：`pkg/tui/btw_panel_test.go:453-454` 的注释写
  "plan 540's temporary cancellable-text branch must be gone"，但 540 在 `dispatchActiveRunInput`
  里的那条分支并未删除——它经可取消分发器的 panel-first 新分支把 `/btw` 行交给面板；测试断言
  （开面板、`why  this?` 双空格保留、拒绝成为系统帧、无面板端口的 session 把行原样交给引擎）
  按计划意图通过，只是注释措辞与实际结构不符。
- **没跑的**：Test plan 末尾需要真实终端与真实模型的手工验证（转圈→答案、`←` 翻看、答案到来前
  Esc 撤回、审批卡片挤掉后重开、`ctrl+c` 关面板）。

### 评审方复跑的 done 判据（worktree 内，HEAD `910898de`）

- 机械比对：2 个 `BEGIN FILE` 块（`btw_panel.go` 645 行、`btw_panel_test.go` 909 行）与 worktree
  逐字节一致；4 个只含 EDIT 的文件（`run.go` 10 处、`notify.go`、`chat_session.go`、`render.go`）
  在基线 blob 上按计划顺序应用后与 worktree 整文件相等。
- `go build -tags fts5 ./...`、`go vet -tags fts5 ./...` exit 0；`gofmt -l cmd pkg` 空。
- `bash -o pipefail -c "go test -tags fts5 -count=1 ./pkg/tui -run 'Btw|SideQuestion' -v | tee …"`
  exit 0；`--- PASS` 恰好 17（本计划 15 + 540 的 2），FAIL 0，无 `[no tests to run]`。
- `go test -race … -run 'TestChatSessionBtwPanel(RetainsAnOffscreenFailure|PortTalksToTheEngine|BusyOutcomeIsNotReplayed)$'`
  → 3 PASS，无 DATA RACE。
- `go test -tags fts5 -count=1 ./pkg/tui ./pkg/architecture` → `ok pkg/tui 231.807s`、`ok pkg/architecture 2.097s`。
- grep：`if cmd == "compact" || cmd == "btw" {`=1、`if cmd == "btw" {`=1、`case "btw":`=1、
  `case SideQuestionMsg:`=1、`panel.btw.cancelPending()`=1、`buildBtwPanel(b, panel, spinner, width)`=1。
- 评审重点核对：`openBtwPanel` 的三个不开条件（无端口／无 viewport 或模态占输入→交回引擎回退）；
  `accepts` 双 ID（引擎 ID 或本屏 request ID）；`settle` 在 kept 时重读快照、不按文本去重；
  `btwComposerIdle` 的草稿／主循环待办／`blockingSlashDepth` 门；`PanelAskSideQuestion` 在 goroutine
  里等、只经 `notifyUIScoped` 说话、返回 cancel；主循环无任何对 `SideQuestionMsg` 的等待、不在主
  goroutine 调 `Core.AskSideQuestion`。执行器实做了 review 1 要求的三项红 Case 变异（`accepts` 按
  question 比较／`btwComposerIdle` 恒 true／删离屏 notice 暂存），各自让点名用例失败后还原。
