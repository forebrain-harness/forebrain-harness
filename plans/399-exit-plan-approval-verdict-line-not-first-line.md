# Plan 399: exit_plan_mode 审批面板取评审的 Verdict 行，而非消息首行

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**:
> `git diff --stat 48106f4e -- pkg/turn/approval.go pkg/turn/approval_test.go pkg/turn/model.go .claude/skills/run-forebrain/fake_provider.py`
> and `git status --porcelain -- <same paths>`. If any in-scope file has
> changed since this plan was written — committed or not — compare the
> "Current state" excerpts against the live code before proceeding; on a
> mismatch **in the cited region**, treat it as a STOP condition. Line
> numbers alone drifting is NOT a stop: re-locate by symbol/excerpt.

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW（纯显示提取逻辑；fallback 保留旧行为；不改任何决策/交付/回放语义）
- **Depends on**: none
- **Category**: bug（审批 UX 显示错误结论）
- **Planned at**: commit `48106f4e`, 2026-11-30
- **Owner 报障（2026-11-30，本会话）**: exit_plan_mode 审批面板里 plan-reviewer
  的评审结论取错了——应取 `Verdict:` 行，却取到 reviewer 最后一条助手消息的
  首行（一句开场白）。截图里 reviewer（custom/qwen4-max-preview）先写
  「修复 2 闭环验证完成，且全量宿主套件实跑纠正了我初审的一个算术疑虑：」，
  `Verdict: approve — …` 在其后；面板显示的是开场白。
- **与 plan 382 裁决的关系**: 382 当时裁决「评审**首行**原样、不做枚举解析」。
  本计划按 owner 新报障修订「首行」这一半：改为**定位 verdict 行**；
  「原样返回、不解析 verdict 枚举值」那一半保留不变。382 的其余语义
  （action 键控、`PlanReviews` 与模型侧 guidance 合同、仅最近一条 done）全部不动。

## Why this matters

用户在再次审批面板上靠结论行判断 reviewer 给的是 approve / approve with
changes / rework。reviewer 提示词要求首行写 `Verdict: …`，但真实模型经常先写
一段开场白再给 verdict（本报障即实例）。引擎无条件取首个非空行，于是面板把
开场白当结论展示——用户在决策当场看到的不是评审结论，而是无关的铺垫。
修复后引擎扫描评审全文定位 verdict 行（兼容中英文、加粗、全角冒号变体），
找不到标记时回退旧行为；TUI 与 web 两端同时生效（它们渲染同一个引擎字段）。

## Current state

### 根因链（每一环都已对照源码核实于 48106f4e）

1. 评审完成时，`RunPlanReview` 把 reviewer 的最终文本存进
   `plan_reviewed` 事件（`pkg/turn/approval.go:1854`）：

   ```go
   finish(planReviewOutcomeDone, nil, result.Text, result.Duration)
   ```

   `result.Text` 来自 `pkg/process/run_executor.go:479-483`（trim 后的
   reviewer 最终回答全文）。**全文里包含 verdict 行，只是不在首行。**
2. 再次审批的结论行由 `LatestPlanReviewVerdict`
   （`pkg/turn/approval.go:1655`）派生，提取逻辑在 :1674：

   ```go
   line := planReviewFirstLine(payload.Text)
   ```

   而 `planReviewFirstLine`（`approval.go:1689-1698`）**无条件取首个非空行**：

   ```go
   // planReviewFirstLine is the review's conclusion as written: its first line
   // that carries anything, trimmed, with its markdown left alone.
   func planReviewFirstLine(text string) string {
       for _, line := range strings.Split(text, "\n") {
           if trimmed := strings.TrimSpace(line); trimmed != "" {
               return trimmed
           }
       }
       return ""
   }
   ```

   这就是根因：提取信任「首行即 verdict」的提示词契约，而真实模型会违反它。
   `planReviewFirstLine` 全仓只有 :1674 一个调用点（已 grep 核实）。
3. 两端面板渲染同一个字段，**均无需改动**：
   - TUI：`pkg/tui/overlays.go:618-628`（`buildApprovalContent` 内）：

     ```go
     if v := o.req.LatestReviewVerdict; v != nil {
         writeLine("")
         writeLine("\x1b[1mReview by %s\x1b[0m", planReviewModelDisplay(v.Provider, v.Model))
         bodyWidth := width - 4
         if bodyWidth < 20 {
             bodyWidth = 20
         }
         md := renderAssistantMarkdownWithWidth(strings.TrimSpace(v.Line), bodyWidth, DiffThemeUnknown)
         if md == "" {
             md = strings.TrimSpace(v.Line)
         }
     ```

     截图里面板正是此处（选项文案 "Yes, clear context (25% used) and
     proceed" 来自 overlays.go:369）。
   - web：`frontend/src/components/chat/PlanApprovalDock.vue:38-41`
     （`<MessageResponse :content="latestVerdict.line" />`）。
   - gateway wire：`pkg/gateway/api_extra.go` 的 `planReviewVerdictWire`
     原样搬运 `Line`，无需改动。
4. 提示词契约（`pkg/agent/subagent_defs.go:126`，`planReviewerMethod`，
   所有项目类型共用）：

   ```
   "- First line: `Verdict: approve` | `approve with changes` | `rework`, with one sentence of justification.\n"
   ```

   **不改提示词**——模型违反契约是常态，提取端必须稳健。

### 真实评审样本（verdict 行的变体，必须全部兼容）

plan 382 从真实状态库（`fb_session_events`，`event_type='plan_reviewed'`，
`$.text`）记录的样本：

```
Verdict: approve — 上轮唯一的遗留问题已修好并经 8 次重复跑证实稳定，…
Verdict: approve with changes — 上轮两个问题都已修好并经干跑/真机证实，…
**Verdict: rework** — 修订稿的核心机制（Step 3/4：…）在真实链路上取不到值。…
**结论：approve** — 上一轮提出的三处问题都已修正，并逐条核对无误；…
**结论：批准，但需要做一处修改**——上一轮提出的两个问题都已修正；…
```

本报障样本（verdict 行在开场白与正文之后）：

```
修复 2 闭环验证完成，且全量宿主套件实跑纠正了我初审的一个算术疑虑：

- webviewRpc.test.js: 基线 9 pass / 3 fail → 施加修复 2 后 12/12 pass。
- 全量宿主套件：94 tests / 93 pass / 1 skipped / 0 fail。

---

Verdict: approve — 上轮三条发现全部修订到位并经实跑验证，新增并发回归红→绿，三条修复均断链；无实质问题。

上轮发现逐条复核
1. …
```

### 仓库内既有先例：verdict 可以不在开头

`pkg/run/goal.go:142-144`（`parseGoalVerdict` 的注释）：

```go
// parseGoalVerdict reads the verdict the check ends with. The check may
// reason before it, so the verdict is the last JSON object in its answer.
```

goal evaluator 早已接受「模型先推理、verdict 在后」并扫描定位。本计划对
plan-review 结论行做同理的事：**定位 verdict 行，而非假设它在首行**。

### 修复设计（owner 报障即裁决）

- 扫描评审全文的每一行，返回**第一个以 verdict 标记开头**的行（trim 首尾
  空白后**原样**返回，markdown 记号保留，交给两端既有渲染）。
- 标记判定（仅用于匹配，不改动返回内容）：去掉行首的 markdown 装饰
  （`#` 标题、`>` 引用、`-` 列表符、空白）与任意位置的 `*`/`_` 加粗/斜体
  记号后，行以 `verdict:` / `verdict：`（英文词大小写不敏感）或
  `结论:` / `结论：` 开头。覆盖上面全部真实样本，含 `**结论**：approve`
  （加粗在冒号前闭合）这类变体。
- **首个匹配行胜出**。提示词的报告顺序把 verdict 放在问题清单之前，
  正常评审里第一个 verdict 行就是 reviewer 自己的结论。
- **无标记时回退首个非空行**（＝现行为）：自由措辞的评审仍有开场行可显示，
  不产生空面板，也不回归 plan 382 的既有测试。
- 不解析 verdict 枚举值（approve/rework 等着色/分支）——382 的这半裁决保留。

### 必须尊重的既有语义（不得改动）

- `PlanReviewsForAction` 的 action 键控、`ComposeDenyFeedback` /
  `BuildApprovalResumeWithPlanReviews` / `DeliverPlanReview` 的模型侧合同。
- `LatestReviewVerdict` 只在 `len(req.PlanReviews) == 0` 时填充
  （`approval.go:2040-2043` 附近，own-action 抑制）——本计划不碰该分支。
- gate 无卡、transcript 卡规则、回放——一律不碰。
- 事件读取 newest-first、outcome 词表 `done/stopped/timed_out/failed`
  （`approval.go:1641-1646`），只有 `done` 算完成评审——不碰。

### 关键符号坐标（写计划时核实于 48106f4e）

| 符号 | 位置 | 作用 |
|---|---|---|
| `LatestPlanReviewVerdict` | `pkg/turn/approval.go:1655` | 结论行派生 helper（改提取调用与注释） |
| `planReviewFirstLine` | `pkg/turn/approval.go:1691` | 首行提取（**替换**为 verdict 行扫描） |
| 提取调用点 | `pkg/turn/approval.go:1674` | `line := planReviewFirstLine(payload.Text)` |
| `PlanReviewVerdict` 类型 | `pkg/turn/model.go:723-728` | 显示字段（只改 :718-722 注释） |
| `RunPlanReview` / finish | `pkg/turn/approval.go:1767 / :1854` | 评审全文入事件（不碰） |
| TUI 渲染块 | `pkg/tui/overlays.go:618-631` | 渲染 `v.Line`（不碰） |
| web 渲染块 | `frontend/src/components/chat/PlanApprovalDock.vue:38-41` | 渲染 `latestVerdict.line`（不碰） |
| `planReviewEventDB` / `appendPlanReviewedBy` | `pkg/turn/approval_test.go:681 / :833` | 测试 helper |
| `TestLatestPlanReviewVerdictKeepsTheFirstLineVerbatim` | `pkg/turn/approval_test.go:900` | 既有首行原样测试（改名＋注释，用例不变） |
| `TestPendingExitPlanRequestCarriesLatestReviewVerdict` | `pkg/turn/approval_test.go:935` | gate 级测试范本 |
| `PLAN_REVIEW_VERDICT` | `.claude/skills/run-forebrain/fake_provider.py:255` | 真机 fixture（加开场白） |
| reviewer 识别标记 | `fake_provider.py:252`（`PLAN_REVIEWER_MARK`） | 真机场景用（不碰） |
| `PlanSetForSession` / `PlanDir` | `pkg/state/plan_set.go:210 / :44` | 真机播种布局依据（不碰） |
| mode 文件 `plan_files` | `pkg/state/mode.go:51 / :69-75` | 真机播种所有权依据（不碰） |

### 仓库约定（exemplar）

- 测试风格：testify `require`；表驱动用 `map[string]struct{...}`——
  `approval_test.go:900-915` 是不带子测试的形状，`submit_test.go:522-537`
  （`TestAutoContinueIgnoresFailuresWithoutAReset`）是带 `t.Run(name, …)`
  的形状：本计划 Step 1 要后者（每例独立报红），Step 3 照 :935 的 gate 形状。
- 注释风格：解释「为什么」的整句英文注释，随代码 surroundings。
- 读取降级：解析失败 `continue`、读失败返回空——`LatestPlanReviewVerdict`
  既有形状不变。
- conventional commits（例：`fix(turn): show the review's verdict line, not its opening line, on the exit-plan approval`）。

## Commands you will need

在本仓根目录运行。直接调 `go` 编译 `pkg/pdf` 需要自带 PKG_CONFIG_PATH
（Makefile 只在 make 内部设置）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
```

| Purpose | Command | Expected on success |
|---|---|---|
| 聚焦测试（新用例，Step 1 红） | `CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -run SkipsPreamble -count=1` | Step 1 时 FAIL（6 个子用例）；Step 2 后 ok |
| 聚焦测试（verdict 族） | `CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -run 'PlanReviewVerdict' -count=1` | ok，全部新旧用例 pass |
| 引擎全量 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -count=1` | ok |
| TUI 回归 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'ExitPlan' -count=1` | ok |
| gateway 回归 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'SessionApprovalRequest' -count=1` | ok |
| fixture 语法 | `python3 -m py_compile .claude/skills/run-forebrain/fake_provider.py` | exit 0 |
| 格式 | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| Vet | `CGO_ENABLED=1 go vet -tags fts5 ./...` | exit 0 |
| 全量 Go（scratch home） | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1 -timeout 30m` | exit 0，或唯一失败为已知预存红（见下） |
| 真机验收 | run-forebrain skill 的 `driver.sh`（见 Step 5） | 第二屏 verdict 断言通过 |

已知预存红（基线 `48106f4e` 与 HEAD 同，勿修勿归因于本改动）：
`pkg/architecture TestTestFilesCorrespondToProductionFiles` 报 **4 个**孤儿
测试文件——`pkg/gateway/login_lock_test.go`、`pkg/gateway/serve_core_test.go`、
`pkg/lsp/jsonrpc_limit_test.go`、`pkg/tui/deliverables_outcome_test.go`（均无
同名生产文件；plan 397 执行记录 2026-11-30 复核仍红，复核 399 时实测同一
清单）。全量套件若仅此项红、且清单与上面四个一致，留证即可；清单里多出
第 5 个文件＝你的改动引入的，先修。

首次构建/原生依赖缺失时先 `make build`。**不要**运行 `scripts/test-db.sh`
（本计划不动存储层）。前端零改动，无需跑前端套件。

## Suggested executor toolkit

- **run-forebrain** skill（`.claude/skills/run-forebrain/SKILL.md`）：Step 5
  真机验收的唯一入口——driver.sh 的隔离 home/端口/tmux 配方、`screen` 抓屏、
  信任提示与审批按键配方。先读它再动 driver。

## Scope

**In scope**（只许改这些）:
- `pkg/turn/approval.go` — 替换 `planReviewFirstLine` 为 verdict 行扫描；
  更新 :1674 调用与 :1648-1654 helper 注释
- `pkg/turn/approval_test.go` — 新用例＋既有用例改名/注释
- `pkg/turn/model.go` — 仅 `PlanReviewVerdict` 的注释（:718-722）
- `.claude/skills/run-forebrain/fake_provider.py` — `PLAN_REVIEW_VERDICT`
  加开场白＋注释（:253-259）
- `plans/README.md` — 本计划状态行（收尾）

**Out of scope**（一律不碰，即使看起来相关）:
- `pkg/tui/overlays.go`、`pkg/gateway/api_extra.go`、`frontend/` 全部——
  它们原样渲染引擎给的 `Line`，引擎修好即两端修好。
- `pkg/agent/subagent_defs.go` 的 reviewer 提示词——契约不改，提取端稳健。
- `PlanReviewsForAction` / `ComposeDenyFeedback` /
  `BuildApprovalResumeWithPlanReviews` / `DeliverPlanReview` /
  `PendingForRun` 的 own-action 抑制分支——语义不变。
- `pkg/state` 存储层、`pkg/process/run_executor.go`、任何迁移。
- `.claude/skills/run-forebrain/driver.sh` 与 `SKILL.md`——真机基建若因
  预存漂移失败，报告即可，不顺手修（见 Step 5 hatch）。
- verdict 枚举解析/着色、面板内展开全文——382 明确推迟，本计划不补。

## Git workflow

- 被派发执行时：进隔离 worktree（dispatch 从 HEAD 创建），按逻辑单元
  commit（conventional commits，例：
  `fix(turn): show the review's verdict line, not its opening line, on the exit-plan approval`）。
  **绝不 push、绝不 merge 进 dev/用户分支**——落地由评审方按 owner 指示做。
- 若被要求直接在主树工作区实施：owner 常设规则 no-git-commits——改动留
  工作区不 commit，报告里说明。
- 不 revert/stash/丢弃任何不是你做的改动；测试若红在你没碰的文件，先查
  `git status` 归因（仓内可能有其他代理的活跃 worktree），必要时 peer_send。

## Steps

### Step 1: 复现（只加测试，不改生产代码）

在 `pkg/turn/approval_test.go` 追加（放在
`TestLatestPlanReviewVerdictKeepsTheFirstLineVerbatim` 之后；用例表照它的
`map[string]struct{ text, want string }`，`t.Run(name, …)` 外壳照
`submit_test.go:522-537`）：

```go
// A reviewer that writes a preamble before its verdict breaks the prompt's
// first-line contract; the panel must still show the verdict line, not the
// preamble (plan 399). With no verdict marker at all, the first non-empty line
// answers as before.
func TestLatestPlanReviewVerdictSkipsPreamble(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ text, want string }{
		"preamble then verdict": {
			"修复 2 闭环验证完成，且全量宿主套件实跑纠正了我初审的一个算术疑虑：\n\n- webviewRpc.test.js: 基线 9 pass / 3 fail，修复后 12/12 pass。\n\n---\n\nVerdict: approve — 上轮三条发现全部修订到位并经实跑验证。\n\n上轮发现逐条复核\n1. 修复 3 漏写 channel 初始化 → 已修。",
			"Verdict: approve — 上轮三条发现全部修订到位并经实跑验证。",
		},
		"bold verdict mid-text": {
			"The revision checks out against the sources.\n\n**Verdict: rework** — the mechanism claim is falsified.\n\nStep 3 cannot read it.",
			"**Verdict: rework** — the mechanism claim is falsified.",
		},
		"chinese verdict mid-text": {
			"先说一句总评。\n\n**结论：approve** — 三处问题都已修正。\n\n细节略。",
			"**结论：approve** — 三处问题都已修正。",
		},
		"heading verdict": {
			"Intro line.\n\n## Verdict: approve with changes — one sentence.\n\nBody.",
			"## Verdict: approve with changes — one sentence.",
		},
		"full-width colon": {
			"前言。\n\nVerdict：approve — 一句理由。",
			"Verdict：approve — 一句理由。",
		},
		"bold closes before colon": {
			"Intro.\n\n**结论**：approve — 一句理由。",
			"**结论**：approve — 一句理由。",
		},
		"no marker falls back to first line": {
			"Just a free-form review.\n\nMore.",
			"Just a free-form review.",
		},
		"marker mid-line is not a verdict line": {
			"The verdict: approve is what the planner claimed.\n\nSecond line.",
			"The verdict: approve is what the planner claimed.",
		},
	} {
		// Each case is its own subtest: `require` stops the goroutine at the
		// first mismatch, so one shared loop body would report a single failure
		// and hide which of the eight cases the fix still misses. Go 1.22+ gives
		// each iteration its own tc, so no shadow copy is needed.
		t.Run(name, func(t *testing.T) {
			_, runs, sessionID := planReviewEventDB(t)
			appendPlanReviewedBy(t, runs, sessionID, "act-1", "rev-1", "done", "openai", "gpt-5.1", tc.text)
			verdict, ok := LatestPlanReviewVerdict(context.Background(), runs, sessionID)
			require.True(t, ok)
			require.Equal(t, tc.want, verdict.Line)
		})
	}
}
```

**Verify（红）**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -run SkipsPreamble -count=1 -v`
→ **FAIL**，`--- FAIL:` 恰好 **6 条**（`bold_closes_before_colon`、
`bold_verdict_mid-text`、`chinese_verdict_mid-text`、`full-width_colon`、
`heading_verdict`、`preamble_then_verdict`：实际值＝各自文本的首行而非
verdict 行），另 2 个 fallback 用例 pass。把失败输出留进报告＝复现证据
（复核已实测：不加 `t.Run` 时只报一条，因 `require` 立即终止且 map 顺序
随机）。若 8 个全 pass，说明根因与计划不符——STOP。

### Step 2: 引擎——verdict 行扫描（红→绿）

2a. `pkg/turn/approval.go`：把 `planReviewFirstLine`（:1689-1698）整体替换为：

```go
// planReviewVerdictLine is the review's conclusion as written: the first line
// that opens with a verdict marker — "Verdict:" or "结论:", ASCII or full-width
// colon, the English word case-insensitive — returned verbatim with its
// markdown intact. The reviewer prompt asks for that line first, but real
// reviewers sometimes write a preamble before it, so every line is checked,
// not just the first. When no line carries a marker, the first non-empty line
// answers instead, so a free-form review still shows its opening line.
func planReviewVerdictLine(text string) string {
	first := ""
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if first == "" {
			first = trimmed
		}
		if planReviewLineOpensWithVerdict(trimmed) {
			return trimmed
		}
	}
	return first
}

// planReviewLineOpensWithVerdict reports whether a line opens with the verdict
// marker, looking past the markdown decoration a reviewer may wrap it in:
// bold/italic markers anywhere, heading hashes, blockquote arrows and list
// bullets at the front. The decoration is stripped for the test only — the
// caller returns the line as written.
func planReviewLineOpensWithVerdict(line string) bool {
	bare := strings.TrimLeft(line, "#>- \t")
	bare = strings.ReplaceAll(bare, "*", "")
	bare = strings.ReplaceAll(bare, "_", "")
	bare = strings.TrimSpace(bare)
	lower := strings.ToLower(bare)
	return strings.HasPrefix(lower, "verdict:") || strings.HasPrefix(lower, "verdict：") ||
		strings.HasPrefix(bare, "结论:") || strings.HasPrefix(bare, "结论：")
}
```

2b. 调用点（:1674）改为：

```go
line := planReviewVerdictLine(payload.Text)
```

2c. `LatestPlanReviewVerdict` 的注释（:1648-1654）替换为：

```go
// LatestPlanReviewVerdict returns the conclusion line of the conversation's
// newest completed review — the verdict the planner last absorbed, which a
// later approval shows because the review itself stayed keyed to the action
// the delivery closed. Only outcome "done" with a non-empty conclusion counts;
// the conclusion is the review's verdict line ("Verdict:" / "结论:"), found
// even when a preamble precedes it, falling back to the first non-empty line
// when no verdict marker is present. The line is verbatim — real reviews write
// it in English or Chinese, plain or bold — and no verdict value is parsed out
// of it.
```

2d. `pkg/turn/model.go` 的 `PlanReviewVerdict` 注释（:718-722）替换为：

```go
// PlanReviewVerdict is the conclusion line of a completed plan review, as a
// later approval shows it: the reviewer's verdict line — verdict plus one
// sentence of justification, verbatim, found even when a preamble precedes it
// — with the model that wrote it. The line keeps its markdown; each surface
// renders it the way it renders the plan itself.
```

2e. 既有测试 `TestLatestPlanReviewVerdictKeepsTheFirstLineVerbatim`
（approval_test.go:900）改名为
`TestLatestPlanReviewVerdictKeepsTheVerdictLineVerbatim`，其注释
（:897-899）替换为：

```go
// The conclusion line is the reviewer's verdict line as written: the prompt
// makes it the verdict plus one sentence, and real reviews write it in English
// or Chinese, plain or bold, so nothing is parsed out of it.
```

四个用例（plain/bold/chinese/indented）**一字不改**——它们的 verdict 都在
首行，新逻辑下必须仍 pass。

**Verify（绿）**:
- `CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -run 'PlanReviewVerdict' -count=1` → ok（含 Step 1 新用例与全部既有用例）。
- `CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -count=1` → ok（无回归）。
- `grep -n "planReviewFirstLine" pkg/turn/approval.go` → 无输出。

### Step 3: gate 级测试——再次审批携带 verdict 行

在 `pkg/turn/approval_test.go` 追加，结构照 :935
`TestPendingExitPlanRequestCarriesLatestReviewVerdict` 的前半（建 action A →
挂评审 → `DeliverPlanReview` 关闭 → 建 action B → `gate.Pending`），仅评审
文本与断言不同：

```go
// The re-submitted approval shows the verdict line even when the review opened
// with a preamble: the user decides on the verdict, not the reviewer's lead-in
// (plan 399).
func TestPendingExitPlanRequestVerdictSkipsPreamble(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	_, runs, sessionID := planReviewEventDB(t)
	actions := &state.ActionService{DB: runs.DB}
	first, err := runs.CreateRun(ctx, sessionID, "plan the work")
	require.NoError(t, err)
	firstAction, err := actions.CreatePending(ctx, sessionID, "exit_plan_mode", map[string]any{"session_id": sessionID})
	require.NoError(t, err)
	require.NoError(t, runs.SetWaitingAction(ctx, first.ID, state.Wait{
		RunID: first.ID, ActionID: firstAction.ID, ToolName: "exit_plan_mode", ToolInputJSON: "{}",
	}))
	appendPlanReviewedBy(t, runs, sessionID, firstAction.ID, "rev-old", "done", "custom", "qwen4-max-preview",
		"修复 2 闭环验证完成，且全量宿主套件实跑纠正了我初审的一个算术疑虑：\n\nVerdict: approve — 上轮三条发现全部修订到位并经实跑验证。\n\n上轮发现逐条复核\n1. 已修。")
	_, err = DeliverPlanReview(ctx, actions, firstAction.ID)
	require.NoError(t, err)
	require.NoError(t, runs.SetStatus(ctx, first.ID, state.RunStatusDone))

	resubmitted, err := runs.CreateRun(ctx, sessionID, "resubmit the plan")
	require.NoError(t, err)
	secondAction, err := actions.CreatePending(ctx, sessionID, "exit_plan_mode", map[string]any{"session_id": sessionID})
	require.NoError(t, err)
	require.NoError(t, runs.SetWaitingAction(ctx, resubmitted.ID, state.Wait{
		RunID: resubmitted.ID, ActionID: secondAction.ID, ToolName: "exit_plan_mode", ToolInputJSON: "{}",
	}))
	gate := &PendingApprovalGate{Runs: runs, Actions: actions}

	req, err := gate.Pending(ctx, sessionID)
	require.NoError(t, err)
	require.NotNil(t, req)
	require.Empty(t, req.PlanReviews)
	require.NotNil(t, req.LatestReviewVerdict)
	require.Equal(t, "Verdict: approve — 上轮三条发现全部修订到位并经实跑验证。", req.LatestReviewVerdict.Line)
	require.Equal(t, "custom", req.LatestReviewVerdict.Provider)
	require.Equal(t, "qwen4-max-preview", req.LatestReviewVerdict.Model)
}
```

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -run 'PendingExitPlanRequest' -count=1`
→ ok（新旧用例全 pass）。再跑 TUI/gateway 回归（两端渲染逻辑未动，必须仍绿）：
- `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'ExitPlan' -count=1` → ok
- `CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'SessionApprovalRequest' -count=1` → ok

### Step 4: 真机 fixture——reviewer 回答加开场白

`.claude/skills/run-forebrain/fake_provider.py:253-259`，把：

```python
# The reviewer prompt's format contract, as a real review writes it: the
# verdict plus one sentence of justification on the first line, then the body.
PLAN_REVIEW_VERDICT = (
    "Verdict: approve with changes — the step order is sound; one verification "
    "command needs its expected output pinned.\n\n"
    "## Problems\n1. The step that runs the suite does not say what it expects.\n"
)
```

替换为：

```python
# The reviewer prompt's format contract asks for the verdict on the first line,
# but real reviewers sometimes open with a preamble instead (plan 399). The
# fixture does too, so the approval panel's verdict-line scan is what the
# plan-review scenario exercises; the verdict and body stay as plan 382 wrote
# them.
PLAN_REVIEW_VERDICT = (
    "The revision checks out against the sources; my one arithmetic doubt from "
    "the first pass is resolved by the full suite run.\n\n"
    "Verdict: approve with changes — the step order is sound; one verification "
    "command needs its expected output pinned.\n\n"
    "## Problems\n1. The step that runs the suite does not say what it expects.\n"
)
```

其余（`serve_plan_review`、turn 计数、`PLAN_REVIEWER_MARK`）一律不碰。
已 grep 核实：验收脚本（`scripts/acceptance/`）不依赖这段文本。

**Verify**: `python3 -m py_compile .claude/skills/run-forebrain/fake_provider.py` → exit 0。

### Step 5: 真机验收（driver plan-review 场景；基建失败可降级）

先读 `.claude/skills/run-forebrain/SKILL.md`。隔离 work/session/port：

```bash
export FOREBRAIN_RUN_WORK="$TMPDIR/forebrain-run-399" FOREBRAIN_RUN_SESSION=fb-399 FOREBRAIN_RUN_PORT=8794
# scratch project 必须是 git 仓库，否则 DefaultProjectTypeForRoot 判成 office、
# plan 工具未注册（plan 382 执行记录偏差②）。driver 只 mkdir -p，预创建即可复用：
mkdir -p "$FOREBRAIN_RUN_WORK/proj" && git -C "$FOREBRAIN_RUN_WORK/proj" init -q
D=.claude/skills/run-forebrain/driver.sh
$D start plan-review
```

信任提示由 `cmd_start` 自己答（`Trust this folder?` → Down Enter，见
driver.sh:145-165），不要另发按键。你只需：提交一句话（`$D submit 'plan the
change'`）→ 批准 turn#1 的 `enter_plan_mode`（`$D key Enter`，第 1 项即 Yes）。
第一屏 exit_plan_mode 审批出现后抓屏：含 `Tool: exit_plan_mode`，
`$D screen | grep -c 'Review by'` = 0。

**计划播种（必须，否则评审 ErrNoPlan、无第二屏）**。注意：plan 382 的播种
配方已过期——计划存储统一（`2d631c54`）后，目录是 `<projectRoot>/plans`，
且会话 mode 文件的 `plan_files` 必须记录所有权（`pkg/state/plan_set.go:210-228`、
`pkg/state/mode.go:51,69-75`）。

**路径要点**（复核真机实测）：状态库在 `<FOREBRAIN_HOME>/state/forebrain.state.sqlite`
（`pkg/state/db.go:228`），但 mode 文件在 **stateRoot** 下，而 stateRoot＝
`<FOREBRAIN_HOME>/workspace`（`pkg/config/primary_agent.go:87` `ActiveStateRoot`）
—— 路径是 `$FOREBRAIN_RUN_WORK/home/workspace/state/modes/<SID>.json`，
**不是** `home/state/modes/…`。该文件在 turn#1 批准 `enter_plan_mode` 之后才
由 TUI 写出，脚本建不出它；先 `ls` 确认它在，再执行下面的播种。

在**第一屏出现后、选评审之前**执行：

```bash
SID=$(sqlite3 "file:$FOREBRAIN_RUN_WORK/home/state/forebrain.state.sqlite?mode=ro" \
  "SELECT id FROM fb_sessions ORDER BY rowid DESC LIMIT 1")
PROJ_ABS=$(cd "$FOREBRAIN_RUN_WORK/proj" && pwd -P)
mkdir -p "$PROJ_ABS/plans"
printf '# Plan\n\n1. Ship the change.\n' > "$PROJ_ABS/plans/plan.md"
python3 - "$FOREBRAIN_RUN_WORK/home/workspace/state/modes/$SID.json" "$PROJ_ABS/plans/plan.md" <<'PY'
import json, sys
path, plan = sys.argv[1], sys.argv[2]
with open(path) as f:
    st = json.load(f)
files = st.get("plan_files") or []
if plan not in files:
    files.append(plan)
st["plan_files"] = files
with open(path, "w") as f:
    json.dump(st, f, indent=2)
    f.write("\n")
PY
cat "$FOREBRAIN_RUN_WORK/home/workspace/state/modes/$SID.json"   # 必须含 plan_files
```

`pwd -P` 在 macOS 上把 `/var/...` 写成 `/private/var/...`，与 TUI 侧拼出的
目录拼写不同——`samePlanDir`（`pkg/state/plan_set.go:265`）按解析后的真实
目录比对，两种拼写都认，照抄即可。

动一下光标让 overlay 重渲染后抓屏。**`Ship the change` 不是播种成功的证据**：
`approvalPlanContent`（`pkg/tui/overlays.go:2425-2437`）在 `PlanText` 为空时
自己读 `PlanFilePath`，所以只要 plan.md 存在，`plan_files` 没记录也照样显示
（复核实测：第二屏在空 `plan_files` 下已显示计划正文）。播种成功的证据是
`cat` 出的 mode 文件含 `plan_files`，以及评审真的跑起来（不报 ErrNoPlan、
出现 `Review by`）。若连 `Ship the change` 都看不到，说明播错了目录——先
排查，不要继续选评审。
按 `Down` 三次移到第 4 项「Ask another model to review this plan」再 `Enter`
（复核实测的按键序列；`$D key Down Down Down` → `$D key Enter`）→ 模型
picker `Enter` →（若出现思考强度屏再 `Enter` 取默认）→ 评审运行 → 交付 →
planner 自动重交（不需要额外按键）。轮询抓屏直到第二屏审批出现（多出第 5 项
「Ask … to review it again」、`Review by` 头在），断言：

```bash
$D screen > "$TMPDIR/screen-399.txt"
grep -A1 'Review by' "$TMPDIR/screen-399.txt" | grep -q 'Verdict: approve with changes'  # exit 0
# 开场白不得紧跟 "Review by" 头（若本修复未生效，这里会命中）：
grep -A1 'Review by' "$TMPDIR/screen-399.txt" | grep -q 'revision checks out' && echo BUG-STILL-PRESENT || true
$D stop
```

（pane 宽 120，复核实测整条 verdict 行在一行内显示、`grep -A1` 恰好取到它；
末行的 `|| true` 是给 `set -e` 脚本用的——断言成立时那行内部 `grep` exit 1。
两条断言在修复前后的判别力已实测：未修二进制 → `BUG-STILL-PRESENT`、正向
NO-MATCH；Step 2 的代码 → 正向 MATCH、负向静默。抓屏输出留存进报告。）

**降级 hatch**：若 driver 基建失败（端口/tmux/信任提示/播种被 TUI 覆写/
评审 ErrNoPlan 且排查后确认是预存基建漂移而非本改动），按 SKILL.md
troubleshooting 尝试一次；仍失败则**跳过本步**，在报告里记录卡点（命令、
错误、归因），以 Step 1–4 的测试链为验收依据。**不要**改 driver.sh、
SKILL.md 或任何 out-of-scope 文件去绕。

**Verify**: 第二屏 `Review by` 头后紧跟 verdict 行、无开场白；`$D stop` 干净
退出。或：降级 hatch 触发且卡点已留证。

### Step 6: 广域门禁＋索引

```bash
gofmt -l cmd pkg third_party plugins        # 无输出
CGO_ENABLED=1 go vet -tags fts5 ./...       # exit 0
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1 -timeout 30m
```

全量若有失败：先诊断是否预存（已知 architecture 红见 Commands 节）或他人
改动（`git status`），不属于本改动且无法归因时报告，不顺手修。最后更新
`plans/README.md` 本计划行（定点插入/编辑，不重排他行；edit 前重读现状，
仓内可能有并行代理在追加行）。

**Verify**: 门禁全绿（或唯一失败为已知预存红并留证）；README 行状态 DONE
（或按派发者指示留 IN PROGRESS）。

## Test plan

- 新测试（随 Step 落地）：
  - `pkg/turn/approval_test.go`：`TestLatestPlanReviewVerdictSkipsPreamble`
    （8 子用例：报障样本、加粗中段、中文中段、标题行、全角冒号、加粗先闭合、
    无标记回退、行中 verdict 不误匹配）、
    `TestPendingExitPlanRequestVerdictSkipsPreamble`（gate 级跨 action 携带）。
  - 改名：`TestLatestPlanReviewVerdictKeepsTheVerdictLineVerbatim`（用例不变）。
- 结构范本：approval_test.go:900（表驱动）/ :935（gate 级）。
- 回归：`./pkg/turn` 全量、`./pkg/tui -run ExitPlan`、
  `./pkg/gateway -run SessionApprovalRequest` 全绿；Step 6 全量套件。
- 失败路径：无标记评审回退首行（不空面板）；行中 "The verdict:" 不误匹配；
  既有 newest-done/failed-回退/坏 payload 跳过用例必须仍 pass。

## Done criteria

ALL must hold:

- [ ] Step 1 红态证据（6 子用例 FAIL）在报告里，Step 2 后转绿
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -count=1` exit 0
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'ExitPlan' -count=1` exit 0
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'SessionApprovalRequest' -count=1` exit 0
- [ ] `grep -n "planReviewFirstLine" pkg/turn/approval.go` 无输出；
      `grep -n "planReviewVerdictLine" pkg/turn/approval.go` 命中 helper 与调用点
- [ ] `python3 -m py_compile .claude/skills/run-forebrain/fake_provider.py` exit 0
- [ ] `gofmt -l cmd pkg third_party plugins` 无输出；`go vet -tags fts5 ./...` exit 0
- [ ] 全量 `./... -timeout 30m`（scratch home）exit 0，或唯一失败为已知预存
      architecture 红并留证
- [ ] 真机：第二屏 verdict 断言通过；或降级 hatch 触发且卡点留证
- [ ] `git status` 对照 Scope：无 in-scope 之外的源码改动（plans/README.md 除外）
- [ ] `plans/README.md` 状态行已更新

## STOP conditions

Stop and report back (do not improvise) if:

- drift check 发现**被引用区域**内容与 Current state 摘录不符（行号漂移不算）。
- Step 1 的 8 个子用例在**未改生产代码前**全 pass——根因与计划不符。
- Step 2 后既有 verdict 用例（newest-done / failed 回退 / 坏 payload /
  首行原样四例）出现非预期失败——说明扫描逻辑改了不该改的语义。
- 任一 Step 的 verify 合理修复后仍两次失败。
- 需要触碰 out-of-scope 文件（尤其 overlays.go / api_extra.go / frontend /
  subagent_defs.go / PlanReviewsForAction 语义）才能完成。
- 「评审全文含 verdict 行、只是不在首行」这一前提被源码或真机证伪。
- 发现并行代理正在改你需要的文件区域——peer_send 协调，串行或让行。

（Step 5 的 driver 基建失败走该步的降级 hatch，不是全计划 STOP。）

## Maintenance notes

- reviewer 提示词（subagent_defs.go planReviewerMethod）若改 verdict 措辞
  契约（如新增「结论」以外的标记词），`planReviewLineOpensWithVerdict`
  的前缀表要跟着扩；取行原样的设计不需要改解析。
- 首个匹配行胜出：若评审在给出自己的 verdict 之前先引用了上一轮的
  verdict 行（行首恰好是 `Verdict:`），会显示被引用的那行。真实样本未见
  此形态，接受该取舍；若出现，再议「最后一个匹配」或锚定报告结构。
- 无标记回退保留 pre-399 行为：自由措辞评审仍显示开场行，不产生空面板。
- 评审方重点 scrutinize：装饰剥离只用于匹配（`Line` 必须原样，含 `**`/`##`）；
  `PendingForRun` 的 own-action 抑制分支未被波及；deny 反馈合同未动；
  fixture 开场白不会泄漏进面板（真机负向断言）。
- 明确推迟（沿 382）：verdict 枚举解析/着色、面板内展开全文、web 恢复窗口
  全文渲染。
- 预存基建漂移（范围外，未修）：driver 的 plan-review 场景在计划存储统一
  （`2d631c54`）后需手工播种 plan 文件＋mode 文件 `plan_files`（Step 5 配方）；
  未来可把播种脚本化进 driver，本计划不做。

## Review record（2026-11-30，review-plan 复核；基线 `48106f4e`，HEAD `d1c96611`）

复核独立复现了根因，并在真机上 A/B 验证了本计划的 Step 2 代码，据此修入五处：

1. **根因确认**（不采信计划、独立探针）：往 `pkg/turn` 注入探针测试
   （`go test -overlay`，生产文件零改动），喂报障原文 →
   `LatestPlanReviewVerdict` 返回 `"修复 2 闭环验证完成，且全量宿主套件实跑
   纠正了我初审的一个算术疑虑："`，即开场白。链路每一环复核与计划一致：
   `run_executor.go:479-483` 存全文、`approval.go:1674` 取首非空行、两端只渲染
   `Line`。全仓无第二处同类提取点。
2. **Step 1 的「恰好 6 个子用例失败」原样不可能**：`require` 在循环里
   `FailNow`，只报一条且 map 顺序随机。改为 `t.Run` 隔离后实测 **6 FAIL /
   2 PASS**，与本节的说法一致。
3. **Step 5 播种路径**：mode 文件在 `<FOREBRAIN_HOME>/workspace/state/modes/`，
   不是 `<FOREBRAIN_HOME>/state/modes/`；按旧配方会 `FileNotFoundError`。
4. **Step 5 的「`Ship the change` ＝播种证据」是假证据**：overlay 自读
   `PlanFilePath`，正文显示与 `plan_files` 无关（实测）。
5. **预存红清单**：`TestTestFilesCorrespondToProductionFiles` 实测 4 个孤儿
   测试文件，非 1 个。

真机 A/B（隔离 home/端口 8794，fixture 临时改为先写开场白；未提交任何改动）：

```
未修二进制：Review by deepseek/deepseek-chat
           The revision checks out against the sources; my one arithmetic doubt …
           → 正向 grep NO-MATCH，负向 grep 命中 BUG-STILL-PRESENT
Step 2 代码（go build -overlay 换成改后的 approval.go）：
           Review by deepseek/deepseek-chat
           Verdict: approve with changes — the step order is sound; one verification …
           → 正向 MATCH，负向静默
```

修复后回归（同样用 overlay，生产文件零改动）：`./pkg/turn` 全量 ok；Step 3 的
gate 测试逐字通过；`gofmt -l`／`go vet ./pkg/turn` 净；`./pkg/tui -run ExitPlan`
与 `./pkg/gateway -run SessionApprovalRequest` ok。**Step 2 的代码形状、
Step 3 的测试与 Step 5 的两条断言均已验证可直接使用**——执行器照抄即可，
只需把 Step 1 的 `t.Run` 与 Step 5 的路径按上文执行。

## Implementation Status

**DONE — 2026-11-30 execute，tech lead 复核 APPROVE，并按 owner 指令 ff-only
落 dev `bc797fd5`（未 push），worktree／分支已清理**（执行器
`alibaba/deepseek-v4.1-flash-1017`；隔离 worktree
`.worktrees/exec-399`／分支 `exec-399`，BASE `d1c96611`；advisor 只派发与复核，
未改源码）。

提交（3 笔，均未 push）：

- `875ca84f test(turn): reproduce the verdict line being skipped for a preamble`
  （只含 `approval_test.go`，+55）
- `50f8fc7a fix(turn): show the review's verdict line, not its opening line, on
  the exit-plan approval`（`approval.go` +50/−12、`approval_test.go` +45/−4、
  `model.go` 注释 8 行）
- `bc797fd5 test(run-forebrain): open the plan-review fixture with a preamble`
  （`fake_provider.py` +7/−2）

改动逐字照计划：`planReviewFirstLine` → `planReviewVerdictLine`（首个标记行
胜出、无标记回退首非空行）＋ `planReviewLineOpensWithVerdict`（匹配时剥离
`#>-`、`*`、`_`，返回原样）；调用点与两处类型/helper 注释按 2c/2d 替换；既有
用例改名 `TestLatestPlanReviewVerdictKeepsTheVerdictLineVerbatim`，四例一字未改；
Step 1 的 8 子用例与 Step 3 的 gate 测试逐字落地。`pkg/tui`、`pkg/gateway`
wire、`frontend/`、提示词零改动。

tech lead 复核（全部在 worktree 内亲跑，非采信执行器报告）：

| 检查 | 结果 |
|---|---|
| 红态：`git checkout 875ca84f` 后 `go test ./pkg/turn -run SkipsPreamble -v` | **6 FAIL / 2 PASS**，实际值恰为各自文本首行（`修复 2 闭环验证完成…`、`Intro.`、`先说一句总评。` 等）——复现 owner 报障，且根因断在提取端 |
| `-run PlanReviewVerdict` / `-run PendingExitPlanRequest` / `./pkg/turn` 全量 | ok / ok / ok 4.4s |
| `./pkg/tui -run ExitPlan` / `./pkg/gateway -run SessionApprovalRequest` | ok 2.0s / ok 0.7s |
| `grep planReviewFirstLine pkg/turn/approval.go` | 零命中；`planReviewVerdictLine` 命中调用点 :1676 与 helper :1698，`planReviewLineOpensWithVerdict` :1720 |
| `python3 -m py_compile fake_provider.py` / `gofmt -l cmd pkg third_party plugins` / `go vet -tags fts5 ./...` | exit 0 / 无输出 / exit 0 |
| 全量 `./... -count=1 -timeout 30m`（scratch home） | 唯一红包 `pkg/architecture`，无本改动引入的失败（清单见下条） |
| 真机（worktree 二进制，隔离 `$TMPDIR/forebrain-run-399-adv`／Session `fb399adv`／端口 8795） | 第一屏 `No plan found.`＋4 选项、`Review by` 计数 0 → 播种 `proj/plans/plan.md`＋mode 文件 `plan_files`（`cat` 证实）→ Down×3+Enter 评审 → 第二屏 `Review by` 下**紧跟** `Verdict: approve with changes — …`；正向 `POSITIVE-MATCH`、负向 `NEGATIVE-CLEAN`；`$D stop` → stopped exit 0 |
| 同次真机判别力证据 | 该条 `plan_reviewed` 事件存的 `payload_json.$.text` 首行**就是开场白**（`The revision checks out against the sources; my one arithmetic doubt …`，outcome=done），面板显示的 verdict 行只能来自扫描 |

**偏差（均判为合理，未越 scope）**：

1. 新鲜 worktree 缺 `third_party/pdfium`、`third_party/libtokenizers`（gitignore），
   执行器从主树只读拷贝并按本 worktree 改 `pdfium.pc` 的 `prefix=`；只写
   worktree 内被忽略文件，`git status` 仍 clean。
2. Step 5 首次用计划原文的 `$TMPDIR/forebrain-run-399`，目录里有上一轮残留
   （旧 `plan.md`＋旧 mode 文件）而让计划正文在未播种时已显示——正是计划里
   「`Ship the change` 不是播种证据」那个陷阱；未删他人残留，换全新 work 目录
   重跑才得到干净的 `No plan found.` 首屏。
3. 提交拆分 3 笔而非 2 笔：Step 3 的 gate 测试与 2e 的用例改名同在
   `approval_test.go`，无法按 hunk 无损拆开，故并入第二个 commit；fixture 单列。

**计划文档勘误（预存事实，非本次引入）**：Commands 节「已知预存红＝
`TestTestFilesCorrespondToProductionFiles` 的 4 个孤儿测试文件」不完整。dev
HEAD（`d1c96611`）上 `pkg/architecture` 另有 3 个既红：`TestPackageShape`
（36 包 > 35）、`TestEveryPackageHasDocGo`（`pkg/appserver` 无 doc.go）、
`TestPackagesStayUnderThirtyProductionFiles`（`pkg/gateway` 36 个生产文件）——
advisor 在主树同 HEAD 复跑确认同样红，与 plan 399 无关；新鲜 worktree 里还会
多一个 `TestWebBuildLoadsNoExternalAsset`（`pkg/gateway/dist` 未构建）。四项
均留证未修（超出本计划 scope）。

**落地与清理（2026-11-30，owner 指令「合并回主树dev分支，并清理worktree/分支」）**：
主树 dev 在 `d1c96611`（＝worktree BASE）时 `git merge --ff-only exec-399` →
`d1c96611..bc797fd5`，4 文件 +151/−20，与并行代理的未提交改动零冲突；合并后
主树复跑 `./pkg/turn -run 'PlanReviewVerdict|PendingExitPlanRequest'` ok 0.7s。
已 `git worktree remove --force .worktrees/exec-399`（worktree 内仅 ignored 的
`third_party/` 拷贝未跟踪，HEAD 与 dev 同点、0 未合并提交）＋
`git branch -d exec-399`（was `bc797fd5`）。**未 push。**

**未做**：`plans/README.md` 只由 advisor 更新本行状态（执行器按派发指示跳过）；
未 push；verdict 枚举着色、面板内展开全文沿 382 继续推迟。