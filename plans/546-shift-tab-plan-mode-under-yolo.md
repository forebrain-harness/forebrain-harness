# 修复：`--yolo` 下 Shift+Tab 完全不响应，plan 模式没有手动退回 agent 模式的出路

- **Generated and delivered by**: minimax-mplan-cn/DeepSeek-Flash@high
- **Review rounds**: 3
- **Last review conclusion**: ## Verdict: approve

## Status

TODO（P1 / S / LOW；基线 `dev` `3838da41bebdc599881a57514562decc4504cc8a`，工作树对 in-scope 文件干净）

**漂移检查（任何一步之前）**：

```bash
git diff --stat 3838da41bebdc599881a57514562decc4504cc8a -- pkg/tui/run.go pkg/tui/render.go pkg/tui/reducer.go pkg/tui/run_test.go
```

期望：空（内容与基线一致；行号可能因本计划未触的其它提交漂移，内容不一致才是 STOP）。

## Why

owner 报障（2026-12-20）：TUI 里按 Shift+Tab 没有任何效果；只能用 `/plan` 进 plan 模式，之后没有任何手动办法回 agent 模式。

根因已用真实运行复现：**进程带 `--yolo` 启动**。`--yolo` 只应钉死**审批预设**（full access），但 `hotkeyCycleMode` 把整个键一早 `return true` 掉了，把 **plan/agent 模式切换**也一并冻结；而 `/plan` 不受 yolo 闸门限制、只能进不能退，于是 plan 模式成了一扇只有入口没有出口的门。

### 根因链（逐环已核实）

1. `cmd/forebrain/root.go:69` 注册 `--yolo` 全局旗；`:112-115` 在 `globalYOLO` 时写入 `FOREBRAIN_YOLO=1`，于是 `safety.RuntimeYOLOEnabled()`（`pkg/safety/store.go:1167-1174`）为真。owner 的实际进程链已确认：`/…/forebrain --yolo`（PID 67060，本会话宿主 TUI）——正是本会话所在 TUI。
2. 终端 Shift+Tab 的字节是 `ESC [ Z`，`pkg/tui/input_events.go:1613-1616` 把它翻成 `hotkeyCycleMode`；这条路径本身没问题（见下方排除项）。
3. `pkg/tui/run.go:6610` `case hotkeyCycleMode:`：
   - `:6615-6618` batch 项目分支会画一条可见状态帧 `mode / The mode is fixed in batch projects.`；
   - `:6619-6624`：
     ```go
     // --yolo fixes full access for every conversation of this process, so
     // the key has nothing to cycle: it does nothing at all, and the footer
     // does not offer it (owner 2026-11-04). Plan mode is still /plan's.
     if safety.RuntimeYOLOEnabled() {
         return true
     }
     ```
     **静默返回**——无状态帧、无错误、不碰 state，这就是“没有任何效果”。
   该早退来自 `b8d27627`（2026-11-04，`feat: pin yolo approval posture`）：当时把“预设被钉死、键无事可做”落成了“整个键什么都不做”。但 `safety.ApplyYOLO`（`pkg/safety/store.go:1178-1186`）钉的只是 `ApprovalPreset`——**不含 plan/agent 模式**。
4. `/plan` 不受 yolo 限制：`pkg/turn/executor.go:509-548` `execPlan` 只在 `st.Mode != ModePlan` 时 `state.Switch(..., ModePlan)`（`:521-524`）；plan 模式内裸 `/plan` 只回显已有计划或 `"Plan mode is on …"`（`:525-539`），**从不离开 plan 模式**；其注释 `:512-513` 明说退出 plan 模式归审批流与 plan-mode 热键。
5. 其他表面都堵死：
   - `/permissions` 在 yolo 下只回 `yoloPresetFixedNote`（`pkg/tui/commands.go:2610-2618`），且它改的是预设不是模式；
   - `ChatSession.ApplyPermissionPreset` 在 yolo 下直接拒绝（`pkg/tui/chat_session.go:3838-3840`，`errYOLOPresetFixed`）；
   - `/agent`（`pkg/turn/executor.go:675`）切的是 primary agent 及其工作区，与 plan/agent 模式无关；
   - web 的 `switch_mode`（`pkg/gateway/server.go:2119-2155`）不查 yolo，说明“yolo 钉预设”本来就不该钉模式。
6. 页脚也被同一判断教坏了：`syncPlanModeIndicator`（`pkg/tui/run.go:2197`）调 `renderer.SetModeCycleFixed(safety.RuntimeYOLOEnabled())`；`pkg/tui/reducer.go:4637-4650` 据此把两个段换成去掉热键提示的 `planModeFixedFooterLabel` / `fullAccessFixedFooterLabel`（`pkg/tui/render.go:4570-4599`）。

### 真实运行复现（复现先于修复）

隔离工作目录（不触 `~/.forebrain`）、由 HEAD 构建的二进制、`tmux` 驱动（`tmux send-keys -H 1b 5b 5a` 发送 `ESC [ Z`）。完整可复跑步骤见 Step 4；当时的命令是：

```bash
W="$TMPDIR/fb-yolo"; bash .forebrain/skills/run-forebrain/driver.sh build   # 或 CGO_ENABLED=1 go build -tags fts5 -o $W/forebrain ./cmd/forebrain
# driver serve 铺好隔离 home、模型行与假 provider（$W/home、$W/proj）
export FOREBRAIN_RUN_WORK="$W" FOREBRAIN_RUN_SESSION=fb-yolo FOREBRAIN_RUN_PORT=8792
bash .forebrain/skills/run-forebrain/driver.sh serve reply hi
tmux new-session -d -s fb-yolo -x 120 -y 40 -c "$W/proj" \
  "FAKE_LLM_KEY=sk-local-fake FOREBRAIN_HOME=$W/home FOREBRAIN_YOLO=1 $W/forebrain --yolo 2>$W/tui.err; echo EXIT=\$?; exec bash"
tmux send-keys -t fb-yolo Down Enter          # 首次进入该目录的信任页（开在 Quit 上）
```

屏幕（`tmux capture-pane -t fb-yolo -p`）：
== before
full access deepseek/deepseek-chat                                    100%/1M
== after shift+tab #1        （无任何变化，也没有状态帧）
full access deepseek/deepseek-chat                                    100%/1M
== after /plan
plan mode deepseek/deepseek-chat                                      100%/1M
== shift+tab in plan mode
plan mode deepseek/deepseek-chat                                      100%/1M
```

此时磁盘上的模式文件（交互入口显式传 `WorkspaceRoot = sess.StateRoot()`，`cmd/forebrain/interactive.go:146-161`，即 `<home>/workspace`；没有显式值时 `streamState.stateRoot()` 也回落到 `pkg/tui/run.go:2160-2171` 同一路径；文件在 `pkg/state/mode.go:76-78` 的 `modePath`，`<stateRoot>/state/modes/cli-<uuid>.json`）：

```
$ cat "$TMPDIR/fb-yolo/home/workspace/state/modes/"*.json
{ "mode": "plan", "phase": "plan", "pre_plan_mode": "agent", "updated_at": … }
```

即 `/plan` 把模式写进去了，`Shift+Tab` 在 yolo 下连这个文件都没碰。

对照（同一二进制，**不带 yolo**，同一串字节 `ESC [ Z`）：

```
full access deepseek/deepseek-chat
→ shift+tab → plan mode (shift+tab to cycle) deepseek/deepseek-chat
→ shift+tab → full access (shift+tab to cycle) deepseek/deepseek-chat
→ shift+tab → deepseek/deepseek-chat
```

### 排除的其他解释

- **终端没把 Shift+Tab 送成 `ESC [ Z`**：对照运行同二进制、同字节即正常循环；`input_events.go:1613-1616` 与单测 `TestReadRawInputEventsShiftTabEmitsTogglePlanMode`（`pkg/tui/input_events_test.go:92`）都通。
- **batch 项目模式固定分支**：会在屏幕画 `The mode is fixed in batch projects.`，owner 看到的是“没有任何效果”；且项目类型是 coding。
- **mode 状态存储读写失败**：失败走 `renderer.PrintError(err)` 会有可见错误；非 yolo 对照下同一 `statepkg.Switch` 能切成功且页脚随之更新（yolo 下 `/plan` 后页脚也正确显示 plan mode，说明 `state.stateRoot()`/session id 一致）。
- **页脚没同步**：yolo 下页脚显示 `plan mode`，证明状态与页脚链路是通的，只有热键处理早退。

## Approach

模式（agent / plan）与审批预设（workspace-write / full-access）是两个独立事实。`--yolo` 只钉**预设**，因此 Shift+Tab 在 yolo 下保留两个模式停靠点、只跳过预设停靠点：

- **yolo**：`agent ⇄ plan`（按 Shift+Tab 进 plan，再按回 `PrePlanMode`，缺省 `agent`）；**绝不调用 `ApplyPermissionPreset`**（yolo 下它必返回 `errYOLOPresetFixed`）。
- **非 yolo**：保持现状不变——`default → plan → (PrePlanMode + full access) → workspace-write → default`。
- **页脚**：删掉 `modeCycleFixed` 及其两个 Fixed 标签。键在 yolo 下不再 inert（它切换模式），yolo 下页脚恢复显示带提示的两段：`plan mode (shift+tab to cycle)` / `full access (shift+tab to cycle)`。这与**无沙箱机器**的既有表现一致（那里预设同样改不了，但键切换模式，页脚一直显示带提示的 `full access (shift+tab to cycle)`，见 `TestHotkeyCyclesOnlyFullAccessAndPlanWithoutASandbox`）——同一状态同一标签，不新增第二套文案。**owner 已确认（2026-12-20 AskUserQuestion）选「带提示」这一项**。
- 对 2026-11-04 裁决的处理：保留其“预设钉死、`/permissions` 只回 `Full Access fixed by --yolo`、不写任何 preset 行”的全部内容，撤回的是“连模式也不许切”这一半——它正是让 plan 模式变成死路的直接原因；owner 本次报障取代该半条。
- 已知冗余（不改）：yolo 下 `Runner.SessionPresetFor` 恒答 full access（`pkg/run/permissions.go:974-977`），因此生产里 yolo 时 `fullAccess` 本就恒真；plan-exit 分支的 `!yolo` 守卫与 `!fullAccess` 守卫在 yolo 下都会挡住预设写入——保留 `!yolo` 是把意图写明白（也防测试 fake 的 preset 取值改变），不要为了“简化”删掉任何一半。

### 不变量（不得破坏）

- 非 yolo 的三档循环与 `/permissions` 同源写预设（会话自己的行）行为不变。
- batch 项目：模式仍固定，仍画 `mode / The mode is fixed in batch projects.`。
- yolo 下：任何按键/命令都不得写 approval preset 行（`session.appliedPresets` 恒空）。
- `statepkg.Switch` 保持 `PrePlanMode`/`HasExitedPlan` 簿记；不得改用 `statepkg.Set`。
- 不改 `/plan` 文案、不改 `cmd/forebrain/root.go`、不改 `pkg/safety`、不改 gateway/web/VS Code。

## Files to change

| 文件 | 改动 |
| --- | --- |
| `pkg/tui/run.go` | `handleIdleHotkey` 的 `hotkeyCycleMode`（`:6610-6681`）去掉 yolo 早退、按 `yolo` 跳过预设停靠点；`syncPlanModeIndicator`（`:2197`）删 `SetModeCycleFixed` 调用 |
| `pkg/tui/render.go` | 删字段 `modeCycleFixed`（`:317-319`）、常量 `planModeFixedFooterLabel`/`fullAccessFixedFooterLabel`（`:4583-4587`）、`SetModeCycleFixed`（`:4589-4599`） |
| `pkg/tui/reducer.go` | `composerFooterSidesLocked`（`:4637-4650`）删两处 `if r.modeCycleFixed { lead = …Fixed… }` |
| `pkg/tui/run_test.go` | 把 `TestHotkeyCycleDoesNothingUnderYOLOAndFooterDropsTheHint`（`:4923-4974`）换成新契约的测试（见下） |

明确 out of scope：`cmd/forebrain/root.go`、`pkg/safety/**`、`pkg/turn/**`、`pkg/gateway/**`、`frontend/**`、`editors/**`、`pkg/tui/commands.go`（`/permissions` 的 yolo 提示不动）。

## Steps

### Step 1 — 先落测试并看它红（锚定根因）

在 `pkg/tui/run_test.go:4923-4974` 处，把 `TestHotkeyCycleDoesNothingUnderYOLOAndFooterDropsTheHint` 替换为（沿用该文件既有风格：`fakeSession`、`syncPlanModeIndicator`、`handleIdleHotkey`）：

```go
// --yolo pins the approval preset to full access for the whole process; the
// plan/agent mode it does not pin. Shift+tab therefore still switches between
// the two modes under --yolo, writes no preset, and the footer keeps offering
// the key (owner report 2026-12-20).
func TestHotkeyCycleUnderYOLOSwitchesBetweenPlanAndAgentWithoutTouchingThePreset(t *testing.T) {
	t.Setenv(safety.EnvYOLO, "1")
	home := t.TempDir()
	session := &fakeSession{activePreset: safety.PresetFullAccess}
	renderer := NewRenderer(io.Discard, io.Discard)
	renderer.SetComposerFooter(ComposerFooter{Model: "openai/gpt-5"})
	state := &streamState{sessionID: "s1", session: session, home: home, workspaceRoot: home}
	footer := func() string {
		renderer.mu.Lock()
		defer renderer.mu.Unlock()
		return renderer.composerFooterText(120)
	}
	step := func(want statepkg.Mode) {
		t.Helper()
		if !handleIdleHotkey(context.Background(), session, renderer, state, nil, nil, hotkeyCycleMode) {
			t.Fatal("expected the cycle hotkey to be handled")
		}
		st, err := statepkg.Get(home, "s1")
		if err != nil {
			t.Fatalf("state.Get: %v", err)
		}
		if st.Mode != want {
			t.Fatalf("mode = %q, want %q", st.Mode, want)
		}
		if len(session.appliedPresets) != 0 {
			t.Fatalf("presets applied under --yolo: %v", session.appliedPresets)
		}
	}

	syncPlanModeIndicator(renderer, state)
	if got := footer(); !strings.HasPrefix(got, fullAccessFooterLabel+" ") {
		t.Fatalf("full access footer under --yolo = %q, want %q with the key hint", got, fullAccessFooterLabel)
	}

	// Default → plan → default, and the footer follows the mode each time.
	step(statepkg.ModePlan)
	if st, _ := statepkg.Get(home, "s1"); st.PrePlanMode != statepkg.ModeAgent {
		t.Fatalf("pre_plan_mode = %q, want %q — entering plan mode by hotkey must keep the bookkeeping", st.PrePlanMode, statepkg.ModeAgent)
	}
	if got := footer(); !strings.HasPrefix(got, planModeFooterLabel+" ") {
		t.Fatalf("plan mode footer under --yolo = %q, want %q with the key hint", got, planModeFooterLabel)
	}
	step(statepkg.ModeAgent)
	if got := footer(); !strings.HasPrefix(got, fullAccessFooterLabel+" ") {
		t.Fatalf("full access footer after leaving plan mode = %q, want %q", got, fullAccessFooterLabel)
	}
	step(statepkg.ModePlan)
	step(statepkg.ModeAgent)

	// Plan mode reached another way (/plan) is left by the same key.
	if _, err := statepkg.Switch(home, "s1", statepkg.ModePlan); err != nil {
		t.Fatal(err)
	}
	syncPlanModeIndicator(renderer, state)
	if got := footer(); !strings.HasPrefix(got, planModeFooterLabel+" ") {
		t.Fatalf("plan mode footer reached by /plan = %q, want %q", got, planModeFooterLabel)
	}
	step(statepkg.ModeAgent)
}
```

现有非 yolo 测试（`TestHotkeyCyclesModeThroughPlanAndFullAccess`、`TestHotkeyCyclesOnlyFullAccessAndPlanWithoutASandbox`、`TestFooterShowsPlanModeWhileItLasts`、`TestFooterNamesFullAccessAndPlanModeOutranksIt`）原样保留，作为非 yolo 三档循环与页脚契约的回归证明，不改一字。

运行（期望 **FAIL**）——失败点是**第一条页脚断言**：`full access footer under --yolo = "full access openai/gpt-5", want "full access (shift+tab to cycle)" with the key hint`（在 HEAD + 仅本测试时实测红在这一行；mode 断言在页脚断言之后才走到，所以红在页脚，不是“mode 仍是 agent”）：

```bash
CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestHotkeyCycleUnderYOLO' -count=1
```

（若想要 mode 断言先红也行，交换页脚与 `step` 顺序即可；本计划按上面顺序，红在页脚。）

### Step 2 — 修 `hotkeyCycleMode`（`pkg/tui/run.go`）

把 `:6619-6624` 的 yolo 早退删掉，改在分支里跳过预设停靠点：

```go
		// --yolo pins the approval preset to full access for the life of the
		// process (safety.ApplyYOLO); it does not pin plan/agent mode, which
		// /plan can still enter. The key therefore keeps the two mode stops
		// under --yolo and only skips the preset stops — freezing the whole
		// key here stranded plan mode with no manual way out (owner
		// 2026-12-20).
		yolo := safety.RuntimeYOLOEnabled()
		st, _ := statepkg.Get(state.stateRoot(), state.sessionID)
		currentPreset := ""
		if session != nil {
			_, currentPreset = session.PermissionPresets(state.sessionID)
		}
		fullAccess := currentPreset == safety.PresetFullAccess
		…
		switch {
		case st.Mode == statepkg.ModePlan:
			// Plan mode is the second stop of the cycle, so leaving it hands the
			// conversation to full access. With no sandbox the preset is already
			// the only one there is, and the cycle is just the two modes.
			target := st.PrePlanMode
			if strings.TrimSpace(string(target)) == "" {
				target = statepkg.ModeAgent
			}
			if !switchMode(target) {
				return true
			}
			if !yolo && safety.SandboxAvailable() && !fullAccess {
				setPreset(safety.PresetFullAccess)
			}
		case !yolo && fullAccess && safety.SandboxAvailable():
			// Full access is the third stop: the way out of it is the default
			// preset, which asks again outside the workspace.
			if !setPreset(safety.PresetWorkspaceWrite) {
				return true
			}
		default:
			if !switchMode(statepkg.ModePlan) {
				return true
			}
		}
		syncPlanModeIndicator(renderer, state)
		return true
```

要点：`switchMode`/`setPreset` 闭包与 batch 分支原样保留；yolo 下绝不进 `setPreset`（`ApplyPermissionPreset` 会返回 `errYOLOPresetFixed` 并 `PrintError`）。`!yolo` 与 `!fullAccess` 在 yolo 下都冗余（`pkg/run/permissions.go:974-977`：yolo 的 `SessionPresetFor` 恒答 full access），两半都保留是把意图写明，不是死代码要清。

运行（期望 PASS）：

```bash
CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestHotkeyCycle' -count=1
```

### Step 3 — 页脚去掉“键是死的”那套状态（`render.go` / `reducer.go` / `run.go`）

- `pkg/tui/run.go:2197`：删 `renderer.SetModeCycleFixed(safety.RuntimeYOLOEnabled())`。
- `pkg/tui/render.go`：删 `modeCycleFixed` 字段（`:317-319`）及其注释；删 `planModeFixedFooterLabel`/`fullAccessFixedFooterLabel` 与整段“the footer must not offer a key that does nothing”注释（`:4581-4587`）；删 `SetModeCycleFixed`（`:4589-4599`）。
- `pkg/tui/reducer.go:4637-4650`：删 `if r.modeCycleFixed { lead = planModeFixedFooterLabel }` 与 `if r.modeCycleFixed { lead = fullAccessFixedFooterLabel }`，保留 `lead = planModeFooterLabel` / `lead = fullAccessFooterLabel`。

`syncPlanModeIndicator` 仍保留 `SetPlanMode`/`SetFullAccess`/`SetBatchReadOnly`/`recordModeChange` 全部原有行为。

运行（期望全 PASS）：

```bash
CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestHotkeyCycle|TestFooter|TestBatchFooter' -count=1
```

### Step 4 — 门禁与真实运行验收

```bash
gofmt -l pkg/tui                                    # 空
CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui           # exit 0
CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 # ok（整包，约 4 分钟）
CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1   # ok（结构守卫）
```

真实运行（可逐条照抄；隔离 home，不触 `~/.forebrain`；`--yolo` 会在 `cmd/forebrain/root.go:112` 自设 `FOREBRAIN_YOLO=1`）：

```bash
W="$TMPDIR/fb-yolo-verify"
rm -rf "$W"
export FOREBRAIN_RUN_WORK="$W" FOREBRAIN_RUN_SESSION=fb-yolo-verify FOREBRAIN_RUN_PORT=8793
bash .forebrain/skills/run-forebrain/driver.sh build           # → $W/forebrain
bash .forebrain/skills/run-forebrain/driver.sh serve reply hi  # 建 $W/home（含模型行）、$W/proj，起假 provider

# 带 --yolo 启动 TUI（--home 见 cmd/forebrain/root.go:68，与 FOREBRAIN_HOME 等价）
tmux new-session -d -s fb-yolo-verify -x 120 -y 40 -c "$W/proj" \
  "FAKE_LLM_KEY=sk-local-fake FOREBRAIN_HOME=$W/home $W/forebrain --home $W/home --yolo 2>$W/tui.err; echo EXIT=\$?; exec bash"
# 信任页按轮询答（照 driver.sh:155-190 的做法）：慢启动也能等到，只发一次 Down Enter，
# 答完等它从屏幕消失再继续——固定 sleep 会在冷启动 >4s 时漏答，或被第二个 Enter 提交空消息。
trusted=no
for i in $(seq 1 300); do
  pane="$(tmux capture-pane -t fb-yolo-verify -p 2>/dev/null || true)"
  case "$pane" in
    *"Trust this folder?"*)
      if [ "$trusted" = no ]; then tmux send-keys -t fb-yolo-verify Down Enter; trusted=yes; fi ;;
    *) [ "$trusted" = yes ] && break ;;
  esac
  sleep 0.1
done
# 等 composer 的页脚出现再开始按键
for i in $(seq 1 100); do
  tmux capture-pane -t fb-yolo-verify -p | grep -q 'full access (shift+tab to cycle)' && break
  sleep 0.1
done
tmux capture-pane -t fb-yolo-verify -p | tail -3
#   期望：full access (shift+tab to cycle) deepseek/deepseek-chat … 100%/1M

# 模式文件：交互入口显式传 WorkspaceRoot = sess.StateRoot()（cmd/forebrain/interactive.go:146-161），
# 即 <home>/workspace；文件在 <stateRoot>/state/modes/cli-<uuid>.json（pkg/state/mode.go:76-78 modePath）
tmux send-keys -t fb-yolo-verify -H 1b 5b 5a; sleep 1
tmux capture-pane -t fb-yolo-verify -p | tail -3
#   期望：plan mode (shift+tab to cycle) …
cat "$W/home/workspace/state/modes/"*.json
#   期望："mode": "plan"、"pre_plan_mode": "agent"

tmux send-keys -t fb-yolo-verify -H 1b 5b 5a; sleep 1
tmux capture-pane -t fb-yolo-verify -p | tail -3
#   期望：full access (shift+tab to cycle) …
cat "$W/home/workspace/state/modes/"*.json
#   期望："mode": "agent"（pre_plan_mode 已被 Switch 清空）

# /plan 进入 plan 模式，再由 Shift+Tab 手动离开
tmux send-keys -t fb-yolo-verify -l '/plan'; sleep 0.3; tmux send-keys -t fb-yolo-verify Enter; sleep 1
tmux capture-pane -t fb-yolo-verify -p | tail -3
#   期望：plan mode (shift+tab to cycle) …
tmux send-keys -t fb-yolo-verify -H 1b 5b 5a; sleep 1
tmux capture-pane -t fb-yolo-verify -p | tail -3
#   期望：full access (shift+tab to cycle) …
cat "$W/home/workspace/state/modes/"*.json
#   期望："mode": "agent"

# yolo 的预设钉死未被动摇
tmux send-keys -t fb-yolo-verify -l '/permissions'; sleep 0.3; tmux send-keys -t fb-yolo-verify Enter; sleep 1
# 这一帧落在 pane 中段，tail 看不到：用 grep 断言
tmux capture-pane -t fb-yolo-verify -p | grep -F 'Full Access fixed by --yolo'
#   期望：命中一行  Full Access fixed by --yolo
tmux kill-session -t fb-yolo-verify; kill "$(cat "$W/provider.pid")" 2>/dev/null
```

非 yolo 对照（同一套隔离目录，`FOREBRAIN_RUN_WORK="$TMPDIR/fb-noyolo-verify"`、`FOREBRAIN_RUN_SESSION=fb-noyolo-verify`、`FOREBRAIN_RUN_PORT=8794`，启动行**去掉 `--yolo`**（`--yolo` 自己在 `cmd/forebrain/root.go:112-115` 设 `FOREBRAIN_YOLO=1`，所以也不要另带该环境变量），其余命令同上；页脚第一次期望起依次为 `plan mode (shift+tab to cycle)`、`full access (shift+tab to cycle)`、无模式段（只剩模型），再按回到 `plan mode (shift+tab to cycle)`）。

## Done criteria

- `grep -n "RuntimeYOLOEnabled" pkg/tui/run.go` 恰 1 行命中：`hotkeyCycleMode` 里的 `yolo := safety.RuntimeYOLOEnabled()`（`syncPlanModeIndicator` 里已无调用）；`hotkeyCycleMode` 内没有先于模式切换的 `return true`（batch 分支除外，它画状态帧）。
- `grep -rn "SetModeCycleFixed\|modeCycleFixed\|planModeFixedFooterLabel\|fullAccessFixedFooterLabel" pkg/` 零命中。
- 新测试 `TestHotkeyCycleUnderYOLOSwitchesBetweenPlanAndAgentWithoutTouchingThePreset` 在 HEAD+仅测试时为 FAIL（失败文本为第一条页脚断言 `full access footer under --yolo = "full access openai/gpt-5", …`），Steps 2–3 后 PASS；`TestHotkeyCyclesModeThroughPlanAndFullAccess`、`TestHotkeyCyclesOnlyFullAccessAndPlanWithoutASandbox`、`TestFooterShowsPlanModeWhileItLasts`、`TestFooterNamesFullAccessAndPlanModeOutranksIt` 原样 PASS。
- `gofmt -l pkg/tui` 空、`go vet -tags fts5 ./pkg/tui` exit 0、`go test -tags fts5 ./pkg/tui -count=1` ok、`go test -tags fts5 ./pkg/architecture -count=1` ok。
- 真实运行：Step 4 的每一条 `期望` 均成立（yolo 六组观察 + 非 yolo 三档对照）。
- `git diff --stat -- pkg/tui` 恰 4 个文件：`pkg/tui/run.go`、`pkg/tui/render.go`、`pkg/tui/reducer.go`、`pkg/tui/run_test.go`（`plans/README.md` 是跟踪中的文档、本计划有意加一行；`plans/546-…md` 未跟踪——两者不算代码越界）。

## STOP conditions

- 若在**非 yolo** 进程里复现 Shift+Tab 无响应（说明是按键序列/终端层问题而非本因）：停下报告，按新证据另立方案。
- 若基线漂移检查显示 in-scope 文件内容不同于 `3838da41` 的记录（例如并行会话改了 `pkg/tui/run.go`）：停下与 owner 确认，不覆盖他人改动。
- 若除被替换的 yolo 测试外还有测试/文档断言“yolo 下 Shift+Tab inert 或页脚无提示”：停下报告（当前 grep 为零命中）；不得悄悄扩 scope。
- 若实现中发现 yolo 的其它语义依赖“模式早退”（当前 grep 只有 `run.go:6622` 一处）：停下报告。
- 若真实运行中页脚正确但 `<home>/workspace/state/modes/cli-<sid>.json` 未写 plan/agent（或反向）：停下定位读写根，不靠改测试迁就。

## Maintenance notes

- **概念边界**：`--yolo` 钉的是审批预设（`safety.ApplyYOLO` → full access），不是模式；`/plan`、`enter_plan_mode`/`exit_plan_mode`、Shift+Tab 是模式入口。今后任何“钉死”逻辑只应钉其中一件。
- **刻意不做的后续**：不新增 `/plan off` 之类的退出命令——退出 plan 模式的设计出口就是 Shift+Tab 与 `exit_plan_mode` 审批；若将来 owner 想要命令式退出，在 `pkg/turn` 里单独设计，不改 `/plan` 的“进入”语义。
- **页脚文案（owner 2026-12-20 已定）**：yolo 下两个段都保留 `(shift+tab to cycle)` 提示（键确实切换模式，且与无沙箱机器同一状态同一文案）。评审提过的另一选项（yolo 下只写 `full access`）已被 owner 否决，不实现。
- **审阅重点**：`hotkeyCycleMode` 里 yolo 分支绝不触碰 preset；非 yolo 三档循环顺序与预设写入同 `/permissions`；页脚两段恢复到唯一的标签常量。
- 真实模型无关：此修复不涉及请求/流；无需真实 provider 验收。

## Implementation Status

- **Verdict**: APPROVE（tech lead 评审，2026-12-20）
- **Worktree / branch**: `.worktrees/exec-546-shift-tab-yolo` / `exec-546-shift-tab-yolo`（自 `3838da41` 创建，已按 owner 指令收口）
- **Executor commit**: `9a8c6801` `fix(tui): shift+tab cycles plan/agent mode under --yolo`（4 文件 +44/−60，带 `Signed-off-by`）；rebase 到 dev tip `22098477` 后为 **`a8ddec2b`**（新 SHA，内容不变）
- **Scope**: `git diff --stat 3838da41..HEAD` 恰 4 文件——`pkg/tui/run.go`、`pkg/tui/render.go`、`pkg/tui/reducer.go`、`pkg/tui/run_test.go`；无越界。评审时 worktree `git status --short` 干净（symlink 的 `third_party/*` 与拷贝的 `pkg/gateway/dist` 在 gitignore 内）。
- **Diff 精读**: 与计划 Step 1–3 逐字一致——yolo 早退替换为 `yolo := safety.RuntimeYOLOEnabled()` 并在模式分支按 `!yolo` 跳过 `setPreset`；`syncPlanModeIndicator`/`render.go`/`reducer.go` 的 `modeCycleFixed` 机制与两个 Fixed 标签整体删除；旧 yolo 测试按计划换成新契约测试（含 `PrePlanMode` 往返断言）。
- **偏差（1 条，可接受）**: 计划 Step 2 标注 `-run 'TestHotkeyCycle'` 期望 PASS，但新测试第一条页脚断言依赖 Step 3 删掉 `SetModeCycleFixed` 才变绿，所以 Step 2 后仍红在同一行、Step 3 后 PASS。这是计划步骤顺序的小瑕疵（非 STOP、非实现偏差），未改任何计划要求。
- **Done criteria 亲跑（评审本人在 worktree，不采信报告）**:
  - `gofmt -l pkg/tui` 空；`go vet -tags fts5 ./pkg/tui` exit 0。
  - `grep -n RuntimeYOLOEnabled pkg/tui/run.go` 恰 1 行：`:6624 yolo := safety.RuntimeYOLOEnabled()`；`grep -rn "SetModeCycleFixed\|modeCycleFixed\|planModeFixedFooterLabel\|fullAccessFixedFooterLabel" pkg/` 零命中。
  - `go test -tags fts5 ./pkg/tui -run 'TestHotkeyCycle|TestFooter|TestBatchFooter' -count=1` → ok（`TestHotkeyCycleUnderYOLOSwitchesBetweenPlanAndAgentWithoutTouchingThePreset`、`TestHotkeyCyclesModeThroughPlanAndFullAccess`、`TestHotkeyCyclesOnlyFullAccessAndPlanWithoutASandbox`、`TestFooterShowsPlanModeWhileItLasts`、`TestFooterNamesFullAccessAndPlanModeOutranksIt`、`TestBatchFooterLabel` 全 PASS）。
  - `go test -tags fts5 ./pkg/tui -count=1` → `ok … 229.247s`；`go test -tags fts5 ./pkg/architecture -count=1` → `ok … 1.870s`。
  - 新测试 pre-fix 红：执行器与评审前两轮都在 `3838da41` 上复现过失败文本 `full access footer under --yolo = "full access openai/gpt-5", want "full access (shift+tab to cycle)" with the key hint`。
  - 真实运行（评审本人用 worktree 构建的二进制、隔离 home、tmux，`--yolo`）：起始 `full access (shift+tab to cycle) … 100%/1M` → Shift+Tab 进 `plan mode (shift+tab to cycle)`，mode 文件 `{"mode":"plan","phase":"plan","pre_plan_mode":"agent"}` → 再按回 `full access (shift+tab to cycle)`，`{"mode":"agent","has_exited_plan":true}` → `/plan` 进 plan → Shift+Tab 回 `full access …`（mode agent）→ `/permissions` `grep -F 'Full Access fixed by --yolo'` 命中。
  - 非 yolo 对照（同一二进制、去掉 `--yolo`）：起始仅模型 → `plan mode (shift+tab to cycle)` → `full access (shift+tab to cycle)` → 仅模型 → 再按回 `plan mode (shift+tab to cycle)`，与改动前一致。
- **合并与清理（owner 2026-12-20 指令）**: exec 分支 rebase 到当时 dev tip `22098477`（`feat(audit): require independent plan review`，只动 `pkg/skill`，无冲突）→ `git merge --ff-only exec-546-shift-tab-yolo` → dev 尖 `a8ddec2b`；`git worktree remove .worktrees/exec-546-shift-tab-yolo`＋`git branch -d exec-546-shift-tab-yolo` 已执行；**未 push**。合并态主树快跑：`gofmt -l pkg/tui` 空、`go test -tags fts5 ./pkg/tui -run 'TestHotkeyCycle|TestFooter|TestBatchFooter' -count=1` → `ok 0.692s`（未重跑整包：rebase 只带入 `pkg/skill` 的无关提交，pkg/tui 代码逐字未变）。
- **未做 / 留给 owner**: 未 push；主树里已合并的 `plans/546-…md`（未跟踪）与 `plans/README.md` 改动按惯例留工作区，由 owner 决定是否提交。

