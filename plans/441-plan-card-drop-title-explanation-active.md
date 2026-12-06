# 441 · plan 卡三删：payload 的 Explanation、item 的 title、工作行任务名（Active）

**Status**: DONE（**APPROVE**，2026-12-05；**已合并**：owner 指令下 rebase 到 `aadc0a81` 后 `--ff-only` 落 dev `72ce75c0`，worktree 与同名分支已删——见文末「Implementation Status」）
**基线**: dev `fa55dd65`（2026-12-05）；下列全部源码锚点均在该提交上核实（含一轮独立冷读评审，2026-12-05，发现已全部折入），执行前逐条 `git show fa55dd65:<path> | sed -n 'A,Bp'` 对照，内容不一致即 STOP。
**类型 / 优先级 / 规模 / 风险**: UI + 引擎契约删除 / P1 / M / MED（三端 UI 与两条线上 JSON 契约 `plan_updated`、run-end payload 变窄，旧键自然忽略）
**worktree**: `.worktrees/exec-441-plan-card-drop-labels`（从 dev 建）

---

## 1. Why（owner 2026-12-05 原话与裁决）

owner 截图：TUI 里 `session_todo` 的 plan 卡「Updated Plan」头下多出一行与第一条清单项相同的文字。取证结论：那是 `PlanUpdatedPayload.Explanation`，由 `emitPlanUpdateStep` 写成「进行中行的 title（没传就回落 content）」，`planText` 把它写在卡片正文第一行；第一条清单项自身再带 ▣ 画一次，所以看起来重复。

owner 三条指令 + 三项裁决（AskUserQuestion，2026-12-05）：

1. 「完整删除 plan 卡 payload 里的 Explanation 字段的语义、UI、生产代码和测试代码」
2. 「完整删除每一条 item 的 title 字段，包括 session_todo 工具 schema 里的 title 字段、UI、生产代码和测试代码」
3. 第 3 问（session_todo 工具卡被 `ToolStepRendersAsPlan` 抑制、由 plan 卡顶替）：**本轮不动，只在计划里写清设计答案**（§9）。
4. 工作行任务名（`payload.Active` / `PlanActive` / web `plan.active` / VS Code `Checklist: 1/5 — 任务`）：**一并删除，三端只显示 ☑N/M**。title 原本就是为它而设的，title 删了它只能显示进行中行的整句 content，owner 选择不要。
5. 存量数据：**不迁移，自然忽略**——没有表/列变更，旧 todo JSON 里的 `title`/`active_form`、旧事件 payload 里的 `explanation`/`active`/`plan_active` 由 Go 解码自然忽略（`encoding/json` 不拒未知键），下次 `set` 即重写文件。不写兼容分支、不写迁移。owner 规则「不为废弃的或删掉的语义写单元测试」：只删/改既有断言，不加「它没了」的新用例。

---

## 2. 现状（基线证据）

### 2.1 引擎

- `pkg/event/run_events.go:750-774`
  ```go
  type PlanUpdateItem struct {
      ID      string `json:"id,omitempty"`
      Content string `json:"content,omitempty"`
      Status  string `json:"status,omitempty"`
      Active  string `json:"active,omitempty"`        // ← 删
  }
  type PlanUpdatedPayload struct {
      Title       string           `json:"title,omitempty"`
      Explanation string           `json:"explanation,omitempty"` // ← 删
      Completed   int              `json:"completed,omitempty"`
      Total       int              `json:"total,omitempty"`
      Items       []PlanUpdateItem `json:"items,omitempty"`
      // Active is the in-progress item's title ...                  // ← 删（含注释）
      Active string `json:"active,omitempty"`
      AgentID string `json:"agent_id,omitempty"`
  }
  ```
  同文件 `:231-235` `RunPlanFacts{PlanDone json:"plan_done"; PlanTotal json:"plan_total"; PlanActive json:"plan_active,omitempty"}` ← 删 `PlanActive`（嵌在 `TurnCompletedPayload`/`TurnCancelledPayload`/`TurnErrorPayload` 里，`:268/:274/:281`）。
- `pkg/event/plan_progress.go`（全文 66 行）：`PlanProgress{Done, Total, Active}`、`Facts()`、`PlanProgressOf(items, completed, total, fallback)`、`shortestActiveTaskTitle(items, fallback)`（`:40-66`，读 `item.Active`，回落 content，再回落 fallback=Explanation）；`import "strings"`（`:4`）只被这个函数使用。
- `pkg/state/todo.go:20-45`：`Item{ID, Content, Status, Title json:"title,omitempty", UpdatedAt}` + `UnmarshalJSON` 读旧名 `active_form` ← 整个方法删。
- `pkg/tool/session_tools.go`
  - `:124-146` `sessionTodoItem{ID, Content, Status, Title jsonschema_description:"Short present-tense label shown while this row is in progress..."}` + `UnmarshalJSON`（`active_form`）← 删字段与方法（schema 随反射自动消失；`Items` 的描述 `:154` 本就只说 id/content/status）。
  - `:157-177` `normalizeSessionTodoItems` 透传 `Title` ← 删。
  - `:221-247` `set` 分支 `state.Item{..., Title: it.Title}`（`:233`）← 删该行。
  - `:250-257` `singleLineText` 注释拿 title 举例 ← 改成只说 content（函数保留，content 仍折成单行）。
  - `:259-313` `emitPlanUpdateStep`：`:276-288` `activeLabels`、`:293` `Active: active`、`:296-303` `Explanation`、`:306` `payload.Active = PlanProgressOf(...).Active` ← 全删。
- `pkg/turn/events.go:82-122`：注释「three facts」← 改「two」；`LastPlanProgressOfRun`/`PlanProgressAtRunEnds` 调 `event.PlanProgressOf(x.Items, x.Completed, x.Total, x.Explanation)`（`:96/:115`）。
- `pkg/turn/executor.go:1117-1131` `copySlashSessionState` 复制 `Title: item.Title`（`:1126`）← 删该行。
- 输入解码：`pkg/llm/tool.go:287` 用普通 `json.Unmarshal` 解工具参数（无 `DisallowUnknownFields`），模型若仍发 `title` 不会被拒，只是被忽略——这就是「不写兼容分支」的依据。

### 2.2 TUI

- `pkg/tui/render.go:7498-7522` `planText`：先写 `Explanation` 一行，再逐行 `statusGlyph + " " + content`；无 items 且无 explanation → `(empty plan)`。
- `pkg/tui/reducer.go`：`:203` `Counters.PlanActive`；`:1863-1884` `PlanUpdatedMsg` 分支（`:1869` `if r.tracker != nil {` 保留，`:1870-1876` 算 `active`）调 `tracker.ObservePlanProgress(done, total, active)` / `ObserveAgentPlanProgress(agentID, done, total, active)`；`:2269-2279` `shortestActiveTaskTitle(items, fallback)` 包装；`:9073` tracker 字段 `planActive`（`:9167` 清零、`:9554`/`:9571`/`:9687` 复制进 Counters）；`:9342-9355` `ObserveAgentPlanProgress`；`:9691-9710` `ObservePlanProgress`。
- `pkg/tui/run.go:5285-5299` `formatWorkingCounters`：注释 `:5286-5288`「the shortest active title」← 改；`☑done/total` 后追加 `" " + c.PlanActive`（`:5295-5297`）← 删。
- `pkg/tui/commands.go:909-925` `replayWorkedFrame` 传 `PlanActive: plan.Active`（`:919`）。
- `pkg/tui/plan_drawer.go:273-293`：注释说明「planText 先写 Explanation……会把活动项显示两次」，`:291-293` 丢弃首条非 item 行；`:329-334` `planDrawerIsItemLine`（唯一调用点就是 `:291`）。

### 2.3 gateway（REST 行 + run-end 事实）

- `pkg/gateway/api_extra.go:2270` worked 行 `PlanActive string json:"plan_active,omitempty"`；`:2566-2567` `worked.PlanDone, worked.PlanTotal, worked.PlanActive = progress.Done, progress.Total, progress.Active`。
- `pkg/gateway/wsevents.go:769-771` 注释「three facts」← 改「two」；`:760-773` 两个函数只透传，随 `PlanProgress`/`RunPlanFacts` 变窄自动跟随。
- `plan_active` 的全部读取方（评审逐仓 grep）：Go 侧仅 `api_extra.go:2567` 与经 WS 结束帧的 `RunPlanFacts`（`server.go:934`、`wsevents.go:84-96`）；TS 侧仅 `frontend/src/lib/api.ts:192`（transcript 行类型）→ `useChatStream.ts:1530`，以及 `:2684`。`pkg/channel`、`pkg/run`、`cmd`、`plugins`、`scripts/acceptance`、`docs/integration/batch-tasks.md`（只列事件类型）、VS Code 宿主 0 命中。

### 2.4 web（`frontend/src`，VS Code webview 以 `@/*` 别名共用）

- `frontend/src/lib/api.ts:192` transcript 行类型 `planActive?: string`。
- `frontend/src/composables/useChatStream.ts`：`:47-52` `PlanUpdateItem.active`；`:54-62` `PlanUpdateData.explanation` / `.active`；`:128-130` `ChatMessage.workedPlanActive`（`:1530` 赋值）；`:2128` `RuntimeStatus.planActive`；`:2436` 解析 `item.active`；`:2449-2458` 解析 `explanation`/`active`；`:2523-2528` `WorkedPlanProgress.active`；`:2622-2641` `workedLineOf`/`workedLineText` 拼 `active`；`:2658` `runEndPatch`；`:2680-2686` `planProgressOfPayload` 读 `payload.planActive`；`:2966-2969` `formatRuntimeStatusLabel`；`:4658-4660`；`:4931-4933` `planActive: planUpdate.active`。`workedLineOf` 的 Pick 收窄安全：调用方 `ChatView.vue:231/:426/:2853`、`RunWorkedLine.vue:65`、webview `ThreadView.vue:75/:214` 都传完整 `ChatMessage`。
- `frontend/src/components/chat/PlanUpdateCard.vue:10` `<TaskItem v-if="plan.explanation" class="plan-card-why">`、`:98-102` `.plan-card-why` 样式。
- `frontend/src/components/chat/PlanProgressSegments.vue:9` `<span v-if="plan.active">{{ plan.active }}</span>`（注释 `:14-19` 也写了「the task in flight」）。
- `frontend/src/components/chat/SubagentTab.vue:46` `:tail="retryLine ? '' : (record.plan?.active ?? '')"`。**注意 `RunStatusLine.tail` 不只它一个绑定者**：`ChatView.vue:485` `:tail="runLine.tail"` 与 webview `ComposerBar.vue:5` 把 **first-token 等待段**（`ChatView.vue:2765-2771` / `ComposerBar.vue:277-280` 算出）作为 tail 传入，`RunStatusLine.vue:42` 的 prop 注释也这么写。所以 `RunStatusLine.vue` 本身**不改**（仅 `:21-23` 注释「a long task name」改「a long tail segment」），只删 SubagentTab 这一处绑定。
- `frontend/src/views/ChatView.vue:675/:683/:694` 的 `planActive` 是 plan 抽屉「当前激活页签」的 ref，与进度无关，**不改**（Done 判据的 grep 要把它排除）。

### 2.5 VS Code 宿主（`editors/vscode/src`）

- `sessionState.ts:16-31` `PlanItem.active`、`Checklist.explanation`；`:227-239` `checklistOf`；`:287-301` `checklistProgress()` 返回 `{done,total,active}`、`activeTitle()`。
- `statusBar.ts:38-40` `progress.active ? l10n.t('Checklist: {0}/{1} — {2}', …) : l10n.t('Checklist: {0}/{1}', …)`。
- `editors/vscode/l10n/bundle.l10n.zh-cn.json:33` `"Checklist: {0}/{1} — {2}": "待办：{0}/{1}，{2}"`（`:34` 的两参版保留）。
- webview 有自己的门禁：`editors/vscode/webview/package.json` `typecheck: vue-tsc --noEmit`、`test: vitest run`，`@/*` 指向 `frontend/src/*`（`webview/tsconfig.json:6`、`vite.config.ts:34`）——它直接消费被收窄的类型，必须一起跑。

### 2.6 第 3 问涉及面（本轮不改，仅登记）

`pkg/event/run_events.go:781-809`（`PlanEmittingTool`/`ToolStepRendersAsPlan`）、`pkg/tool/format.go:4044`（StepEvent 包装）、`pkg/tool/notification.go:55-66`（投影 `RunEventFromStep` 在此拒绝）、`pkg/tui/chat_turn.go:285/:338`、`pkg/tui/commands.go:291-303/:2191-2201`（回放按位配对 `takeReplayPlanUpdate`）、`pkg/gateway/server.go:2734/:2752`、`pkg/state/session_events.go:472-497`（审计面板 SQL 谓词）、`pkg/state/schema_migrations.go:3658-3687`（v1 迁移镜像）。

---

## 3. 做法（契约）

| 概念 | 改后唯一形态 |
| :-- | :-- |
| 清单行 | `PlanUpdateItem{ID, Content, Status}`；`state.Item{ID, Content, Status, UpdatedAt}`；工具入参 `sessionTodoItem{ID, Content, Status}`。content 是行唯一的文字。 |
| plan 事件 | `PlanUpdatedPayload{Title, Completed, Total, Items, AgentID}`。 |
| 运行结束事实 | `PlanProgress{Done, Total}`、`RunPlanFacts{PlanDone, PlanTotal}`（JSON `plan_done`/`plan_total`）；REST worked 行只剩 `plan_done`/`plan_total`。 |
| 卡片 | TUI `planText` = 每行 `glyph + " " + content`，无 items → `(empty plan)`；web `PlanUpdateCard` = 标题 + items。 |
| 工作行 / 状态栏 | 只显示 ☑done/total（TUI `formatWorkingCounters`、web `PlanProgressSegments`、VS Code `Checklist: {0}/{1}`），无任务名。web `RunStatusLine.tail` 继续承载 first-token 等待段。 |
| 回放 | 旧 payload 里的 `explanation`/`active`/`plan_active` 被忽略，回放卡与 live 卡同形。 |

不做的：不保留任何兼容读法（`active_form`、`title`、`explanation`）；不改 §2.6 的抑制/顶替管线；不动 `PlanUpdatedPayload.Title`（卡片标题「Updated Plan」保留）。

**外部评审（owner 指定 deepseek，2026-12-05，「approve with changes」）折入**：Done 判据的 `Explanation` grep 改为词边界并覆盖测试文件（`run_events.go:311` 的 `llm.ErrorExplanation` 注释是合法命中，`-w` 把它排除）；Step 4 补三处会残留旧说法的注释；Step 0 增加**改前取证**（基线上先截一张带无符号首行的图，含「两条 in_progress 时首行是两个标签用空格拼成一行」的情形，让 §7「还有第二个产地」的 STOP 可判）；Step 3 的 vet 补 `-tags fts5`；e2e 种子里的旧键按 owner 裁决顺手清掉。评审者自己建的 `.worktrees/plan-review-1132841061` 与第二轮的 `.worktrees/plan-review-922930675`（含探针 `pkg/event/zz_review_test.go` 与指向主树 `third_party/{libtokenizers,pdfium}` 的符号链接）是它的验证草稿，**不属于本计划**，owner 可 `git worktree remove --force` 掉。第二轮（同模型）再折入：Step 0.4 的工作行期望按字节最短规则改为 `验证并提交`、取证改用 driver 的文本 `screen`（无 PNG 产出路径）、e2e 兜底改为 `FOREBRAIN_E2E_SPEC=… scripts/acceptance/web_e2e.sh` 或 playwright `--list`、Step 7 两种形态的序列与文本份数写死、Done grep 覆盖 `frontend/e2e`。**第三轮**（同模型）再折入：Done 第 2/5 条的 e2e 路径收窄到 `message-cards.spec.ts`（`settings-goal-evaluator-model.spec.ts:85` 的「no explanation」是设置页注释，不在范围）；真机取证改为 `FAKE_REPLY_DELAY=20` + `$D wait` 确定性抓 working/settled 两帧（owner 裁决：运行中那一帧也要），改前 4 份 + 改后 5 份文本；driver 行号映射订正为 `reset`/`start tool`/`submit`/`sid` = `:329/:130/:183/:312`。**第四轮**（同模型）：working 帧的等待模式从 `esc to interrupt` 改为卡头 `Updated Plan`（`wait_for` 第一次抓屏是立即的，前者 run 一开始就有，会拍到卡片未落屏的帧）；形态 B 的改前输入改成与 Step 7 逐字相同。**第五轮**（同模型，approve）：Step 4.6 补 `useChatStream.test.ts:1868` 的 `explanation` 夹具。

---

## 4. 范围（只改这些文件）

**Go 生产代码**
- `pkg/event/run_events.go`、`pkg/event/plan_progress.go`
- `pkg/state/todo.go`
- `pkg/tool/session_tools.go`
- `pkg/turn/events.go`、`pkg/turn/executor.go`
- `pkg/tui/render.go`、`pkg/tui/reducer.go`、`pkg/tui/run.go`、`pkg/tui/commands.go`、`pkg/tui/plan_drawer.go`
- `pkg/gateway/api_extra.go`、`pkg/gateway/wsevents.go`（仅注释）

**Go 测试**
- `pkg/event/plan_progress_test.go`
- `pkg/state/todo_test.go`
- `pkg/tool/session_tools_test.go`、`pkg/tool/request_permissions_test.go`
- `pkg/turn/events_test.go`
- `pkg/tui/reducer_test.go`、`pkg/tui/plan_drawer_test.go`、`pkg/tui/run_test.go`、`pkg/tui/chat_session_test.go`、`pkg/tui/commands_test.go`
- `pkg/gateway/wsevents_test.go`、`pkg/gateway/approval_test.go`

**web**：`frontend/src/lib/api.ts`、`frontend/src/composables/useChatStream.ts`、`frontend/src/components/chat/PlanUpdateCard.vue`、`PlanProgressSegments.vue`、`SubagentTab.vue`、`RunStatusLine.vue`（仅注释）；测试 `frontend/src/composables/useChatStream.test.ts`、`frontend/src/views/ChatView.test.ts`、`frontend/src/components/chat/RunStatusLine.test.ts`、`frontend/src/components/chat/SubagentTab.test.ts`、`frontend/e2e/message-cards.spec.ts`（只删种子里的两个旧键，owner 裁决）。

**VS Code**：`editors/vscode/src/sessionState.ts`、`editors/vscode/src/statusBar.ts`、`editors/vscode/l10n/bundle.l10n.zh-cn.json`；测试 `editors/vscode/src/sessionState.test.ts`。webview 源码无改动，但它的 typecheck/test 是门禁。

**明确不在范围**：§2.6 全部文件；`pkg/turn/model.go:954`（只数 completed）；`pkg/gateway/api_extra.go:3131`（`handleSessionTodos` 直接编码 `state.List`，`title` 随结构体消失）；`frontend/src/lib/api.ts:1837-1839`（`SessionTodosResponse` 本就无 title）；`frontend/src/views/ChatView.vue`（`planActive` ref 是抽屉页签）；`editors/vscode/webview/src/components/ComposerBar.vue`（tail 是 first-token 段，保留）；docs（仓库内无 `active_form`/plan explanation 文案）；`plans/` 其他文件。

---

## 5. 步骤（每步末尾是检查与期望）

### Step 0 · 基线与门禁基线
1. `git worktree add .worktrees/exec-441-plan-card-drop-labels -b exec-441-plan-card-drop-labels dev`，进入该目录；`git rev-parse --short HEAD` = `fa55dd65`。
2. 漂移检查（内容不符即 STOP；**执行基线已更新为 `8e914be9`，见 §11——`git show fa55dd65:` 一律换成 `git show 8e914be9:`，内容锚点全部仍在，只有部分测试/l10n 文件行号漂移**）：`git show fa55dd65:pkg/event/run_events.go | sed -n '750,774p'`、`git show fa55dd65:pkg/tool/session_tools.go | sed -n '259,313p'`、`git show fa55dd65:pkg/event/plan_progress.go | grep -c "func shortestActiveTaskTitle"`（=1；该名字在文件里共出现 2 次）。
3. 基线门禁（记下既有红项，后面只对比不修）：
   ```bash
   export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
   gofmt -l cmd pkg third_party plugins                      # 期望空
   CGO_ENABLED=1 go vet -tags fts5 ./...                      # 期望静默
   FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 ./pkg/event ./pkg/state ./pkg/tool ./pkg/turn ./pkg/tui ./pkg/gateway ./pkg/architecture
   cd frontend && pnpm typecheck && pnpm test                 # 期望全绿
   cd editors/vscode && npm run typecheck && npm test          # 宿主，期望全绿
   cd editors/vscode/webview && npm run typecheck && npm test  # webview，期望全绿
   ```
   `pkg/architecture` 允许既有 FAIL：评审在基线实跑为 4 个（`TestPackageShape`、`TestEveryPackageHasDocGo`、`TestPackagesStayUnderThirtyProductionFiles`、`TestTestFilesCorrespondToProductionFiles`），以你本次实跑为准写进实施记录，只对比不修。
4. **改前取证（动任何源码之前，在还是基线的 worktree 里；owner 裁决：两种形态都要，且运行中那一帧也要）**。驱动脚本 `D=.forebrain/skills/run-forebrain/driver.sh`（`reset`/`start tool`/`submit`/`sid`/`wait`/`screen` 在 `driver.sh:329/:130/:183/:312/:193/:192`）。`$D screen` 是 tmux `capture-pane` 的**文本**（PNG 只在 `paint_dump.sh`+`term_replay.py` 的像素回放路径里有，本计划不需要）。工作行是瞬时画面：`session_todo` 瞬时完成，`$D submit` 后直接 `$D screen` 抓到的通常已是收尾帧——所以用 `FAKE_REPLY_DELAY=20`（`fake_provider.py:145-150`，扣住工具跑完后的那条纯文本回复 20 秒）把「卡片已画、工作行在跑」的状态稳定住，再用 `$D wait` 确定性等待。每种形态取两帧，共 4 份文本放 `$TMPDIR`，不进仓库：
   ```bash
   D=.forebrain/skills/run-forebrain/driver.sh
   # 形态 A：两条 in_progress
   $D reset
   FAKE_REPLY_DELAY=20 $D start tool '{"name":"session_todo","arguments":{"action":"set","items":[{"id":"1","content":"穷举内置工具","status":"in_progress"},{"id":"2","content":"验证并提交","status":"in_progress"}]}}'
   $D submit 'go'
   $D wait 'Updated Plan' 25;   $D screen > $TMPDIR/before-2ip-working.txt
   $D wait 'Worked for' 30;         $D screen > $TMPDIR/before-2ip-settled.txt
   # 形态 B：一进行中一待办（owner 截图的形态）
   $D reset
   FAKE_REPLY_DELAY=20 $D start tool '{"name":"session_todo","arguments":{"action":"set","items":[{"id":"1","content":"穷举内置工具：注册表里的全部工具名","status":"in_progress"},{"id":"2","content":"验证并提交","status":"pending"}]}}'
   $D submit 'go'
   $D wait 'Updated Plan' 25;   $D screen > $TMPDIR/before-1ip-working.txt
   $D wait 'Worked for' 30;         $D screen > $TMPDIR/before-1ip-settled.txt
   ```
   基线期望：两种形态的 working 帧里，卡头 `● Updated Plan` 下一行是**无符号**的一行——形态 A 是 `穷举内置工具 验证并提交`（`:300-302` 把两个标签用空格拼成一行），形态 B 是 `穷举内置工具：注册表里的全部工具名`——再往下才是 `▣ …` 行；composer 工作行带任务名：形态 A `- Working (… ☑0/2 验证并提交`（最短规则按**字节**长度取最短者，`plan_progress.go:58` 的 `len`；`验证并提交` 15 字节 < `穷举内置工具` 18 字节；评审在基线实跑 `PlanProgressOf` 得 `Active="验证并提交"`），形态 B `☑0/2 穷举内置工具：注册表里的全部工具名`；settled 帧里是 `Worked for … ☑0/2 <同一任务名> …` 加同一张卡。形态 B 的输入与 Step 7 逐字相同（对照才是同一输入）。**等待模式用卡头 `Updated Plan` 而不是 `esc to interrupt`**：后者 run 一开始就有（`run_test.go:3314`），而 `wait_for` 的第一次抓屏是立即的（`driver.sh:24-28`），会拍到卡片还没落屏的那一帧——恰恰是这条取证要证明的那一行缺失；卡头只可能随卡片出现，此时 run 仍在 20 秒延迟里，工作行必然同帧。这四份文本是 §1 因果链的实证，也是 Step 7「改后」的对照；基线上 working 帧里抓不到 `Updated Plan` 或抓不到无符号首行即 STOP（驱动不等价 / 因果链不成立，回报）。

### Step 1 · 引擎：event / state / tool / turn
1. `pkg/event/run_events.go`：`PlanUpdateItem` 删 `Active`；`PlanUpdatedPayload` 删 `Explanation`、`Active` 及其两段注释；`RunPlanFacts` 删 `PlanActive`。
2. `pkg/event/plan_progress.go`：`PlanProgress{Done, Total}`；`Facts()` 只带 Done/Total；`PlanProgressOf(completed, total int) PlanProgress` 只做负数钳 0；删除 `shortestActiveTaskTitle` **与 `import "strings"`**（它只被该函数使用）；注释里不再出现 title/active/in-flight。
3. `pkg/state/todo.go`：`Item` 删 `Title`；删除 `UnmarshalJSON` 方法（`encoding/json` 仍被 `Load`/`Save` 用，import 保留）。
4. `pkg/tool/session_tools.go`：`sessionTodoItem` 删 `Title` 与 `UnmarshalJSON`；`:250-254` 注释去掉 title 举例；`normalizeSessionTodoItems` 删 `Title:`；`set` 分支删 `Title: it.Title`；`emitPlanUpdateStep` 删 `activeLabels`/`active`/`Explanation`/`payload.Active`，`PlanUpdateItem{ID, Content, Status}`。
5. `pkg/turn/events.go`：`:82-84` 注释「three facts」改「two」；`:96/:115` 改 `event.PlanProgressOf(last.Completed, last.Total)` / `(update.Completed, update.Total)`；`pkg/turn/executor.go:1126` 删 `Title: item.Title,`。
6. 测试：
   - `pkg/event/plan_progress_test.go`：表驱动只留「empty → zeros」「counters pass through」「negative counters clamp to zero」三例，删 `fallback`/`Active` 字段与其余用例。
   - `pkg/state/todo_test.go`：删除 `TestItemReadsLegacyActiveForm`（`:458-472`）。
   - `pkg/tool/session_tools_test.go`：删除 `TestPlanUpdatePayloadActiveMatchesTheSharedRule`（`:555-585`，含上方注释）**与 `:17` 的 `pkg/event` import**（该文件 `event.` 只有 `:578` 一处）。
   - `pkg/tool/request_permissions_test.go`：`:4192` 的 `sessionTodoItem` 字面量去 `Title: "Writing tests"`（`TestSessionTodoInputAcceptsTodoWriteShape`）；`:4303-4305` 删 Explanation 断言；`:4406-4411` 删 `Explanation` 与 `Items[0].Active` 断言；**整段删除** `TestSessionTodoSetPersistsTitleIntoPlanUpdate`（`:4414-4439`，它只测 title→Explanation/Active）；`:5063` 入参 JSON 去掉 `"title":"writing\nthe\ttests"`，`:5070-5077` 删 Explanation 与 `Items[0].Active` 断言，保留 `Items[0].Content == "write the tests"`。
   - `pkg/turn/events_test.go`：`:343/:377` 夹具去 `Explanation`；`:353` 删 `require.Equal(t, "short", got.Active)`；`:389` 期望改为 `event.PlanProgress{Done: 2, Total: 3}`。
7. 检查：
   ```bash
   gofmt -l pkg/event pkg/state pkg/tool pkg/turn          # 空
   CGO_ENABLED=1 go vet -tags fts5 ./pkg/event ./pkg/state ./pkg/tool ./pkg/turn
   FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 ./pkg/event ./pkg/state ./pkg/tool ./pkg/turn   # ok
   grep -n "Explanation\|Active" pkg/event/plan_progress.go pkg/event/run_events.go   # plan_progress.go 0；run_events.go 逐条看只剩无关命中
   grep -n "Title" pkg/state/todo.go pkg/tool/session_tools.go                         # todo.go 0；session_tools.go 只剩 "Updated Plan" 与 artifact 无关命中
   ```

### Step 2 · TUI
1. `pkg/tui/render.go` `planText`：删 `:7499` 的 explanation 条件与 `:7503-7505` 的写入；无 items → `(empty plan)`。
2. `pkg/tui/reducer.go`：`Counters` 删 `PlanActive`；tracker 删 `planActive` 字段及 `:9167/:9554/:9571/:9687` 四处；`ObservePlanProgress(done, total int)`、`ObserveAgentPlanProgress(agentID string, done, total int)`（删 `active` 形参、trim 与赋值，`:9339-9341` 注释同步）；`PlanUpdatedMsg` 分支删 `:1870-1876` 的 `active` 推导（**`:1869` 的 `if r.tracker != nil {` 保留**），直接 `ObservePlanProgress(m.Payload.Completed, m.Payload.Total)` / `ObserveAgentPlanProgress(agentID, …)`；删除 `:2265-2279` `shortestActiveTaskTitle` 及其注释。
3. `pkg/tui/run.go`：`:5286-5288` 注释改「…but the checklist counters」；`:5295-5297` 删 `PlanActive` 追加。`pkg/tui/commands.go:919` 删 `PlanActive: plan.Active,`。
4. `pkg/tui/plan_drawer.go`：删 `:291-293` 首行丢弃与 `:329-334` `planDrawerIsItemLine`；`:277-284` 注释改写为「planText 的每一行都是 item 行（`(empty plan)` 是唯一的单行例外，照原样灰字画出）」。
5. 测试：
   - `pkg/tui/reducer_test.go`：`:140` `ObservePlanProgress(1, 2)`；`:156` 前缀改 `"Worked for 1m 02s ☑1/2 "`；`:866/:871/:896` 去 `Explanation`；`:885` 与 `:914` 去掉 `|| snap.PlanActive != "Write tests"`；`:910` 去掉 `strings.Contains(out.Frames[0].Content, "Writing tests") ||`（保留 ▣/□ 两项）。
   - `pkg/tui/plan_drawer_test.go`：`:249-250` 注释改为只说 glyph/悬挂缩进；删除 `:293-315`「withExplanation」整段。（`:932/:1012/:1063/:1064` 等把 `☑3/7 <文字>` 当任意标题串喂给解析器的用例**不改**——它们测的是 token 识别。）
   - `pkg/tui/run_test.go`：`:3309/:3317/:3329/:4889/:4907` 去 `PlanActive: …`；期望串 `:3314`→`"- Working (20s • esc to interrupt) ☑1/3"`、`:3319`→`"\\ Working (21s • esc to interrupt) ☑2/3"`、`:3332`→`"| Working (20s • esc to interrupt) ☑1/3"`、`:4895`→`"☑1/3"`、`:4910`→`"- Working (20s • esc to interrupt) ☑1/3"`；`:4906` 测试名 `…AndShowsActiveTask` 改 `…AndShowsChecklistCounters`；`:3896` `ObservePlanProgress(1, 3)`；删除 `TestShortestActiveTaskTitle`（`:4915-4983`，含其上方注释）。
   - `pkg/tui/chat_session_test.go:9850` `ObservePlanProgress(2, 5)`；`pkg/tui/commands_test.go:4091-4092` 期望改 `"☑2/3"`。
6. 检查：
   ```bash
   gofmt -l pkg/tui                                       # 空
   CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui
   FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 ./pkg/tui -run 'Plan|Worked|Working|Reducer|Tracker|Drawer|Replay'   # ok
   FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 ./pkg/tui                                                      # ok（慢，~4 分钟）
   ```

### Step 3 · gateway
1. `pkg/gateway/api_extra.go:2270` 删 `PlanActive` 字段；`:2567` 改为 `worked.PlanDone, worked.PlanTotal = progress.Done, progress.Total`；`wsevents.go:769-771` 注释「three facts」改「two」。
2. 测试：`pkg/gateway/wsevents_test.go` `:259` 去 `Explanation`、`:263` 去 `Active`、`:286` 只比 `Completed`/`Total`、`:1796` 去 `Explanation`、`:1804` 去 `got.Active`（期望 `{2 3}`）、`:1841` 去 `PlanActive`；`pkg/gateway/approval_test.go:1039` 去 `PlanActive`。
3. 检查：`gofmt -l pkg/gateway` 空；`export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" && CGO_ENABLED=1 go vet -tags fts5 ./pkg/gateway`（与其余门禁同 tag，tag 决定的编译错误在这里就暴露）；`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 ./pkg/gateway` ok。

### Step 4 · web
1. `frontend/src/lib/api.ts:192` 删 `planActive?: string`。
2. `useChatStream.ts`：`PlanUpdateItem` 删 `active`；`PlanUpdateData` 删 `explanation`、`active`（含 doc 注释）；`ChatMessage` 删 `workedPlanActive`（`:130`、`:1530`）；`RuntimeStatus` 删 `planActive`（`:2128`）；`:2436`、`:2449`、`:2454`、`:2458` 删对应解析；`WorkedPlanProgress` 删 `active`（`:2526`）；`workedLineOf` 的 Pick 去掉 `'workedPlanActive'`、`:2627` 去 `active`；`workedLineText` `:2638` 删 `line.plan?.active ?? '',` 一段；`:2658` 去 `workedPlanActive`；`:2684-2685` 删 `active`，返回 `{ done, total }`；`:2968` 去 `active`；`:4660` 去 `active`；`:4931-4933` 删 `planActive: planUpdate.active` 与其注释。**三处注释同步改掉旧说法**（否则 Done 第 5 条 grep 不为 0 / 注释说假话）：`formatRuntimeStatusLabel` 的 doc 注释（`:2950-2960` 一带，「checkbox, done/total, the task in flight」→「checkbox and done/total」）、`:4658`「…not its explanation」整句删、`:4932`「explanation line — the same title the terminal's working line names」整句删。
3. `PlanUpdateCard.vue`：删 `:10` 行与 `:98-102` `.plan-card-why`。
4. `PlanProgressSegments.vue`：删 `:9` 行；注释 `:14-19` 改为「the checkbox and done/total」。
5. `SubagentTab.vue:46` **只删这一行 `:tail` 绑定**（`:34-38` 注释里没有 tail 字样，不必改）；`RunStatusLine.vue` **不改代码**，仅 `:21-23` 注释「a long task name」改「a long tail segment」。`ChatView.vue:485` 与 webview `ComposerBar.vue:5` 的 `:tail` 是 first-token 等待段，保留。
6. 测试：
   - `useChatStream.test.ts`：`:163` 行字面量去 `planActive`、`:171` 去 `workedPlanActive`；`:336-338` 去 `active`（期望 `'Worked for 1m 12s 3/5 15:04'`）；`:414-420` 去 `planActive`/`active`；`:245-300` 夹具与期望去 `explanation`/`active`；`:1139/:1147` 去 `planActive`/`workedPlanActive`；`:1865` 去 `active`、`:1868` 去 `explanation`（评审第五轮点名的唯一漏网夹具）；`:2213-2238`（去 `explanation`、`active`，`plan` 期望 `{ done, total }`）；`:2284-2312`（同上；`toMatchObject` 改比 `total`；`:2312` 删 `planActive` 断言）；`:3503` 去 `explanation`。
   - `RunStatusLine.test.ts:20` 去 `active`、`:27` 删 `expect(segments[1]).toContain('fix the middleware')`（`:28` 的 first-token 断言保留）。
   - `SubagentTab.test.ts:136` 去 `active`。
   - `ChatView.test.ts:638/:665` 去 `planActive`，**`:648`** 删 `expect(text).toContain('fix the middleware')`（**`:649` 的 `first token 1.2s` 与 `:651` 的顺序断言保留**）。
7. `frontend/e2e/message-cards.spec.ts:200/:203`：删种子里的 `explanation: '读 README',` 与 `active: '读 README'`（断言只看标题与 item content，不会红）。有浏览器：`FOREBRAIN_E2E_SPEC=e2e/message-cards.spec.ts scripts/acceptance/web_e2e.sh`（脚本 `:10-20` 为单 spec 设计）。无浏览器的无头检查：`cd frontend && npx playwright test --list -c e2e/playwright.config.ts e2e/message-cards.spec.ts` → `Total: 8 tests in 1 file`（证明 spec 仍可解析；`pnpm typecheck` 不覆盖 e2e——`frontend/tsconfig.json` 只 include `src/**`），并在实施记录里注明「e2e 未真跑」。
8. 检查：`cd frontend && pnpm typecheck`（0 错）`&& pnpm test`（全绿）；`cd editors/vscode/webview && npm run typecheck && npm test`（全绿）。

### Step 5 · VS Code 宿主
1. `sessionState.ts`：`PlanItem` 删 `active`；`Checklist` 删 `explanation`；`checklistOf` 删 `:231`、`:236` 的 `active`；`checklistProgress` 返回 `{ done, total }`；删除 `activeTitle`。
2. `statusBar.ts:38-40` 改为单行 `lines.push(vscode.l10n.t('Checklist: {0}/{1}', progress.done, progress.total))`。
3. `editors/vscode/l10n/bundle.l10n.zh-cn.json:33` 删除该键（`:34` 保留）。
4. 测试：`sessionState.test.ts` `:83-111` 去 `active`/`explanation`（`:106` 断言删）、`:238` 去 `explanation: ''`、`:251-274` 测试名改「checklistProgress reads the primary checklist's counters」，`:269` 去 `active`，`:274` 期望 `{ done: 1, total: 4 }`。
5. 检查：`cd editors/vscode && npm run typecheck && npm test`（全绿）；`grep -rn "— {2}" editors/vscode/src editors/vscode/l10n` 0 命中。

### Step 6 · 全量门禁（合并前）
```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins                                   # 空
CGO_ENABLED=1 go vet -tags fts5 ./...                                   # 静默
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 ./pkg/architecture ./pkg/event ./pkg/state ./pkg/tool ./pkg/turn ./pkg/tui ./pkg/gateway ./pkg/process
cd frontend && pnpm typecheck && pnpm test && pnpm build
cd editors/vscode && npm run typecheck && npm test
cd editors/vscode/webview && npm run typecheck && npm test && npm run build
```
期望：`pkg/architecture` 的 FAIL 集合与 Step 0 逐行一致（新增即 STOP）；其余全 ok；`pkg/process` 作为下游包回归（它在基线不引用 `RunPlanFacts`，跑它只为确认编译与测试不受波及）。

### Step 7 · 真机（TUI 必做；web/VS Code 由单测 + typecheck 覆盖）
与 Step 0.4 的四份改前文本对照，改后共 **5 份**文本（owner 裁决：两种形态的 working/settled 帧都要，另加一次回放）。同 Step 0.4 的驱动与等待方式（`FAKE_REPLY_DELAY=20` + `$D wait`；`reset`/`start tool`/`submit`/`sid`/`wait`/`screen` 在 `driver.sh:329/:130/:183/:312/:193/:192`；SKILL.md `:45` 写的 `.claude/skills/...` 是旧路径，不存在）：
```bash
D=.forebrain/skills/run-forebrain/driver.sh
# 形态 A：两条 in_progress
$D reset
FAKE_REPLY_DELAY=20 $D start tool '{"name":"session_todo","arguments":{"action":"set","items":[{"id":"1","content":"穷举内置工具","status":"in_progress"},{"id":"2","content":"验证并提交","status":"in_progress"}]}}'
$D submit 'go'
$D wait 'Updated Plan' 25;   $D screen > $TMPDIR/after-2ip-working.txt
$D wait 'Worked for' 30;         $D screen > $TMPDIR/after-2ip-settled.txt
# 形态 B：一进行中一待办（owner 截图的形态）
$D reset
FAKE_REPLY_DELAY=20 $D start tool '{"name":"session_todo","arguments":{"action":"set","items":[{"id":"1","content":"穷举内置工具：注册表里的全部工具名","status":"in_progress"},{"id":"2","content":"验证并提交","status":"pending"}]}}'
$D submit 'go'
$D wait 'Updated Plan' 25;   $D screen > $TMPDIR/after-1ip-working.txt
$D wait 'Worked for' 30;         $D screen > $TMPDIR/after-1ip-settled.txt
# 回放形态 B：旧行若带 explanation 也被忽略，卡与 worked 行与 live 同形
RESUME_ID=$($D sid) $D start hang
$D wait 'Worked for' 30;         $D screen > $TMPDIR/after-1ip-replay.txt
```
改后期望：两份 working 帧里，卡头 `● Updated Plan` 下一行直接是 `▣ …`，**头与首行之间没有任何无符号行**；composer 工作行只有 `☑0/2`（两种形态都是两条清单项），后面没有任务文字。两份 settled 帧与回放帧里，`Worked for … ☑0/2 …` 同样不带任务名，卡片同形。

---

## 6. Done 判据（机器可查）

```bash
# 1. 三个被删概念在源码里归零（`-w` 把 run_events.go:311 注释里的 llm.ErrorExplanation 排除在外；覆盖测试文件）
grep -rnw "Explanation" pkg --include=*.go | grep -v "^pkg/llm/"   # 0
grep -rn "PlanActive\|plan_active\|workedPlanActive" pkg frontend/src frontend/e2e/message-cards.spec.ts editors/vscode/src editors/vscode/l10n editors/vscode/webview/src   # 0
grep -n "planActive" frontend/src/composables/useChatStream.ts frontend/src/lib/api.ts frontend/src/composables/useChatStream.test.ts frontend/src/views/ChatView.test.ts   # 0（ChatView.vue 的同名 ref 不在此列，白名单）
grep -rn "active_form\|LegacyActiveForm\|shortestActiveTaskTitle\|activeLabels" pkg   # 0
grep -rn "explanation\|plan-card-why\|plan?.active\|plan\.active\|activeTitle" frontend/src/components/chat frontend/src/composables/useChatStream.ts frontend/e2e/message-cards.spec.ts editors/vscode/src   # 0（e2e 只扫这一个文件：settings-goal-evaluator-model.spec.ts:85 的「no explanation」是设置页注释，不在范围）
grep -n '"title"' pkg/state/todo.go                                   # 0
grep -n "— {2}" editors/vscode/l10n/bundle.l10n.zh-cn.json            # 0
```
2. Step 0/6 全部门禁：相对基线无新增红项；`pkg/architecture` FAIL 集合与基线一致。
3. 真机文本九份齐全且符合期望：改前 `before-2ip-working/settled.txt`、`before-1ip-working/settled.txt`（有无符号首行；working 与 settled 行都带任务名），改后 `after-2ip-working/settled.txt`、`after-1ip-working/settled.txt`、`after-1ip-replay.txt`（头下直接是 ▣ 行；工作行与 worked 行只有 ☑0/2）。
4. `git status --short` 里只有 §4 列出的文件（以及 `plans/README.md`、本计划的状态行）。
5. 不提交、不 push（owner 常设规则：no-git-commits，除非另行指令）。

---

## 7. STOP 条件

- Step 0 漂移检查内容不符。
- 需要改 §4 之外的文件才能编译/转绿（例如 `pkg/channel`、docs、`pkg/state/schema_migrations.go`、`ChatView.vue`、`ComposerBar.vue`）——停下报告，不自行扩范围。
- 某条测试失败落在你没碰过的文件里：先问正在改它的 agent（peer_send），不代修。
- 同一条验证连续两次失败：重新评估方案，不循环试错。
- 真机里卡头下仍出现无符号行：说明还有第二个产地（grep `planText\|FramePlan`），停下取证。
- web/webview 的 first-token 段从状态行消失：说明误删了 `RunStatusLine.tail`，回退该处。

---

## 8. 测试策略

- 删掉的语义不写新用例（owner 规则）：只删/改既有断言，让套件保持真实、保持绿。整段删除的用例只限「只测被删语义」的：`TestItemReadsLegacyActiveForm`、`TestPlanUpdatePayloadActiveMatchesTheSharedRule`、`TestSessionTodoSetPersistsTitleIntoPlanUpdate`、`TestShortestActiveTaskTitle`。
- 保留并转绿的承重点：`planText` 仍写 `(empty plan)`（`reducer_test.go` 的空 plan 用例）；drawer 仍按 glyph 识别 item 行并悬挂缩进（`TestPlanDrawerContent` 前半段）与 `☑N/M` token 识别（`plan_drawer_test.go:932/:973`）；`PlanProgressOf` 负数钳 0；回放 worked 行仍带 `☑N/M`（`replayWorkedFrame`、`commands_test.go:4091`）；`RunStatusLine` 的 first-token tail 段（`RunStatusLine.test.ts`、`ChatView.test.ts:649/:651`）。
- 回归面：三端 + webview typecheck 保证 TS 侧没有残留读 `active`/`planActive` 的编译期引用；Go 侧 `go vet ./...` 保证没有残留字段引用。

---

## 9. 第 3 问设计答案：为什么是「抑制 + 顶替」，而不是「把工具卡直接画成 plan 卡」

**现状是什么**：一次 `session_todo` 调用在步骤账本里落三行——`tool_call_started`、`plan_updated`（工具处理器内部经 `StepHookFromContext` 发出，带结构化 `PlanUpdatedPayload`）、`tool_call_completed`。三端的 live hook（`chat_turn.go:285/:338`、`server.go:2734/:2752`）、投影（`notification.go:63`）、回放（`commands.go:297`）、审计 SQL（`session_events.go:478-480`）、v1 迁移（`schema_migrations.go:3676`）都用同一个谓词「这是 plan 工具且没失败 ⇒ 不画工具卡」，只留 plan 卡。所以从用户视角，**工具卡已经就是 plan 卡**——「抑制」只是让通用工具管线别再画第二张。

**「直接画成 plan 卡」意味着什么**：工具卡的本体是生命周期事件 + 文本结果（`tool_call_completed` → `BuildRenderedToolStepNotification` 的 body），session_todo 的结果是 JSON 清单。要把它画成 plan 卡，每个渲染器都得认出 session_todo 并解析它的输出 JSON：TUI `render.go`、gateway WS step、web step 处理、VS Code、子代理视图、回放 `replayToolMessage`、审计面板 SQL——同一个特判抄进 N 个渲染器，比现在「一个谓词」更多而不是更少。

**plan 不只是卡**：它是非卡片消费者的数据——TUI 进度跟踪（改后只剩 done/total）、gateway 运行结束的 `RunPlanFacts`（`LastPlanProgressOfRun` 从事件表读 `plan_updated`）、`PlanProgressAtRunEnds`（回放 worked 行）、plan 抽屉、子代理视图按 `AgentID` 路由。它们读的是 `plan_updated` 事件，不是工具输出；若 plan 只是工具卡的一种画法，这些消费者都得去解析工具 JSON。

**失败语义**：调用失败时没有 plan 可画，必须回落普通错误卡；现在这是 `ToolStepRendersAsPlan` 里 `errText == ""` 一个分支，而不是每个渲染器各写一遍。

**结论**：这层不是多余的抽象，而是「给某个工具一张结构化富卡、同时让通用管线保持一致」的最便宜写法；命名叫「抑制」让它听起来比实际糟。真正可优化的两点，都是独立重构、本轮按 owner 裁决不做：
1. 谓词按工具名硬编码在 `pkg/event`，并在 SQL 里有两份镜像（审计谓词、v1 迁移）——`state` 不能 import `event`、SQL 调不了 Go，改成工具元数据声明也去不掉 SQL 镜像，收益有限。
2. 每次调用三行步骤 + 回放按位配对（`takeReplayPlanUpdate`）——可改成把 `PlanUpdate` 挂到 `tool_call_completed` 步骤上、投影处一次替换为 `plan_updated` 事件，单行落库、回放同行取 payload；代价是持久化步骤形状变化、回放要兼容新旧两种形状。对瞬时工具收益小，登记为后续候选（需 owner 另立计划）。

---

## 10. 维护说明

- 评审者重点看：① `planText` 删 Explanation 后 `(empty plan)` 分支仍可达（`len(p.Items)==0`）；② `planDrawerContentRows` 删首行丢弃后，`(empty plan)` 单行仍被当作非 item 行灰字画出；③ TS 两处 Pick/`Partial<ChatMessage>` 去掉 `workedPlanActive` 后 `runEndPatch` 的展开不残留键；④ VS Code l10n 只删三参键，两参键保留；⑤ `RunStatusLine.tail` 与两处 first-token 绑定原样保留。
- 后续交互：若将来要给工作行加「进行中任务」展示，唯一来源应是 item 的 content，不要再引入第二个标签字段。
- 延后项：§9 第 2 点「单行步骤」重构；`pkg/architecture` 既有 FAIL 另立计划；`.forebrain/skills/run-forebrain/SKILL.md:45` 的 `D=` 旧路径另修。

---

## 11. 基线更新（执行前复核，2026-12-05，tech lead）

dev 在计划审批期间前进：`fa55dd65` → **`8e914be9`**（439 合并 `8e914be9` + 两个审批文案提交）。在范围内逐锚复核：**所有内容锚点在 `8e914be9` 上都存在，没有内容漂移**，只有行号漂移——8 个在范围内的文件有增量改动（`pkg/tool/session_tools.go`、`pkg/tool/session_tools_test.go`、`pkg/tool/request_permissions_test.go`、`pkg/tui/chat_session_test.go`、`pkg/gateway/api_extra.go`、`frontend/src/lib/api.ts`、`frontend/src/views/ChatView.test.ts`、`editors/vscode/l10n/bundle.l10n.zh-cn.json`）。**执行以 `8e914be9` 为基线**：Step 0.1 的 `git rev-parse --short HEAD` = `8e914be9`；漂移检查 = 内容仍在。行号订正（只列变化的）：

| 锚点 | 旧（fa55dd65） | 新（8e914be9） |
| :-- | :-- | :-- |
| `pkg/tool/session_tools_test.go` 的 `pkg/event` import | `:17` | `:18` |
| `TestPlanUpdatePayloadActiveMatchesTheSharedRule`（含上方注释） | `:555-585` | `:559-586`（下一个测试从 `:588` 起） |
| `request_permissions_test.go` 第二处 `unexpected explanation`（`TestSessionTodoSetPersistsTitle…` 之前那个测试） | `:4406-4411` | `:4407` 起，`Items[0].Active` 断言紧随其后 |
| `TestSessionTodoSetPersistsTitleIntoPlanUpdate` 整段 | `:4414-4439` | `:4414-4440` |
| `"title":"writing\nthe\ttests"` 入参 / 其断言块 | `:5063` / `:5070-5077` | `:5065` / `:5072-5079` |
| `pkg/tui/chat_session_test.go` 的 `ObservePlanProgress(2, 5, …)` | `:9850` | `:9874` |
| `editors/vscode/l10n/bundle.l10n.zh-cn.json` 的 `Checklist: {0}/{1} — {2}` 键 | `:33` | `:84`（两参键紧随其后，保留） |

其余锚点（`session_tools.go` 全部、`api_extra.go:2270/:2567`、`api.ts:192`、`ChatView.test.ts:638/:648/:665`、所有 TUI/前端/VS Code 生产文件与其余测试）行号未变。

**派发方式**：worktree `.worktrees/exec-441-plan-card-drop-labels`（分支同名，从 `8e914be9` 建）由派发方创建，执行者跳过 Step 0.1 的 `git worktree add`。Done 第 5 条的「不提交、不 push」指 owner 的主树；在隔离 worktree 的分支上按派发前言提交，不 push、不 merge。

**worktree 构建与驱动提示**（run-forebrain SKILL.md:410-421）：新建 worktree 没有 gitignored 的 `third_party/libtokenizers` 与 `third_party/pdfium`，直接 `$D build`/`make build` 会去 CDN 慢下载——先把主树的这两个目录符号链接进 worktree（`ln -s /Users/doudou/workspace/unionj-cloud/forebrain-harness/third_party/libtokenizers <worktree>/third_party/libtokenizers`，`pdfium` 同理），`PKG_CONFIG_PATH` 指向 worktree 里的 `third_party/pdfium/$(go env GOOS)_$(go env GOARCH)`；前端与 VS Code 的 node_modules 也要在 worktree 里各自安装（`frontend`、`editors/vscode`、`editors/vscode/webview`）。驱动前设置自己的实例：`export FOREBRAIN_RUN_WORK=$TMPDIR/forebrain-run-441 FOREBRAIN_RUN_SESSION=fb-441 FOREBRAIN_RUN_PORT=8762`（其他会话可能在用默认实例）。worktree 自带 `.forebrain/skills/run-forebrain/driver.sh`（已跟踪），`REPO` 由脚本位置推出，所以 `$D` 构建的是 worktree 的二进制；Step 7 改完 Go 代码后必须 `$D build`（`$D start` 复用 `$FOREBRAIN_RUN_WORK/forebrain`，不会自动重编），否则改后取证拍到的是旧二进制。

---

## Implementation Status

**VERDICT: APPROVE**（2026-12-05；执行器 alibaba/deepseek-v4.1-flash-1017，tech lead 在同一 worktree 独立重跑全部 Done 判据）
**WORKTREE**: `.worktrees/exec-441-plan-card-drop-labels`，分支 `exec-441-plan-card-drop-labels`，基点 `8e914be9`（dev），单提交 `7fcdf13f`「fix(plan): the checklist is its rows and its counters」——41 文件 +163/−621。**合并（2026-12-06，owner 指令「合并回主树dev分支，删除worktree和同名分支」）**：dev 已前进两个 docs 提交（`f34b555c`、`aadc0a81`，只动 plans/），在 worktree 内 `git rebase dev` → `72ce75c0`（`git diff 7fcdf13f HEAD -- pkg frontend editors cmd scripts` 为空，代码与评审过的提交逐字节一致），主树 `git merge --ff-only` 落 dev；`pkg/tui/chat_session_test.go` 带另一会话（-69）的 92 行未提交 WIP，按「备份→restore→merge→`apply --3way`→新增行逐行比对一致→reset 取消暂存」贴回，已回执对方。合并态门禁（主树亲跑）：gofmt 空、vet 静默、event/state/tool/turn/gateway ok、`pkg/architecture` 恰 4 个基线既有 FAIL、frontend typecheck 0 错 + 1737 测试、VS Code 宿主 173 过、webview 163 过（`pkg/tui` 全量在主树未跑——树上带 -69 的 WIP；该提交的 `pkg/tui` 已在 worktree 以同代码跑过 ok 231s）。随后 `git worktree remove` + `git branch -d` 完成；未 push。

**任务状态**：Step 0（基线门禁 + 改前取证 4 份）done；Step 1（event/state/tool/turn）done；Step 2（TUI）done；Step 3（gateway）done；Step 4（web，含 e2e 种子）done；Step 5（VS Code 宿主）done；Step 6（全量门禁）done；Step 7（真机 5 份）done。§9 第 3 问按裁决只写答案不实施。

**tech lead 亲跑结果**（worktree 内）：
- Done 判据 1 七组 grep 全部 0（`Explanation` 词边界排除 `pkg/llm`；`PlanActive|plan_active|workedPlanActive`；四个 web 文件的 `planActive`；`active_form|LegacyActiveForm|shortestActiveTaskTitle|activeLabels`；`explanation|plan-card-why|plan?.active|plan.active|activeTitle`；`todo.go` 的 `"title"`；l10n 的 `— {2}`）。
- `gofmt -l cmd pkg third_party plugins` 空；`CGO_ENABLED=1 go vet -tags fts5 ./...` 静默。
- `go test -tags fts5 -count=1`：event/state/tool/turn/gateway ok；`pkg/tui` ok（231s）；`pkg/process` ok（234s）；`pkg/architecture` 恰为基线的 4 个既有 FAIL（`TestPackageShape` 36 包、`TestEveryPackageHasDocGo` appserver、`TestPackagesStayUnderThirtyProductionFiles` pkg/gateway 36、`TestTestFilesCorrespondToProductionFiles` 含 439 合入的 `pkg/tui/approval_wording_test.go`）——与基线逐行一致，441 未新增文件。
- frontend：`pnpm typecheck` 0 错，204 文件 / 1737 测试全绿；VS Code 宿主 typecheck ok、173 pass / 0 fail / 1 skip；webview typecheck ok、12 文件 / 163 测试全绿。
- 真机九份文本（`$TMPDIR/{before,after}-{2ip,1ip}-{working,settled}.txt`、`after-1ip-replay.txt`）逐份看过：改前两种形态卡头下都有无符号行（两条 in_progress 时是 `穷举内置工具 验证并提交` 的空格拼接），working 行 `☑0/2 验证并提交` / `☑0/2 穷举内置工具：注册表里的全部工具名`（字节最短规则），settled 行 `Worked for 20s ☑0/2 <任务名>`；改后头下直接是 `▣ …`，working/settled/回放都只有 `☑0/2`。e2e 单 spec 真跑 8 passed（执行器，Chrome 在场）。

**偏差（已核实、接受）**：
1. 范围外一文件：`frontend/src/components/chat/SubagentConversation.test.ts` 两处 `WorkedPlanProgress` 夹具带 `active`，不删则 `pnpm typecheck` TS2353——纯夹具，同子系统。
2. `pkg/tui/plan_drawer_test.go` `TestPlanDrawerOverflowHintCountsRowsWithoutItems` 期望 `rowsTotal` 6→8、hint `3 below`→`5 below`：planText 不再写首行，普通帧的首行不再被丢弃；该用例仍证明「普通帧按显示行计数」。
3. `pkg/tool/request_permissions_test.go` `TestSessionTodoPlanUpdateLabelsFoldToSingleLine` 保留名字、改为断言 content 折行（title 已不存在）；`TestSessionTodoSetPersistsTitleIntoPlanUpdate` 按计划整段删除。
4. webview 无 `package-lock.json`，`npm ci` 不可执行；其 typecheck/test/build 经 pnpm 链接依赖真实跑过。
5. 执行环境：e2e 假 provider 端口 8762 与 run-forebrain 驱动实例冲突一次，停驱动后通过；一次 `pnpm test` 在 e2e 并发时报告 4 条 unhandled error，单独重跑 exit 0。

**未做 / 留给 owner**：合并（`git merge --ff-only exec-441-plan-card-drop-labels` 或按惯例 rebase 后 ff）；两个评审草稿 worktree `.worktrees/plan-review-1132841061`、`.worktrees/plan-review-922930675` 可 `git worktree remove --force`；`.forebrain/skills/run-forebrain/SKILL.md:45` 的 `D=` 旧路径另修；`pkg/architecture` 4 个既有 FAIL 另立计划；§9 第 2 点「单行步骤」重构为后续候选。
