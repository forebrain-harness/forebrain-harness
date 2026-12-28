# Plan 603: 作答前把交付物提醒送进请求（coding/office 各自逐字文案；回合内压缩不重复、不对已交付误报）

- **Generated and delivered by**: forebrain-harness review-plan 会话（2026-12-28；按 owner 当日裁定重写，替代同号原稿）
- **Review rounds**: 2
- **Last review conclusion**: APPROVE（独立冷读两轮：第 1 轮 REVISE 1 BLOCKER + 1 MAJOR + 4 MINOR 全部处置；第 2 轮闭环 APPROVE，见文末「评审记录」）

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in the "STOP conditions" section occurs, stop and report — do not
> improvise. 所有改动以本文的 `BEGIN EDIT` / `BEGIN FILE` 块为准：每个块都是
> 在 `7d193fea` 干净克隆里实跑过测试的原文字节（见文末「评审记录」）。
>
> **Drift check (run first)**: 先执行下方「Git workflow」的前置块，再逐条跑
> Step 0 的锚点 grep。锚点全部命中 → 继续；任一不符 → STOP 并上报实际输出。
> 不要用 `git diff <sha> -- <整文件>` 判红：共享检出里并行会话的无关改动会让它非空。


## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: LOW–MED（只在会话链尾部追加一条既有形状的 reminder 消息；不写库、不迁数据；新增一个有界内存表；回滚＝回退提交）
- **Depends on**: 602（`currentTurnMessages` / `planReminderMessage` / `recordReminderAdoption` 的形状，DONE `c800e055`）；与 604 协同但**无代码依赖**（可独立执行、任意先后）
- **Category**: bug（交付动作的运行时契约缺口）
- **Planned at**: commit `7d193fea`（dev，2026-12-28）；所有锚点行号取自 `git show 7d193fea:<path>`，共享检出里可能漂移，以内容定位

## Owner decisions（2026-12-28，本计划的契约）

1. **覆盖范围**：coding 与 office 提醒——以「本次请求的工具表里有 `present_files`」为门控（`present_files` 三类都注册，`pkg/tool/registry.go:324-326`；子代理的工具表永远没有它：`pkg/run/subagent.go:653` 与 `pkg/tool/permissions.go:839` 都按 `PrimaryOnlyToolName`（`pkg/tool/artifacts.go:497`）过滤）。**batch 不在覆盖范围**（owner 2026-12-28 冷读复核后裁定）：batch 与无项目根目录的会话不写台账——`savepointEnabled`（`pkg/tool/state.go:2019`）→ `SavepointScopeSupported` 对 batch 恒假（`pkg/state/rewind.go:196`），`TestFileToolLedgerSkipsNonGated`（`pkg/tool/file_tools_test.go:4533`）钉住——台账触发源对 batch 恒空，提醒在生产里不可达；batch 的交付继续由 `outputs/` 扫描兜底（忘了 `present_files` 不是零交付）。
2. **触发源**：引擎写入台账 `(*state.SessionStore).FileChangesForRunTree(ctx, sid, runID)`（`pkg/state/rewind.go:386`），不扫消息里的工具参数。
3. **每回合至多一条、不兜底**：运行时不替模型登记交付物、不按节奏重复。「回合」在本计划里按 **run** 计（一次用户提交的整轮作答，跨 steer 也不重复轰炸）。
4. **文案按类型逐字定稿**（owner 2026-12-28 评审裁定）：coding＝本轮改动文件；office＝只交付成品、排除 helper/中间数据/scratch、限项目目录内。两份都以 `present_files` 各自的工具描述为准（`pkg/tool/artifacts.go:57-58`），并各有一份 golden。
5. **去重加有界 per-run 状态**（owner 2026-12-28 评审裁定）：回合内压缩把 marker 或已调用的 `present_files` 折进摘要后，同一 run 不再提醒、更不对已交付的模型误称「you have not called `present_files`」。

## Why this matters

`present_files` 是唯一能给本次交付物挂上标题、描述与卡片的动作，它的契约今天只写在冻结的系统提示里；作答那次请求里没有任何东西再提这件事。后果按类型不同：coding 有轮末补漏（忘了只是卡片没标题/描述）；**office 没有兜底，忘了＝这轮零交付**；batch 有 `outputs/` 扫描。

原稿的提醒只有一个致命缺口：去重靠在 `currentTurnMessages(msgs)` 里数 marker，而压缩产生的摘要是**非 meta 的 user 消息**（`assembly/service.go:982` `llm.UserMessage(llm.Text(SummaryPrefix+"\n"+summary))`，`state/compact_parts.go:19-28`），`isSessionTodoTaskTurn`（`pkg/run/config.go:2040`）把它当新的回合边界——压缩后 `turn` 只剩尾巴，marker 与已调用的 `present_files` 都不在了，而触发源在数据库里仍然成立。本轮评审用反例测试实测：模型**已调用过** `present_files` 的同一 run，压缩后的下一条请求又被追加了一条「you have not called `present_files` for them」；`present_files` 每次调用都无条件 `AddArtifact`（`pkg/tool/artifacts.go:336`），模型照做就会多出重复版本的卡片。原稿还让三类共用 coding 的「every file the turn created or modified」集合文案，与 office（不得交付 helper/scratch）和 batch（只交付 `outputs/`）的工具描述直接冲突。

本计划：同一机制、coding/office 两份逐字文案、去重＝消息检查 + 包装器内有界 per-run 状态（`reminded` 只在内层调用成功后记，`presented` 在请求历史或响应里见到 `present_files` 即记）。

## Current state（全部摘录来自 `7d193fea`）

- **接线点**：`pkg/run/runner.go:1090-1097` 记忆引用提醒那段内联 `if`（`llmClient = wrapMemoryCitationReminderLLM(...)`）；`:1164` 才 `WrapRecoverableLLM(llmClient, …)`，所以这里加的包装器只进会话链，压缩摘要请求既不消费也不确认提醒。`r.SessionStore` 是 `*state.SessionStore`，`r.ProjectType()` 返回 `state.NormalizeProjectType(r.Deps.ProjectType)`（`runner.go:3774-3779`）。
- **复用件（只调用，不改）**：`planReminderMessage(text)`（`pkg/run/config.go:1643`）→ `Role=user, IsMeta=true`，正文 `"<system-reminder>\n"+text+"\n</system-reminder>"`；`recordReminderAdoption(ctx, message, insertAt)`（`:1636`）把消息发布给编排循环，循环 `adoptReminders`（`pkg/run/orchestration_llm.go:401-422`）按记录顺序采纳并用 `sessionCarriesReminder` 去重；`reminderAdoptionSink.take()`（`:1602`）；`hasToolNamed(tools, want)`（`pkg/run/orchestration_llm.go:3299`）；`currentTurnMessages(msgs)`（`pkg/run/citation_reminder.go:135`）。
- **有界 run 级缓存的先例**：`reminderRunCacheCap = 512`（`pkg/run/config.go:684`）；`peerAwarenessRuns`（`:1840-1877`）＝互斥锁保护的 map + FIFO 淘汰，本计划的 run 状态照它的形状。
- **台账与身份键**：`FileChangesForRunTree` 外层谓词带 `session_id=?`、`ORDER BY id ASC`（`pkg/state/rewind.go:187, :390`）；`RecordFileChanges` 把空 `Origin` 归一成 `"file_tool"`、拒绝空路径、**不碰文件系统**（`:285-292`），所以测试可以直接用字面路径；`CreatedAtMs` 为 0 读作 now（`:297-300`）。台账的会话键是 `tool.ConversationSessionIDFromContext(ctx)`（`pkg/tool/state.go:2028`，`stampFileChange`），子代理的 worker 会话 id 与它不同（`:293-311` 文档注释）——提醒读台账必须用同一个键。
- **run id 在生产 ctx 里**：`pkg/run/supervisor.go:232/:276`、`pkg/gateway/session_context.go:37`、`pkg/tui/chat_turn.go:1237`。
- **`present_files` 工具名**：`pkg/tool/artifacts.go:49` `const presentFilesToolName = "present_files"`（未导出）。
- **gofmt 事实**（本轮实测）：同一 `return a + b +` 表达式里第二个字符串字面量续行的缩进会被 gofmt 改写；所以每条文案的「列表之后」部分写成**一个**字面量。
- **环境事实**（本轮实测）：`pkg/run`、`pkg/tool` 都依赖 `pkg/pdf`（cgo，pkg-config `pdfium`）；冷缓存下不设 `PKG_CONFIG_PATH` 跑 `go vet ./pkg/run ./pkg/tool` 报 `Package 'pdfium' not found`、`exit=1`（热缓存会掩盖）。`third_party/pdfium/`、`third_party/libtokenizers/`、`pkg/gateway/dist/*` 都是 gitignored。

## Commands you will need

```bash
# 每个命令块自带的前导（shell 变量不跨块保留；每块都要带）。
# FOREBRAIN_HOME 必须是临时目录：绝不能继承指向真实安装的环境变量（FOREBRAIN.md House rules）。
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export FOREBRAIN_HOME="$(mktemp -d)"
export CGO_ENABLED=1
```

```bash
# 块 A：gofmt（只看本计划文件）
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export FOREBRAIN_HOME="$(mktemp -d)"
export CGO_ENABLED=1
gofmt -l pkg/run/present_reminder.go pkg/run/present_reminder_test.go pkg/run/runner.go pkg/tool/artifacts.go
# 块 B：vet
go vet -tags fts5 ./pkg/run ./pkg/tool
# 块 C：焦点测试（本计划 17 个；-run 锚定 ^ 前缀，PASS 行数是判据，防止选不中测试的假绿）
go test -tags fts5 ./pkg/run -run '^TestPresentReminder' -count=1 -v 2>&1 | tee /tmp/p603-focus.log | grep -E '^(--- FAIL|ok|FAIL)'
echo "PASS=$(grep -c '^--- PASS: ' /tmp/p603-focus.log) FAIL=$(grep -c '^--- FAIL: ' /tmp/p603-focus.log) NOTESTS=$(grep -c 'no tests to run' /tmp/p603-focus.log)"
# 块 D：present_files 既有回归
go test -tags fts5 ./pkg/tool -run '^TestPresentFiles' -count=1 -v 2>&1 | tee /tmp/p603-tool.log | grep -E '^(--- FAIL|ok|FAIL)'
echo "PASS=$(grep -c '^--- PASS: ' /tmp/p603-tool.log)"
# 块 E：全量（受影响包；每包一次调用，-count=1 禁缓存）
go test -tags fts5 ./pkg/run -count=1
go test -tags fts5 ./pkg/tool -count=1
go test -tags fts5 ./pkg/architecture -count=1
```

期望：块 A 无输出；块 B exit 0；块 C 末行 `PASS=17 FAIL=0 NOTESTS=0`；块 D 末行 `PASS=17`（基线实测 17，本计划不改 `pkg/tool` 的测试）；块 E 三行 `ok`。`./pkg/tool` 在高负载下有两条**与本计划无关**的计时类用例（`TestShellLedgerCancelledCommandStillRecorded`、`TestStandaloneShellDiffBudgetOnManyFiles`）可能抖动：若只有它们红，单独重跑 `go test -tags fts5 ./pkg/tool -run '^TestShellLedgerCancelledCommandStillRecorded$|^TestStandaloneShellDiffBudgetOnManyFiles$' -count=3` 全 PASS 则视为环境抖动，在报告里写明两次输出；**不要改测试**。

## Scope

**In scope**（只许改这些）：
- `pkg/tool/artifacts.go`：只加一行导出常量（Edit 1）
- `pkg/run/runner.go`：只加一段接线（Edit 2）
- `pkg/run/present_reminder.go`（新建）
- `pkg/run/present_reminder_test.go`（新建，17 个顶层测试，不用 `t.Run`，`--- PASS` 行数＝测试函数数）
- `pkg/run/testdata/present_files_reminder_{coding,office}.golden`（新建，两份逐字文案）
- `plans/README.md`：本计划的状态行

**Out of scope**（不要碰）：
- `pkg/turn/deliverables.go`、`pkg/turn/submit.go`（轮末补漏与 coding 闸门；交付物语义归 604）
- `pkg/tool/artifacts.go` 里 `present_files` 的 handler、三段描述常量、`testdata/*.golden`、`PrimaryOnlyToolName`；`pkg/tool/registry.go`
- `pkg/run/citation_reminder.go`、`pkg/run/config.go`、`pkg/run/orchestration_llm.go`（只调用，不改）
- `pkg/state/**`（`FileChangesForRunTree` 只读复用）
- `agent/*DeliveryPrompt`、系统提示措辞、三端展示（`pkg/tui`、`frontend`、`editors`）
- `pkg/architecture/testdata/graph.json`（本计划不新增包、不新增跨包 import：`pkg/run` 已 import `pkg/tool`/`pkg/state`/`pkg/llm`，`pkg/tool` 不加 import）

## Git workflow

- 派发进 `.worktrees/<short-kebab-name>`（主检出的 git worktree，从 HEAD 切出）；**先跑下面的前置块**。
- **计划与索引必须已在 worktree 里**：`grep -cF '603-present-files-reminder](603-present-files-reminder.md)' plans/README.md` → `1`。为 `0` 说明本计划与其索引行尚未提交/拷入（`7d193fea` 时两份都还未提交），状态行无从更新 → **STOP** 上报，不要自行造行。
- 不 push、不合并；改动默认留在 worktree 未提交，除非派发者要求提交。要求提交时用仓库格式：`fix(run): remind the model to present deliverables before the reply`，正文 `Why/What/Verification`（只写真跑过的命令）+ `Executed-by: <UI 页脚的 Model@Effort>`，`git commit -s`。
- 漂移检查按 **Step 0 的内容锚点** 逐条核对，不按整文件 diff：`pkg/run/runner.go` 在基线之后有并行会话的会话速率改动（`Deps` 结构体，已随 `3d6939ce` 进入 dev，远离本计划接线点），整文件 diff 非空是预期；锚点对不上才是 STOP。

### 前置块（新 worktree 自举；每个计划各自执行一次）

```bash
# 仅在 .worktrees/<name> 这类新 worktree 里需要：gitignored 的原生依赖与前端构建产物不在版本库里。
# `git worktree list` 的第一行是主检出；在主检出里直接执行时 MAIN == 当前目录，下面全是空操作。
MAIN="$(git worktree list | head -1 | awk '{print $1}')"
for d in pdfium libtokenizers; do
  if [ ! -e "third_party/$d" ] && [ -d "$MAIN/third_party/$d" ]; then ln -s "$MAIN/third_party/$d" "third_party/$d"; fi
done
if [ ! -e pkg/gateway/dist/index.html ] && [ -f "$MAIN/pkg/gateway/dist/index.html" ]; then
  mkdir -p pkg/gateway/dist && cp -R "$MAIN/pkg/gateway/dist/." pkg/gateway/dist/
fi
if [ -e "third_party/pdfium/$(go env GOOS)_$(go env GOARCH)/pdfium.pc" ] \
   && [ -e "third_party/libtokenizers/$(go env GOOS)_$(go env GOARCH)" ] \
   && [ -f pkg/gateway/dist/index.html ]; then echo PREREQ_OK; else echo PREREQ_MISSING; fi
```

期望输出 `PREREQ_OK`。输出 `PREREQ_MISSING` → **STOP**：worktree 缺原生依赖/前端产物，报告派发者（主检出里 `make pdfium libtokenizers` 与 `make ui` 可重建，不要在新 worktree 里联网重拉）。

## Steps

### Step 0: 锚点核实（不做修改）

```bash
# 每条「→」后面是基线 7d193fea 上的实测结果。
grep -rn "present_files" pkg/run/*.go | grep -v _test | wc -l                          # → 1（只有 subagent.go 的一句注释）
grep -c 'wrapPresentFilesReminderLLM' pkg/run/runner.go                                 # → 0（尚未接线）
grep -rl '^func TestPresentReminder' pkg/run/*_test.go | wc -l                          # → 0（尚无同名测试）
grep -c '^const presentFilesToolName = "present_files"$' pkg/tool/artifacts.go           # → 1
grep -cF 'llmClient = wrapMemoryCitationReminderLLM(llmClient, r.workspaceRoot(), r.ProjectKey, r.Config(), r.SessionStore)' pkg/run/runner.go   # → 1
grep -c '^func currentTurnMessages(' pkg/run/citation_reminder.go                       # → 1
grep -c '^func planReminderMessage(' pkg/run/config.go                                  # → 1
grep -c '^func recordReminderAdoption(' pkg/run/config.go                               # → 1
grep -c '^func hasToolNamed(' pkg/run/orchestration_llm.go                              # → 1
grep -c '^const reminderRunCacheCap = 512$' pkg/run/config.go                           # → 1
grep -c '^func (s \*SessionStore) FileChangesForRunTree(' pkg/state/rewind.go           # → 1
ls pkg/run/testdata/                                                                    # → 只有 office_plan_prompts.golden.json
```

全部相符 → 继续。`wrapPresentFilesReminderLLM` 已存在或 `TestPresentReminder*` 已存在 → **STOP**（有人做过）。其余不符 → **STOP** 并贴出实际输出。

### Step 1: `pkg/tool` 导出工具名

<!-- BEGIN EDIT 1 pkg/tool/artifacts.go -->
#### Edit 1（`pkg/tool/artifacts.go`）：Export PresentFilesToolName alias

找到（基线中恰好 1 处）：
```go
const presentFilesToolName = "present_files"
```

替换为：
```go
const presentFilesToolName = "present_files"

// PresentFilesToolName is the deliverable action's tool name, exported for
// layers that must recognise the call without a second spelling of it
// (pkg/run's reminder recognises the call and gates on the tool table).
const PresentFilesToolName = presentFilesToolName
```
<!-- END EDIT 1 pkg/tool/artifacts.go -->

**Verify**:

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export FOREBRAIN_HOME="$(mktemp -d)"
export CGO_ENABLED=1
grep -c '^const PresentFilesToolName = presentFilesToolName$' pkg/tool/artifacts.go   # → 1
go vet -tags fts5 ./pkg/tool                                                            # → exit 0
```

### Step 2: 接进会话链（紧跟记忆引用提醒的 `if` 块之后）

<!-- BEGIN EDIT 2 pkg/run/runner.go -->
#### Edit 2（`pkg/run/runner.go`）：Wire present-files reminder into session chain

找到（基线中恰好 1 处）：
```go
	if r.ProjectType() != state.ProjectTypeBatch {
		llmClient = wrapMemoryCitationReminderLLM(llmClient, r.workspaceRoot(), r.ProjectKey, r.Config(), r.SessionStore)
	}
```

替换为：
```go
	if r.ProjectType() != state.ProjectTypeBatch {
		llmClient = wrapMemoryCitationReminderLLM(llmClient, r.workspaceRoot(), r.ProjectKey, r.Config(), r.SessionStore)
	}
	// The deliverable reminder joins here for the same reason the other
	// reminders do: it belongs to this conversation's next request, and a
	// compaction's summary request must neither consume nor acknowledge it.
	// present_files is registered for every project type, so there is no
	// project-type gate here — the request's tool table decides.
	llmClient = wrapPresentFilesReminderLLM(llmClient, r.SessionStore, r.ProjectType())
```
<!-- END EDIT 2 pkg/run/runner.go -->

**Verify**:

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export FOREBRAIN_HOME="$(mktemp -d)"
export CGO_ENABLED=1
grep -n 'wrapPresentFilesReminderLLM' pkg/run/runner.go    # → 恰好 1 行，且是 llmClient = … 那一行
gofmt -l pkg/run/runner.go pkg/tool/artifacts.go            # → 无输出
go vet -tags fts5 ./pkg/run ./pkg/tool                      # → exit 0
```

### Step 3: 新文件——包装器与两份 golden

<!-- BEGIN FILE pkg/run/present_reminder.go -->
```go
package run

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// presentFilesReminderMarker is the reminder's own text marker.
const presentFilesReminderMarker = "Deliverables not presented"

// presentFilesReminderMaxPaths caps how many paths the reminder lists.
const presentFilesReminderMaxPaths = 8

// presentFilesReminderText renders the verbatim per-project-type reminder.
// state.NormalizeProjectType keeps office and batch as themselves and maps
// everything else to coding; the default arm is coding's set rule. Batch
// conversations never reach it: they record no ledger rows, so the reminder
// has nothing to trigger on (their delivery is the outputs/ scan). The list is
// strings.Join(first 8, ", ") followed by " and N more" (no parentheses) when
// there are more than 8 paths.
func presentFilesReminderText(projectType string, paths []string) string {
	listed := paths
	more := 0
	if len(listed) > presentFilesReminderMaxPaths {
		more = len(listed) - presentFilesReminderMaxPaths
		listed = listed[:presentFilesReminderMaxPaths]
	}
	moreText := ""
	if more > 0 {
		moreText = fmt.Sprintf(" and %d more", more)
	}
	list := strings.Join(listed, ", ") + moreText
	call := "`" + tool.PresentFilesToolName + "`"
	switch state.NormalizeProjectType(projectType) {
	case state.ProjectTypeOffice:
		return presentFilesReminderMarker + ": this turn wrote or changed these paths (not all of them are deliverables): " + list +
			"; you have not called " + call + " yet. Do not call it while you are still working. When the finished work is complete and final, call " + call +
			" once with the finished deliverables only — never helper scripts, intermediate data or scratch files unless the user explicitly asked for them, and only files inside the project directory. If the user's message named the files to deliver, present exactly those. Never present a deleted file."
	default:
		return presentFilesReminderMarker + ": this turn you wrote or changed " + list +
			"; you have not called " + call + " yet. Do not call it while you are still working. When the work is complete and the files are final, call " + call +
			" once with every file the turn created or modified, each with a short title and description. If another session is working in the same directory, present only what this conversation itself produced. If the user's message named the files to deliver, present exactly those — no others and none missing. Never present a deleted file."
	}
}

// presentFilesReminderRunState is what one run has already done, remembered
// across mid-turn compactions that fold transcript reminders and tool calls
// into the summary.
type presentFilesReminderRunState struct {
	reminded  bool
	presented bool
}

// presentFilesReminderLLM appends at most one deliverable reminder per run when
// this turn's write ledger holds undeleted paths and the model has not presented
// files. It never registers deliverables itself and never fails a request.
type presentFilesReminderLLM struct {
	inner       llm.LLM
	sessions    *state.SessionStore
	projectType string

	mu   sync.Mutex
	runs map[string]presentFilesReminderRunState
	// order holds insertion order of runs keys for bounded FIFO eviction; a
	// run has no end callback at this layer, same as peerAwarenessRuns.
	order []string
}

// wrapPresentFilesReminderLLM returns inner unchanged when inner or sessions is
// nil. present_files is registered for every project type, so the gate is the
// request's own tool table (subagents never carry it — it is primary-only).
func wrapPresentFilesReminderLLM(inner llm.LLM, sessions *state.SessionStore, projectType string) llm.LLM {
	if inner == nil || sessions == nil {
		return inner
	}
	return &presentFilesReminderLLM{
		inner:       inner,
		sessions:    sessions,
		projectType: state.NormalizeProjectType(projectType),
		runs:        make(map[string]presentFilesReminderRunState),
	}
}

func (w *presentFilesReminderLLM) Execute(ctx context.Context, msgs []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	runID := strings.TrimSpace(tool.RunIDFromContext(ctx))
	// Only this turn's history counts: a present_files call from an earlier
	// turn belongs to another run, and must not silence this one.
	if runID != "" && messagesCallPresentFiles(currentTurnMessages(msgs)) {
		w.record(runID, false, true)
	}
	text, ok := w.reminder(ctx, msgs, tools)
	send := msgs
	if ok {
		message := planReminderMessage(text)
		recordReminderAdoption(ctx, message, len(msgs))
		send = append(append([]llm.Message(nil), msgs...), message)
	}
	res, err := w.inner.Execute(ctx, send, tools)
	if err == nil {
		presented := res != nil && res.Message != nil && toolCallsIncludePresentFiles(res.Message.ToolCalls)
		w.record(runID, ok, presented)
	}
	return res, err
}

func (w *presentFilesReminderLLM) reminder(ctx context.Context, msgs []llm.Message, tools []*llm.Tool) (string, bool) {
	if !hasToolNamed(tools, tool.PresentFilesToolName) {
		return "", false
	}
	// Match the ledger writer's session key: stampFileChange stamps
	// tool.ConversationSessionIDFromContext, falling back to AgentSessionID.
	sid := strings.TrimSpace(tool.ConversationSessionIDFromContext(ctx))
	runID := strings.TrimSpace(tool.RunIDFromContext(ctx))
	if sid == "" || runID == "" {
		return "", false
	}
	turn := currentTurnMessages(msgs)
	if len(turn) == 0 {
		return "", false
	}
	if reminded, presented := w.flags(runID); reminded || presented {
		return "", false
	}
	for _, m := range turn {
		if m.Role == llm.RoleUser && m.IsMeta && strings.Contains(llm.TextContent(m.Parts...), presentFilesReminderMarker) {
			return "", false
		}
	}
	if messagesCallPresentFiles(turn) {
		return "", false
	}
	rows, err := w.sessions.FileChangesForRunTree(ctx, sid, runID)
	if err != nil {
		return "", false
	}
	paths := make([]string, 0, len(rows))
	seen := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		if row.Deleted || strings.TrimSpace(row.Path) == "" {
			continue
		}
		if _, dup := seen[row.Path]; dup {
			continue
		}
		seen[row.Path] = struct{}{}
		paths = append(paths, row.Path)
	}
	if len(paths) == 0 {
		return "", false
	}
	return presentFilesReminderText(w.projectType, paths), true
}

func (w *presentFilesReminderLLM) flags(runID string) (reminded, presented bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	st := w.runs[runID]
	return st.reminded, st.presented
}

func (w *presentFilesReminderLLM) record(runID string, reminded, presented bool) {
	if runID == "" || (!reminded && !presented) {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	st, exists := w.runs[runID]
	if !exists {
		w.order = append(w.order, runID)
		for len(w.order) > reminderRunCacheCap {
			oldest := w.order[0]
			w.order = w.order[1:]
			delete(w.runs, oldest)
		}
	}
	st.reminded = st.reminded || reminded
	st.presented = st.presented || presented
	w.runs[runID] = st
}

func messagesCallPresentFiles(msgs []llm.Message) bool {
	for _, m := range msgs {
		if m.Role != llm.RoleAssistant {
			continue
		}
		if toolCallsIncludePresentFiles(m.ToolCalls) {
			return true
		}
	}
	return false
}

func toolCallsIncludePresentFiles(calls []llm.ToolCall) bool {
	for _, call := range calls {
		if strings.EqualFold(strings.TrimSpace(call.Function.Name), tool.PresentFilesToolName) {
			return true
		}
	}
	return false
}
```
<!-- END FILE pkg/run/present_reminder.go -->

<!-- BEGIN FILE pkg/run/testdata/present_files_reminder_coding.golden -->
```text
Deliverables not presented: this turn you wrote or changed /work/report.md, /work/data.csv; you have not called `present_files` yet. Do not call it while you are still working. When the work is complete and the files are final, call `present_files` once with every file the turn created or modified, each with a short title and description. If another session is working in the same directory, present only what this conversation itself produced. If the user's message named the files to deliver, present exactly those — no others and none missing. Never present a deleted file.
```
<!-- END FILE pkg/run/testdata/present_files_reminder_coding.golden -->

<!-- BEGIN FILE pkg/run/testdata/present_files_reminder_office.golden -->
```text
Deliverables not presented: this turn wrote or changed these paths (not all of them are deliverables): /work/report.md, /work/data.csv; you have not called `present_files` yet. Do not call it while you are still working. When the finished work is complete and final, call `present_files` once with the finished deliverables only — never helper scripts, intermediate data or scratch files unless the user explicitly asked for them, and only files inside the project directory. If the user's message named the files to deliver, present exactly those. Never present a deleted file.
```
<!-- END FILE pkg/run/testdata/present_files_reminder_office.golden -->

**Verify**:

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export FOREBRAIN_HOME="$(mktemp -d)"
export CGO_ENABLED=1
gofmt -l pkg/run/present_reminder.go                    # → 无输出
go vet -tags fts5 ./pkg/run                              # → exit 0（此刻测试文件还没建，编译通过即可）
ls pkg/run/testdata/ | grep -c 'present_files_reminder_.*\.golden'   # → 2
```

### Step 4: 行为测试（17 个顶层测试）

<!-- BEGIN FILE pkg/run/present_reminder_test.go -->
```go
package run

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

var presentReminderGoldenPaths = []string{"/work/report.md", "/work/data.csv"}

type presentReminderFixture struct {
	store *state.SessionStore
	sid   string
	runID string
	inner *lspRecordingLLM
	tools []*llm.Tool
	msgs  []llm.Message
}

func newPresentReminderFixture(t *testing.T) *presentReminderFixture {
	t.Helper()
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := state.NewSessionStore(db, "main")
	sid := "s-present"
	if err := store.Ensure(ctx, sid, sid); err != nil {
		t.Fatal(err)
	}
	run, err := (&state.RunStore{DB: db}).CreateRun(ctx, sid, "查一下")
	if err != nil {
		t.Fatal(err)
	}
	pt, err := llm.NewRawTool(tool.PresentFilesToolName, "test present tool", map[string]any{"type": "object"}, func(context.Context, string) (any, error) {
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	assistant := llm.AssistantMessage(nil, llm.ToolCall{ID: "c1", Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "write_file", Arguments: `{"file_path":"/work/report.md","content":"x"}`}})
	msgs := []llm.Message{
		llm.UserMessage(llm.Text("查一下")),
		assistant,
		llm.ToolResultMessage("c1", llm.Text("wrote")),
	}
	return &presentReminderFixture{store: store, sid: sid, runID: run.ID, inner: &lspRecordingLLM{}, tools: []*llm.Tool{pt}, msgs: msgs}
}

func (f *presentReminderFixture) ctxWith(runID string, sink *reminderAdoptionSink) context.Context {
	ctx := tool.WithRunID(llm.WithAgentSessionID(context.Background(), f.sid), runID)
	if sink != nil {
		ctx = withReminderAdoptionSink(ctx, sink)
	}
	return ctx
}

func (f *presentReminderFixture) addRow(t *testing.T, path, runID string, createdMs int64, deleted bool) {
	t.Helper()
	if err := f.store.RecordFileChange(context.Background(), state.FileChange{
		SessionID: f.sid, RunID: runID, Path: path, Deleted: deleted, CreatedAtMs: createdMs,
	}); err != nil {
		t.Fatal(err)
	}
}

func presentReminderGolden(t *testing.T, projectType string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "present_files_reminder_"+projectType+".golden"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(string(raw), "\n")
}

func TestPresentReminderAppendedAtTheAnswerRequest(t *testing.T) {
	f := newPresentReminderFixture(t)
	for _, p := range presentReminderGoldenPaths {
		f.addRow(t, p, f.runID, 0, false)
	}
	inner := f.inner
	w := wrapPresentFilesReminderLLM(inner, f.store, state.ProjectTypeCoding)
	sink := &reminderAdoptionSink{}
	base := append([]llm.Message(nil), f.msgs...)
	if _, err := w.Execute(f.ctxWith(f.runID, sink), f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(inner.gotMsgs) != len(base)+1 {
		t.Fatalf("inner gotMsgs=%d want %d", len(inner.gotMsgs), len(base)+1)
	}
	last := inner.gotMsgs[len(inner.gotMsgs)-1]
	want := "<system-reminder>\n" + presentReminderGolden(t, state.ProjectTypeCoding) + "\n</system-reminder>"
	if last.Role != llm.RoleUser || !last.IsMeta || llm.TextContent(last.Parts...) != want {
		t.Fatalf("reminder mismatch:\n got=%q\nwant=%q", llm.TextContent(last.Parts...), want)
	}
	if len(f.msgs) != len(base) || f.msgs[0].Role != base[0].Role || llm.TextContent(f.msgs[1].Parts...) != llm.TextContent(base[1].Parts...) {
		t.Fatalf("caller's slice mutated")
	}
	adopted := sink.take()
	if len(adopted) != 1 || adopted[0].insertAt != len(base) || !planReminderMessagesEqual(adopted[0].message, last) {
		t.Fatalf("adoptions=%+v want one identical message at %d", adopted, len(base))
	}
}

func TestPresentReminderCapsPathsAtEight(t *testing.T) {
	nine := []string{"m1.md", "m2.md", "m3.md", "m4.md", "m5.md", "m6.md", "m7.md", "m8.md", "m9.md"}
	got := presentFilesReminderText(state.ProjectTypeCoding, nine)
	wantPrefix := presentFilesReminderMarker + ": this turn you wrote or changed m1.md, m2.md, m3.md, m4.md, m5.md, m6.md, m7.md, m8.md and 1 more;"
	if !strings.HasPrefix(got, wantPrefix) {
		t.Fatalf("cap prefix mismatch:\n got=%q\nwant prefix=%q", got, wantPrefix)
	}
	if strings.Contains(got, "m9.md") {
		t.Fatalf("9th path leaked: %q", got)
	}
}

func TestPresentReminderStaysSilentOnTheFirstRequestOfATurn(t *testing.T) {
	f := newPresentReminderFixture(t)
	f.addRow(t, presentReminderGoldenPaths[0], f.runID, 0, false)
	f.msgs = []llm.Message{llm.UserMessage(llm.Text("查一下"))}
	w := wrapPresentFilesReminderLLM(f.inner, f.store, state.ProjectTypeOffice)
	if _, err := w.Execute(f.ctxWith(f.runID, nil), f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != 1 {
		t.Fatalf("first request of turn got %d messages, want 1", len(f.inner.gotMsgs))
	}
}

func TestPresentReminderStaysSilentWhenTheTurnAlreadyPresented(t *testing.T) {
	f := newPresentReminderFixture(t)
	f.addRow(t, presentReminderGoldenPaths[0], f.runID, 0, false)
	f.msgs = append(f.msgs,
		llm.AssistantMessage(nil, llm.ToolCall{ID: "pf1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: tool.PresentFilesToolName, Arguments: `{"files":[]}`}}),
		llm.ToolResultMessage("pf1", llm.Text("presented")),
	)
	w := wrapPresentFilesReminderLLM(f.inner, f.store, state.ProjectTypeCoding)
	if _, err := w.Execute(f.ctxWith(f.runID, nil), f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != len(f.msgs) {
		t.Fatalf("already-presented gotMsgs=%d want %d", len(f.inner.gotMsgs), len(f.msgs))
	}
}

func TestPresentReminderStaysSilentWithoutWrites(t *testing.T) {
	f := newPresentReminderFixture(t)
	w := wrapPresentFilesReminderLLM(f.inner, f.store, state.ProjectTypeCoding)
	if _, err := w.Execute(f.ctxWith(f.runID, nil), f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != len(f.msgs) {
		t.Fatalf("empty ledger gotMsgs=%d want %d", len(f.inner.gotMsgs), len(f.msgs))
	}
}

func TestPresentReminderFiresOncePerTurn(t *testing.T) {
	f := newPresentReminderFixture(t)
	f.addRow(t, presentReminderGoldenPaths[0], f.runID, 0, false)
	f.msgs = append(f.msgs, planReminderMessage(presentFilesReminderText(state.ProjectTypeCoding, []string{presentReminderGoldenPaths[0]})))
	w := wrapPresentFilesReminderLLM(f.inner, f.store, state.ProjectTypeCoding)
	if _, err := w.Execute(f.ctxWith(f.runID, nil), f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != len(f.msgs) {
		t.Fatalf("marker already in turn gotMsgs=%d want %d", len(f.inner.gotMsgs), len(f.msgs))
	}
}

func TestPresentReminderSkipsWhenTheToolIsNotOffered(t *testing.T) {
	f := newPresentReminderFixture(t)
	f.addRow(t, presentReminderGoldenPaths[0], f.runID, 0, false)
	w := wrapPresentFilesReminderLLM(f.inner, f.store, state.ProjectTypeCoding)
	if _, err := w.Execute(f.ctxWith(f.runID, nil), f.msgs, nil); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != len(f.msgs) {
		t.Fatalf("nil tools gotMsgs=%d want %d", len(f.inner.gotMsgs), len(f.msgs))
	}
	f.inner.gotMsgs = nil
	readTool, err := llm.NewRawTool("read_file", "read", map[string]any{"type": "object"}, func(context.Context, string) (any, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Execute(f.ctxWith(f.runID, nil), f.msgs, []*llm.Tool{readTool}); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != len(f.msgs) {
		t.Fatalf("other tool gotMsgs=%d want %d", len(f.inner.gotMsgs), len(f.msgs))
	}
}

func TestPresentReminderNoRunIDNoReminder(t *testing.T) {
	f := newPresentReminderFixture(t)
	f.addRow(t, presentReminderGoldenPaths[0], f.runID, 0, false)
	w := wrapPresentFilesReminderLLM(f.inner, f.store, state.ProjectTypeCoding)
	noRun := llm.WithAgentSessionID(context.Background(), f.sid)
	if _, err := w.Execute(noRun, f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != len(f.msgs) {
		t.Fatalf("no run id gotMsgs=%d want %d", len(f.inner.gotMsgs), len(f.msgs))
	}
	f.inner.gotMsgs = nil
	noSid := tool.WithRunID(context.Background(), f.runID)
	if _, err := w.Execute(noSid, f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != len(f.msgs) {
		t.Fatalf("no sid gotMsgs=%d want %d", len(f.inner.gotMsgs), len(f.msgs))
	}
}

func TestPresentReminderIgnoresPreviousTurns(t *testing.T) {
	f := newPresentReminderFixture(t)
	r, err := (&state.RunStore{DB: f.store.DB()}).GetRun(context.Background(), f.runID)
	if err != nil || r == nil {
		t.Fatalf("GetRun: %v", err)
	}
	f.addRow(t, "/work/old.md", "other-run", (r.CreatedAt-60)*1000, false)
	w := wrapPresentFilesReminderLLM(f.inner, f.store, state.ProjectTypeCoding)
	if _, err := w.Execute(f.ctxWith(f.runID, nil), f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != len(f.msgs) {
		t.Fatalf("old ledger row leaked: gotMsgs=%d want %d", len(f.inner.gotMsgs), len(f.msgs))
	}
	f.inner.gotMsgs = nil
	f.addRow(t, presentReminderGoldenPaths[0], f.runID, 0, false)
	if _, err := w.Execute(f.ctxWith(f.runID, nil), f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != len(f.msgs)+1 {
		t.Fatalf("control row did not fire: gotMsgs=%d want %d", len(f.inner.gotMsgs), len(f.msgs)+1)
	}
}

func TestPresentReminderExcludesDeletedFiles(t *testing.T) {
	f := newPresentReminderFixture(t)
	f.addRow(t, "/work/deleted.md", f.runID, 0, true)
	w := wrapPresentFilesReminderLLM(f.inner, f.store, state.ProjectTypeCoding)
	if _, err := w.Execute(f.ctxWith(f.runID, nil), f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != len(f.msgs) {
		t.Fatalf("only deleted row fired: gotMsgs=%d want %d", len(f.inner.gotMsgs), len(f.msgs))
	}
	f.inner.gotMsgs = nil
	f.addRow(t, presentReminderGoldenPaths[0], f.runID, 0, false)
	if _, err := w.Execute(f.ctxWith(f.runID, nil), f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	body := llm.TextContent(f.inner.gotMsgs[len(f.inner.gotMsgs)-1].Parts...)
	if !strings.Contains(body, presentReminderGoldenPaths[0]) || strings.Contains(body, "/work/deleted.md") {
		t.Fatalf("deleted filtering body=%q", body)
	}
}

func TestPresentReminderIdentityWithoutStore(t *testing.T) {
	inner := &lspRecordingLLM{}
	f := newPresentReminderFixture(t)
	if got := wrapPresentFilesReminderLLM(inner, nil, state.ProjectTypeCoding); got != inner {
		t.Fatalf("nil sessions wrapper = %T, want original inner", got)
	}
	if got := wrapPresentFilesReminderLLM(nil, f.store, state.ProjectTypeCoding); got != nil {
		t.Fatalf("nil inner wrapper = %T, want nil", got)
	}
}

func TestPresentReminderCopyGoldenPerProjectType(t *testing.T) {
	for _, pt := range []string{state.ProjectTypeCoding, state.ProjectTypeOffice} {
		got := presentFilesReminderText(pt, presentReminderGoldenPaths)
		want := presentReminderGolden(t, pt)
		if got != want {
			t.Fatalf("golden mismatch for %s:\n got=%q\nwant=%q", pt, got, want)
		}
	}
}

func TestPresentReminderSilentAfterMidTurnCompaction(t *testing.T) {
	for _, scenario := range []string{"after_reminder", "after_presented"} {
		f := newPresentReminderFixture(t)
		f.addRow(t, presentReminderGoldenPaths[0], f.runID, 0, false)
		w := wrapPresentFilesReminderLLM(f.inner, f.store, state.ProjectTypeCoding)
		before := append([]llm.Message(nil), f.msgs...)
		if scenario == "after_presented" {
			before = append(before,
				llm.AssistantMessage(nil, llm.ToolCall{ID: "pf1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: tool.PresentFilesToolName, Arguments: `{"files":[]}`}}),
				llm.ToolResultMessage("pf1", llm.Text("presented")),
			)
		}
		if _, err := w.Execute(f.ctxWith(f.runID, nil), before, f.tools); err != nil {
			t.Fatal(err)
		}
		if scenario == "after_reminder" && len(f.inner.gotMsgs) != len(before)+1 {
			t.Fatalf("precondition: first request should remind, got %d", len(f.inner.gotMsgs))
		}
		if scenario == "after_presented" && len(f.inner.gotMsgs) != len(before) {
			t.Fatalf("precondition: presented request should be silent, got %d", len(f.inner.gotMsgs))
		}
		summaryMsg := llm.UserMessage(llm.Text(state.CompactSummaryPrefix + "\nEarlier writes summarized."))
		if !state.IsCompactSummaryMessage(summaryMsg) {
			t.Fatalf("summary must satisfy IsCompactSummaryMessage")
		}
		compacted := []llm.Message{
			summaryMsg,
			llm.AssistantMessage(nil, llm.ToolCall{ID: "r2", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"b.md"}`}}),
			llm.ToolResultMessage("r2", llm.Text("read")),
		}
		if len(currentTurnMessages(compacted)) == 0 {
			t.Fatalf("precondition: compacted tail turn must be non-empty")
		}
		f.inner.gotMsgs = nil
		sink2 := &reminderAdoptionSink{}
		if _, err := w.Execute(f.ctxWith(f.runID, sink2), compacted, f.tools); err != nil {
			t.Fatal(err)
		}
		if len(f.inner.gotMsgs) != len(compacted) || len(sink2.take()) != 0 {
			t.Fatalf("scenario %s: compaction re-fired reminder (gotMsgs=%d want %d)", scenario, len(f.inner.gotMsgs), len(compacted))
		}
	}
}

func TestPresentReminderNewRunAfterPresentedTurnStillReminds(t *testing.T) {
	f := newPresentReminderFixture(t)
	runs := &state.RunStore{DB: f.store.DB()}
	w := wrapPresentFilesReminderLLM(f.inner, f.store, state.ProjectTypeCoding)
	// Turn 1 (run 1): the model presented; the conversation history keeps
	// that call forever.
	first := append(append([]llm.Message(nil), f.msgs...),
		llm.AssistantMessage(nil, llm.ToolCall{ID: "pf1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: tool.PresentFilesToolName, Arguments: `{"files":[]}`}}),
		llm.ToolResultMessage("pf1", llm.Text("presented")),
	)
	if _, err := w.Execute(f.ctxWith(f.runID, nil), first, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != len(first) {
		t.Fatalf("turn 1 must be silent: got %d", len(f.inner.gotMsgs))
	}
	if err := runs.SetStatus(context.Background(), f.runID, state.RunStatusDone); err != nil {
		t.Fatal(err)
	}
	// Turn 2 is a new run in the same conversation and the same wrapper
	// instance: new writes, nothing presented in this turn -> remind again.
	secondRun, err := runs.CreateRun(context.Background(), f.sid, "再做一个")
	if err != nil {
		t.Fatal(err)
	}
	f.addRow(t, presentReminderGoldenPaths[0], secondRun.ID, 0, false)
	second := append(append([]llm.Message(nil), first...),
		llm.UserMessage(llm.Text("再做一个")),
		llm.AssistantMessage(nil, llm.ToolCall{ID: "c2", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "write_file", Arguments: `{"file_path":"/work/report.md","content":"y"}`}}),
		llm.ToolResultMessage("c2", llm.Text("wrote")),
	)
	f.inner.gotMsgs = nil
	sink := &reminderAdoptionSink{}
	if _, err := w.Execute(f.ctxWith(secondRun.ID, sink), second, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != len(second)+1 || len(sink.take()) != 1 {
		t.Fatalf("a new run after a presented turn must be reminded again: gotMsgs=%d want %d", len(f.inner.gotMsgs), len(second)+1)
	}
}

// presentReminderRespondingLLM answers every request with a present_files tool
// call, the way a model that delivers in its response does.
type presentReminderRespondingLLM struct{ lspRecordingLLM }

func (m *presentReminderRespondingLLM) Execute(ctx context.Context, msgs []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	m.lspRecordingLLM.Execute(ctx, msgs, tools)
	return &llm.Result{Message: &llm.Message{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{
		ID: "pf9", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: tool.PresentFilesToolName, Arguments: `{"files":[]}`},
	}}}}, nil
}

// TestPresentReminderPresentedInResponseThenCompactionStaysSilent: the model's
// present_files call arrives in the RESPONSE, then it writes a file, and
// compaction folds the call into the summary before the next request. Only the
// response-side record can keep that request from saying "you have not called".
func TestPresentReminderPresentedInResponseThenCompactionStaysSilent(t *testing.T) {
	f := newPresentReminderFixture(t)
	inner := &presentReminderRespondingLLM{}
	w := wrapPresentFilesReminderLLM(inner, f.store, state.ProjectTypeCoding)
	if _, err := w.Execute(f.ctxWith(f.runID, nil), f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(inner.gotMsgs) != len(f.msgs) {
		t.Fatalf("precondition: first request must carry no reminder, got %d", len(inner.gotMsgs))
	}
	f.addRow(t, presentReminderGoldenPaths[0], f.runID, 0, false)
	inner.gotMsgs = nil
	compacted := []llm.Message{
		llm.UserMessage(llm.Text(state.CompactSummaryPrefix + "\nEarlier: presented files, then continued.")),
		llm.AssistantMessage(nil, llm.ToolCall{ID: "r3", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"b.md"}`}}),
		llm.ToolResultMessage("r3", llm.Text("read")),
	}
	if _, err := w.Execute(f.ctxWith(f.runID, nil), compacted, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(inner.gotMsgs) != len(compacted) {
		t.Fatalf("response-side present_files lost across compaction: gotMsgs=%d want %d", len(inner.gotMsgs), len(compacted))
	}
}

// TestPresentReminderListsAPathOnce: write_file then edit_file leaves two
// ledger rows for one path; the reminder lists it once.
func TestPresentReminderListsAPathOnce(t *testing.T) {
	f := newPresentReminderFixture(t)
	f.addRow(t, presentReminderGoldenPaths[0], f.runID, 0, false)
	f.addRow(t, presentReminderGoldenPaths[0], f.runID, 0, false)
	f.addRow(t, presentReminderGoldenPaths[1], f.runID, 0, false)
	w := wrapPresentFilesReminderLLM(f.inner, f.store, state.ProjectTypeCoding)
	if _, err := w.Execute(f.ctxWith(f.runID, nil), f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	body := llm.TextContent(f.inner.gotMsgs[len(f.inner.gotMsgs)-1].Parts...)
	if n := strings.Count(body, presentReminderGoldenPaths[0]); n != 1 {
		t.Fatalf("path listed %d times: %q", n, body)
	}
}

func TestPresentReminderRetriesAfterFailedCall(t *testing.T) {
	f := newPresentReminderFixture(t)
	f.addRow(t, presentReminderGoldenPaths[0], f.runID, 0, false)
	w := wrapPresentFilesReminderLLM(f.inner, f.store, state.ProjectTypeCoding)
	f.inner.err = errors.New("provider unavailable")
	if _, err := w.Execute(f.ctxWith(f.runID, nil), f.msgs, f.tools); err == nil {
		t.Fatal("expected inner error")
	}
	if len(f.inner.gotMsgs) != len(f.msgs)+1 {
		t.Fatalf("failed attempt still sent reminder to inner: got %d", len(f.inner.gotMsgs))
	}
	f.inner.err = nil
	f.inner.gotMsgs = nil
	sink := &reminderAdoptionSink{}
	if _, err := w.Execute(f.ctxWith(f.runID, sink), f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != len(f.msgs)+1 || len(sink.take()) != 1 {
		t.Fatalf("retry after failed call did not re-offer reminder: gotMsgs=%d", len(f.inner.gotMsgs))
	}
}
```
<!-- END FILE pkg/run/present_reminder_test.go -->

**Verify**（Commands 块 C 原样）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export FOREBRAIN_HOME="$(mktemp -d)"
export CGO_ENABLED=1
go test -tags fts5 ./pkg/run -run '^TestPresentReminder' -count=1 -v 2>&1 | tee /tmp/p603-focus.log | grep -E '^(--- FAIL|ok|FAIL)'
echo "PASS=$(grep -c '^--- PASS: ' /tmp/p603-focus.log) FAIL=$(grep -c '^--- FAIL: ' /tmp/p603-focus.log) NOTESTS=$(grep -c 'no tests to run' /tmp/p603-focus.log)"
grep -c '^func TestPresentReminder' pkg/run/present_reminder_test.go   # → 17
```

期望末尾 `PASS=17 FAIL=0 NOTESTS=0`。这 17 个里钉住本计划承重行为的是：
- `TestPresentReminderAppendedAtTheAnswerRequest`：正文与 **golden 文件**逐字节相等（不是拿被测函数的输出和自己比）、调用方切片未被改、`sink.take()` 恰一条且 `insertAt == len(msgs)`。
- `TestPresentReminderCopyGoldenPerProjectType`：coding/office 两份文案各自等于 golden；golden 是手写的（office 含 `never helper scripts`、coding 含 `another session is working in the same directory`）。
- `TestPresentReminderSilentAfterMidTurnCompaction`：同一包装器、同一 run、同一台账，压缩摘要（`state.CompactSummaryPrefix`，`IsCompactSummaryMessage` 为真）之后的请求**原样**送给内层、零采纳——「已提醒过」与「已交付过」两个场景都覆盖。
- `TestPresentReminderRetriesAfterFailedCall`：内层失败的调用不记「已提醒」，重试仍会带上提醒。
- `TestPresentReminderPresentedInResponseThenCompactionStaysSilent`：模型的 `present_files` 调用出现在**响应**里（不是请求历史里），随后写文件、压缩把调用折进摘要——只有响应侧记录能让下一条请求不说「you have not called」（内层用一个每次都回 `present_files` 调用的 fake）。
- `TestPresentReminderListsAPathOnce`：同一路径两条台账行（`write_file` 后 `edit_file` 是常态）在提醒里只列一次。
- `TestPresentReminderNewRunAfterPresentedTurnStillReminds`：同一包装器实例、同一会话，上一回合（另一个 run）已 `present_files`、历史里留着那次调用；新 run 有新写入且本回合未交付 → 必须再次提醒。它钉住「`presented` 的历史扫描只看**当前回合**」——若扫全量历史，模型第一次交付之后每个回合都会被静默。

### Step 5: 回归（Commands 块 D、块 E）

块 D → `PASS=17`；块 E → `./pkg/run ./pkg/tool ./pkg/architecture` 三行 `ok`。

### Step 6: 真机验收（有真实凭据时做；没有则如实上报未做）

在**真实 `~/.forebrain` home + 真实模型**下（owner 2026-12-21：真机验证必须用真实 home）：

1. office 或 coding 项目会话里发一条要产出一个文件的请求。期望：本回合台账有该文件、模型尚未 `present_files` 时，`~/.forebrain/logs/debug.log*` 的 `for_request:` 行里出现 `<system-reminder>` + 对应类型 golden 的正文 + `</system-reminder>`；轮末交付物组里有带标题/描述的卡片。
2. 让模型在同一轮里先 `present_files` 再继续调用工具：之后每一条请求里**不再**出现该 marker。
3. 同一会话再发一条要产出新文件的请求（第二回合）：仍须出现该 marker（上一回合的 `present_files` 不得让本回合静默）。
4. 触发一次上下文压缩后继续同一轮：至多再出现 0 条，不得出现「you have not called `present_files`」。
5. batch 项目会话（若有）：**不**出现该 marker（batch 不写台账，提醒不触发；交付仍由 `outputs/` 扫描兜底）。

环境没有可用凭据 → 报告里明写「未跑，原因：…」，不要伪造。

## Test plan

- Step 4 的 17 个顶层测试：追加形状与采纳位置、8 条上限、回合首请求静默、已交付静默、台账空静默、marker 已在静默、工具表缺工具静默、无 run id / 无会话 id 静默、旧行被 SQL 排除＋对照触发、被删行过滤、nil store 恒等、coding/office golden、压缩后静默（两场景）、失败后重试、已交付回合之后的新 run 仍提醒、响应里交付后压缩仍静默、同路径只列一次。
- 回归：`./pkg/tool -run '^TestPresentFiles'`（17）＋ `./pkg/run ./pkg/tool ./pkg/architecture` 全量。
- 反证（评审已做，执行器不必重做）：把「`err == nil` 才记」改成恒记 → `RetriesAfterFailedCall` 红；删掉 per-run 标记检查 → `SilentAfterMidTurnCompaction` 红；改一个文案词 → golden 用例红；把 `", "` 拼接改成 `"; "` → 追加用例红；把 `presented` 的历史扫描改回全量 `msgs` → `NewRunAfterPresentedTurnStillReminds` 红；把响应侧 `presented` 判定关掉 → `PresentedInResponseThenCompactionStaysSilent` 红；删掉路径去重 → `ListsAPathOnce` 红。

## Done criteria

- [ ] 块 A 无输出；块 B exit 0。
- [ ] 块 C → `PASS=17 FAIL=0 NOTESTS=0`，且 `grep -c '^func TestPresentReminder' pkg/run/present_reminder_test.go` → 17。
- [ ] 块 D → `PASS=17`；块 E → 三包 `ok`。
- [ ] `grep -c 'wrapPresentFilesReminderLLM' pkg/run/runner.go` → 1；`grep -c '^const PresentFilesToolName = presentFilesToolName$' pkg/tool/artifacts.go` → 1；`grep -c '^func currentTurnMessages(' pkg/run/citation_reminder.go` → 1（复用 602 的，没写第二个）。
- [ ] `git status --porcelain -- pkg/tool/artifacts.go pkg/run/present_reminder.go pkg/run/present_reminder_test.go pkg/run/runner.go pkg/run/testdata` 恰好 6 行：` M pkg/tool/artifacts.go`、` M pkg/run/runner.go`、`?? pkg/run/present_reminder.go`、`?? pkg/run/present_reminder_test.go`、`?? pkg/run/testdata/present_files_reminder_coding.golden`、`?? pkg/run/testdata/present_files_reminder_office.golden`。
- [ ] 不得触碰清单为零改动：在从 HEAD 切出的 worktree 里 `git diff --name-only HEAD -- pkg/turn pkg/state pkg/tool/registry.go pkg/tool/testdata pkg/run/citation_reminder.go pkg/run/config.go pkg/run/orchestration_llm.go pkg/architecture/testdata/graph.json` → 无输出；非空 → STOP（worktree 里没有别人的未提交改动，非空只可能是本计划改的）。本计划不支持在共享主检出里执行。
- [ ] Step 6 真机验收：报告里明写「已跑，证据 …」或「未跑，原因：…」。
- [ ] `plans/README.md` 本计划行状态更新。

## STOP conditions

- Step 0 任一锚点与期望不符（尤其：`wrapPresentFilesReminderLLM` 或 `TestPresentReminder*` 已存在——有人做过；或复用件签名变了）。
- 前置块输出 `PREREQ_MISSING`，或 `plans/README.md` 里没有本计划的索引行。
- 需要改 `pkg/turn/deliverables.go`、`pkg/state/**`、`pkg/run/citation_reminder.go`、`pkg/run/config.go`、`pkg/run/orchestration_llm.go`，或 `pkg/tool/artifacts.go` 里 `present_files` 的 handler/描述/`PrimaryOnlyToolName` 才能实现。
- `pkg/architecture` 变红（fan-out、分层、文件名、测试文件对应）——停止并报告，不要抬预算、不要加 import 例外。
- 测试证明提醒会破坏既有提醒的采纳顺序/去重，或同一请求里出现两条提醒。
- 同一验证在修正一次后第二次仍失败：停止并上报两次输出。全量回归失败点不在 Scope 文件里（可能是别的会话的改动或上面点名的两条计时用例）：原样上报，不修、不回退、不绕过。

## Maintenance notes

- **成本**：`turn` 非空且工具表含 `present_files` 时每个请求多一次 `FileChangesForRunTree`（按 session 索引）；本 run 已提醒或已交付后，在读库之前就早退。内存：每个包装器实例一张 ≤512 项的 run 表（runID + 两个布尔），FIFO 淘汰，照 `peerAwarenessRuns`。随对话保留的只有那条 IsMeta 消息（与另外五种提醒同价）。
- **稳健性**：台账读失败 → 不提、不报错、不阻断请求；内层调用失败 → 不记「已提醒」，重试仍带；不新增 goroutine、文件句柄或无界等待。
- **已知边界（如实）**：① per-run 状态只在包装器实例内——跨进程重启、或压缩后会话链被重建（例如会话模型切换）会丢标记；此时若 marker 与 `present_files` 调用都已折进摘要，可能再提一次。② 先 `present_files` 后又写文件：同一 run 不再提（owner 决策 3，coding 由轮末补漏兜 `file_tool`）。③ 提醒看到的是台账路径，同根并发会话经 shell 窗口串入的路径也在其中（604 不改台账）；coding 文案已写明「another session is working in the same directory, present only what this conversation itself produced」，office 文案写明「不是所有路径都是交付物」。④ `present_files` 调用失败也算「已调用」而静默（与 602 对引用工具的处理一致）。⑤ batch 与无项目根目录的会话不写台账，提醒不触发（owner 2026-12-28 裁定：不在覆盖范围；batch 由 `outputs/` 扫描兜底）；这类会话的 `reminded` 永不置位，所以整个 run 每个请求仍付一次结果为空的 `FileChangesForRunTree`（按 session 索引，成本可忽略）。⑥ FIFO 淘汰（`reminderRunCacheCap`）没有单测，先例 `peerAwarenessRuns` 同样没有——「内存表有界」目前只靠读码。
- **跨平台**：文案与逻辑不含路径处理；台账路径原样透传。
- **reviewer 要看**：`reminded` 只在 `err == nil` 后记；`presented` 的两个来源（**当前回合**的请求历史扫描 + 响应 ToolCalls；不扫更早回合，它们的调用属于别的 run）；两份 golden 与 `artifacts.go:57-58` 的集合规则一致；`ConversationSessionIDFromContext` 与 `stampFileChange` 同键。
- 回滚＝回退本提交；无数据迁移。

## 评审记录

- **本轮（2026-12-28，`review-plan plans/603 + 604`，基线 `7d193fea`，只读主树源码；全部实证在 `/private/tmp/fb-rv-603604` 的一次性克隆里）**：原稿（qkey/qwen4-max 两轮 APPROVE）按修订后的 Step 1/2/4 在克隆里落成生产代码＋10 个用例，**10/10 PASS**，`./pkg/run` 全量 ok、`./pkg/architecture` ok——骨架成立；但独立反例测试证明两类行为/契约缺陷，另有若干必红判据：
  - P603-01 **MAJOR（已修）**：压缩后同一 run 二次提醒，并对**已调用过** `present_files` 的模型写「you have not called `present_files` for them」（反例输出：`gotMsgs=4 want 3; adoptions=1`）；根因＝摘要是非 meta user 消息、构成 `isSessionTodoTaskTurn` 边界，`turn` 只剩尾巴，而触发源在库里。修法＝有界 per-run 状态（`reminded`/`presented`），`presented` 同时来自请求历史与响应 ToolCalls（评审自查：只看响应会漏——fake inner 只回空 assistant，模型发起的调用出现在下一请求历史里）。
  - P603-02 **MAJOR（已修）**：三类共用 coding 集合文案，office/batch 被要求「every file the turn created or modified」，与 `artifacts.go:58-59` 冲突；文案非逐字定稿、正例用被测函数输出自比自。修法＝`r.ProjectType()` 传入、按类型逐字文案＋手写 golden（门禁第 1 轮 G603-B1 后收窄为 coding/office 两份）。
  - P603-03 **MINOR（已修）**：Done 判据 `git diff --stat 7d193fea -- … pkg/tool … → 空` 与 Step 1 改 `pkg/tool/artifacts.go` 自相矛盾（照抄必红）。
  - P603-04 **MINOR（已修）**：Done 判据 `git status --porcelain -- pkg/run pkg/tool plans` 在当前树就有 `plans/604`、605+ 未跟踪文件与并行会话的 `pkg/run/*` 改动（实测 7+ 行）；改为精确到本计划文件的 7 行清单。
  - P603-05 **MINOR（已修）**：`grep -c "func currentTurnMessages" pkg/run/*.go → 1` 实际输出 83 行（多文件逐个计数）；改为单文件精确签名。
  - P603-06 **MINOR（已修）**：Commands 表之外所有 `go vet`/`go test` 行都不带 `PKG_CONFIG_PATH`，冷缓存实测 `Package 'pdfium' not found`、`exit=1`；且表格单元格吞 `|` 的风险——含 `|` 的命令全部移出表格、放进自带前导的代码块。
  - P603-07 **MINOR（已修）**：`-run 'PresentReminder'` 未锚定、无 PASS 计数；改为 `'^TestPresentReminder'` ＋ `PASS=17 FAIL=0 NOTESTS=0`。
  - P603-08 **MINOR（已修）**：台账键 `llm.AgentSessionIDFromContext` 与写入方 `stampFileChange` 的 `ConversationSessionIDFromContext` 不同名（主回合相等、子代理不等）；改用同一键。Step 6 真机验收原写 `(…)` 与文案「无括号」规则打架；改为对照 golden 正文。
  - P603-09 **MINOR（已修）**：计划与其 README 行在 `7d193fea` 均未提交，新 worktree 里不存在 → 状态行无从更新；加入显式前置 grep 与 STOP；并补 worktree 缺 gitignored 依赖的自举块（克隆实测缺它时 vet/test 失败）。
  - P603-10 **MAJOR（评审自审发现并修，门禁前）**：`presented` 的请求历史预扫原写的是全量 `msgs`——上一回合（另一个 run）的 `present_files` 调用会被算到当前 run 头上，模型第一次交付之后**每个回合都不再提醒**（反例：新 run 有新写入，`gotMsgs=8 want 9`）。修法＝只扫 `currentTurnMessages(msgs)`，并加 `TestPresentReminderNewRunAfterPresentedTurnStillReminds` 钉住（把扫描改回全量即红）。
  - 评审实测（最终版 v3，规格树 `s603` @`7d193fea`，另在 dev tip `3d6939ce` 的克隆上按本计划文件回放后逐字执行命令块 A–E）：A 无输出；B `go vet` 0；C `PASS=17 FAIL=0 NOTESTS=0`；D `PASS=17`；E `./pkg/run` ok（89.7s）、`./pkg/tool` ok（50.6s）、`./pkg/architecture` ok（8.8s）。此前三套件并行高负载时 `./pkg/tool` 曾红在 `TestStandaloneShellDiffBudgetOnManyFiles`（计时预算类，本计划对 `pkg/tool` 只加一个常量别名），未改基线同日全量 ok（95.0s）。7 项反证变异（恒记、删 per-run 标记、改文案词、改拼接、历史扫描改全量、关响应侧判定、删路径去重）全部被对应用例捕获。
- **独立冷读门禁 · 第 1 轮（2026-12-28，全新上下文 `plan` 评审者；克隆 `/private/tmp/cr603`，只读主树）**：**REVISE**，1 BLOCKER + 1 MAJOR + 4 MINOR，处置如下：
  - G603-B1 **BLOCKER（已修，owner 裁定 A）**：batch 与无项目根目录的会话不写台账（`savepointEnabled` → `SavepointScopeSupported` 对 batch 恒假，`rewind.go:196`；`TestFileToolLedgerSkipsNonGated` 钉住；评审用真实 `write_file` → 台账 → 包装器对四种会话实跑：coding/office 有行且提醒，batch/rootless 零行不提醒），batch 文案在生产里不可达，原 Step 6.4 真机不可能通过。owner 裁定 603 只覆盖 coding+office：删 batch 分支与 golden，Owner decisions / Maintenance ⑤ / Step 6.5 同步。
  - G603-M1 **MAJOR（已修）**：`presented` 的「响应 ToolCalls」来源零测试覆盖（把判定关掉 15/15 仍绿）。加 `TestPresentReminderPresentedInResponseThenCompactionStaysSilent`（评审给出并验证；作者复验：关掉判定 → `gotMsgs=4 want 3` 红）。
  - G603-m1 **MINOR（已修）**：路径去重零覆盖；加 `TestPresentReminderListsAPathOnce`（删去重 → 红）。
  - G603-m2 **MINOR（已修，604 同步）**：Done 的「不得触碰」`git diff --name-only 7d193fea …` 在 dev 前进后（`3d6939ce` 已含 `pkg/state/runrt.go` 等）对干净 worktree 也非空；改为 `git diff --name-only HEAD` 且非空即 STOP，删掉「目录折叠」一句。
  - G603-m3 **MINOR（已修）**：真机验收加「同一会话第二回合仍提醒」。
  - G603-m4 **MINOR（已记）**：FIFO 淘汰无单测（先例同样没有）→ Maintenance ⑥ 如实写明。
  - 评审同时独立复现了作者自审的 P603-10（旧版 `gotMsgs=7 want 8`）并确认新版修复成立；其余事实主张（压缩摘要边界、`summaryChain` 分叉、`adoptReminders` 去重、缓存先例、子代理不可见、会话键、`FileChangesForRunTree` 谓词、golden 与工具描述一致、无模型/厂商名）逐条核实为真。事故记录：评审者一条命令误把自己的 16:40 快照拷回主树计划文件（902 行旧版），随后被作者 16:51 的重写覆盖，作者对照生成缓冲核对无 hunk 丢失；此后评审者未再写主树。
- **独立冷读门禁 · 第 2 轮（闭环复核，同一评审者，克隆 `/Volumes/ORICO/cr603-r2` @`3d6939ce`，只读主树）**：**APPROVE**——G603-B1/M1/m1–m4 逐条 CLOSED：batch 分支与 golden 已删（Step 3 Verify 实测 2）、三级证据（`savepointEnabled` → `SavepointScopeSupported` → `TestFileToolLedgerSkipsNonGated`）核实；两条新用例各自只被自己的突变打红；m2 的命令在从 `3d6939ce` 切出的干净克隆里为 0 行（同路径对 `7d193fea` 仍 3 行）。评审实跑：回放 6 块（每个 find 恰 1 处，`git status` 恰 6 行）；Step 0 11 条在 `3d6939ce` 全部相符；块 A 无输出；块 B exit 0；块 C `PASS=17 FAIL=0 NOTESTS=0`；块 D `PASS=17`；块 E `./pkg/run` ok（91.9s）、`./pkg/tool` ok（84.6s）、`./pkg/architecture` ok（14.8s）；7 项突变全部被捕获、恢复后 `cmp` 一致。余 3 条不阻塞的文案项已回填本版：N1「office/batch 文案」→「office 文案」；N2 Maintenance ⑤ 补「batch/无根会话每请求仍付一次空台账查询」；N3 头部 `Review rounds` 置 2、结论 APPROVE。执行前置提醒：计划与索引行在 `3d6939ce` 仍未提交，派发前须提交或拷入（Git workflow 已写 STOP）。

## 执行记录（2026-12-28）

- **评审**：reviewer 亲跑 worktree 复验 → **APPROVE**（6 个提交文件与计划被测树逐字节相同；gofmt 净、`go vet` 0；块 C `PASS=17 FAIL=0 NOTESTS=0`、块 D `PASS=17`；块 E `./pkg/run` ok（77.0s）、`./pkg/tool` ok（44.8s）、`./pkg/architecture` ok（6.5s）；Done 各 grep 计数 1/1/1；无清单外文件）。
- **执行者**：`qoqo/DeepSeek-Flash@max`，worktree `.worktrees/603-present-files-reminder`（分支同名，基线 `3d6939ce`）；提交 `97c0449f`（`fix(run): remind the model to present deliverables before the reply`，6 文件 +671，`Executed-by: qoqo/DeepSeek-Flash@max` + DCO）；偏差：无（README 由 reviewer 豁免更新）。
- **收口**：`git merge --ff-only` 落 dev `97c0449f`（未 push）；worktree 与同名分支已删；README 本行状态更新（留工作区未提交）。合并后连同 604 一起在主检出复跑五包全量 ok。
- **未跑**：Step 6 真机验收（执行期不干扰真实 `~/.forebrain` 的并行会话；留待 owner 在真实 home 按 Step 6 五条验收，尤其第 3 条「同一会话第二回合仍提醒」与第 5 条 batch 不出现）。
