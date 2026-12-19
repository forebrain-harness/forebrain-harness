# Plan 535: 把 35,151 行 TUI 测试拆成共享夹具与 16 个域文件，测试集合逐项不变

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**: planned-at 基线仍是
> `1cec849d1a090429140ddbbfad421dbda2182030`，但开工必须在 526 已 DONE、合入 dev 之后。
> 先运行完整 WIP/目标门：输出必须为空，helpers 与 16 个域目标必须尚不存在；
> `main_test.go` 只有作为**已合并 526 的干净 tracked 文件**才允许已存在，否则也不得覆盖。
>
> ```bash
> export PLAN_TMP="${PLAN_TMP:-$(mktemp -d)}"
> git status --porcelain -- pkg/tui/chat_session_test.go pkg/tui/main_test.go pkg/tui/chat_session_helpers_test.go pkg/tui/chat_session_{approval,slash,approval_overlay,characterization,rendering,plan_review,logging_mcp,mention_steer,setup,question_overlay,queue_selector,renderer,tool_render,composer_state,viewport,runtime}_test.go
> for path in pkg/tui/chat_session_helpers_test.go pkg/tui/chat_session_{approval,slash,approval_overlay,characterization,rendering,plan_review,logging_mcp,mention_steer,setup,question_overlay,queue_selector,renderer,tool_render,composer_state,viewport,runtime}_test.go; do
>   test ! -e "$path" || { echo "target already exists: $path"; exit 1; }
> done
> if test -e pkg/tui/main_test.go; then git ls-files --error-unmatch pkg/tui/main_test.go >/dev/null; fi
> ```
>
> 再跑 `git ls-files --error-unmatch pkg/tui/chat_session_test.go` 和
> `git diff --stat 1cec849d1a090429140ddbbfad421dbda2182030 -- pkg/tui/chat_session_test.go pkg/tui/main_test.go`。
> 526 新增 `TestMainPinsThrowawayHome`，所以开工计数必须采用其后树木，而不是原始基线计数。
> 用原文件＋可能存在的 `main_test.go` 合并核对，避免入口所在文件不同造成假漂移：
>
> ```bash
> {
>   cat pkg/tui/chat_session_test.go
>   if test -f pkg/tui/main_test.go; then cat pkg/tui/main_test.go; fi
> } > "$PLAN_TMP/tui-526-declarations.before"
> grep -c '^func ' "$PLAN_TMP/tui-526-declarations.before"                         # 526 后开工期望 1181
> grep -c '^func Test' "$PLAN_TMP/tui-526-declarations.before"                     # 526 后开工期望 952（含 TestMain）
> grep -c '^func Benchmark' "$PLAN_TMP/tui-526-declarations.before"                # 1
> grep -R '^func TestMain(m \*testing.M)' pkg/tui/*_test.go | wc -l                # 1
> grep -R '^func TestMainPinsThrowawayHome' pkg/tui/*_test.go | wc -l              # 1
> grep -c '^func newCharacterizationSession(t \*testing.T, client llm.LLM) \*ChatSession {' pkg/tui/chat_session_test.go # 1
> grep -c '^func stripANSI(s string) string {' pkg/tui/chat_session_test.go                        # 1
> grep -c '^type sessionEnv struct {' pkg/tui/chat_session_test.go                                 # 1
> ```
>
> 计数或 helper 锚不符即 STOP。`git diff --stat` 非空时重读 Current state；526 对
> `TestMain` 的隔离改动及新增 `TestMainPinsThrowawayHome` 是预期差异，不得用原始基线覆盖。

## Status

- **Priority**: P3
- **Effort**: L（526 后 951 个普通顶层测试、36 个跨文件 helper 函数、8 个共享 fixture 类型，16 个域文件）
- **Risk**: MED（纯测试内移动，但全包共享 fixture 与唯一 `TestMain` 使漏移动、重复定义和测试漏跑容易静默发生）
- **Depends on**: `plans/526-tui-test-main-pins-forebrain-home.md`（先隔离全包 `FOREBRAIN_HOME`）
- **Category**: tech-debt / tests（F24）
- **Planned at**: commit `1cec849d`（dev），2026-12-18。所有行号、规模和摘录均指完整基线 `1cec849d1a090429140ddbbfad421dbda2182030`，不是未提交 WIP。

## Why this matters

`pkg/tui/chat_session_test.go` 在原始基线上是 35,151 行；526 合入后的开工树有 1,181 个函数声明，承载 951 个普通顶层测试、唯一 TestMain 和全包共享夹具。评审一个会话测试要跨越多域代码，其他测试文件又隐式依赖这里的 helper，使移动或重命名都可能造成大范围编译失败。拆分后共享夹具有唯一归属、测试按域定位，而迁移前后每个测试及 subtest 的名称和 pass/fail/skip 结果都由机器对比证明不变。

## Current state

### 规模修正与全包夹具中枢

基线实测：

- 原始 `1cec849d` 的 `pkg/tui/chat_session_test.go` 为 **35,151 行**；526 在其后新增 `TestMainPinsThrowawayHome`，所以本计划所有开工/完成判据统一使用 **1,181 个 `^func `、952 个 `^func Test`（含 TestMain）、951 个普通顶层测试**；另有 1 个 Benchmark；
- 不是只有“另外六个测试文件”使用这里：逐符号对基线所有 `pkg/tui/*_test.go` 对账，**36 个顶层 helper 函数被 21 个其他测试文件引用；8 个共享类型再加入两个 type-only 文件 `chat_slash_test.go` 与 `turn_lifecycle_test.go`，引用文件并集是 23 个（21＋2）**。这是当前证据，不沿用旧 F24 的 six-files 描述。

`newCharacterizationSession` 的 doc 在 `chat_session_test.go:6284-6289` 明说它按 production 方式接线、使用真实临时 SQLite store：

```go
// newCharacterizationSession builds a ChatSession wired the way production
// does (mirrors openProcessChatSession over a process.Environment), backed by a real
// temp SQLite store and a scripted LLM instead of a live provider. A nil
// client skips Runner.Load, for callers that need to set more Runner fields
// (e.g. ProjectRoot) before loading with their own SetLLMOverrideForTest call.
func newCharacterizationSession(t *testing.T, client llm.LLM) *ChatSession {
```

它不是只服务本文件：`pkg/tui/chat_surface_test.go:686`、`:758` 等多处直接调用。渲染 helper 也广泛共享，`chat_session_test.go:17734-17743`：

```go
var ansiPattern = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func stripANSI(s string) string {
	return ansiPattern.ReplaceAllString(s, "")
}

var allANSIPattern = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

func stripAllANSI(s string) string {
	return allANSIPattern.ReplaceAllString(s, "")
}
```

例如 `pkg/tui/reducer_test.go:948` 与 `pkg/tui/chat_surface_test.go:1249` 都调用 `stripANSI`；`pkg/tui/stderr_unix_test.go` 使用 `createTempLog`。这些调用方不需要修改，因为所有测试仍是 `package tui`。

### 必须提取的共享 fixture（完整清单）

下表行号是基线定义点。移动类型时必须连同其**全部 receiver methods** 一起移动，例如 `fakeSelector` 的 `Select`/`Input`/`Review` 等、`sessionEnv.session`；只为该 fixture 服务的私有辅助（如 `scriptedItem`、`sampleForm`）也随它移动。不得复制一份留在域文件中。

| 域 | 共享 helper 函数 | 共享 fixture 类型 |
|---|---|---|
| 通用/会话 | `quoteJSON@60`、`newTestActions@71`、`modelLabel@1888`、`waitFor@3601`、`createTempLog@12514`、`ptrInt@17828`、`testConfig@23265`、`ptrTo@30827`、`loadDocumentForTest@33566` | `sessionEnv@30700` |
| characterization/LLM | `newCharacterizationSession@6289`、`settleAsyncResumesOnCleanup@6435`、`captureCharacterization@6690`、`awaitResumedRun@6738`、`decideApproval@6790`、`newTestPNG@8383` | `sequencedLLM@6230`、`notifiedRecorder@6443`、`capturingLLM@8359` |
| approval/overlay/setup | `heldInput@3579`、`newFakeRawSelector@3922`、`runOverlayWithKeys@3948`、`withServiceDecisions@3965`、`editApprovalRequest@4680`、`exitPlanReviewRequest@11373`、`newTestOverlay@15359`、`twoQuestionForm@15392` | `scriptedApprovalSink@14400`、`fakeSelector@15102`、`backtrackSelector@30442` |
| render/input | `queuePreviewPlainLines@9590`、`deliveredSteerTranscript@10212`、`writeTinyPNG@13435`、`stripANSI@17736`、`stripAllANSI@17742`、`useANSI256ColorProfile@17832`、`renderToolCardFrame@18621`、`paintedScreen@19437`、`rowOfPrimaryText@24195`、`registerTUISkill@23743`、`fanoutFrameForTest@24810`、`newScrolledJumpToBottomRenderer@27365`、`rowCellBackgrounds@27546` | `lockedBuffer@25682` |

合计 **36 个函数 + 8 个类型**。目标只有 `chat_session_helpers_test.go` 一份；域内只被本域使用的 helper 仍随该域移动，不为了“集中”而把 526 后全部 1,181 个函数塞进 helpers 文件。

### 唯一 TestMain 与 526 的先后关系

基线 `chat_session_test.go:12523-12533`：

```go
func TestMain(m *testing.M) {
	// A selection released in a test copies like a real one; keep it off the
	// system clipboard of the machine running the suite.
	clipboardWriteText = func(context.Context, string) error { return nil }
	if data, err := llm.RepoModelsJSONForTest(); err == nil {
		if cat, err := llm.Parse(data); err == nil {
			llm.SetGlobalCatalogForTest(cat)
		}
	}
	os.Exit(m.Run())
}
```

基线树不存在 `plans/526-tui-test-main-pins-forebrain-home.md`，所以不能声称其内容已落。执行时 526 必须先存在、DONE 并合入 dev；其结果是全包测试在 `m.Run()` 前把 `FOREBRAIN_HOME` 隔离到临时位置，不再读/写开发者真实 home，并新增 `TestMainPinsThrowawayHome`。本文摘录只用于定位原入口，**不是目标函数体**：移动时保留执行时已经含 526 隔离逻辑的当前版本。

本计划明确把 `TestMainPinsThrowawayHome` 分到 `chat_session_logging_mcp_test.go`（该域由 16 增为 **17**）；`main_test.go` 只保留唯一 `TestMain`，不承载这个普通测试。若 526 落地时把新测试放在 `main_test.go`，Step 4 必须把它移入 logging/MCP 域，函数体不变。

### 域文件边界与测试守恒

区间是基线定位 aid；helpers 先移走后，按首/末测试符号移动剩余声明。每个区间内的测试局部 helper、类型、const/var 和 Benchmark 随该域移动。

| 目标文件 | 基线区间 | 顶层测试数 | 首个测试 → 末个测试 |
|---|---:|---:|---|
| `chat_session_approval_test.go` | 60–1887 | 35 | `TestCompleteSurfaceToolApprovalDecisionAppliesPermissionUpdate` → `TestApplyPermissionPresetSurvivesConfigApply` |
| `chat_session_slash_test.go` | 1888–3101 | 35 | `TestApplyModelSelectionKeepsSessionPermissionPreset` → `TestInstallSkillPackageAsyncReportsFailure` |
| `chat_session_approval_overlay_test.go` | 3102–6029 | 95 | `TestPreferredSessionIDNilSession` → `TestArrowStartsOnFirstOption_RichPickerFilterReset` |
| `chat_session_characterization_test.go` | 6030–8861 | 37 | `TestBug2_InterruptedRunWithQueuedTurnsRestoresQueue` → `TestCharacterizationToolArrayIsStableAcrossTurns` |
| `chat_session_rendering_test.go` | 8862–10987 | 64 | `TestCJKComposerBlockNoExtraBlankLines` → `TestDiffPaletteFor` |
| `chat_session_plan_review_test.go` | 10988–12268；13555–14911 | 66 | `TestExitPlanProceedChoicesPreserveCurrentPermissions` → `TestPlanReviewShowsInTheAgentRosterAndCanBeStoppedFromIt` |
| `chat_session_logging_mcp_test.go` | 12269–12869（另含 526 新增的 `TestMainPinsThrowawayHome`） | 17 | `TestRedirectProcessLoggingKeepsTheRecordLevel` → `TestMCPToolStructuredOutputWithoutTextSuppressesRawJSON` |
| `chat_session_mention_steer_test.go` | 12870–13554 | 18 | `TestUpdateMentionOverlayLifecycle` → `TestReconcilePendingSteersNoopWhenInactive` |
| `chat_session_setup_test.go` | 14912–15358；30064–30699 | 20 | `TestSupportedProvidersMatchMainstreamSet` → `TestConfigApplyRepointsEveryConfigHolder` |
| `chat_session_question_overlay_test.go` | 15359–16369 | 42 | `TestQuestionOverlaySingleSelectCommit` → `TestQuestionOverlaySubmitViewRendering` |
| `chat_session_queue_selector_test.go` | 16370–17733 | 53 | `TestMergedSubmissionsRenumberImagePlaceholders` → `TestEditedRestoredDraftRebuildsFromComposer` |
| `chat_session_renderer_test.go` | 17734–19436 | 42 | `TestCompactProgressBarShowsItsPercentage` → `TestRendererViewportBeginComposerOverlaySetsOverlayActive` |
| `chat_session_tool_render_test.go` | 19437–23264 | 110 | `TestRendererViewportBeginComposerOverlayHidesCursorOnRacingPaint` → `TestStatusMarkdownRendersMCPCountsAndTokens` |
| `chat_session_composer_state_test.go` | 23265–27364 | 151 | `TestNewSlashOverlay_StartsActiveAndEmpty` → `TestJumpToBottomButtonTextPluralization` |
| `chat_session_viewport_test.go` | 27365–30063 | 74 | `TestViewportPaintShowsJumpToBottomControlOnlyWhenScrolledUp` → `TestViewportRunningToolHeaderRuleDoesNotChangeWithOutputLength` |
| `chat_session_runtime_test.go` | 30700–35151 | 92 | `TestSubagentFailureLandsInItsOwnView` → `TestPerSessionPlanReviewStillCancellable` |
| **合计** | 覆盖原文件全部测试声明及 526 新测试 | **951** | 另有唯一 `TestMain` 与 1 个 Benchmark；`TestMainPinsThrowawayHome` 已计入 logging/MCP 的 17 |

## Approach

1. **526 先落且执行串行。** 确认 `chat_session_test.go`、可能由 526 建立的 `main_test.go` 和全部待创建目标均无 WIP；helpers/域目标必须不存在，main 例外仅限已合并 526。开工锚固定为 1,181 个函数、952 个 Test 前缀声明（含 TestMain）、951 个普通顶层测试；再记录包级 import 并集、architecture FAIL 名单和完整 `go test -json` 结果。
2. **共享夹具只移动一份。** 把上表 36 个函数、8 个类型及其 receiver methods/私有依赖移入 `chat_session_helpers_test.go`，调用方完全不改。
3. **TestMain 全包唯一。** 若 526 已在 `main_test.go`，保留并核对其隔离逻辑；否则把当前 `TestMain`（含 526 改动）原样移入 `main_test.go`。绝不从旧基线复制一份造成两个 `TestMain`。`TestMainPinsThrowawayHome` 是普通测试，固定归入 logging/MCP 域，不留在 main。
4. **按域移动，逐文件跑完其中所有测试。** 16 个目标文件均为 `package tui`，只裁剪 import。每移完一个文件，自动从该文件提取全部顶层测试名并用一个锚定 `-run` 表达式全部执行，禁止“build 过就算移动成功”。
5. **完整结果对比而非只数 `--- PASS`。** 使用 `go test -json -run '^Test'`，收集所有非空 `Test` 的终态 `pass`/`fail`/`skip`（包括 subtests），排序后 diff。这样并发执行顺序变化不会误报，漏测试或结果变化会立即显示。
6. **不改测试语义。** 不改测试名、subtest 名、`t.Parallel`、cleanup、fixture 内容、超时、benchmark 或任何断言；不新增平台分支和定时器。import 并集不变，因此不重跑 `scripts/package-graph.sh`。

## Files to change

> **修订 2026-12-19（architecture 命名守卫）**：原表 16 个 `chat_session_*_test.go` 与 `main_test.go` 违反 `pkg/architecture` 两条守卫（文件名最多 2 个下划线；`X_test.go` 必须与同名生产文件 `X.go` 同行且一对一）。因此**不新建独立域文件、不改 `pkg/architecture/cache_test.go`、不新增无配对生产文件**：`chat_session_test.go` 保留为共享夹具（36 helper 函数、8 共享类型及必要声明）＋唯一 `TestMain`（526 的 `FOREBRAIN_HOME` 隔离逻辑原样）＋`TestMainPinsThrowawayHome`；其余 16 个域的顶层测试按语义追加到 `pkg/tui` 已有的、与生产文件配对的测试文件（如 `chat_slash_test.go`、`overlays_test.go`、`render_test.go`、`run_test.go`、`plan_drawer_test.go`、`input_events_test.go`、`setup_test.go`、`tool_header_test.go`、`notify_test.go`、`chat_turn_test.go`、`chat_surface_test.go` 等）。所有声明总数、1181/952 计数、测试名与 `go test -json` 结果多重集、Benchmark/TestMain 唯一性、gofmt/vet/architecture 无新增 FAIL 判据均不变；原表的 16 个新文件名与每文件计数表作废，由实际语义映射替代。

| 文件 | 改动 |
|---|---|
| `pkg/tui/chat_session_test.go` | 所有声明移出后删除 |
| `pkg/tui/chat_session_helpers_test.go` | 新建；36 个共享 helper 函数、8 个共享 fixture 类型及必须随行声明 |
| `pkg/tui/main_test.go` | 新建并只保留唯一 `TestMain`；若 526 已建立则沿用该文件，不重复创建，也不把 `TestMainPinsThrowawayHome` 留在其中 |
| `pkg/tui/chat_session_approval_test.go` | 新建；35 个顶层测试 |
| `pkg/tui/chat_session_slash_test.go` | 新建；35 个顶层测试 |
| `pkg/tui/chat_session_approval_overlay_test.go` | 新建；95 个顶层测试 |
| `pkg/tui/chat_session_characterization_test.go` | 新建；37 个顶层测试 |
| `pkg/tui/chat_session_rendering_test.go` | 新建；64 个顶层测试 |
| `pkg/tui/chat_session_plan_review_test.go` | 新建；66 个顶层测试 |
| `pkg/tui/chat_session_logging_mcp_test.go` | 新建；17 个顶层测试（含 `TestMainPinsThrowawayHome`），不含 TestMain |
| `pkg/tui/chat_session_mention_steer_test.go` | 新建；18 个顶层测试 |
| `pkg/tui/chat_session_setup_test.go` | 新建；20 个顶层测试 |
| `pkg/tui/chat_session_question_overlay_test.go` | 新建；42 个顶层测试 |
| `pkg/tui/chat_session_queue_selector_test.go` | 新建；53 个顶层测试 |
| `pkg/tui/chat_session_renderer_test.go` | 新建；42 个顶层测试 |
| `pkg/tui/chat_session_tool_render_test.go` | 新建；110 个顶层测试 |
| `pkg/tui/chat_session_composer_state_test.go` | 新建；151 个顶层测试 |
| `pkg/tui/chat_session_viewport_test.go` | 新建；74 个顶层测试及原 Benchmark |
| `pkg/tui/chat_session_runtime_test.go` | 新建；92 个顶层测试 |

**不改**：其他 **23 个**引用 helper 的测试文件（21 个函数引用文件＋`chat_slash_test.go`/`turn_lifecycle_test.go` 两个 type-only 文件）、任何 `pkg/tui` 生产代码、526 的 home 隔离逻辑、`pkg/architecture/cache_test.go`、`go.mod`/`go.sum`。若需要改调用方才能编译，通常是共享类型或 receiver method 没完整移动；回到 Step 2，而不是改调用方。

## Verification

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export PLAN_TMP="${PLAN_TMP:-$(mktemp -d)}"

# 改动前：包级 import、声明数与 architecture 基线。
{ go list -tags fts5 -f '{{join .Imports "\n"}}' ./pkg/tui; go list -tags fts5 -f '{{join .TestImports "\n"}}' ./pkg/tui; go list -tags fts5 -f '{{join .XTestImports "\n"}}' ./pkg/tui; } | sort -u > "$PLAN_TMP/tui-imports.before"
{
  cat pkg/tui/chat_session_test.go
  if test -f pkg/tui/main_test.go; then cat pkg/tui/main_test.go; fi
} > "$PLAN_TMP/tui-526-declarations.before"
grep -c '^func ' "$PLAN_TMP/tui-526-declarations.before" > "$PLAN_TMP/functions.before"
grep -c '^func Test' "$PLAN_TMP/tui-526-declarations.before" > "$PLAN_TMP/test-functions.before"
test "$(cat "$PLAN_TMP/functions.before")" -eq 1181
test "$(cat "$PLAN_TMP/test-functions.before")" -eq 952
grep -R '^func TestMainPinsThrowawayHome' pkg/tui/*_test.go | wc -l   # 1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 > "$PLAN_TMP/arch.before.out" 2>&1 || true
grep -E '^\s*--- FAIL' "$PLAN_TMP/arch.before.out" | sort > "$PLAN_TMP/arch.before"
wc -l < "$PLAN_TMP/arch.before"    # 期望 4；否则 STOP

# 改动前完整跑所有 Test（含 subtests），stdout 保留 JSON，失败会直接使命令非零。
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -json -tags fts5 ./pkg/tui -count=1 -run '^Test' > "$PLAN_TMP/tui.before.json"

# 把测试名与终态规范化；包级事件 Test 为空，不计入测试集合。
canonicalize_tui_results() {
  python3 - "$1" <<'PY'
import json, sys
rows = set()
with open(sys.argv[1], encoding="utf-8") as f:
    for line in f:
        event = json.loads(line)
        if event.get("Test") and event.get("Action") in {"pass", "fail", "skip"}:
            rows.add((event["Test"], event["Action"]))
for test, action in sorted(rows):
    print(f"{action}\t{test}")
PY
}
canonicalize_tui_results "$PLAN_TMP/tui.before.json" > "$PLAN_TMP/tui.before.results"

# 每移动一个域文件，运行该文件的全部顶层测试：
tests=$(sed -nE 's/^func (Test[A-Za-z0-9_]+)\(.*/\1/p' '<目标文件>' | paste -sd'|' -)
test -n "$tests"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -run "^($tests)$"

# 改动后同样完整跑，并比较测试名、subtest 名和 pass/fail/skip。
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -json -tags fts5 ./pkg/tui -count=1 -run '^Test' > "$PLAN_TMP/tui.after.json"
canonicalize_tui_results "$PLAN_TMP/tui.after.json" > "$PLAN_TMP/tui.after.results"
diff -u "$PLAN_TMP/tui.before.results" "$PLAN_TMP/tui.after.results"   # 必须无输出
wc -l "$PLAN_TMP/tui.before.results" "$PLAN_TMP/tui.after.results"     # 两行数量必须相同

# 最终强制门：
gofmt -l cmd pkg third_party plugins        # 必须空
CGO_ENABLED=1 go vet -tags fts5 ./...       # 必须静默
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1

{ go list -tags fts5 -f '{{join .Imports "\n"}}' ./pkg/tui; go list -tags fts5 -f '{{join .TestImports "\n"}}' ./pkg/tui; go list -tags fts5 -f '{{join .XTestImports "\n"}}' ./pkg/tui; } | sort -u > "$PLAN_TMP/tui-imports.after"
diff -u "$PLAN_TMP/tui-imports.before" "$PLAN_TMP/tui-imports.after"   # 必须无输出
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 > "$PLAN_TMP/arch.after.out" 2>&1 || true
grep -E '^\s*--- FAIL' "$PLAN_TMP/arch.after.out" | sort > "$PLAN_TMP/arch.after"
comm -13 "$PLAN_TMP/arch.before" "$PLAN_TMP/arch.after"   # 必须无输出：没有新增 FAIL
```

`go test -json` 没有用管道包住，因此测试失败不会被 Python 吞掉。architecture 的 `|| true` 只允许 4 个已知 FAIL；编译错误、panic 或测试未运行仍 STOP。若 before 套件本身红，先修基线或汇报，不能用“before/after 一样红”完成本计划。

## Steps

### Step 1 — 串行与 526 闸门，保存 before 证据

确认 526 文件存在、DONE、其 `FOREBRAIN_HOME` 隔离和 `TestMainPinsThrowawayHome` 已合入 dev。先重跑 Drift check 的完整 WIP/目标门：helpers 与 16 个域目标必须不存在；`main_test.go` 若存在，必须是已合并 526 的干净 tracked 文件。全包定位唯一 `TestMain` 和唯一新测试，核对入口在 `m.Run()` 前完成隔离。运行 Verification 的 import、声明数、architecture 和 `tui.before` 命令；保留 before 结果供最终 diff。

**Verify**：

```bash
git status --porcelain -- pkg/tui/chat_session_test.go pkg/tui/main_test.go pkg/tui/chat_session_helpers_test.go pkg/tui/chat_session_{approval,slash,approval_overlay,characterization,rendering,plan_review,logging_mcp,mention_steer,setup,question_overlay,queue_selector,renderer,tool_render,composer_state,viewport,runtime}_test.go   # 必须空
for path in pkg/tui/chat_session_helpers_test.go pkg/tui/chat_session_{approval,slash,approval_overlay,characterization,rendering,plan_review,logging_mcp,mention_steer,setup,question_overlay,queue_selector,renderer,tool_render,composer_state,viewport,runtime}_test.go; do
  test ! -e "$path" || { echo "target already exists: $path"; exit 1; }
done
if test -e pkg/tui/main_test.go; then git ls-files --error-unmatch pkg/tui/main_test.go >/dev/null; fi
grep -R '^func TestMain(m \*testing.M)' pkg/tui/*_test.go | wc -l   # 1
grep -R '^func TestMainPinsThrowawayHome' pkg/tui/*_test.go | wc -l # 1
test "$(cat "$PLAN_TMP/functions.before")" -eq 1181
test "$(cat "$PLAN_TMP/test-functions.before")" -eq 952
test "$(wc -l < "$PLAN_TMP/tui.before.results")" -gt 0
```

期望无 WIP、目标未被占用、唯一 TestMain/新测试、1181/952 计数、before 全绿且结果集非空。526 缺失或基线红均 STOP。

### Step 2 — 提取全部共享 fixture 到 helpers 文件

按 Current state 完整清单移动 36 个函数、8 个类型及其 receiver methods/私有依赖到 `chat_session_helpers_test.go`。关联 var（如 `ansiPattern`、`allANSIPattern`）跟随使用它的 helper。只裁剪 import，不重排方法逻辑，不改其他测试文件。

**Verify**：

```bash
gofmt -l pkg/tui/chat_session_helpers_test.go pkg/tui/chat_session_test.go   # 空
CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -run 'TestCompleteSurfaceToolApprovalDecisionAppliesPermissionUpdate|TestNoExternalLegacyTUIImports|TestRendererStartupHint'
```

期望编译成功且三个代表测试 PASS；若其他测试文件报 undefined，列出缺失符号并回到本步补齐，不能修改调用方或复制 helper。

### Step 3 — 让唯一 TestMain 落到 main_test.go

若 526 已建好 `main_test.go`，只确认当前唯一入口并保留；否则把当前 `TestMain` 连同 doc/clipboard/catalog/526 home 隔离原样移入新建的 `main_test.go`。logging/MCP 测试移入自己的域文件，不随 TestMain 留在入口文件。`TestMainPinsThrowawayHome` 若暂时位于 main，保留到 Step 4 再原样移入 logging/MCP；最终 main 只有 TestMain。

**Verify**：

```bash
grep -R '^func TestMain(m \*testing.M)' pkg/tui/*_test.go | wc -l   # 1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -run 'TestSuccessfulTurnRecordsOneCompleted|TestFailedTurnRecordsOneFailure'
```

期望唯一入口、两个测试 PASS；测试不得写真实 home。若隔离逻辑消失或与 526 不同，STOP。

### Step 4 — 依次移动 16 个域文件，每个文件全量执行自己的测试

严格按 Current state 表的首/末测试和数量移动。helpers 已移走的声明不要复制；`TestMain` 不计入 **951** 个普通顶层测试；`TestMainPinsThrowawayHome` 必须进入 `chat_session_logging_mcp_test.go`，使其总数为 **17**；唯一 Benchmark 随 `chat_session_viewport_test.go`。每创建一个文件，立即执行下列验证，再移动下一个。

**Verify（对每个域文件重复）**：

```bash
file='<当前域文件>'
tests=$(sed -nE 's/^func (Test[A-Za-z0-9_]+)\(.*/\1/p' "$file" | paste -sd'|' -)
test -n "$tests"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -run "^($tests)$"
```

期望每文件匹配数等于表中测试数（可用 `grep -c '^func Test' "$file"` 对比），go test PASS。任何一个文件失败就停在该文件，不继续移动。

### Step 5 — 删除空壳原文件并检查声明守恒

确认 `chat_session_test.go` 只剩 package/import/空白后删除。将 helpers、16 个域文件和 `main_test.go` 的 `^func ` 总数与 Step 1 的 `$PLAN_TMP/functions.before` 对比；检查唯一 TestMain 与唯一 Benchmark。

**Verify**：

```bash
test ! -e pkg/tui/chat_session_test.go
cat pkg/tui/chat_session_helpers_test.go pkg/tui/chat_session_{approval,slash,approval_overlay,characterization,rendering,plan_review,logging_mcp,mention_steer,setup,question_overlay,queue_selector,renderer,tool_render,composer_state,viewport,runtime}_test.go pkg/tui/main_test.go > "$PLAN_TMP/tui-split-declarations.after"
grep -c '^func ' "$PLAN_TMP/tui-split-declarations.after" > "$PLAN_TMP/functions.after"
grep -c '^func Test' "$PLAN_TMP/tui-split-declarations.after" > "$PLAN_TMP/test-functions.after"
test "$(cat "$PLAN_TMP/functions.after")" -eq 1181
test "$(cat "$PLAN_TMP/test-functions.after")" -eq 952
diff -u "$PLAN_TMP/functions.before" "$PLAN_TMP/functions.after"   # 数字相同，diff 无输出
diff -u "$PLAN_TMP/test-functions.before" "$PLAN_TMP/test-functions.after" # 空
grep -R '^func TestMain(m \*testing.M)' pkg/tui/*_test.go | wc -l   # 1
grep -c '^func TestMainPinsThrowawayHome' pkg/tui/chat_session_logging_mcp_test.go # 1
cat pkg/tui/chat_session_{approval,slash,approval_overlay,characterization,rendering,plan_review,logging_mcp,mention_steer,setup,question_overlay,queue_selector,renderer,tool_render,composer_state,viewport,runtime}_test.go | grep -c '^func Test' # 951
cat pkg/tui/chat_session*_test.go | grep -c '^func Benchmark'       # 1
```

期望原文件消失、函数总数守恒、TestMain/Benchmark 各 1。

### Step 6 — 完整 after 测试与逐项 diff

运行 Verification 的 `tui.after.json`、canonicalize、结果 diff 和行数对比。随后再跑普通 `go test ./pkg/tui -count=1`，确保非 JSON 模式也完整通过。

**Verify**：

```bash
diff -u "$PLAN_TMP/tui.before.results" "$PLAN_TMP/tui.after.results"   # 空
wc -l "$PLAN_TMP/tui.before.results" "$PLAN_TMP/tui.after.results"     # 数量相同
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1
```

期望无测试新增、丢失、改名或终态变化，普通全包测试 PASS。

### Step 7 — 全套门禁与索引

运行 Verification 最终 gofmt、vet、import 并集和 architecture 门；检查 diff 只有声明移动/import 裁剪，再更新索引（若 reviewer 维护则跳过）。

**Verify**：

```bash
gofmt -l cmd pkg third_party plugins
CGO_ENABLED=1 go vet -tags fts5 ./...
diff -u "$PLAN_TMP/tui-imports.before" "$PLAN_TMP/tui-imports.after"
comm -13 "$PLAN_TMP/arch.before" "$PLAN_TMP/arch.after"
```

期望 gofmt 空、vet 静默、两个 diff/comm 无输出。

## Test plan

| 测试/检查 | 文件 | 钉住什么 | 判据 |
|---|---|---|---|
| 526 的 `TestMainPinsThrowawayHome`、home 隔离与唯一 `TestMain` | `chat_session_logging_mcp_test.go` 承载普通测试；`main_test.go` 只承载 TestMain | 测试不读/写真实 home，拆分时隔离不被旧函数体覆盖；新测试不丢失 | 526 先全绿；本计划 logging/MCP＝17，全包普通测试＝951、Test 前缀声明＝952、TestMain＝1 |
| 每文件锚定 `-run` | 16 个域文件 | 每个移动后的顶层测试实际执行，而非只编译 | 每文件测试数符合表，全部 PASS |
| `go test -json -run '^Test'` before/after | 全 `pkg/tui` | 顶层测试与 subtests 的名称、数量、pass/fail/skip 完全不变 | 排序结果 diff 为空、行数相同 |
| `TestNoExternalLegacyTUIImports` | `chat_session_mention_steer_test.go` | 文件移动没有借机动内部 import 架构 | 继续 PASS |
| `TestMainAgentExitGateStepsDrawNoCard` 等 runtime/overlay 测试 | 对应域文件 | 跨域共享 fixture 接线不变 | 继续 PASS |
| `pkg/architecture` | `pkg/architecture/cache_test.go` | TUI fan-out 不变、无新增 FAIL | 与 before 比无新增 FAIL；基线已有 4 个 |

本计划不新增测试、不改断言，因此没有红→绿用例。Benchmark 只做声明守恒与编译检查，不用墙钟耗时作判据；零测试语义变更由完整 JSON 结果集对比证明。

## Done criteria

```bash
# 1. 原文件消失，共享 helpers、唯一 TestMain、16 个域文件存在。
test ! -e pkg/tui/chat_session_test.go
ls pkg/tui/chat_session_helpers_test.go pkg/tui/main_test.go \
  pkg/tui/chat_session_{approval,slash,approval_overlay,characterization,rendering,plan_review,logging_mcp,mention_steer,setup,question_overlay,queue_selector,renderer,tool_render,composer_state,viewport,runtime}_test.go
grep -R '^func TestMain(m \*testing.M)' pkg/tui/*_test.go | wc -l   # 1

# 2. 526 后声明与测试集合守恒：1181 个函数、952 个 Test 前缀声明、951 个普通顶层测试。
test "$(cat "$PLAN_TMP/functions.after")" -eq 1181
test "$(cat "$PLAN_TMP/test-functions.after")" -eq 952
diff -u "$PLAN_TMP/functions.before" "$PLAN_TMP/functions.after"     # 空
diff -u "$PLAN_TMP/test-functions.before" "$PLAN_TMP/test-functions.after" # 空
diff -u "$PLAN_TMP/tui.before.results" "$PLAN_TMP/tui.after.results" # 空
wc -l "$PLAN_TMP/tui.before.results" "$PLAN_TMP/tui.after.results"   # 数量相同
grep -c '^func Test' pkg/tui/chat_session_logging_mcp_test.go        # 17
grep -c '^func TestMainPinsThrowawayHome' pkg/tui/chat_session_logging_mcp_test.go # 1
cat pkg/tui/chat_session_{approval,slash,approval_overlay,characterization,rendering,plan_review,logging_mcp,mention_steer,setup,question_overlay,queue_selector,renderer,tool_render,composer_state,viewport,runtime}_test.go | grep -c '^func Test' # 951
cat pkg/tui/chat_session*_test.go | grep -c '^func Benchmark'        # 1

# 3. import 不变、无新增 architecture FAIL。
diff -u "$PLAN_TMP/tui-imports.before" "$PLAN_TMP/tui-imports.after" # 空
comm -13 "$PLAN_TMP/arch.before" "$PLAN_TMP/arch.after"              # 空

# 4. 最终验证门。
gofmt -l cmd pkg third_party plugins
CGO_ENABLED=1 go vet -tags fts5 ./...
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1

# 5. 范围检查：只应有原文件删除和本计划目标测试文件；生产代码与其他测试不应改。
git status --porcelain -- pkg/tui pkg/architecture
```

所有命令满足注释期望值才算完成；reviewer 还要确认 36 个 helper、8 个类型没有复制副本，526 的 TestMain 隔离逻辑未被覆盖。

## STOP conditions

1. 526 文件不存在、未 DONE，当前 `TestMain` 没有隔离 `FOREBRAIN_HOME`，或 `TestMainPinsThrowawayHome` 尚未合入。
2. `chat_session_test.go`、526 可能建立的 `main_test.go` 或任一待创建目标有 WIP；helpers/域目标已存在，或 main 不是已合并 526 的干净 tracked 文件；不得覆盖他人文件。
3. 526 后开工锚不是 1,181 个函数、952 个 Test 前缀声明（含 TestMain）、951 个普通顶层测试，或 helper/TestMain/TestMainPinsThrowawayHome 唯一性锚不符。
4. before 全包测试失败、测试未运行或 architecture before 不是登记的 4 个 FAIL。
5. 移动后需要修改其他测试文件、生产代码、测试名、断言、`t.Parallel`、cleanup 或 fixture 内容才能编译/通过。
6. 任一域文件的实际顶层测试数与表中数量不符，或其锚定 `-run` 没有执行全部测试。
7. before/after JSON 结果 diff 非空，包括测试/subtest 丢失、改名、pass/fail/skip 变化。
8. 全包出现 0 个或多个 `TestMain`，函数声明数不守恒，Benchmark 丢失。
9. 包级 import 并集变化、TUI fan-out 变化或 architecture 出现新增 FAIL。
10. 看似需要新增平台分支、定时器、全局状态或重复 helper 才能通过；这些都是越界。
11. 同一验证两次合理修正仍失败；保留 before/after JSON 并汇报。

## Maintenance

- 新测试按域进入对应文件；新域出现时再建立语义清晰的新文件，不要恢复 `chat_session_test.go` 这个杂物入口。
- 只有两个及以上测试文件真正共享的 fixture 才放 `chat_session_helpers_test.go`；单域 helper 留在自己的域文件，避免 helpers 文件变成第二个 35k 行中枢。
- 修改共享 fixture 时必须搜索全包调用方，尤其是 `sessionEnv`、`newCharacterizationSession`、`stripANSI` 和各类 selector；不要只跑当前域测试。
- `main_test.go` 永远只能有一个 `TestMain`。后续 home、catalog、clipboard 等进程级设置都在该入口维护，不能在域文件新增第二个入口。
- 测试拆分后仍应保持 `go test -json` 可比较：测试名与 subtest 名是回归契约的一部分。重命名应作为独立、明确的行为变更评审，不混入文件移动。
- 本计划不合并重复测试、不调整 fixture 语义、不优化测试耗时；这些都需要独立计划和新的行为证据。

## Implementation Status

**VERDICT: APPROVE**（advisor 只派发与复核，2026-12-19；2 轮：首轮拆分文件名触发 architecture 命名守卫 STOP 后按修订布局重做）。**已 rebase 后 ff-only 合入 dev `17020936`（含 `1e383e32`），worktree 与同名分支已删除，未 push**。

- **Worktree/分支**: `.worktrees/exec-535-split-tui-tests`，分支 `exec-535-split-tui-tests`；已删除。
- **Commits**: `1e383e32`+`17020936`（最终树 11 个 `pkg/tui/*_test.go` 变更，+34825/−34764）。
- **最终布局（修订）**: `chat_session_test.go` 保留共享 helper/类型 + 唯一 `TestMain`（526 隔离原样）+ `TestMainPinsThrowawayHome`；16 个域测试并入现有配对文件 `chat_slash_test.go`/`chat_surface_test.go`/`input_events_test.go`/`notify_test.go`/`overlays_test.go`/`plan_drawer_test.go`/`render_test.go`/`run_test.go`/`setup_test.go`/`step_cards_test.go`；无新增无配对测试文件、未改 `pkg/architecture/cache_test.go` 或生产代码。
- **评审亲跑**: gofmt 空、vet 静默；全包 `pkg/tui` ok（232.0s）；`go test -json` 前后 3109 条测试结果多重集一致（0 fail/skip），声明计数 1181/952、TestMain=1、Benchmark=1；architecture FAIL 与 before 相同（仅环境性缺 dist，命名守卫 PASS）；8 个目标文件仅追加声明并合并 import（`run_test.go` 追加区 `run.`→`runpkg` 等 alias 改写避免双 import 守卫，原正文 0 改动），其余 23 个引用文件未动。
