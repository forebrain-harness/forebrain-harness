# Plan 416: 两端的 @ / 选择器跟随草稿——草稿清空时它们一起消失

> **Executor instructions**：按步执行。每一步的 `Verify` 命令都要真跑并核对预期输出，绿了再进下一步。
> 出现 "STOP conditions" 里任一条就停下报告，不要自己改方案。做完更新 `plans/README.md` 里本计划的索引行状态。
>
> **Drift check（先跑）**：
> `git status --porcelain -- pkg/tui` 必须为空、`git diff --stat b9554901 -- pkg/tui` 必须为空
> （pkg/tui 在本计划写就时是干净的；若已有改动，先读「Current state」逐条比对，不符即 STOP）。
> `frontend/src/components/ForebrainPromptTextarea.vue` 与 `.test.ts` 在本计划写就时**已带他人未提交改动**
> （写就时 186 行：菜单重构 + agent 45 的标题栏删除），那属预期基线、**不是漂移、绝不能回退**：
> 只核对下面七个锚点是否仍在（行号可漂移，按内容找）——
> `function syncMentionState()`、`nextTick(() => syncMentionState())`（在 `onCompositionEnd` 里）、
> `watch(() => textInput.value, async (text) => {`（Step 5 的落点，`syncMentionState` 现在就在它上面）、
> `<div v-if="!slashOpen && mentionOpen" class="forebrain-menu"`、`const { textInput, setTextInput, submitForm, ... } = usePromptInput()`、
> `mentionMenuLevel.value === 'files'` / `mentionMenuLevel.value === 'bots'` 两段 keydown 分支（Step 5(b) 的落点）。
> 任一锚点找不到 = STOP。

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: MED
- **Depends on**: none
- **Category**: bug
- **Planned at**: commit `b9554901`，2026-12-01
- **并行归属**：`frontend/src/components/ForebrainPromptTextarea.vue` + `.test.ts` 已与 agent 45 对表
  （peer 回复：它在这两个文件里的改动已收尾、不会再碰；它删的是 `.forebrain-menu-head`/padding，
  与本计划的追加点不重叠）。追加即可，不要重排它的改动。
- **owner 裁决（2026-12-01，两次 user_interaction）**：
  1. web 的同型缺陷**本期一并修**，先与 agent 45 对表（已完成）；
  2. 0 候选菜单**本期一并修**：↑/↓/Tab 还给历史与队列；`/` 选择器同一条规则一并修；
  3. web 的「0 候选层吞掉 Enter」**本期一并修**（只有真的有待选项时才 consume）；
  4. 0 候选 @ 菜单的**视觉保持现状**（仍画 8 行块 + 一行 `(no matching files)`，只是不再扣押键盘）——
     因此 `pkg/tui/render.go` / `reducer.go` 不动。

## Why this matters

owner 截图报障：在 TUI composer 里粘一个带 `@` 的 npm 包名（`@vscode/test-electron`）再回车发送，
composer 空着、却永远挂着 `(no matching files)` 的 @ 选择器，footer（模型/上下文占用那行）也跟着消失；
↑/↓ 历史回溯和 Tab 跟发在这一屏上全部失灵，只能靠敲一个无关字符或 Esc 才能恢复。

根因不是渲染，而是**派生状态没人重新派生**：@ 选择器（和 / 选择器）是从「草稿 + 光标」算出来的，
只有一个入口 `ComposerState.HandleDraftUpdate` 会重算它，而「清空 composer」的那条公共复位
`streamState.resetComposerForActiveRunDraft` 记得清 `SlashOverlay`、忘了清 `MentionOverlay`。
第二个后果同源：选择器的「是否持有键盘」闸门只看 `Active`、不看有没有候选行，于是一个 0 候选的空菜单
也会吃掉 ↑/↓/Tab，并在 Enter 时阻止输入层发布「草稿已空」——这恰好把上面的复位漏洞掩盖成常态。
web composer 是同一形状的第二份实现（`submitForm` 直接写 `textInput.value = ''`，没有按草稿重算选择器）。

第三份形态在 web：菜单的 keydown 无论有没有可选项都先 `preventDefault`，于是草稿里带 `@token` 时 Enter 发不出去。
`/` 选择器又是同一个形状（0 匹配仍 `Active=true`），吃的也是同一批键。

修好之后：发送/排队/撤回/召回任何一条路径上，空 composer 就是空 composer——没有死菜单、没有吃掉的方向键、
footer 回来；0 候选的 @ 菜单与 0 匹配的 `/` 面板只保留「显示没有匹配」，不再扣押键盘；
web 在 0 候选的菜单层按 Enter 直接发送。

## Current state

### 现场证据（本计划写就时在隔离 home 里用 `run-forebrain` harness 复现，仓库未改）

工作目录/会话隔离：`export FOREBRAIN_RUN_WORK=$TMPDIR/forebrain-run-mention FOREBRAIN_RUN_SESSION=fb-mention FOREBRAIN_RUN_PORT=8771`。

① 空 composer 发送后菜单不消失、footer 消失：

```
$ .claude/skills/run-forebrain/driver.sh send '@vscode/test-electron'   # 菜单打开，显示 (no matching files)
$ .claude/skills/run-forebrain/driver.sh key Enter                     # 发送
── 屏幕（tail -12）──
───────────────────────────────────────────────────────────────────────────────
›
───────────────────────────────────────────────────────────────────────────────
  (no matching files)
(下面 7 行空白，本应是 footer 那行 deepseek/deepseek-chat)
```

② 同一屏按 ↑（本该回溯上一条 `hello first`）无任何反应；敲一个 `x` 后菜单消失、footer 回来
（证明状态没坏、只是没人重算）。③ 干净 composer 上按 ↑ 正常回溯出 `hello first`，
证明 ↑ 失灵确实是这个 0 候选菜单持有的键盘。④ 运行中把 `@vscode/test-electron` 打进 steer 框再按 Tab：
什么都不发生——消息没排队、草稿与菜单原地不动、`$D messages` 仍只有 `first turn`
（Tab 被 `hotkeyOverlayAccept` 吃掉）。⑤ 有候选时键盘归菜单照旧正常：`@` → ↓ → Enter 后 composer 变
`alpha.txt`（第二个候选，说明 ↓ 被消费且移动了选中），footer 在、没有发送。
⑥ `/` 选择器同一个形状：`submit 'hello first'` 后有历史，再输 `/zzzznosuchcommand`（面板显示
`No matching commands`），按 ↑ 后 composer **仍是** `/zzzznosuchcommand`——历史回溯被 0 匹配的 `/` 面板吃掉
（干净 composer 上 ↑ 能回溯出 `hello first`，见 ③）。

### 代码链（file:line 是写就时的实测行号）

TUI：

- `pkg/tui/notify.go:2174-2199` — `ComposerState.HandleDraftUpdate`：草稿与光标的**唯一**入口，末尾调
  `c.updateMentionOverlay(draft)`。
- `pkg/tui/commands.go:3716-3747` — `updateMentionOverlay(draft)`：草稿里光标处没有 `@token` 就把
  `MentionOverlay = nil`；否则按 query 调 `turn.Search` 填 `Visible`（0 命中时 `Visible` 为空切片）。
- `pkg/tui/run.go:3658-3676` — `resetComposerForActiveRunDraft`，发送/排队/steer/`/命令` 重发/召回等
  **所有**「草稿已经离开 composer」的路径都走它（`grep -c "resetComposerForActiveRunDraft()" pkg/tui/run.go`
  = **20** 处调用；代表性几处：`run.go:1097` 空闲发送、`1414` /skills、
  `2128` 新会话、`2814` 重启发送、`3213` 召回排队项、`3490` 召回草稿、`4533` 起跑、`5256-5302` 运行中插话、
  `5578-5593`、`5828`、`5872`）。它清了 `SlashOverlay`，**没清 `MentionOverlay`**：

  ```go
  func (s *streamState) resetComposerForActiveRunDraft() {
      ...
      s.composer.PendingPastes = nil
      s.composer.Attachments = nil
      s.composer.SlashOverlay = nil      // ← 只清了 slash
      s.holdComposer = false
      ...
  }
  ```

- `pkg/tui/run.go:3868-3871` — 每次重画 composer 时把两个「谁持有键盘」闸门写给输入读取器
  （**两个字都只看 `Active`，不看有没有可选项**）：

  ```go
  overlay := state.composer.SlashOverlay
  mentionOv := state.composer.MentionOverlay
  slashOverlayActive.Store(overlay != nil && overlay.Active)          // ← 同样不看候选
  mentionOverlayActive.Store(mentionOv != nil && mentionOv.Active)    // ← 不看有没有候选行
  ```

- `pkg/tui/commands.go:3585-3590` — `/` 选择器在「没有精确/唯一前缀匹配」时**故意保持面板打开**
  （`o.Active = true` + `rebuildFiltered`，屏幕显示 `No matching commands`），于是 `Visible` 为空而
  `Active` 为真 —— 与 @ 的 0 候选菜单完全同形。
- `pkg/tui/run.go:3903-3904` — 行来源：`if mentionOv != nil && mentionOv.Active { rows = overlayRowsFromMention(mentionOv) }`。
- `pkg/tui/commands.go:3769-3782` — `overlayRowsFromMention`：`len(Visible) == 0` 时返回
  `[]OverlayRow{{Text: "(no matching files)"}}`。
- `pkg/tui/reducer.go:4683` — `if len(overlayRows) == 0 { … footer … }`：有菜单行就**不画 footer**，
  所以死菜单顺带抹掉 footer（这解释了截图里那行消失）。
- `pkg/tui/input_events.go:93-96` — 闸门契约原文：
  「mentionOverlayActive gates whether Up/Down route to overlay nav and Tab routes to overlay-accept
  instead of queue-follow-up.」
  消费点：`input_events.go:1435`（↑/↓ 走 overlay nav 而不是历史）、`:1690`（Tab 走 overlay accept 而不是跟发）。
- `pkg/tui/input_events.go:1778-1790` — Enter 时**只要任一闸门为真就不发布空草稿**：

  ```go
  if !slashOverlayActive.Load() && !mentionOverlayActive.Load() {
      ch <- inputEvent{kind: inputEventDraft, draft: "", cursor: 0}
  }
  ```

  所以 0 候选菜单开着时，Enter 发送不会把「草稿已空」告诉上层，`HandleDraftUpdate("")` 不会跑
  → 选择器原地不动（这就是截图状态的直接形成机制）。
- 已有的「显式清」先例（说明这是被漏掉的同义重复，不是新语义）：`run.go` 里有三处手写
  `composer.MentionOverlay = nil` —— `:934`（Esc 收起选择器）、`:2723`（`applyComposerDraft` 切视图，
  与 `SlashOverlay` 成对清）、`:5280`（运行中插话路径，与 `SlashOverlay` 成对清）。
  `grep -n "composer\.MentionOverlay = nil" pkg/tui/run.go` 今天 3 处命中，其中 `s.composer.` 形式只有
  `:2723` 一处（另两处写作 `state.composer.`）。

web（第二份实现，同一语义）：

- `frontend/src/components/ForebrainPromptTextarea.vue:504-535` — `syncMentionState()`：按 textarea 的
  value + 光标重算 `slashOpen`/`mentionOpen`（两个选择器都在这一个函数里）。
- 触发点只有键盘/组合输入：`onInput()`（`:789`，`emit('typed')` 后调 `syncMentionState()`）与
  `onCompositionEnd()`（`:798`，`nextTick(() => syncMentionState())`，现成的写法先例）；
  `acceptMention` 的 `keepOpen` 分支还有一处（`:485`）。全文件 `grep -c "syncMentionState()"` = **4**。
- 已有一个「按草稿变化跑一次」的 watcher：`:328 watch(() => textInput.value, async (text) => {…})`，
  但它只查 slash 参数提示（`lockedCommandName` + `slashCommands` 查询），与选择器无关；
  `computed/nextTick/ref/watch` 都已 import。
- `frontend/src/components/ForebrainPromptTextarea.vue:886` — 菜单渲染条件
  `<div v-if="!slashOpen && mentionOpen" class="forebrain-menu" role="menu" …>`：只要 `mentionOpen` 还是真就画。
- `ai-elements-vue/packages/elements/src/prompt-input/context.ts:104-106` — `clearInput = () => { textInput.value = '' }`；
  `:128-178` `submitForm()` 在 `onSubmit` 成功后调 `clearInput()` + `clearFiles()`：**直接写 ref，
  没有 input 事件**，所以 `syncMentionState()` 不跑，菜单留在空 textarea 上。
  同一个 `clearInput` 也是宿主（撤回/召回）清空的通道。
- 本文件没有 `watch(() => textInput.value, …)` 与选择器同步（只有 `:328` 的 slash 参数提示查询）。
- `frontend/src/components/ForebrainPromptTextarea.vue:625-706` — keydown 里三层菜单各自
  `preventDefault`：root 层 `ArrowRight/Tab/Enter → openSubmenu`（`:639-643`）；files 层
  `ArrowUp/ArrowDown`（`:647-660`）与 `Tab/Enter`（`:661-667`）**无论有没有候选都先吞键**，候选为空时只是什么都不做；
  bots 层同形（`:669-706`）。所以在 web 上草稿含 `@vscode/test-electron` 时按 Enter **发不出去**
  （root 层进子菜单、files 层 0 候选时吞掉），只能点发送按钮或先按 Esc ——
  与计划给 TUI 立的「0 候选不持键」同一条规则在 web 的缺席。
- `plans/416` 的 own 索引：`plans/README.md` 是 **git tracked** 文件（`git ls-files plans/README.md` 命中），
  所以计划文件与索引行都属于本计划要改的东西（见 Scope / Done criteria）。

### 仓库约定

- 选择器语义属 `pkg/turn`（`TokenAtCursor`/`Search`/`Accept`），TUI 只做「终端视图」——
  这条注释在 `pkg/tui/commands.go:3698-3702`，别把逻辑搬进 `pkg/tui`。
- 断言模式照既有测试：
  - TUI 状态级：`pkg/tui/chat_session_test.go:12628 TestUpdateMentionOverlayLifecycle`
    （`newMentionTestRoot(t)` + `ComposerState.HandleDraftUpdate`）。
  - TUI 渲染级：`pkg/tui/run_test.go:7531 TestIdleSubagentViewHasNoInputBox`
    （`renderComposerWithState(renderer, state)` → `renderer.buildComposerBlock(renderer.composerState, 100)`
    → `stripANSI(strings.Join(block.lines, "\n"))` 断言）。
  - web：`frontend/src/components/ForebrainPromptTextarea.test.ts:339-352`（`mountComposer()` +
    `textarea.element.value = …` + `trigger('input')` + `findAll('[role="menu"]')`）。
- 不为不可达状态写防御代码；取值用白名单收尾（owner 常设规则）。

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| TUI 定点测试 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestComposerPickersHoldTheKeyboardOnlyWithRows' -count=1` | ok，且新用例单独跑时 `--- PASS` |
| TUI 包级回归 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1` | `ok`（约 200–220s） |
| TUI 构建 | `CGO_ENABLED=1 go build -tags fts5 -o ./build/bin/forebrain ./cmd/forebrain` | exit 0 |
| vet / gofmt | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` / `gofmt -l pkg/tui` | exit 0 / 无输出 |
| web 定点 | `cd frontend && corepack pnpm vitest run src/components/ForebrainPromptTextarea.test.ts` | 23 passed（21 现有 + 2 新） |
| web 类型 | `cd frontend && corepack pnpm typecheck` | exit 0 |
| 真机驱动 | `.claude/skills/run-forebrain/driver.sh`（`build`/`reset`/`start`/`send`/`key`/`screen`/`stop`） | 见 Step 4 |

注意：

- `go test ./pkg/tui` 若在 `pkg/pdf` 的 cgo 步炸，按 `FOREBRAIN.md` 导出
  `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"` 再跑（环境问题，不是被改代码的问题）。
- 在 agent 会话里跑包级/全量测试用临时 home：`FOREBRAIN_HOME="$(mktemp -d)" …`。
- 驱动 TUI 前必须 `driver.sh build`（`start` 只在二进制缺失时才 build，旧二进制会让改动「看起来没生效」）；
  用**自己的** work/session/port，避免与其它会话抢默认实例。

## Scope

**In scope**（只准改这些文件）：

- `pkg/tui/run.go` —— 三处：`resetComposerForActiveRunDraft` 清 `MentionOverlay`；`slashOverlayActive` 与
  `mentionOverlayActive` 两个闸门都加「有可选项」。
- `pkg/tui/chat_session_test.go` —— 新增回归用例（放 `TestUpdateMentionOverlayLifecycle` 之后）：@ 的复位+闸门、
  `/` 的闸门各一段断言（可以是一个用例里的两段，也可以两个用例，执行者选一个并保持一致）。
- `frontend/src/components/ForebrainPromptTextarea.vue` —— 追加 `textInput` 后置 watcher；把三个菜单层的
  keydown 守卫改成「有可选项才吞键」（追加/就地改这几行，不重排他人改动）。
- `frontend/src/components/ForebrainPromptTextarea.test.ts` —— 新增两个用例（追加）。
- `plans/416-composer-pickers-follow-the-draft.md` 与 `plans/README.md` —— 计划正文与索引回填（两个都是 git tracked）。

**Out of scope**（明确不碰）：

- `pkg/tui/commands.go`（选择器语义与 `(no matching files)` / `No matching commands` 文案**和面板高度**都不动：
  owner 2026-12-01 裁决「保留现状（仍画 8 行块 + 提示行）」）、`pkg/tui/reducer.go` / `render.go`（渲染不动）、
  `pkg/tui/input_events.go`（闸门的**消费**侧不动，只改 `run.go` 的写入侧）、`pkg/turn/**`（引擎不动）。
- `ai-elements-vue/packages/elements/src/prompt-input/context.ts`（`clearInput` 是宿主契约，另一个 workspace 包，
  本期不改；web 的修复落在组件侧）。
- `pkg/tui/run.go` 里已有的三处手写 `composer.MentionOverlay = nil`（`:934` Esc、`:2723` `applyComposerDraft`、
  `:5280` 插话）—— 修好后前两条与新增那条冗余但语义正确，**本期不动**
  （少一处改动 = 少一处风险；见 Maintenance notes）。
- `editors/vscode/**`（另一个 agent 的活跃区）、`frontend/src/components/chat/ComposerPlusMenu.vue`、
  `frontend/src/assets/main.css`。
- 其它任何「@ 选择器要不要在粘贴时打开」的取舍：**保持现状**（粘贴就是插入文本，选择器跟随草稿）。
  这是设计问题不是本 bug，另议。

## Steps

### Step 1: 先写真机复现，确认基线是坏的（不改代码）

```bash
export FOREBRAIN_RUN_WORK=$TMPDIR/forebrain-run-mention FOREBRAIN_RUN_SESSION=fb-mention FOREBRAIN_RUN_PORT=8771
D=.claude/skills/run-forebrain/driver.sh
$D build                       # 基线二进制（pkg/tui 干净，HEAD = b9554901）
$D stop >/dev/null 2>&1 || true
$D reset >/dev/null 2>&1
$D start reply ok
$D submit 'hello first'
$D wait 'Worked for' 25 >/dev/null 2>&1
$D send '@vscode/test-electron'; sleep 0.5
$D key Enter; sleep 1
$D screen | tail -12          # 期望：`›` 空行 + `(no matching files)`，没有 footer 行
$D key Up; sleep 0.8
$D screen | tail -12          # 期望（坏基线）：composer 仍空——↑ 被死菜单吃掉
```

**Verify**：两次 `screen` 都按上面「期望」出现（这就是要修的那一屏）。

### Step 2: 写 TUI 回归用例，确认它是红的

在 `pkg/tui/chat_session_test.go` 里 `TestUpdateMentionOverlayLifecycle` 之后追加。
这个用例在**本计划写就时已用 `go test -overlay`（仓库树零改动）跑过**：打上 Step 3 的三行后 PASS，
整包 `./pkg/tui` `ok`（212s）；不打补丁时红在第一条 `a picker with no candidates claimed the keyboard`。

```go
// 选择器是从草稿派生出来的，而「谁持有键盘」的闸门必须与「有没有可选项」一致：
// 0 候选的 @ 菜单（"(no matching files)"）与 0 匹配的 / 面板（"No matching commands"）都不该
// 扣押 ↑/↓/Tab，也不该在 Enter 时抑制「草稿已空」的回声；反过来，有可选项时它们照旧持键。
func TestComposerPickersHoldTheKeyboardOnlyWithRows(t *testing.T) {
	newMentionTestRoot(t)
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	state := &streamState{sessionID: "conv", session: &fakeSession{}}
	t.Cleanup(func() {
		mentionOverlayActive.Store(false)
		slashOverlayActive.Store(false)
		composerReadOnly.Store(false)
		setMentionRoot("")
	})

	// 0 候选的 @ 菜单：画出来，但不持键。
	draft := "@vscode/test-electron"
	state.composer.Cursor = len([]rune(draft))
	state.composer.HandleDraftUpdate(draft, nil)
	if state.composer.MentionOverlay == nil {
		t.Fatalf("fixture: %q must open the picker", draft)
	}
	renderComposerWithState(renderer, state)
	lines := stripANSI(strings.Join(renderer.buildComposerBlock(renderer.composerState, 100).lines, "\n"))
	if !strings.Contains(lines, "(no matching files)") {
		t.Fatalf("fixture: the empty menu must be drawn, got %q", lines)
	}
	if mentionOverlayActive.Load() {
		t.Fatal("a picker with no candidates claimed the keyboard")
	}

	// 发送路径：草稿走了，选择器不能留下（resetComposerForActiveRunDraft）。
	state.composer.Text = draft
	state.resetComposerForActiveRunDraft()
	renderComposerWithState(renderer, state)
	if state.composer.MentionOverlay != nil {
		t.Fatalf("the emptied draft kept the picker: %#v", state.composer.MentionOverlay)
	}
	if mentionOverlayActive.Load() {
		t.Fatal("the emptied draft still claims the keyboard")
	}
	lines = stripANSI(strings.Join(renderer.buildComposerBlock(renderer.composerState, 100).lines, "\n"))
	if strings.Contains(lines, "(no matching files)") {
		t.Fatalf("the composer still draws the dead menu: %q", lines)
	}

	// 有候选时闸门照旧：rows 在，方向键归菜单。
	state.composer.Cursor = 1
	state.composer.HandleDraftUpdate("@", nil)
	renderComposerWithState(renderer, state)
	if !mentionOverlayActive.Load() {
		t.Fatal("a picker with rows must keep the arrow keys")
	}

	// / 选择器同一个形状：0 匹配时面板自己写着 "No matching commands"，但仍 Active=true。
	cmd := "/zzzznosuchcommand"
	state.composer.Cursor = len([]rune(cmd))
	state.composer.HandleDraftUpdate(cmd, nil)
	if state.composer.SlashOverlay == nil {
		t.Fatalf("fixture: %q must open the slash picker", cmd)
	}
	if len(state.composer.SlashOverlay.Visible) != 0 {
		t.Fatalf("fixture: %q must match nothing, got %d rows", cmd, len(state.composer.SlashOverlay.Visible))
	}
	renderComposerWithState(renderer, state)
	if slashOverlayActive.Load() {
		t.Fatal("a slash picker with no matches claimed the keyboard")
	}

	// 有匹配的 / 查询（内建命令表里 /mod 恰好只命中一个）仍归菜单。
	state.composer.Cursor = len([]rune("/mod"))
	state.composer.HandleDraftUpdate("/mod", nil)
	renderComposerWithState(renderer, state)
	if state.composer.SlashOverlay == nil || len(state.composer.SlashOverlay.Visible) == 0 {
		t.Fatalf("fixture: /mod must match something: %+v", state.composer.SlashOverlay)
	}
	if !slashOverlayActive.Load() {
		t.Fatal("a slash picker with matches must keep the arrow keys")
	}
}
```

**Verify**：`CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestComposerPickersHoldTheKeyboardOnlyWithRows' -count=1`
→ **FAIL**，第一条失败是 `a picker with no candidates claimed the keyboard`。
（若先红在 fixture 的两条 `fixture:` 断言上，`newMentionTestRoot`/内建命令表的形状与本计划不符 —— STOP 报告，
不要改断言去迁就；`/mod` 的命中数在基线实测 = 1，`/` = 27，`/hel` = 0。）

### Step 3: 修 TUI（三处，全在 `pkg/tui/run.go`）

(a) `resetComposerForActiveRunDraft`（`run.go:3658-3676`）里，在 `s.composer.SlashOverlay = nil` 之后加一行，
并在同处补一句注释（两个选择器都从草稿派生，草稿空了它们一起走——只清一个是本 bug 的形态）：

```go
	s.composer.PendingPastes = nil
	s.composer.Attachments = nil
	s.composer.SlashOverlay = nil
	s.composer.MentionOverlay = nil
	s.holdComposer = false
```

(b) `renderComposerWithState`（`run.go:3868-3872`）的两个闸门都加「有可选项」，并给这行补一句注释
（「0 候选只显示没有匹配，不扣押 ↑/↓/Tab；它开着时 Enter 也不再抑制空草稿的回声」）：

```go
	slashOverlayActive.Store(overlay != nil && overlay.Active && len(overlay.Visible) > 0)
	mentionOverlayActive.Store(mentionOv != nil && mentionOv.Active && len(mentionOv.Visible) > 0)
```

`pkg/tui/input_events.go:93-96` 那段闸门契约注释**一个字都不要改**（它描述的仍是「菜单持有键盘」，
本计划只是让写入侧符合它）。

**Verify**：
- `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestComposerPickersHoldTheKeyboardOnlyWithRows' -count=1` → `ok`
- `gofmt -l pkg/tui` → 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` → exit 0

### Step 4: 真机验证 TUI 的六个场景

先 `$D build`（改了 Go 代码就必须重建，否则跑的是旧二进制）。下表每行都在同一个隔离 home/proj 里跑，
每条之间用 `$D reset` 重来。`proj/` 目录是 `$D start` 才建的，多候选场景要在 **start 之后**造文件：

```bash
printf 'a\n' > "$FOREBRAIN_RUN_WORK/proj/alpha.txt"
printf 'b\n' > "$FOREBRAIN_RUN_WORK/proj/beta.txt"
```

| 场景 | 操作（`$D` = `.claude/skills/run-forebrain/driver.sh`） | 预期 |
|---|---|---|
| S1 报障复现 | `start reply ok` → `submit 'hello first'` → `wait 'Worked for' 25` → `send '@vscode/test-electron'` → `key Enter` | composer 只有 `›` 空行、**没有** `(no matching files)`，footer 行**回来**（形如 `deepseek/deepseek-chat … 100%/200k`；窗口大小取决于 seeded 模型，**不要写死百分比与 1M**，只核对「模型名 + 百分比 + 窗口」这行在）（修复前：三者都相反） |
| S2 键盘归还 | S1 之后 `key Up` | composer 出现 `@vscode/test-electron`（历史回溯恢复；修复前 ↑ 无任何反应） |
| S3 有候选仍持键 | 造好 alpha/beta 后：`start reply ok` → `send '@'` → `key Down` → `key Enter` | composer 变 `alpha.txt`（第二个候选 ⇒ ↓ 确实由菜单消费并移动了选中），footer 在，`$D messages` 没有新增（没被发送） |
| S4 排队路径（Tab） | `start hang` → `submit 'first turn'` → `wait 'esc to interrupt' 25` → `send '@vscode/test-electron'` → `key Tab` | 那条消息进入排队预览、composer 清空、**没有**菜单；`$D messages` 仍只有 `first turn`（修复前：Tab 被空菜单吃掉，草稿和菜单原地不动） |
| S5 无 @ 的普通回归 | `start reply ok` → `submit 'plain message'` → `wait 'Worked for' 25` | 正常发送、composer 干净、footer 在（改动没有波及普通路径） |
| S6 `/` 选择器 | `start reply ok` → `submit 'hello first'` → `wait 'Worked for' 25` → `send '/zzzznosuchcommand'` → `key Up` | composer 变回 `hello first`（历史回溯恢复；修复前 ↑ 被 `No matching commands` 面板吃掉、草稿不动）；再 `send '/mod'` → `key Down` → 面板仍在、↓ 不落到历史（有匹配时照旧持键） |

**Verify**：六条全部符合预期；S1/S2/S4/S6 各留一次 `$D screen` 的输出（S1/S2 用 `tail -14`，S6 用 `sed -n 14,32p`）进报告。

### Step 5: 修 web composer（两处，都在 `ForebrainPromptTextarea.vue`，追加/就地改，不重排他人改动）

(a) 草稿被程序化改写时重算选择器。紧挨**既有**的 `:328` watcher
（`watch(() => textInput.value, async (text) => {…}`，它只管 slash 参数提示）之后新增一个独立 watcher：

```ts
// 草稿不只被键盘改：提交会把它清空（宿主 submitForm → clearInput 直接写 ref），
// 撤回/召回也会整段写回。两个选择器都是按草稿算出来的，这类写入必须同样重算，
// 否则 @ 菜单会留在空输入框上，什么都不显示也关不掉。
watch(
  () => textInput.value,
  () => {
    nextTick(() => syncMentionState())
  },
)
```

三点必须照做：
- **不要**把这一句塞进 `:328` 那个 watcher 体内——它开头就按 `lockedCommandName` 早退
  （`if (!name) { hintCommand.value = null; return }`），早退之后的行不会跑。
- `nextTick` 是承重的：`syncMentionState()` 读的是 textarea DOM 的 `value`/`selectionStart`，
  而 `textInput` 通过 `v-model` 落到 DOM；pre-flush 里直接调会读到旧值。`nextTick` + `syncMentionState`
  是文件里已有的写法（`onCompositionEnd`，`:798`）；`watch`/`nextTick` 都已 import。
- 函数声明会提升，watcher 写在 `syncMentionState` 定义（`:504`）之前也能调到它。

(b) 0 候选的菜单层不再吞键（owner 2026-12-01 裁决：「只有真的有待选项时才 consume」）。
`handleKeyDown` 里三处，**只改 files 与 bots 两层；root 层不动**（它永远有 `Bots`/`Files` 两行可选项，
Enter 进子菜单是它的正常语义）：

```ts
  if (mentionOpen.value && mentionMenuLevel.value === 'files') {
    if (e.key === 'ArrowLeft') { … return }            // 不变：返回上一级永远可用
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      const len = fileCandidates.value.length
      if (len === 0) return                            // 没有候选行：把方向键还给默认行为
      e.stopPropagation()
      e.preventDefault()
      …                                                // 其余原样
      return
    }
    if (e.key === 'Tab' || (e.key === 'Enter' && !e.shiftKey)) {
      const cand = fileCandidates.value[highlightIndex.value]
      if (!cand) return                                // 没有可选行：Enter 发送 / Tab 走焦点
      e.preventDefault()
      void applyFileCandidate(cand)
      return
    }
  }
```

bots 层（`filteredBots`，变量名是 `bot` 而不是 `cand`）照同样的形状改四处：
`ArrowDown`/`ArrowUp` 把 `len === 0` 的早退提到 `stopPropagation`/`preventDefault` 之前；
`Enter`/`Tab` 改成 `const bot = filteredBots.value[highlightIndex.value]; if (!bot) return;` 再 `preventDefault` + `applyMention(bot)`。
注意顺序：`len === 0` / `!cand` / `!bot` 的早退必须放在 `preventDefault()` **之前**（放到后面等于没改）。

**Verify**：`cd frontend && corepack pnpm typecheck` → exit 0；
`cd frontend && corepack pnpm vitest run src/components/ForebrainPromptTextarea.test.ts` → 21 passed（本步尚未加用例）。

### Step 6: 写 web 回归用例，确认它们先红后绿

在 `frontend/src/components/ForebrainPromptTextarea.test.ts` 的 `describe('ForebrainPromptTextarea', …)` 内追加
（位置：`ignores a mid-word @` 用例之后）。两条都用 `vi.waitFor`（该文件 `:370` 已有此写法）——
**不要数 `nextTick`**：watcher 里再套 `nextTick` 会比一次 DOM 更新多一轮 render，两次 `nextTick` 之后菜单仍在
（实测 tick2=1、tick3=0），照抄「两次 nextTick」会得到一条永远红的用例。

```ts
// 提交/撤回把草稿清空时走的是宿主对 ref 的直接写（submitForm 的 clearInput），没有 input 事件：
// 选择器必须跟着草稿一起走，否则 @ 菜单留在空输入框上。
it('closes the @ picker when the host clears the draft for a submission', async () => {
  const search = vi.spyOn(forebrainApi, 'mentionSearch').mockResolvedValue({ query: '', records: [] })
  try {
    const { composer, context } = mountComposer()
    const textarea = composer.find('textarea')
    const draft = '@vscode/test-electron'
    ;(textarea.element as HTMLTextAreaElement).value = draft
    ;(textarea.element as HTMLTextAreaElement).setSelectionRange(draft.length, draft.length)
    await textarea.trigger('input')
    await nextTick()
    expect(composer.findAll('[role="menu"]').length).toBeGreaterThan(0)

    context().setTextInput('')          // 就是 clearInput() 做的那一次写入
    await vi.waitFor(() => expect(composer.findAll('[role="menu"]')).toHaveLength(0))
  } finally {
    search.mockRestore()
  }
})

// 0 候选的层不吞 Enter：光标停在 @vscode/test-electron 上时，进到「Files」子菜单看见没有匹配，
// 再按 Enter 必须把消息发出去（修复前这一下被 preventDefault 吞掉，消息发不出去）。
it('sends on Enter from a menu level with nothing to pick', async () => {
  const search = vi.spyOn(forebrainApi, 'mentionSearch').mockResolvedValue({ query: '', records: [] })
  try {
    const { wrapper, composer } = mountComposer()
    const textarea = composer.find('textarea')
    const draft = '@vscode/test-electron'
    ;(textarea.element as HTMLTextAreaElement).value = draft
    ;(textarea.element as HTMLTextAreaElement).setSelectionRange(draft.length, draft.length)
    await textarea.trigger('input')
    await nextTick()

    await textarea.trigger('keydown', { key: 'ArrowDown' })   // root 高亮移到 Files
    await textarea.trigger('keydown', { key: 'Enter' })       // 进 Files 子菜单，0 候选
    await vi.waitFor(() => expect(search).toHaveBeenCalled())

    await textarea.trigger('keydown', { key: 'Enter' })       // 没有可选行 → 必须落到发送
    await vi.waitFor(() => expect(wrapper.emitted('submit')).toHaveLength(1))
    await vi.waitFor(() => expect(composer.findAll('[role="menu"]')).toHaveLength(0))
  } finally {
    search.mockRestore()
  }
})
```

（`mountComposer` 无需改：`PromptInputProvider` 自带 `onSubmit: msg => emit('submit', msg)`
（`ai-elements-vue/.../PromptInputProvider.vue:15-26`），所以 `wrapper.emitted('submit')` 直接可用。）

**Verify（先红）**：`cd frontend && corepack pnpm vitest run src/components/ForebrainPromptTextarea.test.ts`
→ 2 failed（第一条卡在 `toHaveLength(0)` 超时，第二条 `submit` 一直没有 emit）。
**再验绿**：Step 5 的两处改动在位后两条通过；若某条已绿，把对应改动临时注释掉跑一次确认它变红，立即恢复
（不得把注释版留在工作区）。


### Step 7: 收口门禁

```bash
gofmt -l pkg/tui
CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui
CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -count=1
cd frontend && corepack pnpm typecheck && corepack pnpm vitest run src/components/ForebrainPromptTextarea.test.ts
```

**Verify**：gofmt 无输出；vet/typecheck exit 0；`./pkg/tui` `ok`、`./pkg/turn` `ok`、web **23** passed。
再跑 `git status --porcelain` 核对改动集合：本计划的改动只有 in-scope 六项（`pkg/tui/run.go`、
`pkg/tui/chat_session_test.go`、`frontend/src/components/ForebrainPromptTextarea.vue`、
`frontend/src/components/ForebrainPromptTextarea.test.ts`、本计划文件、`plans/README.md`），
其余仍是既有的他人未提交改动，一律不动。

### Step 8: 更新索引

`plans/README.md` **已经有本计划的两处条目**（写计划时同一回合加的），所以本步是**回填**而不是新增：

1. `## 计划列表` 里 `[416-composer-pickers-follow-the-draft]` 那一行（当前 `:2221`，状态 `TODO`）
   → 把状态改成 `DONE`，并在状态格里补一行实施/验收证据（改了几个文件、定点用例名、真机 S1–S6 结果）。
2. `## 最新审核信息` 顶部那条 2026-12-01 条目（当前 `:8`）→ 末尾追加完成证据同样的一段
   （反过来若还没实施完，就保持 TODO，不要提前写 DONE）。

**Verify**：`grep -n "416-composer-pickers-follow-the-draft" plans/README.md` → 仍是 **2** 处命中
（新增第三处说明你重复索引了，改回）；两处状态一致（都 TODO 或都 DONE）。

## 行为变化矩阵

| 场景 | 旧行为 | 新行为 | 是否刻意 |
|---|---|---|---|
| 提交/排队/召回把草稿清空，且之前 @ 菜单开着 | 菜单原地不动、footer 消失、↑/↓/Tab 失灵，直到敲字或 Esc | 菜单随草稿一起消失，footer 立刻回来 | **刻意修复（本 bug）** |
| 0 候选的 @ 菜单开着，按 ↑/↓ | 被菜单吃掉（`MoveSelection` 对空列表 no-op），历史回溯不可达 | 落到历史回溯 | **刻意修复（owner 裁决）** |
| 0 候选的 @ 菜单开着，按 Tab | 走 `hotkeyOverlayAccept`，无候选 → 什么都不发生 | 落到 `hotkeyQueueFollowUp`（有草稿就排队） | **刻意修复（owner 裁决）** |
| 0 候选的 @ 菜单开着，按 Enter | 输入层**不**发布空草稿（闸门为真），菜单留下 | 发布空草稿 → 上层重算 → 菜单关；发送不变 | **刻意修复** |
| `/` 面板 **0 匹配**（`No matching commands`）时按 ↑/↓/Tab | 同样被面板吃掉：历史回溯与跟发不可达、Enter 也不发布空草稿回声 | 与 @ 同一规则：落到历史/跟发；有匹配（如 `/mod`）时照旧持键 | **刻意修复（owner 裁决）** |
| 有候选的 @ 菜单开着 | ↑/↓ 移动选中、Tab/Enter 接受 | **不变** | 保持 |
| 有候选的 @ 菜单开着时 Enter 接受（不发布空草稿，保住刚插入的 chip） | 保住 | **不变**（闸门仍为真） | 保持 |
| 粘贴带 `@` 的包名 | 打开选择器，显示没有匹配 | **不变**（选择器跟随草稿；是否该开是设计问题，见 Scope） | 保持 |
| web：点发送按钮/宿主清空草稿时 chat 菜单开着 | 菜单留着 | 菜单关闭（mention 与 slash 同一函数重算） | **刻意修复** |
| web：`@token` 光标在 token 里，菜单停在 **files / bots 层且该层 0 候选**时按 Enter | `preventDefault` 吞掉，消息发不出去 | 落到默认行为：**Enter 发送**（提交后菜单也随之关闭） | **刻意修复（owner 裁决）** |
| web：菜单停在 **root 层**（永远有 Bots/Files 两行）按 Enter | 进子菜单 | **不变**——root 层有可选项，Enter 仍归它；要到 files 层再 Enter 才发送 | 保持（有意保留，见 Maintenance） |

## Test plan

- TUI 新用例（`pkg/tui/chat_session_test.go`）：`TestComposerPickersHoldTheKeyboardOnlyWithRows`
  —— 覆盖：0 候选 @ 不持键、复位清 @ 选择器、渲染不再画 `(no matching files)`、@ 有候选仍持键、
  `/` 0 匹配不持键、`/mod` 有匹配仍持键（六个断言组）。
  结构照 `TestIdleSubagentViewHasNoInputBox`（渲染级断言）+ `TestUpdateMentionOverlayLifecycle`（夹具）。
  已用 `-overlay` 实测：不打补丁红在第一条、打上三行后 PASS、整包 `./pkg/tui` `ok`（212s）。
- web 新用例（`frontend/src/components/ForebrainPromptTextarea.test.ts`）两条：
  `closes the @ picker when the host clears the draft for a submission`（程序化清空 → 菜单关闭）与
  `sends on Enter from a menu level with nothing to pick`（0 候选层 → Enter 发送 + 菜单关闭）；
  两条都用 `vi.waitFor`，照 `ignores a mid-word @` 的 harness。
- 回归：`./pkg/tui` 整包（既有 200+ 用例，特别是 `TestReaderDoesNotEchoEmptyDraftAfterOverlayAccept`、
  `TestOverlayAcceptKeepsComposerAttachmentThroughSeedEcho` —— 它们手写 `mentionOverlayActive.Store(true)`，
  不依赖写入侧）；`./pkg/turn` 不改但跑一遍确认选择器语义未受影响；web 组件全文件用例。
- 真机：S1–S6（Step 4）+ web 定点（没有可脚本化的 web e2e，本条以组件用例为证）。

## Done criteria

全部成立：

- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestComposerPickersHoldTheKeyboardOnlyWithRows' -count=1` → ok
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1` → ok
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -count=1` → ok
- [ ] `gofmt -l pkg/tui` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` exit 0
- [ ] `cd frontend && corepack pnpm typecheck` exit 0；`corepack pnpm vitest run src/components/ForebrainPromptTextarea.test.ts` → **23 passed**
- [ ] `grep -c "composer\.MentionOverlay = nil" pkg/tui/run.go` → **4**（基线 3 处：`:934` Esc、`:2723`
      `applyComposerDraft`、`:5280` 插话；加上本计划在 `resetComposerForActiveRunDraft` 新增的一处）
- [ ] `grep -c "s\.composer\.MentionOverlay = nil" pkg/tui/run.go` → **2**（基线只有 `:2723` 一处写 `s.` 形式）
- [ ] `grep -c "len(mentionOv.Visible) > 0" pkg/tui/run.go` → 1；`grep -c "len(overlay.Visible) > 0" pkg/tui/run.go` → 1
- [ ] `grep -c "syncMentionState()" frontend/src/components/ForebrainPromptTextarea.vue` → **5**（基线 4：`:485`/`:504` 定义/`:789`/`:798`）
- [ ] `grep -c "() => textInput.value" frontend/src/components/ForebrainPromptTextarea.vue` → **3**
      （基线 **2**：`:158` 的 `modelValue` getter 与 `:328` 的 watcher；`grep -c` 数的是子串，不是 `watch(` 的次数）
- [ ] `grep -c "if (len === 0) return" frontend/src/components/ForebrainPromptTextarea.vue` → **3**
      （files 层的 `ArrowDown || ArrowUp` 合并在一个分支里 ⇒ 1 处；bots 层 `ArrowDown`、`ArrowUp` 分开 ⇒ 2 处）
- [ ] `grep -c "if (!cand) return" frontend/src/components/ForebrainPromptTextarea.vue` → **1**（files 层的 `Tab || Enter`）
- [ ] `grep -c "if (!bot) return" frontend/src/components/ForebrainPromptTextarea.vue` → **2**（bots 层的 Enter、Tab）
- [ ] 真机 S1–S6 全部符合预期，取证输出留在报告里
- [ ] `git status --porcelain` 里本计划的改动只有 in-scope 六项（两个 pkg/tui 文件、两个 web 文件、本计划、`plans/README.md`），
      其余仍是他人既有改动、无越界、无回退
- [ ] `plans/README.md` 的两处本计划条目已回填（仍只有 2 处命中）

## STOP conditions

- Step 1 的真机复现没有出现「空 composer + (no matching files) + 无 footer」——说明基线状态与计划不符，别继续。
- Step 2 的新用例**没有**在第一条「0 候选扣押键盘」断言上变红（例如先红在 fixture 上）：诊断错了，停下报告。
- Step 2 的红点落在 `/mod` 或 `/zzzznosuchcommand` 的 fixture 断言上（内建命令表形状变了）：
  先 `go test -tags fts5 ./pkg/tui -run 'TestSlash' -count=1` 找现有用例里可用的查询，按实测改 fixture 查询，
  其余断言不许放宽。
- 修完 TUI 后 `./pkg/tui` 出现与 `mention`/`overlay` 无关的失败（例如 `pkg/architecture` 那条预存红
  `TestTestFilesCorrespondToProductionFiles`）：那是已知预存问题，报告一行、不要顺手去修。
- web 的七个锚点任一消失（说明有人又改了那两个文件）：先 peer 对表，别硬合。
- web 用例在 watcher 在位时仍红：说明选择器还有第三个写入通道，回到 Step 5 重新定位，不要放宽断言。
- web 第二条用例（0 候选层按 Enter 发送）在守卫在位仍红：先确认 `wrapper.emitted('submit')` 在该 harness 里到底由
  `PromptInputProvider` 的默认 `onSubmit` 转发（`PromptInputProvider.vue:15-26`）；仍不 emit 就停下报告，
  不要改成「断言 preventDefault 被调用」这类不钉行为的写法。
- 任何一步需要动 out-of-scope 文件（尤其 `pkg/tui/commands.go`、`input_events.go`、`ai-elements-vue/**`）：
  停下报告，交 owner 裁决。

## Maintenance notes

- **不变量**：`MentionOverlay`/`SlashOverlay` 都是从「草稿 + 光标」派生的。今后任何「不经过键盘就改草稿」的
  新路径，要么走 `HandleDraftUpdate`，要么在同一处复位里把两个选择器一起清掉——两者只清一个是本 bug 的形态。
  同一形状的第三份实现（`editors/vscode/**` 的 composer）若将来自带选择器，也适用这条。
- **闸门语义**：`mentionOverlayActive`/`slashOverlayActive` 的契约是「菜单持有键盘」，因此它必须与「画了多少行」
  一致；判断只看 `Active` 不看 `len(Visible)` 会让空菜单扣押 ↑/↓/Tab。`input_events.go:93-96` 的注释未改，
  但写入侧已按「有行才算持有」实现——评审时看这条一致性。
- **reviewer 重点**：(1) `resetComposerForActiveRunDraft` 是否还有别的派生状态没清（本次只补了 mention）；
  (2) 两个闸门同时收窄后，真机 S3/S6 的「有可选项仍持有键盘」不能被破坏；(3) web 的 keydown 守卫早退必须在
  `preventDefault()` 之前（放到后面等于没改）。
- **web 的 root 层仍持 Enter（有意）**：root 菜单永远有 `Bots`/`Files` 两行，Enter 进子菜单是它的正常语义；
  从 root 进去到 0 候选的 files/bots 层后，Enter 才会落到发送。若将来 owner 要求「root 层也不持 Enter」，
  那属于改菜单语义本身，不在本条不变量内。
- **web 的 `mentionSearch` 重复拉取**：评审实测在 root 层打字时调用次数为 **0**（只有进 files 层才拉），
  所以新增的 watcher 不会让打字路径多发请求；若将来在 root 层加了预取，这条要重测。
- **刻意留着没动**：`run.go:934`（Esc）与 `:5280`（插话）两处手写 `MentionOverlay = nil`（修好后冗余但正确，
  删它只增风险；`:2723` 那处在 `applyComposerDraft` 里与 `SlashOverlay` 成对、也不是本期对象）；
  `ai-elements-vue` 的 `clearInput`/`submitForm`（宿主契约，另一个 workspace 包）；
  「粘贴带 @ 是否该打开选择器」的取舍（设计问题，另议）。

## 评审记录（2026-12-01，独立冷读）

一个只读 plan 评审在**自己的隔离 home**（`$TMPDIR/fb416-check`／session `fb416`／port 8781）上独立复现了本 bug
（空 composer + `(no matching files)` + footer 消失、↑ 无反应、Tab 无排队），并逐条核对了本计划的事实链，
结论 needs-rework → 四处机械错误已就地修掉（就是上面 Step 5 / Step 8 / Done criteria / Scope 里现在这版）：

1. Done criteria 的 `grep` 计数写错了形式：基线 `s.composer.MentionOverlay = nil` 只有 1 处（`:2723`），
   另两处写作 `state.composer.`；改完后 `composer.MentionOverlay = nil` 由 3 → 4、`s.` 形式由 1 → 2。
2. Step 8 原写「加一行索引 / 加一条条目」会重复——`plans/README.md` 的两处条目在写计划时已经存在，改为**回填状态**。
3. Step 5 的落点写错：`watch(mentionQuery, …)` 在 `syncMentionState` **之上**（`:287`），且 `:328` 已有一个
   `watch(() => textInput.value, …)`（只管 slash 参数提示）；落点改成紧跟它新增独立 watcher，并写明不能塞进它体内
   （它开头就早退）以及 `nextTick` 为何承重（`syncMentionState` 读 DOM）。
4. Done criteria 里 `grep -n "watch(\s*$"` 在基线即命中（`:131`），是空转判据；换成 `syncMentionState()` 计数 4 → 5
   与 `() => textInput.value` 计数 **2 → 3**（基线 2 处：`:158` 的 `modelValue` getter 与 `:328` 的 watcher，
   第一版把基线写成 1 是错的）。

评审另外给出的实证（可直接采信，执行时仍要自己复跑一遍）：

- `mentionOverlayActive` 的生产写入点只有 `run.go:3871`；`resetComposerForActiveRunDraft` 全仓 20 处调用。
- **没有第三条可达泄漏**：`clearComposer`（`run.go:2509`）一个选择器都不清，但它的生产调用者要么是
  「Ctrl+C 带文本」（输入层先发 `draft ""`，`HandleDraftUpdate` 已清），要么要求 reader 已空（此时 surface 也空，
  `clearComposer` 返回 false）——所以本期不加那行是对的。
- 用 `go test -overlay` 打上本计划的两行 TUI 改动后：新用例 PASS、`TestReaderDoesNotEchoEmptyDraftAfterOverlayAccept` /
  `TestOverlayAcceptKeepsComposerAttachmentThroughSeedEcho` / `TestUpdateMentionOverlayLifecycle` 均 PASS、
  整包 `./pkg/tui` `ok`（212s）；补丁二进制真机 S1–S4 全部符合预期。
- web：基线该测试文件 21 passed；发送按钮真实存在（`ChatView.vue:633`、`WorkshopView.vue:138`、`SubagentTab.vue:118`
  的 `PromptInputSubmit`）⇒ 该 web 缺陷可达；watcher 不会重复拉 `mentionSearch`（`watch(mentionQuery)` 只在 query 变化时取数）。
- 未跑：web 用例的「先红后绿」（评审未在仓库里写临时用例）——留给 Step 6 由执行者实证。

### 第二轮评审（同一评审模型，2026-12-01）与 owner 裁决

第二轮判「approve with changes」，两条实质发现已被采纳，并且各自又经本人独立复核：

1. **web 用例的两条 `nextTick` 永远红**：`submitForm → clearInput` 之后 watcher 里再套一层 `nextTick`，比一次
   DOM 更新多一轮 render（评审实测 tick2 仍 `menus=1`、tick3 才 0）。Step 6 的两条用例改成 `vi.waitFor`
   （该文件 `:370` 已有此写法），并在正文里写明「不要数 tick」。
2. **web 的 Enter 被菜单吞掉**：`ForebrainPromptTextarea.vue:625-706` 三层菜单无论有没有可选项都 `preventDefault`，
   于是草稿含 `@vscode/test-electron` 时 Enter 发不出去。**owner 2026-12-01 裁决：本期一并修**（「0 候选层不吞键」）。
3. **`/` 选择器同形**（`commands.go:3585-3590` 0 匹配仍 `Active=true`，`run.go:3870` 同一行闸门）：
   **owner 裁决：本期一并修**。Step 2 的用例已加 `/` 的两段断言，本人用 `-overlay` 实测：
   `/zzzznosuchcommand` → `Active=true Visible=0`、`/` → 27 行、`/mod` → 1 行、`/hel` → 0 行。
4. **S1 的 footer 期望写死 `100%/1M`**：评审在自己机器上看到 `100%/200k`；本人这边是 `100%/1M`。
   已改成「footer 那行回来（模型名 + 百分比 + 窗口）」，不写死数值。
5. **Scope 与 Done criteria 自相矛盾**：`plans/README.md` 是 git tracked（`git ls-files` 命中），
   已把计划文件与索引写进 in-scope，判据改成「本计划的改动只有 in-scope 六项」。
6. 行号漂移订正：`TestIdleSubagentViewHasNoInputBox` 在 `run_test.go:7531`（不是 7560），
   `rows = overlayRowsFromMention(...)` 在 `run.go:3904`（不是 3898）。

**另一条只有 owner 能定的视觉问题已裁**：修好后打字时那屏 0 候选 @ 菜单仍画成「8 行高、只有一行
`(no matching files)`、footer 让位」。owner 选 **保留现状**（不动 `composerMenuLines` 的固定高度——
它服务「列表变窄时高度不跳」的既有设计）；因此 `pkg/tui/render.go` / `reducer.go` 保持 out of scope。

**本人（本会话）对第二轮 TUI 结论的独立复核**：用 `go test -overlay`（仓库树零改动）把 Step 3 的三行与 Step 2
的用例一起跑——`TestComposerPickersHoldTheKeyboardOnlyWithRows` PASS，整包 `./pkg/tui` `ok`（212.494s），
含 `/` 闸门那行，没有既有用例被收窄打红。web 两处改动本人**未**独立复跑（临时 vitest 文件必须落在
`frontend/` 内才能解析 `@/` 别名），以评审的实测 + Step 6 的先红后绿为证。
