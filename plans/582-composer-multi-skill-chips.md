# Plan 582：TUI composer 任意位置 slash 选择技能、一条消息显式触发多技能，web/VS Code 语义对齐并用 chip 展示已选技能

- **Generated and delivered by**: deepseek/deepseek-flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **执行者须知**：按步骤顺序执行，每步跑验证命令并确认预期结果后再进下一步。触发
> "STOP conditions" 时停下报告，不要即兴发挥。**不要更新 `plans/README.md`**（评审方维护索引）。
> **禁止提交代码**（owner 手动提交）：不建分支、不 commit、不 push、不 stash；改动留在工作区。
>
> **Drift check（先跑）**：
> - `git diff --stat 7bc1f349..HEAD -- pkg/tui/commands.go pkg/tui/run.go pkg/tui/chat_surface.go pkg/tui/chat_session.go pkg/run/controller.go pkg/run/turn_input.go pkg/run/subagent.go pkg/run/orchestration_llm.go pkg/run/skills.go pkg/gateway/run_control.go pkg/gateway/api_extra_subagents.go frontend/src/lib/composerTokens.ts frontend/src/components/ForebrainPromptTextarea.vue editors/vscode/webview/src/components/ComposerBar.vue` 为空（若不为空，逐项对照下面 "Current state" 摘录；不一致 → STOP）
> - `grep -n '^func (o \*SlashOverlay) UpdateFromDraft' pkg/tui/commands.go` 有 1 行
> - `grep -n 'type ComposerSubmission struct' pkg/tui/run.go` 有 1 行
> - `grep -n '^func (s \*ChatSession) dispatchSurfaceContent' pkg/tui/chat_surface.go` 有 1 行
> - `grep -n '^type Input struct' pkg/run/controller.go` 有 1 行
> - `grep -n '^func (s \*Server) skillCommandPrompt' pkg/gateway/api_extra_subagents.go` 有 1 行
> - `grep -n '^export function parseSlash' frontend/src/lib/composerTokens.ts` 有 1 行
> - `grep -n 'data-testid="composer-argument-hint"' frontend/src/components/ForebrainPromptTextarea.vue` 至少 1 行
> - `grep -n 'data-testid="composer-argument-hint"' editors/vscode/webview/src/components/ComposerBar.vue` 至少 1 行
> 任一不符或锚点缺失 → STOP。

## Status

- **Priority**: P1
- **Effort**: L
- **Risk**: MED（跨 TUI / 引擎队列 / 网关 / web / VS Code；输入框镜像层影响光标对齐与测试断言）
- **Depends on**: none（只依赖已落地的 plan 034 任意位置 `/` 选择器基础，不做额外前置）
- **Category**: feature / ux / bug
- **Planned at**: commit `7bc1f349`, 2026-12-27
- **Issue**: 未发布（本次未带 `--issues`）

## Why this matters

owner 2026-12-27 的明确需求，四件事必须同日落在一个计划里：

1. TUI 的 `/` 技能选择器目前只在消息开头可靠；消息中间或消息开头已有 `/skill` 后再在其后输入 `/` 时，选择器仍会被"开头命令"分支抢走，无法在任意位置通过 slash 选择技能。
2. 一条消息只能可靠携带 **一个** 显式技能：TUI 的 `applySlashOutcome` 丢掉了 `turn.Result.Skills`，队列/steer/子代理输入结构只有单个 `SkillName/SkillPath`，`dispatchSurfaceContent` 还会对已展开的提示词重新解析并覆盖技能列表。用户写 `/improve 请 /audit 检查` 或正文中并列多个 `/skill` 时，只有第一个（或完全丢失）会真正加载。
3. web 空闲对话的 ws 路径已经携带 `sc.Skills`，但运行中 steer / 子代理 steer 网关只保留单技能；TUI 的队列输入同样只保留单技能。三端（TUI、web、VS Code webview 复用前端组件）必须语义一致：任意位置 `/skill` 均可选、可多个、按出现顺序去重、提交的原始文本保持不变。
4. web 与 VS Code 输入框里已选中的技能必须用 chip 组件展示（参考截图：软蓝胶囊 + 图标 + 技能名，嵌在正文中）。不照抄截图，采用项目现有 `--forebrain-brand-*` 设计令牌实现有设计感的紧凑药丸；chip 只做视觉呈现，不改变输入框提交的原始文本、光标模型与现有测试契约。

owner 已直接提出本期需求，视为已授权实施，不另行等待 `plans/WEB_REDESIGN_AND_GATEWAY_ACCESS/app-preview.html` 的设计稿确认。

## Current state（已核实，均为 `7bc1f349` 基线）

### 1. 共享词法与引擎技能列表（本计划不改，只依赖）

- `pkg/turn/composer_tokens.go`：`SlashTokenAtCursor(draft, cursor) (start, query, atStart, ok)` 用 **rune 偏移**，sigil 只能出现在开头或空白之后，`atStart` 表示第一个非空字符；`AcceptSlash(draft,start,end,name)` 把 `[start,end)` rune 替换成 `/name `。
- `pkg/turn/executor.go:30-39`：`turn.Execute` 已返回完整技能列表：
  ```go
  res := executeSlash(ctx, content)
  refs := SkillReferences(content)
  if res.SkillName != "" && res.SkillPath != "" {
      res.Skills = append([]SkillSelection{{Name: res.SkillName, Path: res.SkillPath}}, refs...)
  } else {
      res.Skills = refs
  }
  ```
- `pkg/turn/model.go:535-556`：`turn.TurnSubmission` 已有 `Skills []turn.SkillSelection`；`pkg/process/run_executor.go:138-147` 已优先用 `req.Skills`（`run.WithExplicitSkillSelections`），单对字段只是回退。
- `frontend/src/lib/composerTokens.ts` 与 Go 侧共享测试表 `pkg/turn/testdata/composer_tokens.json`，本计划只向该文件追加新导出函数，不改 `parseSlash/acceptSlash/parseMention` 语义。

### 2. TUI 选择器只在"开头分支优先"下解析（`pkg/tui/commands.go:3794-3840`）

```go
func (o *SlashOverlay) UpdateFromDraft(draft string, cursor int, session Session) bool {
	if o == nil { return false }
	if name, editing, _, ok := leadingSlashName(draft, cursor); ok {
		o.Inline = false
		...
		return true
	}
	start, query, _, ok := turn.SlashTokenAtCursor(draft, cursor)
	if !ok { return false }
	o.Inline = true
	o.TokenStart = start
	...
	return true
}
```

问题：草稿以 `/` 开头、光标移到后面的另一个 `/token`（如 `/improve 看 /aud`）时，`leadingSlashName` 仍返回 `ok=true`（`editing=false`），先命中并返回，后面的 `/aud` 永远打不开 inline 选择器。

`leadingSlashName`（3757-3788）用 `composerDisplayText(draft)` 的 rune 索引；`AcceptSlashSelection`（3851-3869）在 `Inline` 时用 rune 的 `[TokenStart, Cursor)` 调 `turn.AcceptSlash`；`SlashPickerSubmitLine`（3876-3896）只处理开头的 `!Inline` 选择器。

TUI 事件循环现状：

- 空闲循环 `pkg/tui/run.go:1024-1038`：`hotkeyOverlayAccept`（Tab）会接受 slash/mention 选择并 `seedReader`、`renderComposerWithState`。
- 空闲循环 1100-1135：Enter 只在 `overlay.Active && !overlay.Inline && len(Visible)>0 && HasPrefix(trimmed line, "/")` 时调用 `SlashPickerSubmitLine`，inline 选择器按 Enter **不会**接受高亮技能而是直接提交半截 `/imp`。
- 空闲循环 Esc 996-1006：先关 mention 再关 slash，已有。
- 运行中 `handleActiveRunInput`（`pkg/tui/run.go:5781+`）：
  - `inputEventDraft` 走 `state.composer.HandleDraftUpdate(draft, session)`，会打开 overlay；
  - `inputEventLine` 5830+：mention 接受后直接进入 `/` 分支或纯文本分支，**没有** inline Enter 接受，也**没有**开头 picker 的 `SlashPickerSubmitLine` 替换；
  - `hotkeyOverlayAccept` Tab 5916-5928 接受后 **没有 render**（外层主循环不一定重绘）；
  - Esc 分支 5930+ 只处理 roster / plan drawer / subagent view / MCP / withdraw / interrupt，**不会关闭** `SlashOverlay` / `MentionOverlay`。
- `pkg/tui/notify.go:2304-2336` `ComposerState.HandleDraftUpdate` 每次创建新 overlay 或复用后调用 `UpdateFromDraft`，无需改结构。

### 3. TUI 提交链只有单技能字段

- `pkg/tui/run.go:2675-2693` `ComposerSubmission` 有 `SkillName`、`SkillPath`，**没有** `Skills`。
- `composerSubmission`（3447-3461）→ `buildComposerSubmission`（3463-3485）只生成 Text/Parts/DisplayText/Attachments；没有按纯文本里的多个 `/skill` 填充列表。
- `queueInput`（3562-3571）只写 `run.Input.SkillName/SkillPath`。
- `rememberRestoredQueuedSubmission`（3503-3521）、`cloneComposerSubmission`（3982-3988）不保留列表；`restoreWithdrawnWork`（3913-3924）清空 `RawInput/GoalObjective/SkillName/SkillPath` 时也要清列表。
- `mergeComposerSubmissions`（4059-4139）注释写死 "A turn carries at most one goal objective and one explicit skill activation"，只保留第一个 `SkillName/SkillPath`。
- `expandSubagentSkillCommand`（3186-3207）与 `applySlashOutcome` 的 `ShouldContinueRun` 分支（6478-6494）都只设置单对字段，**丢掉 `outcome.Skills`**。
- `executeComposerSubmission`（4900-4932）→ `runTurnWithSkill`（4612）→ `runTurnWithDispatch`（4625）参数只有 `skillName, skillPath`；`DispatchSurfaceTurn` 调用（4709-4726）未传 `Skills`。另有 2 个调用方传空值（peer 4987、adopt 5176）和测试辅助 `pkg/tui/run_test.go:5188`。

### 4. `dispatchSurfaceContent` 会重解析并覆盖技能（`pkg/tui/chat_surface.go:236-379`）

```go
skillName := strings.TrimSpace(submission.SkillName)
skillPath := strings.TrimSpace(submission.SkillPath)
var skills []turn.SkillSelection
...
if !submission.LeadingImageChip {
    res, ok = s.slashCommandResult(ctx, sessionID, ch, userText)
}
if ok {
    if res.ShouldContinueRun {
        skills = res.Skills
        next := strings.TrimSpace(res.ContinueInput)
        if next != "" {
            rawInput = userText
            userText = next
            ...
            skillName = strings.TrimSpace(res.SkillName)
            skillPath = strings.TrimSpace(res.SkillPath)
        }
    } ...
} else {
    skills = turn.SkillReferences(userText)
}
```

当 TUI 已将开头 `/skill` 展开为 `UserText=ContinueInput`（模型提示词，不再以 `/` 开头）并带着 `Skills=[a,b]` 时，这里重新 `slashCommandResult(userText)`/`SkillReferences(userText)` 得到空列表，覆盖掉原本的技能；且 `skillName/skillPath` 只留单对。`dispatchUserTurnContent`（`pkg/tui/chat_session.go:3629-3682`）目前 `agBase = run.WithExplicitSkillSelection(agBase, skillName, skillPath)` 后再把 `req.Skills: skills` 交给引擎（`pkg/process/run_executor.go` 会优先用列表）。

### 5. 运行中队列 / steer / 子代理只保存单技能

- `pkg/run/controller.go:34-70` `run.Input` 只有 `SkillName`、`SkillPath`（注释明确是子代理视图 skill 命令的单选）。
- `pkg/run/turn_input.go:22-38` `TurnInputEntry` 同样只有单对；六个 copy 点（99 `enqueueEntry`、152 `takeSteersLocked` 区域、613 `DrainAll`、668 `Snapshot`、968 `SteerIfAttached`、1028 `steer`）都只复制单对；`cloneInput`（1390）不复制技能字段。
- `pkg/run/subagent.go`：
  - `steerEntries`（1380-1391）只写单对；
  - `mergeSteers`（1397-1430）从每个 steer 只收集单对并清空 merged 的单对；
  - 初始执行 3387-3390 只把 `in.SkillName/SkillPath` 转成 `skills`。
- `pkg/run/orchestration_llm.go:184-207` `steerMessages` 对每个 `TurnInputEntry` 只加载一次 `entry.SkillName/SkillPath`，`stepID := fmt.Sprintf("skill-steer-%d-%d", i, time.Now().UnixNano())`。
- `pkg/run/skills.go:624-661` 已有 `run.SkillSelection`、`WithExplicitSkillSelections(ctx, selections)`（去空、按小写名去重、覆盖 context 值）和 `WithExplicitSkillSelection` 单技能简写。

### 6. 网关：空闲 ws 已多技能，运行中/子代理输入只单技能

- `pkg/gateway/server.go:2393-2400` 非 batch 消息总会 `parseSlashCommandWithOptions`；2470-2490 处理 `sc.ShouldContinueRun`；2926-2952 把 `Skills: sc.Skills` 传给 `turn.TurnRequest`，空闲 ws 已能携带 `turn.Execute` 的完整列表。**本计划不改 `server.go` 生产代码**，只补回归测试。
- `pkg/gateway/run_control.go:75-91` `runInputRequest.input()` 只构造 Text/Display/Attachments/MentionImages；`handleRunInput`（131-181）调用 `modelText := s.skillCommandPrompt(&in)` 后 `withWebInputParts`、`q.Steer(in)`。
- `pkg/gateway/api_extra_subagents.go:239-268`：
  ```go
  func (s *Server) skillCommandPrompt(in *run.Input) string {
      line := strings.TrimSpace(in.Text)
      if !strings.HasPrefix(line, "/") { return "" }
      ...
      outcome := parseSlashCommandWithOptions(s, "", "webchat", line, turn.Context{}, nil)
      if strings.TrimSpace(outcome.SkillName) == "" && strings.TrimSpace(outcome.SkillPath) == "" { return "" }
      in.SkillName = strings.TrimSpace(outcome.SkillName)
      in.SkillPath = strings.TrimSpace(outcome.SkillPath)
      return strings.TrimSpace(outcome.ContinueInput)
  }
  ```
  没有写 `outcome.Skills`，且纯文本里的 `/skill`（非开头）直接返回空。
- `handleSubagentInput`（`pkg/gateway/api_extra_subagents.go:170-232`）只在 `strings.HasPrefix(in.Text, "/")` 时调用 `subagentCommandInput`，纯文本中的 inline skill 完全不会被解析；`subagentCommandInput`（270-296）依赖 `skillCommandPrompt` 的单对判断。
- `handleRunQueuedInput`（183-220）本身不解析技能，队列释放后由页面按原文经 ws 重发（ws 会重新解析），语义链保持"原文不丢"即可。

### 7. web / VS Code 输入框与测试基线

- `frontend/src/components/ForebrainPromptTextarea.vue`（1269 行）：
  - 顶部 import `lucide-vue-next` 的 `{ Bot, ChevronLeft, ChevronRight, ChevronUp, FileText, Folder }`；`composerTokens` 引入 `{ acceptSlash, parseMention, parseSlash }`。
  - 状态：`textInput` via `usePromptInput`、`setTextInput`、`textareaRef`、`isComposing`、`slashOpen/slashQuery/slashStart/slashCommands/slashHighlightIndex`、`hintCommand`、`argumentHint` 等。
  - `onMounted`（473-475）只 `nextTick(measureAttachments)`。
  - text watcher（577-583）`nextTick(syncMentionState)`；hint watcher（522-570）与 slash watcher（585-612）调用 `forebrainApi.slashCommands('webchat', query, {duringRun,sideConversation,subagentView})`；slash watcher 只把 `category==='skill'` 放进 `slashCommands`。
  - `syncMentionState`（731-760）读 `el.selectionStart`，`parseSlash` 打开 `slashOpen`；`applySlashCommand`（789-808）用 `acceptSlash` 替换 token；`onInput`（1025）emit typed + sync；IME `onCompositionEnd` `nextTick(syncMentionState)`。
  - 模板 1094-1108 区域：外层 `<div class="relative">` 包着 `<textarea ... :class="cn('max-h-48 min-h-11 w-full min-w-0 flex-1 resize-none overflow-y-auto rounded-none border-0 bg-transparent px-3 py-3 align-top text-base ... md:text-sm ... [field-sizing:fixed]', props.class)">` 和 argument hint overlay（`data-testid="composer-argument-hint"`，`pointer-events-none absolute inset-x-0 top-0 overflow-hidden whitespace-pre-wrap break-words px-3 py-3 text-base md:text-sm`）。
  - scoped style 从 1227 行起，已有 `.composer-att-fold` 示例。
- 设计令牌在 `frontend/src/assets/main.css`：浅色 `--forebrain-brand-soft:#EBF0F9`、`--forebrain-brand-border:#C3D2EC`、`--forebrain-brand-1:#1F4A9E`；暗色 `#1B2A46`/`#2C4573`/`#7EA2EA` 等，另有主题 accent 配色；组件直接用 `var(--forebrain-brand-*)` 即可自动跟随主题。
- `editors/vscode/webview/src/components/ComposerBar.vue:314-380` CSS 已有：
  ```css
  .wv-composer :deep(textarea) { font-size: 13px; }
  .wv-composer :deep([data-testid="composer-argument-hint"]) { font-size: 13px; }
  ```
  webview 复用 `@` 指向 frontend 组件的 `ForebrainPromptTextarea.vue`，使用 npm + `package-lock.json`；frontend 使用 pnpm。
- 兼容的既有测试：
  - `frontend/src/components/ForebrainPromptTextarea.test.ts`：`mountComposer` helper；slash 相关用例都 `vi.spyOn(forebrainApi,'slashCommands').mockResolvedValue({records:[...]})` 并用 `toHaveBeenLastCalledWith`（246/288/348/379/418/444 附近）。**不要用 `mockResolvedValueOnce` 或断言调用次数**。
  - `editors/vscode/webview/src/components/ComposerBar.test.ts`：通过 `setForebrainHttpAdapter` 伪造 HTTP 响应。

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| Go 测试环境 | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"` | 无输出；仅当前 shell 生效 |
| Go 定向测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '<Pattern>' -count=1` | `ok`，新增用例 PASS |
| Go run 包测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run '<Pattern>' -count=1` | `ok` |
| Go gateway 测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run '<Pattern>' -count=1` | `ok` |
| gofmt | `gofmt -l pkg/tui pkg/run pkg/gateway` | 空输出 |
| go vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui ./pkg/run ./pkg/gateway` | exit 0 |
| 前端单测 | `cd frontend && pnpm exec vitest run src/lib/composerTokens.test.ts src/components/ForebrainPromptTextarea.test.ts` | 全部 PASS |
| 前端 typecheck | `cd frontend && pnpm typecheck` | exit 0 |
| 前端 build | `cd frontend && pnpm build` | exit 0 |
| webview 单测 | `cd editors/vscode/webview && npm test -- src/components/ComposerBar.test.ts` | 全部 PASS |
| webview typecheck | `cd editors/vscode/webview && npm run typecheck` | exit 0 |
| webview build | `cd editors/vscode/webview && npm run build` | exit 0 |

说明：`make test-web` 会先 `pnpm install`，本计划禁止安装依赖，直接使用已有 `node_modules` 执行上面的命令即可。

## Scope

**In scope（允许修改的源码与测试）**

TUI / 引擎：
- `pkg/tui/commands.go`（`SlashOverlay.UpdateFromDraft` 等）
- `pkg/tui/run.go`（`ComposerSubmission`、提交/队列/恢复/合并、活跃运行输入处理、`runTurnWithSkill/Dispatch`、`applySlashOutcome`、`expandSubagentSkillCommand`）
- `pkg/tui/chat_surface.go`（`dispatchSurfaceContent` 可信技能列表）
- `pkg/tui/chat_session.go`（`dispatchUserTurnContent` agBase 技能列表、`SendToSubagent` 转发）
- `pkg/tui/input_events_test.go`
- `pkg/tui/run_test.go`
- `pkg/tui/chat_surface_test.go`

运行队列 / 子代理：
- `pkg/run/controller.go`（`Input.Skills`）
- `pkg/run/turn_input.go`（`TurnInputEntry.Skills` 及所有复制点、`cloneInput`）
- `pkg/run/subagent.go`（`steerEntries`、`mergeSteers`、初始执行技能列表）
- `pkg/run/orchestration_llm.go`（`steerMessages` 多技能加载与唯一 stepID）
- `pkg/run/skills.go`（新增 `inputSkillSelections` 归一化 helper，放在 `WithExplicitSkillSelections` 附近）
- `pkg/run/orchestration_llm_test.go`
- 必要时 `pkg/run/subagent_test.go`（若存在同类测试，按现有文件结构调整）

网关：
- `pkg/gateway/run_control.go`（`handleRunInput` 纯文本 inline 技能列表）
- `pkg/gateway/api_extra_subagents.go`（`skillCommandPrompt` 写 `in.Skills`；`handleSubagentInput` 纯文本 inline 技能；turn→run 技能列表转换 helper）
- `pkg/gateway/run_control_test.go`

前端 / VS Code：
- `frontend/src/lib/composerTokens.ts` + `frontend/src/lib/composerTokens.test.ts`
- `frontend/src/components/ForebrainPromptTextarea.vue` + `frontend/src/components/ForebrainPromptTextarea.test.ts`
- `editors/vscode/webview/src/components/ComposerBar.vue` + `editors/vscode/webview/src/components/ComposerBar.test.ts`

**Out of scope（不要修改，即使看起来相关）**
- `pkg/turn/**`（`Execute`、`SkillReferences`、`SlashTokenAtCursor`、`AcceptSlash` 已满足语义）
- `pkg/process/run_executor.go`（已优先 `req.Skills`）
- `pkg/gateway/server.go` 空闲 ws 生产路径（已传 `sc.Skills`；只允许新增测试时读它，不改生产代码）
- `pkg/gateway/api_extra_subagents.go` 中除所列函数外其它端点
- `pkg/tui/chat_slash.go`（`/skills` 面板构造的单技能提交由提交归一化 helper 兜底，无需改）
- `frontend/src/assets/main.css`（复用现有品牌变量，不新增全局 token）
- `plans/README.md` 及 `plans/` 下其它文件
- `pkg/architecture/testdata/graph.json`（本计划不新增 `.go` 生产文件；若需要新增文件，改为在现有文件内追加函数）

## Git workflow

- owner 手动提交；执行者**不建分支、不 commit、不 push、不 stash**，改动留在工作区等待评审。
- 若 owner 后续提交，仓库遵循 conventional commits（例：`fix(tui): ...`、`feat(composer): ...`），但执行者不执行提交命令。

## Steps

### Step 1：TUI 选择器改为"当前光标 token 优先"，并统一 inline Enter 接受与活跃运行 Esc/Tab 行为

1.1 修改 `pkg/tui/commands.go` 的 `SlashOverlay.UpdateFromDraft`：
    - 先调用 `start, query, atStart, ok := turn.SlashTokenAtCursor(draft, cursor)`。
    - 若 `ok && !atStart`：设置 `o.Inline = true`、`o.TokenStart = start`、`o.Active = true`、`o.HintCommand = nil`、`o.FilterText = strings.ToLower(query)`，调用 `o.rebuildFiltered(session)`，返回 `true`。这必须**早于** `leadingSlashName`，解决"开头已有 `/skill`，光标在后面的 `/` token"。
    - 否则原样保留 `leadingSlashName` 分支（开头命令优先于同位置的普通 token）。
    - 若 `ok`（此时 `atStart == true`，如草稿以空白开头再写 `/`）：沿用原先 fallback inline 行为（`Inline=true`、skills-only、`TokenStart=start`）。
    - 否则返回 `false`。
    注意 `leadingSlashName` 的 `restAt/editing` 行为与 `AcceptSlashSelection` 的 `Inline` 分支不改。

1.2 在 `pkg/tui/run.go` 新增一个小 helper（放在 `SlashPickerSubmitLine` 附近或 `streamState` 方法区，必须用于 idle 与 active 两条 line 路径，便于单测）：
    ```go
    // acceptInlineSlashEnter accepts the highlighted skill when Enter is pressed
    // with the inline picker open on the draft's current token. The line was not
    // submitted; the composer keeps editing with "/<skill> " inserted.
    func (s *streamState) acceptInlineSlashEnter(session Session, line string) bool
    ```
    逻辑：
    - `o := s.composer.SlashOverlay`；要求 `o != nil && o.Inline && o.Active && len(o.Visible) > 0`；
    - 仅当 `strings.TrimSpace(line) == strings.TrimSpace(s.composer.DraftText)`（避免延迟到达的旧行误接受）时继续；
    - 调用 `draft, cursor, ok := s.composer.AcceptSlashSelection()`；`ok` 为 false 返回 false；
    - 写 `s.composer.DraftText = draft`、`s.composer.Cursor = composerCursorClamp(draft, cursor)`、`s.composer.HandleDraftUpdate(draft, session)`、`s.seedReader(draft, cursor)`；返回 true。
    不设置 `composer.Text`，不提交消息。

1.3 空闲循环（`pkg/tui/run.go` 1109-1135 一带）：
    - 在 ghost 处理之后、现有"开头 Active overlay Enter 替换"之前插入：
      ```go
      if state.acceptInlineSlashEnter(opts.Session, line) {
          renderComposerWithState(renderer, &state)
          continue
      }
      ```
    - 保留既有 `!overlay.Inline` 的 `SlashPickerSubmitLine` 逻辑。

1.4 活跃运行 `handleActiveRunInput`（`pkg/tui/run.go:5781+`）：
    - 在 `inputEventLine` 分支、mention 接受与空行检查之后、`strings.HasPrefix(commandText, "/")` 分支之前插入：
      ```go
      if state.acceptInlineSlashEnter(session, text) {
          renderComposerWithState(renderer, state)
          return
      }
      if overlay := state.composer.SlashOverlay; overlay != nil && overlay.Active && !overlay.Inline &&
          len(overlay.Visible) > 0 && strings.HasPrefix(strings.TrimSpace(text), "/") {
          text = overlay.SlashPickerSubmitLine(text)
          commandText = strings.TrimSpace(text)
          state.composer.DraftText = text
          state.composer.Cursor = len([]rune(text))
      }
      ```
      （`commandText` 原定义在其后时需前移定义；确保后续 `/` 分支与纯文本分支都用替换后的 `text/commandText`。）
    - `hotkeyOverlayAccept` Tab 接受 slash/mention 后补 `renderComposerWithState(renderer, state)`（与 idle 一致）。
    - Esc 分支（`ev.hotkey == hotkeyEscapeInterrupt`）最前面按 idle 顺序关闭浮层，关闭后 `renderComposerWithState(renderer, state)` 并 `return`：
      1. `state.composer.MentionOverlay != nil` → `nil`，并设 `MentionDismissedDraft = state.composer.DraftText`（与 idle 相同）；
      2. `state.composer.SlashOverlay != nil` → `nil`。
      不得让 Esc 在这一步误触发 withdraw/interrupt。

**Verify**：
- `gofmt -l pkg/tui` 为空
- `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestHandleDraftUpdate|TestComposerStateHandleDraftUpdate|TestAcceptSlashSelection|TestSlashPickerSubmitLine' -count=1` → ok

### Step 2：TUI 提交链、队列与 surface 全程携带完整技能列表

2.1 `pkg/tui/run.go` 的 `ComposerSubmission`（2675-2693）新增：
```go
// Skills carries every skill the message activates by name, in the order the
// composer resolved them (leading command first). Empty keeps the single
// SkillName/SkillPath fallback.
Skills []turn.SkillSelection
```
并在结构体附近新增归一化 helper（同文件、同包，`chat_surface.go`/`chat_session.go` 可直接调用）：
```go
func turnSkillSelectionsForSubmission(sub ComposerSubmission) []turn.SkillSelection
func runSkillSelectionsFromTurn(skills []turn.SkillSelection) []run.SkillSelection
```
规则：
- `turnSkillSelectionsForSubmission`：若 `len(sub.Skills) > 0` 用 `sub.Skills`；否则若 `SkillName` 与 `SkillPath` 都非空，用单项列表；逐项 `TrimSpace`，名或路径为空跳过，按 `strings.ToLower(name)` 去重保序；无有效项返回 `nil`（不要返回非 nil 空切片，避免 `require.Equal` 与 nil 比较失败）。
- `runSkillSelectionsFromTurn`：逐项转换 `turn.SkillSelection` → `run.SkillSelection`，同样去重保序，空返回 `nil`。

2.2 修改以下 TUI 点（`pkg/tui/run.go`）：
- `composerSubmission()`（3447-3461）：构造出 `submission` 后设置 `submission.Skills = turn.SkillReferences(actualText)`（纯文本任意位置 `/skill` 解析；`turn.SkillReferences` 自己会跳过开头 token 并去重）。
- `applySlashOutcome` 的 `ShouldContinueRun` 分支（约 6493 处）：
  ```go
  sub.Skills = append([]turn.SkillSelection(nil), outcome.Skills...)
  ```
  并保留原 `SkillName/SkillPath/GoalObjective` 赋值。
- `expandSubagentSkillCommand`（3186-3207）：同样设置 `sub.Skills = append([]turn.SkillSelection(nil), outcome.Skills...)`。
- `cloneComposerSubmission`（3982-3988）：复制 `in.Skills = append([]turn.SkillSelection(nil), in.Skills...)`。
- `rememberRestoredQueuedSubmission`（3503-3521）：复制 `Skills: append([]turn.SkillSelection(nil), submission.Skills...)`。
- `restoreWithdrawnWork`（3913-3924）：重置处加入 `original.Skills = nil`。
- `mergeComposerSubmissions`（4059-4139）：不再"只保留第一个技能"；遍历每个 `item`，对 `turnSkillSelectionsForSubmission(item)` 按小写名去重保序并入 `merged.Skills`；`GoalObjective` 仍保留第一个；`SkillName/SkillPath` 继续保留第一个非空对以兼容既有字段。注释改为说明多技能按出现顺序合并去重。
- `queueInput`（3562-3571）：新增 `Skills: runSkillSelectionsFromTurn(turnSkillSelectionsForSubmission(submission))`；保留单对字段。
- `SendToSubagent`（`pkg/tui/chat_session.go:2780-2797`）：`run.Input` 新增 `Skills: runSkillSelectionsFromTurn(turnSkillSelectionsForSubmission(submission))`。

2.3 传递技能列表到 turn 提交：
- `runTurnWithSkill`（4612）与 `runTurnWithDispatch`（4625）参数在 `skillPath string` 后增加 `skills []turn.SkillSelection`；`runTurnWithSkill` 转发给 `runTurnWithDispatch`。
- `runTurnWithDispatch` 中 `session.DispatchSurfaceTurn(ctx, turn.TurnSubmission{...})`（4709-4726）增加 `Skills: skills`。
- 更新全部调用者：
  - `executeComposerSubmission`（4932）：传入 `turnSkillSelectionsForSubmission(submission)`；
  - peer（4987）与 adopt（5176）传 `nil`；
  - `pkg/tui/run_test.go:5188` 的测试 helper 传入 `nil`。
- `dispatchUserTurnContent`（`pkg/tui/chat_session.go:3629-3682`）：`agBase` 设置改为优先列表：
  ```go
  if list := runSkillSelectionsFromTurn(skills); len(list) > 0 {
      agBase = run.WithExplicitSkillSelections(agBase, list)
  } else {
      agBase = run.WithExplicitSkillSelection(agBase, skillName, skillPath)
  }
  ```
  仍向 `TurnRequest` 传 `Skills: skills`、`SkillName/skillPath`。

2.4 `pkg/tui/chat_surface.go` `dispatchSurfaceContent`（236-379）：
- 保留 `skillName/skillPath/rawInput/goalObjective` 初始读取。
- 增加：
  ```go
  skills := turnSkillSelectionsForSubmission(submission)
  trustedSkills := len(submission.Skills) > 0
  ```
- 重新解析保护：
  - `if !submission.LeadingImageChip && !trustedSkills { res, ok = s.slashCommandResult(...) }`
  - 若 `ok` 且 `res.ShouldContinueRun`：仍按原逻辑处理 `ContinueInput`/rawInput/goalObjective/单对字段，并令 `skills = append([]turn.SkillSelection(nil), res.Skills...)`（若 `res.Skills` 为空则保留 `turnSkillSelectionsForSubmission` 的列表，不把可信列表清空；实现时写成 `if len(res.Skills) > 0 { skills = ... }`）。
  - 若 `ok` 但非 continue：既有 slash 回复/面板分支不变。
  - 若 `!ok`：`if !trustedSkills { skills = turn.SkillReferences(userText) }`；`trustedSkills` 时**不要**重解析 `userText`（它可能已是 `ContinueInput` 展开文本），保留传入列表与单对字段。
- 后续传参与 `dispatchUserTurnContent` 签名无需新增参数（已有 `skills []turn.SkillSelection`）。

**Verify**：
- `gofmt -l pkg/tui` 为空
- `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestSkillCommandRunsOnTheTextOfAFoldedPaste|TestActiveRunSkillCommandRunsOnTheTextOfAFoldedPaste|TestUnchangedRecalledSubmissionPreservesStructuredPayload|TestDispatchSurfaceTurnSkills' -count=1` → ok

### Step 3：TUI 测试补齐

按现有测试风格新增/更新（不要新增测试文件，避免触碰架构文件清单）：

3.1 `pkg/tui/input_events_test.go`
- 新增 helper 注册多个技能（现有 `registerTUISkill` 会 `ResetDynamic`，不要复用连续调用；参照 `registerTUISkill` 的实现新增 `registerTUISkills(t, names ...string)`，一次性 `ReplaceDynamicSource`）。
- 更新 `TestComposerStateHandleDraftUpdate_MidLineSlashDoesNotActivate`（约 4475）：光标设到 `"hello /co"` 末尾，断言 `SlashOverlay != nil && Inline && TokenStart == len([]rune("hello "))`，改名为 `TestComposerStateHandleDraftUpdate_MidLineSlashOpensInlinePicker`。
- 新增 `TestUpdateFromDraft_PrefersInlineTokenAfterALeadingCommand`：注册 `improve` 与 `audit`；draft `"/improve 看下 /aud"`，光标末尾；断言 `Inline==true`、`TokenStart` 为第二个 `/` 的 rune 位置、`FilterText=="aud"`、`Visible[0].Name=="audit"`；同一草稿光标放到开头 `/improve` 上仍为 `Inline==false` 开头选择器。
- 新增 `TestAcceptInlineSlashEnter_KeepsDraftAndDoesNotSubmit`：构造 `streamState` 含 `ComposerState`（可用 `newRTSession()`/默认 composer），draft `"看下 /imp"` 光标末尾并 `HandleDraftUpdate`；调用 `state.acceptInlineSlashEnter(nil, "看下 /imp")` 返回 true，`composer.DraftText == "看下 /improve "`，`composer.Cursor == len([]rune("看下 /improve "))`；传不匹配 line 返回 false。
- 新增活跃运行集成用例（参照 `TestMultiCycleEditAccumulates` 的 `newRTSession()` + `handleActiveRunInput` fixture）：
  - `TestActiveRunAcceptsInlineSkillAndSteersEverySelectedSkill`：dispatch `inputEventDraft{draft:"看下 /imp", cursor:len}`，再 `inputEventLine{line:"看下 /imp"}`；断言 runtime 仍为空（没有把半截技能当消息），composer DraftText 变为 `"看下 /improve "`，再 dispatch draft `"看下 /improve 再看 /audit"` 与 line 同文；断言 `session.rt.Snapshot()` 只有一条 entry，其 `Skills` 名按序为 `["improve","audit"]`（若实现后字段在 `TurnInputEntry.Skills`），`SkillName` 可为空。
  - `TestActiveRunEscClosesInlinePickerWithoutCancelling`：draft `"看下 /imp"` 打开 inline 后 dispatch `hotkeyEscapeInterrupt`，断言 `state.composer.SlashOverlay == nil` 且未产生队列项。
  - `TestActiveRunLeadingPickerEnterSubstitutesSelectedCommand`：注册 `frontend-design`，draft `"/fron commit 1527"` 光标在 `/fron` 后，dispatch `inputEventLine` 同文；使用带 fake session 的 `cmds`（参照 `skillSlashFn` / `TestActiveRunSkillCommandRunsOnTheTextOfAFoldedPaste`）断言实际收到 `"/frontend-design commit 1527"`（可给 fakeSession 记录 slash line）。

3.2 `pkg/tui/run_test.go`
- 新增 `TestComposerSubmissionCarriesInlineSkillReferences`：注册 `improve`、`audit`；composer draft `"看下 /improve 和 /audit"`；`submissionFromCurrentDraft()` 的 `Skills` 名按序 `[improve, audit]`，`Text` 原始文本不变。
- 新增 `TestApplySlashOutcomeCarriesEveryOutcomeSkill`：用 `skillSlashFn` 风格构造 `SlashOutcome{Skills: []turn.SkillSelection{{Name:"a",Path:"/a"}, {Name:"b",Path:"/b"}}}`（或真实 `turn.Execute` 结果），走 `applySlashOutcome` 后 `sub.Skills` 保序两项且单对 `SkillName/SkillPath` 仍在。
- 新增 `TestQueueInputCarriesEverySkill`：`queueInput(sub)` 的 `run.Input.Skills` 按序两项且去重（重复名只留首个）。
- 新增 `TestMergeComposerSubmissionsUnionsSkillsInOrder`：两个 submission 各带不同技能（其中含重复名），合并后 `Skills` 保序去重，`GoalObjective`/单对仍取第一个。
- 更新 `runTurnWithSkill` 测试 helper（5188）签名。

3.3 `pkg/tui/chat_surface_test.go`
- 新增 `TestDispatchSurfaceTurnTrustsSubmissionSkillsWithoutReparsing`：在 `newSurfaceTestSession` 基础上替换 `s.Core = turn.New(turn.WithSessionStore(s.sessStore()), turn.WithSessionSource(memory.SessionSourceTUI), turn.WithRunExecutor(&batchRunRecorder{}))`（参照 `newBatchSurfaceTestSession` 的构造，但不要用 batch task store）；调用：
  ```go
  err := s.DispatchSurfaceTurn(ctx, turn.TurnSubmission{
      SessionID: sid, UserText: "expanded prompt without slash", DisplayText: "/improve 请 /audit 检查",
      RawInput: "/improve 请 /audit 检查",
      SkillName: "improve", SkillPath: "/skills/improve/SKILL.md",
      Skills: []turn.SkillSelection{{Name:"improve",Path:"/skills/improve/SKILL.md"},{Name:"audit",Path:"/skills/audit/SKILL.md"}},
  })
  ```
  断言 recorder 最后一条 `TurnRequest.Skills` 保序 `[improve, audit]`，且 `UserText` 仍为原 expanded prompt（未被重解析覆盖）。
- 新增/保留 `TestDispatchSurfaceTurnSkillsOpensMenuWithoutTranscriptAppend` 通过。

**Verify**：
- `gofmt -l pkg/tui` 为空
- `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestComposerStateHandleDraftUpdate|TestUpdateFromDraft_|TestAcceptInlineSlashEnter_|TestActiveRunAcceptsInlineSkill|TestActiveRunEscClosesInlinePicker|TestActiveRunLeadingPicker|TestComposerSubmissionCarriesInlineSkill|TestApplySlashOutcomeCarriesEveryOutcomeSkill|TestQueueInputCarriesEverySkill|TestMergeComposerSubmissionsUnionsSkills|TestDispatchSurfaceTurnTrustsSubmissionSkills' -count=1` → ok

### Step 4：`pkg/run` 运行中队列 / steer / 子代理支持多技能

4.1 `pkg/run/controller.go` `Input`（34-70）在 `SkillPath string` 后新增：
```go
// Skills carries every explicit skill the message activates, in order.
// Empty keeps the single SkillName/SkillPath behavior.
Skills []SkillSelection
```
注释同步说明多技能与单对回退。

4.2 `pkg/run/skills.go` 在 `WithExplicitSkillSelections` 附近新增包内 helper：
```go
func inputSkillSelections(in Input) []SkillSelection
func entrySkillSelections(entry TurnInputEntry) []SkillSelection
```
规则：列表非空时用列表，否则用单对；逐项 trim、名/路径空跳过、按 `strings.ToLower(name)` 去重保序；空返回 `nil`。`WithExplicitSkillSelections` 自己做最终去重，helper 主要保证统一入口与稳定顺序。

4.3 `pkg/run/turn_input.go`：
- `TurnInputEntry` 增加 `Skills []SkillSelection`（注释：与 `Input.Skills` 同义，携带一条 steer 的全部显式技能；`SkillName/SkillPath` 保留兼容）。
- 六个 copy 点（99、152、613、668、968、1028）都复制 `Skills`（浅拷贝切片即可，值类型只含字符串；建议 `append([]SkillSelection(nil), ... )`，空保持 nil）。
- `cloneInput`（1390）复制 `in.Skills = append([]SkillSelection(nil), in.Skills...)`。
- `sanitizeSteerInput`（约 982）若 `in.Skills` 为空但单对存在，无需强制填列表；后续 `enqueueEntry` / `steerMessages`/`subagent` 使用 helper 回退就够，避免测试对 nil 切片产生差异。

4.4 `pkg/run/subagent.go`：
- `steerEntries`（1380-1391）：`Skills: cloneSkillSelections(inputSkillSelections(in))`，单对字段照常写。
- `mergeSteers`（1397-1430）：按输入顺序用 `inputSkillSelections(in)` 收集所有 skill（去重保序，跨 steer 也去重），不再只读单对；`merged.SkillName/Path` 清空，同时 `merged.Skills = nil`；返回 `(merged, selections)`。
- 初始执行 3387-3390：替换为 `skills := inputSkillSelections(in)`（复制 list，处理单对回退）。
- 其它 `SkillName` 引用点保持单对兼容逻辑不变。

4.5 `pkg/run/orchestration_llm.go` `steerMessages`（184-207）：
- 对每个 entry：`selections := entrySkillSelections(entry)`。
- 逐个 selection 加载并追加 activation message；stepID 必须唯一：
  `stepID := fmt.Sprintf("skill-steer-%d-%d-%d", i, j, time.Now().UnixNano())`（`j` 为 selection 下标；保持前缀不变，避免破坏已有断言）。
- 加载失败沿用原逻辑（`err == nil` 才追加 activation）。
- 之后追加 `steerMessage(entry)`；多个技能时按列表顺序先分别追加 activation，再追加用户消息（既有"用户卡片先于 Skill card"的提交顺序由 `publishSteerOnCommit` 保持，不要改其顺序逻辑）。

4.6 测试 `pkg/run/orchestration_llm_test.go`：
- 参照 `TestSteerTypedAsASkillCommandActivatesTheSkill`（6585 附近）与 `writeProbeSkill`：
  - 新增 `TestMultiSkillSteerActivatesEverySelectedSkill`：写入两个 skill（需要新 helper `writeNamedProbeSkill(t, name, body)` 或在测试内复制 `writeProbeSkill` 的写法写第二个 SKILL.md），`q.Steer(Input{Text:" tighten ", Parts:..., Skills: []SkillSelection{{Name:"probe-skill",Path:p1},{Name:"probe-two",Path:p2}}})`；用 `toolThenAnswerLLM` 断言第二次请求中按序出现两个 activation message 且各自包含技能正文，最后才是 steer 文本；Skill card step 事件两条（stepID 不同、均 completed）。
  - 保留 `TestSteerTypedAsASkillCommandActivatesTheSkill`、`TestSkillSteerIsDeliveredBeforeItsSkillCard`、`TestSkillSteerRowIsWrittenBeforeItsSkillCard` 为绿色（单对回退不得破坏）。
- 若 `pkg/run/subagent.go` 有 `mergeSteers`/`steerEntries` 现有单测文件，按同样方式补一条多技能合并断言（保持单对用例不变）。

**Verify**：
- `gofmt -l pkg/run` 为空
- `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run 'TestSteerTypedAsASkillCommandActivatesTheSkill|TestSkillSteerIsDeliveredBeforeItsSkillCard|TestSkillSteerRowIsWrittenBeforeItsSkillCard|TestMultiSkillSteerActivatesEverySelectedSkill' -count=1` → ok

### Step 5：网关运行中 / 子代理输入解析多个且任意位置技能

5.1 `pkg/gateway/api_extra_subagents.go`：
- 新增包内 helper（放在 `skillCommandPrompt` 上方）：
  ```go
  func gatewayRunSkillSelections(skills []turn.SkillSelection) []run.SkillSelection
  func leadingBuiltinSlash(text string) bool
  ```
  规则同 TUI：trim、名/路径非空、小写名去重保序、空返回 nil；`leadingBuiltinSlash` 若 trim 后以 `/` 开头，取第一个空白前 token 去 `/` 小写，`turn.IsBuiltinName(name)` 为 true 则返回 true。
- `skillCommandPrompt`（249-268）：
  - 成功解析时在写 `in.SkillName/SkillPath` 同时写 `in.Skills = gatewayRunSkillSelections(outcome.Skills)`（若 outcome.Skills 为空但单对存在，用单对生成列表兜底）。
  - 开头是 builtin 或解析失败分支保持返回空;不覆盖 `in.Skills`（若之前已设保持）。
- 新增/复用函数 `applyInlineSkillReferences(in *run.Input)`：
  ```go
  // For a message whose leading token is not a built-in, every "/name" at a
  // token boundary names a skill. Leading slash commands have already been
  // resolved into in.Skills by skillCommandPrompt.
  func applyInlineSkillReferences(in *run.Input) {
      if in == nil || len(in.Skills) > 0 || leadingBuiltinSlash(in.Text) {
          return
      }
      in.Skills = gatewayRunSkillSelections(turn.SkillReferences(in.Text))
  }
  ```
  注意 `turn.SkillReferences` 本身跳过开头 token，因此开头是已解析技能时列表已有值不会重复；开头未知 `/foo` 时列出后续 inline 引用。

5.2 `pkg/gateway/run_control.go` `handleRunInput`（131-181）：
- `modelText := s.skillCommandPrompt(&in)` 之后调用 `applyInlineSkillReferences(&in)`（此时若开头技能命令已成功且 `ContinueInput != ""`，`in.Skills` 已由 outcome 填好；若纯文本有 `/skill` 则填引用；若开头 builtin `leadingBuiltinSlash` 跳过）。
- 其余 `withWebInputParts` / `q.Steer(in)` / preview 不变；`run.Input.Skills` 会随 `steer` 进入 `TurnInputEntry.Skills`（Step 4）。

5.3 `pkg/gateway/api_extra_subagents.go` `handleSubagentInput`（170-232）：
- 在 `if strings.HasPrefix(in.Text, "/") { ... }` 之后、空消息判断之前调用 `applyInlineSkillReferences(&in)`；这样子代理视图中纯文本 `请用 /improve 再 /audit` 也会携带列表，开头技能命令由 `subagentCommandInput` 设 `in.Skills`。
- `subagentCommandInput`（270-296）无需改判断；`skillCommandPrompt` 现在会设置 `in.Skills`。

5.4 网关测试 `pkg/gateway/run_control_test.go`：
- 把 `registerProbeSkillCommand` 改造为可注册多名的 helper（保留原函数行为或新增 `registerProbeSkillCommands(t, names ...string)`），每个 skill handler 返回各自 `ContinueInput`、`SkillName/SkillPath`；确保 `turn.ResetDynamic()` 只调用一次。
- 新增 `TestRunInputSteersInlineSkillReferencesAlongsidePlainText`：注册 `probe-skill` 与 `probe-two`；POST `/api/runs/<id>/input` body `{"message":"请用 /probe-skill 和 /probe-two 处理"}`；断言 `q.Runtime().Snapshot()[0].Skills` 名按序 `[probe-skill, probe-two]`，`Parts[0].Text` 保持原句。
- 新增 `TestRunInputSteersLeadingSkillWithInlineReferences`：POST `"/probe-skill 请 /probe-two 一起"`；断言 `entry.SkillName=="probe-skill"`、`entry.Skills` 按序 `[probe-skill, probe-two]`，`Parts[0].Text` 为该 handler 的 `ContinueInput`。
- 保留 `TestRunInputLeavesBuiltinAndPlainLinesAlone`（纯文本无 skill 时 `Skills` 为空）。
- 新增子代理输入用例（参照本文件/子代理现有测试）；若子代理测试需要完整 runner，可在 `api_extra_subagents_test.go`（若无则加到现有 gateway 测试文件）用 `handleSubagentInput` + mock runner 验证 `in.Skills`；若夹具过大，至少覆盖 `handleRunInput` 两例 + `run` 包多技能 steer 用例，并在 PR/报告说明子代理路径由 `skillCommandPrompt` 单测直接覆盖（可单测 `skillCommandPrompt` 设置 `in.Skills`）。
- 空闲 ws 回归（可选但推荐，利用 `newAutoContinueGateway` + `recordingRunExecutor`）：注册多技能后 `g.bind(t)`，发 `start_run` content `"请用 /probe-skill 和 /probe-two"`，等待 `g.executor` 记录请求，断言 `last().Skills` 两项保序。若 `autoContinueGateway` 夹具在当前版本不适用，跳过并在报告说明，不要改生产 ws 代码。

**Verify**：
- `gofmt -l pkg/gateway` 为空
- `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'TestRunInputSteersASkillCommandWithItsSelection|TestRunInputSteersInlineSkillReferences|TestRunInputSteersLeadingSkillWithInlineReferences|TestRunInputLeavesBuiltinAndPlainLinesAlone' -count=1` → ok

### Step 6：前端词法新增 `skillChipSpans`

6.1 `frontend/src/lib/composerTokens.ts` 追加（复用已有 `tokenRuneAllowed`、`isSpace`，不改既有函数）：
```ts
export type SkillChipSpan = { start: number; end: number; name: string; raw: string }

/**
 * Every "/name" token that resolves to a known skill, wherever it stands in
 * the draft (start or after whitespace), in text order. Offsets are UTF-16
 * code units (textarea selection indices). Display-only: the submitted text is
 * never rewritten. resolve receives the lowercased name and returns the
 * canonical display name, or undefined when it is not a skill.
 */
export function skillChipSpans(
  text: string,
  resolve: (name: string) => string | undefined,
): SkillChipSpan[]
```
实现要点：
- 从左到右扫描；`text[i] === '/'` 且 `(i === 0 || isSpace(text[i-1]))` 才尝试 token。
- token 内容按 **code point** 贪心收集 `tokenRuneAllowed`（对 surrogate pair 用 `codePointAt` + `String.fromCodePoint`，避免拆坏 emoji/非 BMP 字母），遇到不允许字符（空白、逗号、句号等不在允许集合内的标点）停止；允许集合与 `parseSlash` 完全一致（`_ - . / \ ( ) [ ] ~ :`）。
- `name = text.slice(i + 1, j)`；`name` 非空时调用 `resolve(name.toLowerCase())`；返回非空字符串才加入 `{ start: i, end: j, name: display, raw: text.slice(i, j) }`。
- 若 `j === i + 1`（仅 `/`）不产生 span，扫描继续 `i += 1`。
- 一次 token 扫描后把 `i` 移到 `j` 之后继续；确保多个 token 相邻（空白分隔）都能找到；不要在标点后误把 `/` 当 token（前一个字符不是空白）。

6.2 测试 `frontend/src/lib/composerTokens.test.ts`（追加 describe，不改共享表用例）：
- 开头与中间 token：`"/improve 看下 /audit"` 返回 `[improve@0, audit@...]`。
- 未知技能不返回：`"/nope /improve"` 只有 improve。
- 标点边界：`"请用 /improve，然后"` 能识别 improve（`，` 终止 token）；`"a/b /improve"` 不把 `a/b` 的 `/` 当 token，improve 正常。
- 非允许字符与大小写：`resolve` 收到小写；`"/Improve"` 命中并显示 resolver 返回的规范名；连续 `/improve/improve` 作为单个 token 内容（含 `/` 允许）不拆成两个；`"x /improve"` 与行首 token 均可。
- 多行/空白：`"第一行\n/improve\n第二行 /audit"` 两个 span；`raw` 与 `start/end` 切片一致。

**Verify**：
- `cd frontend && pnpm exec vitest run src/lib/composerTokens.test.ts` → PASS

### Step 7：web 输入框镜像层与技能 chip

7.1 在 `frontend/src/components/ForebrainPromptTextarea.vue` 的 `<script setup>`：
- import 增加 `Sparkles`（`lucide-vue-next`）；`composerTokens` 增加 `skillChipSpans, type SkillChipSpan`。
- 新增技能目录：
  ```ts
  const skillCatalog = ref<Map<string, string>>(new Map())
  let skillCatalogLoaded = false
  function rememberSkillRecords(records: SlashCommandRecord[]) {
    if (!records.length) return
    const next = new Map(skillCatalog.value)
    for (const r of records) {
      if (r.category !== 'skill') continue
      const display = (r.canonicalName || r.name || '').trim()
      if (!display) continue
      next.set(display.toLowerCase(), display)
      if (r.name) next.set(r.name.toLowerCase(), display)
    }
    skillCatalog.value = next
  }
  function resolveSkillName(name: string): string | undefined {
    return skillCatalog.value.get(name.toLowerCase())
  }
  ```
- 目录加载（在 `onMounted` 中追加 `void loadSkillCatalog()`；不阻塞任何已有逻辑）：
  ```ts
  async function loadSkillCatalog() {
    if (skillCatalogLoaded) return
    try {
      const res = await forebrainApi.slashCommands('webchat', '', {
        duringRun: props.duringRun === true,
        sideConversation: props.sideConversation === true,
        subagentView: props.subagentView === true,
      })
      rememberSkillRecords(Array.isArray(res.records) ? res.records : [])
      skillCatalogLoaded = true
    } catch {
      // Composer still works without chips; retry is allowed on next mount.
    }
  }
  ```
- 在 hint watcher 成功拿到 `records` 后调用 `rememberSkillRecords(records)`；slash watcher 的 `records` 成功后也调用 `rememberSkillRecords(records)`（放进 `slashCommands` 的过滤不变，仍只展示 skill）；`applySlashCommand` 里 `rememberSkillRecords([cmd])`。

7.2 光标与分段数据：
- 新增 `const cursorPos = ref(0)`；`syncMentionState` 中把 `const cursor = ...` 同步写入 `cursorPos.value = cursor`（任何分支都要先写）。
- `skillChipSpansForText = computed(() => skillChipSpans(textInput.value, resolveSkillName))`。
- `editingSlashStart = computed(() => { if (!slashOpen.value) return -1; const p = parseSlash(textInput.value, cursorPos.value); return p ? p.start : -1 })`。
- `skillSegments = computed<Array<...>>`：按 `skillChipSpansForText` 把完整文本切分为 `{ kind:'text', text }` 与 `{ kind:'skill', start, end, raw, name, editing: start === editingSlashStart.value }`。注意所有偏移都是 UTF-16，直接 `slice`；覆盖首尾文本段（空串可省略）。
- `showSkillMirror = computed(() => !isComposing.value && !props.disabled && textInput.value.length > 0 && skillChipSpansForText.value.length > 0)`。隐藏某 token 的 chip（`editing`）时该 token 按普通文本渲染，不降低 mirror 激活条件。

7.3 模板（放在 textarea 之前、与 textarea 位于同一个 `<div class="relative">` 内）：
```html
<div
  v-if="showSkillMirror"
  ref="mirrorRef"
  aria-hidden="true"
  data-testid="composer-skill-mirror"
  class="composer-skill-mirror pointer-events-none absolute inset-0 overflow-hidden whitespace-pre-wrap break-words px-3 py-3 text-base md:text-sm"
>
  <template v-for="(seg, i) in skillSegments" :key="`${i}-${seg.start ?? 0}`">
    <span v-if="seg.kind === 'text'" class="composer-skill-text">{{ seg.text }}</span>
    <span v-else-if="seg.editing" class="composer-skill-text">{{ seg.raw }}</span>
    <span v-else class="composer-skill-token" :data-skill="seg.name" data-testid="composer-skill-chip">
      <span class="composer-skill-raw">{{ seg.raw }}</span>
      <span class="composer-skill-chip">
        <Sparkles aria-hidden="true" />
        <span class="composer-skill-chip-name">{{ seg.name }}</span>
      </span>
    </span>
  </template>
</div>
```
- textarea 增加：
  - 动态 class：在 `:class="cn('...', props.class)"` 后追加 `{ 'composer-mirroring': showSkillMirror }`（可改为 `cn(base, props.class, showSkillMirror && 'composer-mirroring')`）；
  - `@scroll="syncMirrorScroll"`；`syncMirrorScroll()` 写 `if (mirrorRef.value && textareaRef.value) mirrorRef.value.scrollTop = textareaRef.value.scrollTop`；在 `syncMentionState` 末尾也调用一次（onInput/keyup/click/select 已走 syncMentionState）。
- `mirrorRef = ref<HTMLDivElement | null>(null)`。
- 注意 Vue 模板中 spanning `<template v-for>` 之间不要引入可见缩进空白（Vue 默认 condense 会去掉换行空白；若测试发现 `mirror.textContent` 多出空格，改为单行渲染或在脚本里 join 文本）。

7.4 scoped `<style scoped>`（追加在 `.composer-att-fold` 之后；全部使用 em 跟随 web 14/16px 与 VS Code 13px 自动缩放）：
```css
.composer-skill-mirror { color: var(--forebrain-text, inherit); }
.composer-skill-text { white-space: pre-wrap; }
.composer-skill-token {
  position: relative;
  display: inline-block;
  white-space: pre;
  vertical-align: baseline;
}
.composer-skill-raw { visibility: hidden; }
.composer-skill-chip {
  position: absolute;
  top: 50%;
  left: -0.12em;
  right: -0.12em;
  transform: translateY(-50%);
  display: flex;
  align-items: center;
  gap: 0.14em;
  height: 1.42em;
  box-sizing: border-box;
  padding: 0 0.16em 0 0.14em;
  border-radius: 0.36em;
  overflow: hidden;
  white-space: nowrap;
  pointer-events: none;
  color: var(--forebrain-brand-1);
  background: var(--forebrain-brand-soft);
  box-shadow:
    inset 0 0 0 1px var(--forebrain-brand-border),
    inset 0 1px 0 color-mix(in srgb, white 45%, transparent);
}
.composer-skill-chip svg {
  width: 0.56em;
  height: 0.56em;
  flex: none;
  stroke-width: 2.2;
  opacity: 0.92;
}
.composer-skill-chip-name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  font-size: 0.86em;
  font-weight: 600;
  letter-spacing: 0.01em;
  line-height: 1;
}
.composer-mirroring {
  color: transparent !important;
  caret-color: var(--forebrain-text, CanvasText);
}
.composer-mirroring::selection {
  background: color-mix(in srgb, var(--forebrain-brand-1) 18%, transparent);
}
```
设计验收点（与截图"参考不照抄"）：
- 用品牌软底 `--forebrain-brand-soft` + 细边 `--forebrain-brand-border` + 品牌前景 `--forebrain-brand-1`，暗色主题随 CSS 变量自动切换；顶部一条内高光给胶囊轻微质感；无动画、不抢正文。
- 图标 `Sparkles` 替代原 `/` 的位置感，名称略缩（0.86em）加粗，胶囊高度 1.42em 居中，紧凑贴近正文行高。
- 绝对定位覆盖在隐藏的原 token 占位之上（raw 隐藏但保留宽度/wrap），左右只外扩 0.12em（小于一个空格的 0.25em），相邻技能由空白分隔时不会重叠，光标位置仍由原生 textarea 原始文本决定。
- 正在编辑的 `/token` 不画 chip（`editing`），显示原始 `/query` 供输入；IME 组合中、禁用、无技能时不启用镜像层，textarea 保持正常文字可见。

7.5 测试 `frontend/src/components/ForebrainPromptTextarea.test.ts`（mock 方式沿用 `vi.spyOn(forebrainApi,'slashCommands').mockResolvedValue({records})`，**不要**用 once/调用次数）：
- 新增 `it('renders a chip for every selected skill without rewriting the submitted text', ...)`：mock 返回 skill 记录 `improve`、`audit`（含 canonicalName）；`mountComposer()` 后 `context().setTextInput('先 /improve 再看 /audit ，结尾')`；`await vi.waitFor(...)` 等 `[data-testid="composer-skill-chip"]` 长度 2；断言 chip 文本分别包含 `improve` / `audit`（Sparkles svg 不算文本）；textarea `.value` 与 `context().textInput.value` 仍为原始文本；textarea class 含 `composer-mirroring`；mirror 的 `aria-hidden="true"`、`data-testid="composer-skill-mirror"`。
- 新增 `it('keeps the token being edited raw and still chips the accepted skills', ...)`：设置 `'先 /improve 再看 /audit'` 并把 selectionStart 移到 `/audit` 末尾，触发 input；等 slash 菜单打开；断言 chip 数量为 1（improve），mirror 文本含 `/audit`，且 `[data-skill]` 中没有 audit。
- 新增 `it('hides the mirror while composing, disabled, or with unknown skills', ...)`：`disabled: true` 时不出现 mirror；输入含 `/improve` 后触发 `compositionstart` mirror 消失、`compositionend` 后恢复；输入 `'/unknown'` 无 mirror。
- 新增 `it('chips a skill followed by punctuation and rejects mid-word slashes', ...)`：`'用 /improve，再试 a/b 和 /audit'` → 2 个 chip（improve、audit），无 `a` chip。
- 保留既有 slash 列表/快捷接受/argument hint 用例全绿（mount 额外调用 slashCommands('',...) 不应影响 `toHaveBeenLastCalledWith` 断言；若发现某一旧断言被 mount 调用影响，调整 mock 预期而不是删除测试，并确保最后一次调用仍符合产品语义）。

**Verify**：
- `cd frontend && pnpm exec vitest run src/lib/composerTokens.test.ts src/components/ForebrainPromptTextarea.test.ts` → 全部 PASS
- `cd frontend && pnpm typecheck` → exit 0

### Step 8：VS Code webview 样式对齐与测试

8.1 `editors/vscode/webview/src/components/ComposerBar.vue` 的 `.wv-composer` CSS 区（`composer-argument-hint` 规则旁）追加：
```css
/* Skill chips are drawn by the shared composer's mirror layer: keep its text
   metrics in step with the 13px textarea so the hidden raw token and the chip
   sit on the same baseline. */
.wv-composer :deep([data-testid="composer-skill-mirror"]) {
  font-size: 13px;
}
```

8.2 测试 `editors/vscode/webview/src/components/ComposerBar.test.ts`：用现有 `setForebrainHttpAdapter` 方式（参考文件 66-88 / 113-155 的 stub 写法），让 `/slash/commands` 返回 `{records:[{name:'improve',canonicalName:'improve',category:'skill',...}]}`，挂载 `bar()` 后找到 composer textarea，输入 `'先 /improve'` 触发 input，`vi.waitFor` 断言 `[data-testid="composer-skill-chip"]` 存在且文本含 `improve`，textarea 值未被改写；`afterEach` 恢复 adapter（沿用现有模式）。

**Verify**：
- `cd editors/vscode/webview && npm test -- src/components/ComposerBar.test.ts` → 全部 PASS
- `cd editors/vscode/webview && npm run typecheck` → exit 0
- `cd editors/vscode/webview && npm run build` → exit 0

## Test plan（汇总）

- 词法：`frontend/src/lib/composerTokens.test.ts` 新增 `skillChipSpans` 用例（开头/中间/多 token/标点边界/大小写/未知/非 BMP）。
- TUI 选择器与输入：`pkg/tui/input_events_test.go` 新增/更新（开头+中间 inline token 优先级、inline Enter 接受、活跃运行 Esc/Tab/inline 接受、活跃运行多技能 steer、活跃运行开头 picker 替换）。
- TUI 提交链：`pkg/tui/run_test.go`（composerSubmission 内联引用、applySlashOutcome 多技能、queueInput、合并去重）；`pkg/tui/chat_surface_test.go`（可信 Skills 不被重解析覆盖）。
- 运行队列：`pkg/run/orchestration_llm_test.go` 多技能 steer 激活与 Skill card；保留全部旧单技能 steer 用例。
- 网关：`pkg/gateway/run_control_test.go` 活跃运行纯文本 inline 多技能、开头技能+inline 多技能、builtin/plain 不受影响；`skillCommandPrompt` 设置 `in.Skills`；可选空闲 ws 多技能回归。
- web 组件：`ForebrainPromptTextarea.test.ts` chip 渲染、编辑中隐藏、禁用/IME/未知、标点与中词 `/`、原文不变、既有选择器用例全绿。
- VS Code：`ComposerBar.test.ts` 共享 chip 实际渲染且 textarea 原文不变。

## Done criteria

- [ ] `gofmt -l pkg/tui pkg/run pkg/gateway` 为空
- [ ] `CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui ./pkg/run ./pkg/gateway` exit 0
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui ./pkg/run ./pkg/gateway -count=1` 全部 ok（或至少跑完 Step 1-5 的所有定向 pattern 且全绿）
- [ ] `cd frontend && pnpm typecheck` exit 0
- [ ] `cd frontend && pnpm exec vitest run src/lib/composerTokens.test.ts src/components/ForebrainPromptTextarea.test.ts` 全 PASS，且 `cd frontend && pnpm build` exit 0
- [ ] `cd editors/vscode/webview && npm run typecheck && npm test -- src/components/ComposerBar.test.ts && npm run build` 全 PASS
- [ ] `grep -n "Skills" pkg/tui/run.go pkg/tui/chat_surface.go pkg/run/controller.go pkg/run/turn_input.go` 能确认多技能列表在提交/队列/steer 全链路传递；`grep -n "SkillName == \"\""` 不存在又只保留单技能的新分支
- [ ] `grep -n "composer-skill-mirror\|composer-skill-chip\|composer-mirroring" frontend/src/components/ForebrainPromptTextarea.vue editors/vscode/webview/src/components/ComposerBar.vue` 命中样式与模板
- [ ] `git status --short` 只包含 Scope 列出的文件（plus 既有未跟踪文件保持不变）
- [ ] 未创建分支、未 commit、未 push、未 stash；未修改 `plans/README.md` 与 Scope 外文件

## STOP conditions

出现以下任一情况停下报告，不要即兴变更方案：

- Drift check 任一锚点不匹配，或 `UpdateFromDraft`、`ComposerSubmission`、`dispatchSurfaceContent`、`run.Input`、`skillCommandPrompt`、`parseSlash`、textarea 模板的实际代码与 "Current state" 摘录不一致。
- 发现必须新增 `.go` 生产文件或修改 `pkg/turn`、`pkg/process/run_executor.go`、`pkg/gateway/server.go` 才能满足语义（说明架构/边界假设不成立）。
- 修改镜像层后，现有 `ForebrainPromptTextarea.test.ts` 中 `toHaveBeenLastCalledWith` 断言因 mount 目录请求稳定失败两次且无法通过调整 `loadSkillCatalog` 时机（如仅在 `onMounted` 发起、保持后续 picker 请求最后调用）解决。
- 镜像层导致 textarea 光标/换行与原文本不一致（例如在安全浏览器尺寸下出现 chip 与光标偏移到无法通过隐藏 raw 占位 + 绝对定位修复），不要改为受控重排改写输入值。
- 多技能 steer 加载导致现有单技能 steer 测试（`TestSteerTypedAsASkillCommandActivatesTheSkill` 等）连续两次失败。
- 网关测试夹具无法安全模拟子代理多技能输入，且尝试在允许文件内补最小单测仍失败；停下说明夹具与覆盖缺口，不要改生产逻辑绕过。
- 任何 `pnpm install` / `npm install` 被触发（依赖缺失）→ 停下报告，不要安装依赖。

## Maintenance notes

- 技能列表规范化现在分散在三处但语义一致：TUI `turnSkillSelectionsForSubmission`（composer 层）、`pkg/run` 的 `inputSkillSelections/entrySkillSelections`（队列/steer 层）、gateway 的 `gatewayRunSkillSelections`（HTTP 输入层）；后续若给 `SkillSelection` 增加字段（如 source/origin），三处转换 helper 都要同步。
- 多个技能的加载顺序约定：开头命令在前，其余按文本出现顺序；`WithExplicitSkillSelections` 按小写名去重。后续若改变技能卡片/激活消息的展示顺序，必须同步检查 `publishSteerOnCommit` 与 `steerMessages` 的 stepID 唯一性与顺序断言。
- web chip 使用镜像层：textarea 仍是唯一输入与提交源；若未来支持富文本/受控 token 编辑器或改动 textarea 的字体/内边距/换行类，必须同步 `.composer-skill-mirror` 的 `px-3 py-3 text-base md:text-sm whitespace-pre-wrap break-words` 与 VS Code 的 13px 覆盖，否则 chip 与光标错位。
- 新增技能（catalog）通过 mount 时的一次性 `slashCommands('webchat','',opts)` 与 picker/hint/apply 结果增量缓存；如果以后 skill 创建后要即时出现在已挂载 composer 的 chip 目录，需要在技能变更事件处刷新 `skillCatalog`，否则需重新挂载。
- 未纳入本计划：TUI 输入框不做 chip 展示（终端渲染保持 `/skill` 文本）；web/VS Code 取消对已选技能的删除交互（chip 为只读视觉层，用户删除原始文本中的 `/skill` 即取消）；`plans/WEB_REDESIGN_AND_GATEWAY_ACCESS/app-preview.html` 设计稿同步可在 owner 后续走设计稿流程时回填。

## Implementation Status

- **Verdict**: APPROVE（主体 0 修订轮；真机验收抓出的既有 inline 菜单渲染根因另起一笔小修，同样 APPROVE、0 修订轮；owner 2026-12-27 后续裁决「短名省略不可接受，技能名无论长短必须完整显示」后追加两笔前端补修 `f7fb3afd`＋`771fcb3b`，经 advisor 真实 Chromium 复核总 0 修订轮（其中 `771fcb3b` 由 owner 指定的 `deepseek/deepseek-flash` 接手执行器在限流替换后验证并提交））。
- **Commits 与落地**: 主体 `d282fe2ef77b8493c9b58008d693c83c519d9cd9`（`feat(composer): support multi-skill activation and inline skill chips`，23 文件 +1275/−67）＋ 同批根因修复 `7b58f4a9208127f249fb17b751deea1359bd2a21`（`fix(tui): render inline slash skill menu on non-command drafts`，2 文件 +111/−2）＋ owner 裁决 chip 完整显示补修 `f7fb3afd2658914639eb2540e7ac622404eec9b7`（`fix(frontend): show full skill names in composer chips`，2 文件 +129/−22）＋ 折行对齐与超宽回退补修 `771fcb3b8b203439fdd63cfdf60a11dcb6e1919e`（`fix(frontend): align wrapped skill tokens and fall back before clipping chips`，同 2 文件 +173/−16）。四笔提交均含 Why/What/Verification、`Signed-off-by: wubin1989 <328454505@qq.com>`，均通过 `scripts/check-commit-message.sh`；`Executed-by` 依次为 `qoqo/kmodel@max`、`qoqo/kmodel@max`、`workbuddy/kimi-k3.2-flash@max`（`f7fb3afd` 后原执行器被 provider 限流，其未提交的二轮改动由 advisor 复核过门禁后，按 owner 指示改用 `deepseek/deepseek-flash` 执行器接 `771fcb3b`，尾注 `deepseek/deepseek-flash@max`）。按 owner 常设规则（2026-10-21 / 2026-12-19）全部 ff-only 线性合入 `dev`：`7bc1f349 → d282fe2e → 7b58f4a9 → f7fb3afd → 771fcb3b`（`git merge-base --is-ancestor` 通过，`dev` 相对 `origin/dev` 为 `ahead 4`，**未 push**）。三个执行 worktree 与同名分支 `.worktrees/exec-582-composer-skills`、`.worktrees/fix-582-inline-slash-render`、`.worktrees/fix-582-chip-full-name` 均已在合并后删除；共享 `third_party` / `node_modules` 与主树 owner 未提交文件零触碰。
- **计划样板句与执行覆盖的消解**:
  - 计划第 5 行、Git workflow 与 Done 第 10 条的「不建分支、不 commit（owner 手动提交）」按 owner 常设 `execute` 规则在 worktree 临时分支提交后 ff-only 落 `dev`（advisor 不改源码，代码改动全部由隔离 worktree 内 executor 完成）。
  - 计划「禁止安装依赖 / 任何 `pnpm/npm install` 即 STOP」严格遵守：全程 **0 次** `pnpm install` / `npm install` / `make` 拉取；executor 通过 symlink 主树已有的 `third_party/pdfium`、`third_party/libtokenizers`、两套 `node_modules` 并拷入 `pkg/gateway/dist` 接线，`PKG_CONFIG_PATH` 指向主树 pdfium（无 `CGO_CFLAGS`/`CGO_LDFLAGS` 全局污染），所有测试带 scratch `FOREBRAIN_HOME` 与 `-tags fts5`。
- **Done criteria（advisor 在 worktree 亲跑，非采信 executor 自报）——全部 PASS**:
  - `gofmt -l pkg/tui pkg/run pkg/gateway` 空；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui ./pkg/run ./pkg/gateway` exit 0。
  - `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui ./pkg/run ./pkg/gateway -count=1` 三包全 `ok`（`tui 232.804s`、`run 73.515s`、`gateway 16.490s`）；`pkg/architecture` `ok 2.954s`；Step 1–5 所有点名新测试 `-v` 独立复跑全 PASS（executor 另对 `UpdateFromDraft` 分支做过 `if false` red-case 变红反证并复原）。
  - `cd frontend && pnpm typecheck` 0；`pnpm exec vitest run src/lib/composerTokens.test.ts src/components/ForebrainPromptTextarea.test.ts` 2 文件 43 tests 全 PASS；`pnpm build` exit 0（8.45s，输出到 worktree 的 `pkg/gateway/dist`）。
  - `cd editors/vscode/webview && npm run typecheck` 0；`npm test -- src/components/ComposerBar.test.ts` 18 tests 全 PASS；`npm run build` exit 0（6.39s）。
  - 链路 grep 命中 `Skills` 贯穿提交/队列/steer 与 chip 模板/样式（`SkillName == ""` 仅命中合并时保留首个单对兼容字段的原逻辑，无新增单技能丢列表分支）；`git diff --name-only` 23 文件与 Scope 集合程序化比对 `OUT_OF_SCOPE: []`、无新增文件；`graph.json`、`pkg/turn/**`、`pkg/process/run_executor.go`、`server.go` 生产代码、`chat_slash.go`、`main.css`、worktree `plans/` diff 全空；提交后 worktree `git status --porcelain` 空。
- **真浏览器 chip 几何与视觉验收（jsdom 覆盖不到的布局项，advisor 亲跑）**:
  - Playwright headless Chromium 驱动 Vite 临时 harness（验收后临时文件自动清理、`git status` 保持干净）：4 种上下文（web 浅色 14px / web 暗色 14px / 窄屏 `<md` 16px / VS Code `.wv-composer` 13px 覆盖）× 7 个光标位。逐字符 Range rect 对比同盒模型纯文本参考：最大 |dx| ≤ **0.047px**、最大 |dy| = **0px**；镜像字符流（text 段 + raw 段）重建结果与原字符串逐字相等；`textarea.value` 与 `selectionStart` 不变；光标进入 `/audit` 时 chip 数 5→4 且该 token 显示 raw；输入 `/zzzz` 未知技能不出现镜像；IME/disabled 隐藏镜像由单测覆盖。长文滚动 `scrollTop=37` 镜像同步精确为 37，3 段重复文本的 16 个 chip 全部对齐。有/无镜像对照 textarea `h/clientH/scrollH` 完全相同（`64/64/84`），0 页面 JS 错误。截图在 `/tmp/plan-582-browser/chips-web-light.png`、`chips-web-dark.png`、`chips-web-narrow-dark-reset.png`、`chips-vscode-13px.png`。
- **真 TUI 端到端验收（`run-forebrain` `driver.sh`，干净主树构建二进制 banner `v0.1.2-0.20261226172913-7b58f4a92081+dirty`）**:
  - 环境严格隔离：`FOREBRAIN_RUN_WORK` 在 `$TMPDIR/forebrain-run-582`、tmux session `fb-582`、端口 8792、预置 `alpha582`/`beta582` 两个带唯一正文标记的技能，绝不触碰 owner 真实 `~/.forebrain`。驱动用逐字符约 60ms 击键（避免 `tmux send-keys -l` 整串突发被 `pasteBurst` 折成粘贴块）。
  - Phase 1（空闲，`hang` provider；证据 `/tmp/plan-582-tui-evidence/phase1-*` 与 `phase1-request-proof.json`）：敲 `look /alpha5` → 屏幕可见 inline 菜单 `Skills > /alpha582` → Enter 补全为 `look /alpha582 `、关菜单、不提交（0 个 LLM 请求）→ 继续敲 `then /beta5` → `/beta582` 菜单可见 → Enter 补全 → 再 Enter 提交一次进入 `esc to interrupt`：首个模型请求 `request-0001.json` 内 `ALPHA_582_BODY_MARKER_ZQ1`（字符偏移 33880）< `BETA_582_BODY_MARKER_ZQ2`（34838）< 用户原文 `look /alpha582 then /beta582`（34872）。
  - Phase 2（运行中，`shell` provider `'sleep 20; echo tool-done'` 提供 20s 运行窗口；证据 `phase2-*` 与 `phase2-steer-request-proof.json`）：运行中敲 `steer /alpha5` → inline 菜单屏幕可见（上方 `Working` 行正常）→ Enter 补全不 steer 不中断 → 续敲 `then /beta5` 开菜单后按 Esc → 菜单关闭、`esc to interrupt` 仍在（未取消运行、草稿未丢）→ Left/Right 重开浮层、Enter 补全 `/beta582` → Enter steer 一次：工具完成后到达模型的请求 `request-0002.json` 消息下标 **7 = alpha 技能激活正文、8 = beta 技能激活正文、9 = 唯一一条 steer 用户消息**（无任何半截 `/alpha5` 独立词泄漏），屏幕依次画出 `● Skill alpha582`、`● Skill beta582` 两张卡并 `Worked for 20s` 正常结束。验收后 tmux 会话与 provider 全部停止，无残留。
- **真机验收发现并同批根因修复的既有问题（`7b58f4a9`）**:
  - 现象：单独合入主体 `d282fe2e` 后，真 TUI 中草稿不以 `/` 开头（如 `look /alpha5`）时，`-overlay` 日志证明 `SlashOverlay` 已正确打开（`inline=true active=true filter="alpha5" vis=1`），但屏幕上完全不画菜单（Enter 会盲选第一项）；草稿以 `/` 开头时却正常显示。
  - 根因链：`renderComposerWithState`（`run.go`）对有活跃 `SlashOverlay` 统一传 `ComposerRenderState.SlashMenu`（`OverlayRows` 留空）；`Renderer.buildComposerBlock`（`reducer.go:4595`）却用旧条件 `strings.HasPrefix(composerText, "/")` 选布局——非 `/` 开头走 `buildNormalComposerBlock`，后者只画 `OverlayRows`、从不渲染 `cs.SlashMenu`（`SlashMenu` 原只在 `buildSlashComposerBlock` 出现）。所有既有单测（含计划 582 新测）只断言 `SlashOverlay` 结构字段或以 `/` 开头草稿的键盘门控，故漏检。
  - 修复（Scope 仅 `pkg/tui/reducer.go` + `pkg/tui/input_events_test.go`，先红后绿）：`buildNormalComposerBlock` 在卡片底边框之后用与 `buildSlashComposerBlock` 相同的 `SlashMenu.layout` 渲染 `cs.SlashMenu`（复用同一 `slashMenuPanel`，不另造菜单转换器，不加额外分隔线、不加新 import、不改 `slashMode` 外框选择），footer 仅在 `cs.SlashMenu == nil && len(overlayRows) == 0` 时绘制。先写测试在未改 `reducer.go` 前跑出红测（`/tmp/plan-582-render-red.log`：非 `/` 草稿缺 `/alpha582`、`/beta582` 菜单行与 `No matching commands`，fixture 断言全过），修后转绿。回归测试同时钉住卡片边框保留、`cursorRow` 仍在草稿行、键盘门控原子值与空匹配提示。
- **已接受偏差（按 merit 逐条裁决，全部不改变计划语义）**:
  1. `chat_surface.go` 的 `submission` 类型是 `turn.TurnSubmission` 而非 `ComposerSubmission`，故抽出共享内部归一化 `normalizeTurnSkillSelections(skills, skillName, skillPath)` 供 `turnSkillSelectionsForSubmission` 与 `dispatchSurfaceContent` 复用（保留计划点名 wrapper 签名，避免复制两份去重逻辑）；`pkg/run` 同样抽出 `normalizeSkillSelections` 供 `inputSkillSelections`/`entrySkillSelections` 复用。
  2. `pkg/run` 无 `cloneSkillSelections`，按计划许可改用 `append([]SkillSelection(nil), inputSkillSelections(in)...)`。
  3. `TestActiveRunAcceptsInlineSkillAndSteersEverySelectedSkill` 先用 inline Enter 分别补全 `/imp`、`/aud`，再在菜单关闭的完整草稿上按 Enter steer：化解了计划 3.1 测试草图（对开着的 `/audit` inline 菜单按同文 Enter 直接期待 steer）与 1.2/1.4 规则（inline 菜单开着按 Enter 必须先接受技能）之间的内在矛盾；实现遵守 1.2/1.4。
  4. Web 标点测试在触发 input 前把光标移到 0，webview 测试先让 picker 请求把技能写入 `skillCatalog` 再把光标移到 0：前者遵守 7.2「正在编辑 token 显示 raw 不画 chip」规则，后者避开 `api.ts` `inFlightReads` 把 mount 时 `q=''` 目录请求与前一用例不同 adapter 下未完成的请求合并的测试隔离陷阱；产品层经 picker/`applySlashCommand` 选中即有 `rememberSkillRecords` 缓存。
  5. 模板 `<template v-for>` 单行无标签间空白输出，避免 `textContent` 多出空白；`type SkillChipSpan` 未作为未使用绑定单独 import（类型推导，vue-tsc 通过）；`TestRunInputLeavesBuiltinAndPlainLinesAlone` 额外断言 `Skills` 为空；`registerProbeSkillCommands` 用 `toks[1:]` 拼接请求参数，原 `TestRunInputSteersASkillCommandWithItsSelection`（`probe-skill go`）结果保持逐字不变。
  6. Scope 收敛：计划 5.4 括号内允许的 `api_extra_subagents_test.go` 未新建/未改，所有网关测试（含子代理 `handleSubagentInput` 集成与 `skillCommandPrompt` 单测、可选空闲 WS 回归）全部放进 Scope 内已有的 `pkg/gateway/run_control_test.go`；`pkg/run/subagent_test.go` 为基线已有且在 Scope 列明的文件。
- **Owner 后续裁决已落地（2026-12-27）：「短名省略不可接受，技能名无论长短必须完整显示」→ `f7fb3afd` + `771fcb3b`**:
  - **裁决背景**：原计划 7.4 冻结 CSS 下短名在胶囊内被 `text-overflow: ellipsis` 截断成 `au…` / `impr…`；advisor 如实呈报后 owner 明确裁决不可接受、任意长度技能名都必须完整显示。
  - **去图标的事实依据（真实 Chromium 像素差分实测）**：隐藏 `/name` 占位中 `/` 只占约 3.9px；最坏合法短名 `/i` 原文总宽仅 7.44px、`/a` 11.70px（14px 字体）。Sparkles 图标即使缩到 `0.5em`（约 6–7px），加内边距后对 1 字符短名必然超出占位宽度；用「胶囊纯品红 vs 外部纯黑文字」逐像素差分测了带图标 3 套紧凑参数，最紧的一套在 532 组敌意排版（紧贴中英文逗号/括号/引号、全大写 `W/M`、中文名）里仍覆盖邻居文字笔画 21 像素（最宽一套 1172 像素）。**去掉图标**、软蓝胶囊保留 `--forebrain-brand-soft` 底 + `--forebrain-brand-border` 内部 1px 细边 + `--forebrain-brand-1` 加粗名 + 顶部微高光，`font-size: 0.88em`、`font-weight: 600`、`padding: 0 0.16em`、`height: 1.3em`，532 组测试覆盖邻居笔画 **0 像素**、被覆盖字符名称截断 **0**。
  - **`f7fb3afd`（第二笔补修的第一段）**：移除 chip 内 `Sparkles` 图标、`.composer-skill-chip svg` 样式与 `Sparkles` import；胶囊改 `width: max-content; max-width: none`，彻底删掉 `overflow: hidden` 与 `text-overflow: ellipsis`；`ForebrainPromptTextarea.test.ts` 增加 `.composer-skill-chip` / `.composer-skill-chip-name` 的 `?raw` 样式契约断言与 1–177 字符全名 DOM 断言（先红后绿：改前 6 chips 渲染但 `svg` 断言失败，red log `/tmp/plan-582-chip-full-red.log`）。
  - **`771fcb3b`（第二笔补修的第二段：真浏览器验收再抓出的两个几何边界）**：
    1. `.composer-skill-token` 原 `display: inline-block; white-space: pre` 会让超长 token（如 64 字符上限名或 177 字符极端名）在镜像层与原生 textarea 的不同位置折行——测量到折行点之后全部 104 个字符偏差整整一行（`dy = 20px`），光标会错位。改为普通内联 `position: relative; white-space: inherit`（继承镜像层 `pre-wrap; break-word`），隐藏 `raw` 与 textarea 逐字同位置折行。
    2. 单行胶囊（`width: max-content`）若宽于镜像内容区（如 64 个 `w` 在 14px 下约 651px，大于 380px VS Code 窄框），从锚点向右画会被镜像 `overflow: hidden` 裁切。新增只读 `syncChipFit()`：在 `nextTick` + 合并 `requestAnimationFrame` 里批量读取 mirror 内边距与各 `.composer-skill-chip` 的 `getBoundingClientRect`，若 `right > innerRight - 4 || left < innerLeft - 1` 则记入 `hiddenChipStarts`；该 token 静默走模板既有的 `v-else-if="seg.editing"` 分支，以**完整原文 `/skillname`** 展示（同样零省略、零截断）；`innerRight - innerLeft <= 0`（jsdom 无布局）直接跳过；`textareaRef` 挂 `ResizeObserver` 响应真实缩放，`watch([showSkillMirror, skillChipSpansForText])` 重置并重测，`onBeforeUnmount` 取消 rAF 并 disconnect。胶囊定位改 `left: 0; top: 0.14em; transform: none` 锚在 `raw` 首片段起点（`position: relative` inline 包含块），`<span class="composer-skill-token">` 增 `:data-start="seg.start"`。同文件 `ForebrainPromptTextarea.test.ts` 更新 CSS 契约并新增 `falls back to full raw text, never a clipped pill, when a pill would exceed the mirror inner width`（mocked `getBoundingClientRect` + fake `ResizeObserver`，验证超宽回退、无省略号、原文不变、50ms 无重渲染循环、放大宽度后胶囊恢复）。
  - **规范依据**：Agent Skills 技能名字符规则上限为 64 字符（`pkg/skill/discover.go:178 specNameMax = 64`，仅小写字母/数字/单连字符、两端无连字符）；177 字符为超规范压力用例，同样通过完整原文回退保证零省略零裁切。
  - **advisor 真实 Chromium 最终验收（对已提交 `771fcb3b` 的 `.vue` 组件，8 场景全 `ok: true`、0 失败）**：日常混排（`a`/`go`/`audit`/`improve`/`代码审查`/`frontend-design`，645px 宽）、64 个 `w` 在 1000px 宽完整胶囊（1 chip）、缩到 640px 与 360px 自动回退完整原文、177 字符回退完整原文、暗色主题、VS Code 13px 窄框、`ResizeObserver` 实时缩宽 1000→360px 触发回退——所有场景逐字符 Range rect 对比纯文本参考 **最大 `dx ≤ 0.094px`、`dy = 0px`**；胶囊标签完整位于胶囊内、`scrollWidth <= clientWidth`、无 `overflow: hidden`/`text-overflow: ellipsis`、无 SVG 图标、无 `…`、胶囊右缘零越过 `innerRight`、`textarea.value` 不变、0 页面 JS 错误。截图证据在 `/tmp/plan-582-chip-fullname-evidence/`（`final-A-daily-web-light.png`、`final-C-max64-fallback-640.png`、`final-D-177-fallback.png`、`final-E-dark-daily.png`、`final-F-vscode13-daily.png`、`final-G-resize-after-shrink.png`、`final-report.json`）。
  - **合并后主树门禁（advisor 亲跑，全部 0）**：`frontend` `pnpm typecheck` 0、`pnpm exec vitest run src/lib/composerTokens.test.ts src/components/ForebrainPromptTextarea.test.ts` 2 文件 **45 tests** 全 PASS、`pnpm build` 0；`editors/vscode/webview` `npm run typecheck` 0、`ComposerBar.test.ts` **18 tests** 全 PASS、`npm run build` 0；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/gateway` 0；`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway ./pkg/architecture -count=1` 两包 `ok`（`gateway 15.811s`、`architecture 3.452s`）；主树非 `plans/` 未提交改动 = 0。
