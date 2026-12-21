# Plan 557: resumed 会话里的工具卡跨 run 串位——新 turn 的卡替换旧 turn 的卡、自己看不见

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

## Status

TODO（P1 / S / MED；基线 `dev` `6f947032`，owner 2026-12-21 要求本期修复）

## Why

owner 在 plan 555 的真机 TUI 走查记录里看到「既有 resumed 会话结束时不显示工具卡」并裁定**必须本期一并修复**。真机 + 源码复核确认：resumed 会话的新 turn 若有一个工具调用的 `StepID` 与旧 turn 某个调用相同（假 provider 的 `call_fake_0` 每次响应从 0 编号；部分 OpenAI 兼容服务也会复用顺序 id），新 turn 的 `FrameTool` 会**原地替换旧 turn 的同 StepID 卡**，于是旧卡变成新调用的命令/结果、新 turn 自己没有卡。

## 复现（真机，driver + 假 provider，已跑）

```bash
export FOREBRAIN_RUN_WORK=/private/tmp/fb-tui-chrome FOREBRAIN_RUN_SESSION=fb-tui-chrome FOREBRAIN_RUN_PORT=8791
D=.forebrain/skills/run-forebrain/driver.sh
$D reset; $D start shell 'echo one'; $D submit 'run echo one'
# 结束：卡片正确
#   ● calling shell
#   ● Ran echo one
#     └ one
#   ● echo one
SID=$($D sid); RESUME_ID=$SID $D start shell 'echo two'; $D submit 'run echo two'
```

resume 后、提交前的屏幕：旧 turn 卡片仍是 `● Ran echo one └ one`（正确）。
提交新 turn 后屏幕：

```
› run echo one
● calling shell
● Ran echo two          ← 旧 turn 的卡被新调用的结果替换
  └ two
● echo one
...
› run echo two
● calling shell
● echo two              ← 新 turn 没有工具卡
─ Worked for 1s
```

数据库证据（隔离 home 的 `fb_session_events`）：两轮 `tool_call_started` 都是 `step_id="call_fake_0"`，但 `run_id` 不同（`3475e6c4…` / `b9edf852…`）；`fb_messages` 的 tool 行各带自己的 `run_id`。

## Root cause（已逐环核实）

1. `pkg/tui/tty_session.go:1325-1340` `viewModel.replaceOrAppendBlock`：对 `FrameFanout, FrameTool, FrameMemoryCompact, FrameSkillInstall, FrameMigration` 以 `b.frame.Kind == f.Kind && b.frame.StepID == f.StepID && !b.frame.RetainAsHistory` 判同一块——**不看 `RunID`**（`Frame.RunID` 字段存在，`reducer.go:93`）。
2. replay 出来的工具 `Message` 没有 `RunID`：`replayToolMessage`（`pkg/tui/commands.go:2140-2149` 的 Message 字面量）、`replayTurnWithReducer` 的 user-shell 记录分支（`commands.go:259-269`）、`replayOrphanToolCallMessage`（`commands.go:1314-1326`）、`replayHeldGateStepMessage`（`commands.go:1360-1368`）。`Reducer.buildFrame`（`pkg/tui/reducer.go:2687-2693`）在 `msg.RunID` 为空时回落 `r.activeRunID`，而 replay 期间 `activeRunID` 恒为空（replay 不喂 `RunStartedMsg`）→ 旧 turn 的 `FrameTool.RunID == ""`。
3. live turn 的工具帧带本轮 `RunID`（`notify.go`/`chat_turn.go` 的 Message 未设 RunID 时 `buildFrame` 用 `r.activeRunID`=本轮 run；`chat_turn.go:505-514` 直接带 `rid`）。`replaceOrAppendBlock` 不看 RunID，于是 live 新帧命中旧 turn 的块并替换它；新块从未 append。
4. 同一根因的第二个面：一个会话里**已有两轮**共享 StepID 的调用时，resume 的两次 replay 帧 `RunID` 都是 `""`，后一轮会替换前一轮的卡。

（`RetainAsHistory` 的审批重试语义不受影响：真机 `shell` 审批流程的 `tool_call_started/completed` 同一 `run_id`，见 `fb_session_events` 实测；现有 `chat_surface_test.go:1395-1430`、`step_cards_test.go:236-257` 覆盖同 run 替换。）

## Scope

**In scope**：

- `pkg/tui/tty_session.go`：`replaceOrAppendBlock` 的 `FrameTool` 身份加上 `RunID`（其它 kind 保持不变）
- `pkg/tui/commands.go`：replay 出的工具消息带上其所在 turn/run 的 `RunID`
- `pkg/tui/*_test.go`：红→绿回归测试
- `pkg/tui/reducer.go`：**仅当**上述改动暴露必须在此调整（例如 `buildFrame` 的回落）才可改；报告里说明

**Out of scope**：`pkg/tui` 之外的一切；fanout/subagent 卡的 `fanoutStates` 按 StepID 建索引的跨 run 碰撞（本计划只修 `FrameTool` 的工具卡；若 executor 发现 fanout 在同等条件下同样实证复现且修法局限在 `pkg/tui`，在 NOTES 写明并**不要**顺带改，留评审决定）。

## Steps

### Step 1: 先红——跨 run 同 StepID 的两张工具卡

在 `pkg/tui` 现有测试里补回归（照 `tty_session.go` / `commands_test.go` Replay* 用例的构造方式）：

- 单元层（最快，直接锁 `replaceOrAppendBlock`）：同一 `viewModel` 上先 `append`/`replaceOrAppendBlock` 一个 `Frame{Kind: FrameTool, StepID: "call_x", RunID: "run-a", Title: "shell", Content: "one"}`，再喂 `Frame{Kind: FrameTool, StepID: "call_x", RunID: "run-b", Title: "shell", Content: "two"}` → 断言两个 `FrameTool` 块（旧块仍在且 Content=="one"，新块存在且 Content=="two"）。基线上第二个会原地替换第一个（红）。
- replay 层（锁 replay 消息的 RunID 链路）：用已有 replay 测试夹具构造两轮 `state.Message`（role `tool`、同 `tool_step_id`、不同 `run_id`），走 `replayTimelineWithReducer` → 断言渲染出两张 `FrameTool` 且各自标题/内容正确（基线上只剩一张）。
- resume + live 层（锁真实缺陷）：replay 一轮带 `FrameTool`（RunID A）后，再 `reducer.Reduce(NewMessageMsg{Msg: Message{Kind: MsgKindTool, StepID: 同, RunID: "run-b", …}})` → 断言旧块未被替换且新块追加（基线上旧块被替换）。

**Verify**：`CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'Resumed|RunID|SameStepID' -count=1` → 基线红（把失败输出贴进报告）。

### Step 2: 修复

1. `pkg/tui/tty_session.go` `replaceOrAppendBlock`：`FrameTool` 的匹配条件加 `b.frame.RunID == f.RunID`（`FrameFanout`/`FrameMemoryCompact`/`FrameSkillInstall`/`FrameMigration` 保持原样）。
2. replay 工具消息补 `RunID`：
   - `replayToolMessage`（`commands.go:2078` 起，返回 `Message` 处）加 `RunID: strings.TrimSpace(turn.RunID)`；
   - `replayTurnWithReducer` 的 user-shell 记录 `Message`（`commands.go:259` 起）加 `RunID: strings.TrimSpace(turn.RunID)`；
   - 孤儿调用：`replayEventItem`（`commands.go:1043`）加 `runID string`，创建时用 `turns[orphan.row].RunID`（`commands.go:676-685`），`flush` 调 `replayOrphanToolCallMessage` 时传入并写进 Message 的 `RunID`；
   - held gate：`replayHeldGateStepMessage(call, at)` 增加 run id 参数，调用处（`commands.go:~742`）传 `turns[i].RunID`。
3. 检查 live 路径无需改动：live `FrameTool` 的 RunID 来自 `buildFrame`（`msg.RunID` 或 `r.activeRunID`），与同一 run 的 started/completed 帧一致。

**Verify**：Step 1 的三个测试转绿；`CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'Approval|Replay|RunID|SameStepID|Resumed' -count=1` → ok。

### Step 3: 门禁

**Verify**：`gofmt -l pkg/tui` 空；`export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` exit 0；`CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1` → ok。

## Done criteria

- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'Approval|Replay|RunID|SameStepID|Resumed' -count=1` ok，且报告含 Step 1 基线红输出
- [ ] 新测试覆盖：两个不同 RunID 的同 StepID `FrameTool` 不互相替换（viewModel 层）；两轮共享 StepID 的 replay 画出两张卡（replay 层）；replay 后 live 新 run 同 StepID 追加新卡且旧卡不变（resume+live 层）；既有 `RetainAsHistory`/审批重试同 run 替换测试仍绿
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1` ok
- [ ] `gofmt -l pkg/tui` 空；`go vet -tags fts5 ./pkg/tui` exit 0
- [ ] `git status --porcelain` 只含 in-scope 文件（`pkg/tui/tty_session.go`、`pkg/tui/commands.go`、`pkg/tui/*_test.go`，以及必要时 `pkg/tui/reducer.go`）
- [ ] `plans/README.md` 557 状态行由评审方更新（执行器不写）

## STOP conditions

- 上述 root cause 引用内容与实际源码不符（行号漂移不算，内容不一致才算）。
- 修复需要改 `pkg/tui` 之外的文件。
- 改 `RunID` 匹配后既有 `pkg/tui` 测试出现和审批重试/回放去重相关的失败，两次合理修复仍不过。

## Git workflow

- 分支 `exec-557-tui-resumed-tool-cards`，worktree `.worktrees/exec-557-tui-resumed-tool-cards`（从 dev HEAD `6f947032` 建）。
- 一个 commit，Conventional Commits + DCO：`fix(tui): key tool cards by run so resumed turns keep their own card`。
- 不 push、不合并；评审合入后重新构建 TUI，用 run-forebrain driver 做真机复验（`shell echo one` → resume → `echo two`，两条卡各自正确）。

## Implementation Status

- **Verdict**: APPROVE（tech lead 亲跑复核；0 修订轮）
- **Worktree / branch**: `.worktrees/exec-557-tui-resumed-tool-cards` / `exec-557-tui-resumed-tool-cards`
- **Base commit**: `6f947032`（dev HEAD）
- **Executor commit**: `3e51e4f5` — `fix(tui): key tool cards by run so resumed turns keep their own card`（4 文件 +160/−6，DCO）
- **Merge**: 已按 owner 常设规则 ff-only 合入 dev `6f947032..3e51e4f5`（未 push）；worktree 与分支已删除
- **Tasks**: Steps 1–3 完成；先红后绿（三条新测试在基线上全部按预期失败：`tool cards = 1, want 2` ×2、`blocks = 1, want 2`）。
- **Deviations**: 无 `pkg/tui/reducer.go` 改动（live 帧 RunID 已由 `buildFrame` 的 `msg.RunID`/`activeRunID` 回落提供）；无其它偏离。
- **Verification run by tech lead (in worktree)**:
  - Scope: `git diff --stat 6f947032..HEAD` = 恰 4 个 in-scope 文件（`pkg/tui/tty_session.go`、`pkg/tui/commands.go`、`pkg/tui/commands_test.go`、`pkg/tui/step_cards_test.go`），worktree `git status --porcelain` 空；diff 审阅：`replaceOrAppendBlock` 仅对 `FrameTool` 追加 `RunID` 相等，四处 replay 工具消息带 `RunID`，新测试断言有效。
  - `gofmt -l pkg/tui` 空；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` exit 0。
  - `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'Resumed|RunID|SameStepID' -count=1` → ok（0.69s）。
  - `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1` → ok（234.9s；既有审批重试/RetainAsHistory 测试全绿）。
- **真机复验（dev `3e51e4f5`，run-forebrain driver + 假 provider，`/private/tmp/fb-tui-chrome`）**:
  - fresh `shell 'echo one'` → `$D start shell 'echo two'` + `RESUME_ID` 续跑：旧 turn 卡保持 `● Ran echo one └ one`，新 turn 出现自己的 `● Ran echo two └ two`（修复前旧卡被改成 two、新 turn 无卡）。
  - 再 resume 一次（会话里已有两轮同 `call_fake_0` 的回放）：屏幕同时正确画出两轮各自的 `Ran echo one └ one` 与 `Ran echo two └ two`。
