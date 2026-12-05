# Plan 005（落地编号 forebrain-harness plans/439）: 非 git 项目也能交接，执行子代理在项目目录原地实施

> **执行者须知**：按步骤执行，每一步跑完验证命令并确认预期输出再进入下一步。遇到「STOP 条件」里任意一条就停下报告，不要自行发挥。
> 本计划的目标仓库**不是**当前会话目录：仓库在 `/Users/doudou/workspace/unionj-cloud/forebrain-harness`（Go 1.26 + Vue，dev 分支）。当前会话目录 `/Users/doudou/workspace/hundsun/guangfa/wenquxing` 只是计划的落点，不要改它下面的任何文件。
> 完成后更新**仓库里** `plans/README.md` 的本计划状态行，并在仓库里的计划副本 `plans/439-hand-off-in-place-without-git.md` 末尾追加 `## Implementation Status` 记录（仓库既有惯例，标题用 `state.ImplementationHeading` 的字面值）。
> 下文所有相对路径都相对 worktree 根 `/Users/doudou/workspace/unionj-cloud/forebrain-harness/.worktrees/exec-439-hand-off-in-place`，除非该步另写了 `cd`。
>
> **Drift check（开工第一步，在仓库主工作区执行）**：
> `git rev-parse --short=8 HEAD` 应为 `087acdc5` 或其后代；再跑
> `git diff --stat 087acdc5 -- pkg/turn pkg/state pkg/tool pkg/run/config.go pkg/run/config_test.go pkg/gateway pkg/tui/overlays.go pkg/tui/chat_surface.go frontend/src frontend/e2e scripts/acceptance .forebrain/skills`
> 与 `git status --porcelain -- <同一组路径>`。写计划时两者均为空。若任一 in-scope 文件在 `087acdc5` 之后有改动（已提交或未提交），逐条把下文「Current state」的摘录与活代码比对；**代码形状**对不上即 STOP（只有行号漂移不算）。
> 注意：主工作区有别的会话未提交的改动（`assets/models.json`、`pkg/config/`、`pkg/process/`、`pkg/tui/setup*.go`、`pkg/tui/chat_session_test.go`、`plans/README.md`），都不在本计划范围内，不要动、不要提交。正因如此，本计划在独立 worktree 里执行。

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED
- **Depends on**: none
- **Category**: direction
- **Planned at**: commit `087acdc5`（dev），2026-12-04
- **评审**: 三轮——`plan` 子代理的独立冷读，以及 owner 指定的 `alibaba/deepseek-v4.1-flash-1017` 的两轮审批前评审；采纳的发现已全部折入，被否决的一条见「Maintenance notes」。

**Owner 裁决（2026-12-04，本会话）**

1. 去掉交接行的「git 仓库」判断条件。
2. 非 git 项目里执行子代理**原地实施**：不建 worktree、不提交、没有分支隔离。
3. 网页端 `exit_plan_mode` 审批面板的说明文案**必须与终端保持一致，不要多加**。终端的交接选择器只有一句问题（`pkg/tui/overlays.go:649`），没有说明行；所以网页那行灰字「在新的 worktree 里实施，不动当前分支」整行删除（git 项目也删），原地版不新增任何文案。
4. 验收脚本里失效的旧路径本期一并修掉（owner 原话：「1 + 所有失效的脚本本期一并修掉」），见 Step 2。
5. 契约措辞由 owner 在本计划审批时过目（附录 A、B，以及两者之间的「与 worktree 版的差异」清单；其中第 2、4 条里的「计划需要 git 时怎么办」两句是第一轮独立评审后补的，请一并定稿）。
6. 技能树 `.forebrain/skills/` 里指向同一旧路径的 6 个文件 13 处一并改；已发布的冻结快照 `.forebrain/skills/.versions/`（v1、v2）不动（owner 原话：「一并改」）。
7. `audit execute` 技能的参考文档 `pkg/skill/system_assets/audit/references/closing-the-loop.md` 本期不改，另开计划（owner 原话：「本期不改，另开计划」）。

## Why this matters

计划 283 让 `Yes, hand off to another model` 只在「项目根在 git 仓库内且有非当前模型」时出现。owner 的会话 `cli-99d28674…`（项目根 `/Users/doudou/workspace/hundsun/guangfa/wenquxing`，coding 类型，不是 git 仓库）因此整场看不到这一行，只能自己执行或反复送审。

只删判断条件会留一条死路：行会出现，但交接契约第 1 步写着「不是 git 仓库就停下」，带 `worktree` 的派发也会被引擎拒绝（`worktree dispatch needs a git repository`）。所以本计划同时给交接补上**原地实施**这条路径：项目根不在 git 仓库内时，执行子代理直接在项目目录里改，主代理照旧当技术负责人验收。git 项目的引擎行为与契约逐字不变。

## Current state

### 落点一：gate（`pkg/turn/approval.go`，`PendingForRun`）

`pkg/turn/approval.go:2086-2090`，交接行唯一的显示条件：

```go
	// The hand-off row needs a git repository (the executor's worktree)
	// and a model to hand to. The models are checked first — a session
	// with none skips the git subprocess entirely.
	req.HandOffAvailable = hasNonCurrentModel(req.PlanReviewModels) &&
		g.ProjectRoot != nil && tool.MainWorktreeRoot(ctx, g.ProjectRoot(ctx, sessionID)) != ""
```

- `tool.MainWorktreeRoot(ctx, dir)`（`pkg/tool/git_worktrees.go:43-53`）跑 `git -C <dir> worktree list --porcelain`，目录不在仓库内、git 报错或超时（2 秒）时都返回 `""`。但**刚 `git init`、还没有任何提交**的仓库会返回非空的根：`worktree list --porcelain` 照样打印 `worktree <path>` 和全零的 `HEAD 000…`（exit 0），随后 `CreateWorktree`（`:99-124`）执行 `git worktree add -b <name> <dir> HEAD`，以 `fatal: not a valid object name: 'HEAD'` 失败。所以「原地」的判据不能只看有没有根，还要看这个根有没有可供检出的提交：`git -C <根> rev-parse --verify --quiet HEAD` 成功与否（空仓库里它 exit 1，已实测）。
- 回放时的项目根由执行器注入：`pkg/run/runner.go:1542` 的 `ctx = tool.WithProjectRoot(ctx, r.ProjectRoot)`，所以真实运行里项目根在仓库内时 `ProjectRootFromContext(ctx)` 非空。
- `pkg/turn/model.go:621-626`，`ToolApprovalRequest.HandOffAvailable` 的注释同样写着「inside a git repository」。
- 既有测试把这条规则钉死：`pkg/turn/approval_test.go:1973-2057` 的 `TestPendingForRunOffersPreviousReviewAndHandOff`（git 夹具 + 「A project outside any repository cannot take a hand-off」）。

### 落点二：交接契约与回放（`pkg/tool/session_tools.go`）

- `:675`，`planHandOffBeforeDispatchSection` 第 1 条：`Confirm the project is a git repository: "git rev-parse --show-toplevel" must succeed. If it does not, stop and tell the user this hand-off needs a git repository.`
- `:679`，`planHandOffExecutorPreamble`：`Work only inside the git worktree named above. … Commit your work in the worktree, on its own branch …`
- `:681-687`，`planHandOffReportFormat`：含 `WORKTREE: path and branch` 一行。
- `:689-698`，`planHandOffReviewSection`：`Run your checks inside the executor's worktree …`、第 2 条用 `git -C <worktree> diff --stat`、第 3 条 `Read the full diff.`
- `:715-748`，单计划契约 `planHandOffContractFormat`；`:777-822`，计划集契约 `planSetHandOffContractFormat`（其中 `:785` 是 `keep each original plan readable beside its implementation record`，注意是 **its**）。两者都由上面这些共享段拼成，`:750-758` 与 `:824-829` 是两个入口函数：

```go
func HandOffPlanExecutionPrompt(planFile, modelDisplay, modelRef, effort string) string {
	return fmt.Sprintf(planHandOffContractFormat, planFile, modelDisplay, handOffArgs(modelRef, effort), state.ImplementationHeading)
}
func HandOffPlanSetExecutionPrompt(entry string, phases []string, modelDisplay, modelRef, effort string) string {
	return fmt.Sprintf(planSetHandOffContractFormat, entry, modelDisplay, phasePathBlock(phases), handOffArgs(modelRef, effort), state.ImplementationHeading)
}
```

- `:925-953`，`exit_plan_mode` 的已批准回放：读出 `handOff`（`actionHandOffModel`，`:482-507`），`state.HandOffPlan(stateRoot, sid, restored, handOff)` 落盘，再返回 `message` 与 `on_completion`。这一段上方 `:905` 已有 `projectRoot := ProjectRootFromContext(ctx)`。两条 `message` 在 `:946`、`:951`，都写着 `in its own git worktree`。

**契约在测试里怎么被钉住**（`pkg/tool/session_tools_test.go`）：

- `TestHandOffContractRendersVerbatim`（`:1087`）：单计划 worktree 版的 `want` 是一整段字面量。
- `TestHandOffPlanSetContractRendersVerbatim`（`:1345`）：计划集 worktree 版的 `want`（`:1352-1399`）是「字面量 + 拼接共享常量」拼出来的，依次拼入 `planHandOffBeforeDispatchSection`、`planHandOffExecutorPreamble`、`"\n" + planHandOffReportFormat`、`planHandOffReviewSection + "\n\n" + planHandOffVerdictSection`。
- `TestSinglePlanContractsSurviveTheSharedSections`（`:1409`）：断言五个 worktree 共享段在交接契约里各恰好出现一次。其中 `planHandOffVerdictSection` 本计划两版共用。

### 落点三：状态与循环提醒

- `pkg/state/mode.go:59-67`，`PlanHandOff{ModelID, Provider, Model, Effort}`，写入函数 `HandOffPlan`（`:172-180`），模式文件布局 `<home>/state/modes/<sid>.json`（`modePath`，`:69-75`）。
- `pkg/run/config.go:1034-1044`，`buildPlanHandOffReminder(planFile string, h state.PlanHandOff, kind string)`：完整形态调 `tool.HandOffPlanExecutionPrompt(planFile, display, ref, h.Effort)`，稀疏形态是一句写死的 `fmt.Sprintf`，含 `review the executor's worktree yourself`。计划集的对应物在 `:1114-1121`。
- 调用点 `pkg/run/config.go:954-963`：`st.PlanHandOff` 非空即走交接提醒。

### 落点四：网关

- `pkg/gateway/api_extra.go:4566-4583`：批准交接前预检 `if req == nil || !req.HandOffAvailable { http.Error(w, "hand off needs a git repository and another configured model", http.StatusBadRequest) }`。
- `pkg/gateway/approval.go:60-62`：gate 接线处的注释写着「The hand-off row needs the project's root: the executor's worktree is created from its repository …」，本计划之后过期。
- 既有测试：`pkg/gateway/api_extra_test.go:10756` `TestGatewayApproveHandOffModel`（末段断言非 git 目录返回 400 且文案含 `hand off needs a git repository`），`:10892` `TestSessionApprovalRequestCarriesPreviousReviewAndHandOff`（末段断言非 git 目录 `hand_off_available` 为 false）。两个夹具分别是 `handOffExitPlanServer`（`:10701`，git 仓库）与 `exitPlanServer`（普通目录）；前者的 doc 注释与后一个测试的 doc 注释（`:10753-10755`）也写着「needs one」。

### 落点五：网页审批面板与终端的文案对照

| 位置 | 文案 | 终端有没有 |
|------|------|------------|
| `frontend/src/components/chat/PlanApprovalDock.vue:106` | 灰字 `chat.exitPlanHandOffHint`：`在新的 worktree 里实施，不动当前分支` / `Runs in a new worktree; your branch stays as it is`（`frontend/src/locales/index.ts:2284`、`:4903`） | **没有**。终端选择器只有 `Which model should carry out this plan? (Esc to go back)`（`pkg/tui/overlays.go:649`） |
| 同文件 `:723-728` | 这行灰字的样式 `.xp-pick .hint` 及其注释，模板里只有这一个元素用它 | — |
| 钉住它的测试 | `frontend/src/components/chat/PlanApprovalDock.test.ts:212`、`frontend/e2e/exit-plan-approval.spec.ts:278` | — |
| `frontend/src/lib/api.ts:1798-1801`、`:1702-1706` | 两段注释写着「the conversation's project is a git repository」「in its own git worktree」 | — |

面板里其余的键都是按钮名、输入占位、ARIA 标签与选择器的问题文案（`chat.exitPlanHandOffChoose`、`chat.exitPlanReviewChoose` 等），终端都有对应物，不动。locale 的 zh/en 键集合由类型 `en: Record<keyof typeof zh, string>`（`index.ts:2642`）约束，两边同删即通过 typecheck，没有别的 locale 一致性测试或快照。

e2e 环境（`scripts/acceptance/web_e2e.sh`）：假模型模式装三个模型行（`:255` `deepseek/deepseek-v4-flash`、`:259` `zhipuai/glm-5.3-flash`、`:262` `deepseek/deepseek-v4-pro`），所以任何 e2e 会话都有「非当前模型」；**真模型模式只装一行**（`:251`），那时 `handOffAvailable` 为 false，规格里断言交接按钮的地方要按 `process.env.E2E_REAL_LLM === '1'` 跳过（`frontend/e2e/support.ts:170` 是既有写法）。`frontend/e2e/office-plan-approval.spec.ts:112-120` 现在断言「非 git 目录里交接按钮不出现」，本计划之后这条必须翻转为出现。

### 落点六：验收脚本的旧路径（现存故障）

`scripts/acceptance/web_e2e.sh:248` 写的是 `SEED="$REPO/.claude/skills/run-forebrain/model_seed.sh"`。这个文件在提交 `6a60e71b`（2026-12-01）已改名到 `.forebrain/skills/run-forebrain/`，仓库里没有 `.claude/` 目录，脚本在装模型行时因 `set -euo pipefail` 直接退出——主工作区现在也是坏的。同样指向旧路径的还有 `scripts/acceptance/driver.sh:68`、`live_subagent.sh:12`（注释）与 `:107`、`memories_search.sh:116`、`native_advisor_workflows.sh:1221`、`read_image.sh:173`、`read_pdf.sh:128`。新位置下 `model_seed.sh` 与 `driver.sh` 都在。活的技能树里还有同一旧路径的 13 处：`.forebrain/skills/run-forebrain/SKILL.md`（`:7`、`:45`、`:134`、`:162`、`:229`、`:270`）、`run-forebrain/mcp_acc.sh`（`:4` 注释、`:41`、`:98`）、`run-forebrain/p8.sh:66`、`run-forebrain/paint_dump_test.go.tmpl:3`、`tui-render-ab-verify/SKILL.md:21`、`tui-render-ab-verify/scripts/drive-card.sh:20`。冻结快照 `.forebrain/skills/.versions/` 下（run-forebrain 的 v1、v2 与 tui-render-ab-verify 的 v1）也有同样多的旧路径，那是已发布版本的存档，不动。

### 落点七：构建输入不在 git 里

`third_party/pdfium/`（`.gitignore:19`）与 `third_party/libtokenizers/`（`.gitignore:15`）被忽略，新建的 worktree 里没有。除 `./pkg/state` 外，本计划要测的包都经 cgo 依赖 pdfium（`pkg-config: pdfium`），需要 `PKG_CONFIG_PATH`；主工作区现在能直接 `go test` 是靠热构建缓存。仓库自己的做法是 `Makefile:43-56`（`test` 目标导出 `PKG_CONFIG_PATH`、`CGO_CFLAGS`、`CGO_LDFLAGS`）与 `web_e2e.sh:62-78`；并行的 `exec-438` worktree 是把主工作区的 `third_party/pdfium/darwin_arm64` 拷过去、`libtokenizers` 做绝对路径符号链接。

### 终端

`pkg/tui/overlays.go:322-328` 与 `:375-377`、`pkg/tui/chat_surface.go:622-629`：行只在 `req.HandOffAvailable` 为真时追加，逻辑不动，只改注释。

### 仓库惯例（执行者照此写）

- **契约 golden 逐字钉**：`TestHandOffContractRendersVerbatim` 的注释原话是「the words are the owner-approved execute variant (2026-11-10), so a drifted sentence here is a behavior change, not a wording tweak」。**worktree 版渲染必须保持逐字不变，worktree 版两个 golden 的 `want` 一个字符都不能改。**原地版照它们的样子各写一个新 golden。
- **测试替身用包级变量**：先例 `shellDiffGit`（`pkg/tool/shell_diff_test.go:503` 用 `t.Cleanup` 还原）。
- **提交信息**：Conventional Commits，见 `git log --oneline -8`（`feat(web): …`、`feat(tui): …`、`docs(plans): …`）。
- **计划目录**：仓库的 `plans/` 被 `.gitignore` 忽略，`git status` 看不到对它的改动。

## Commands you will need

**每个 Go 命令前先在 worktree 根执行下面这段**（Go 不在默认 PATH；pdfium 的 pkg-config 与 Makefile 同款）：

```bash
export PATH=$PATH:/usr/local/go/bin
PDFIUM_DIR="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export PKG_CONFIG_PATH="$PDFIUM_DIR${PKG_CONFIG_PATH:+:$PKG_CONFIG_PATH}"
export CGO_CFLAGS="-I$PDFIUM_DIR/include"
export CGO_LDFLAGS="-L$PDFIUM_DIR/lib -lpdfium"
```

新 worktree 的第一次编译是冷的，每条命令可能要几分钟。链接器打印的 `ld: warning` 是噪音。frontend 的三条先 `cd frontend`。

| 用途 | 命令 | 成功时的预期 |
|------|------|--------------|
| 格式 | `gofmt -l pkg cmd` | 无输出 |
| 静态检查 | `go vet -tags fts5 ./pkg/turn ./pkg/state ./pkg/tool ./pkg/run ./pkg/gateway ./pkg/tui` | exit 0 |
| Go 测试（三包全量） | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/turn ./pkg/state ./pkg/tool -count=1` | 三行 `ok` |
| Go 测试（run，聚焦） | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run 'HandOff\|PlanSet\|Reminder' -count=1` | `ok` |
| Go 测试（gateway，聚焦） | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'HandOff\|SessionApprovalRequest' -count=1` | `ok` |
| Go 测试（tui，聚焦） | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestExitPlan\|TestPlanHandOff\|TestCodingExitPlan\|TestOfficeExitPlan' -count=1 -timeout 20m` | `ok` |
| 前端依赖 | `pnpm install --frozen-lockfile` | exit 0 |
| 前端类型 | `pnpm typecheck` | exit 0 |
| 前端单测 | `pnpm test -- PlanApprovalDock` | 全部通过 |
| 网页 e2e（真二进制 + 真 Chrome） | 回 worktree 根，换一组没被占用的端口与工作目录（别的会话可能在跑同一脚本）：`FOREBRAIN_E2E_WORK="${TMPDIR:-/tmp}/forebrain-web-e2e-439" FOREBRAIN_E2E_GW_PORT=8771 FOREBRAIN_E2E_LLM_PORT=8772 FOREBRAIN_E2E_PROXY_PORT=8773 FOREBRAIN_E2E_SPEC="e2e/exit-plan-approval.spec.ts e2e/office-plan-approval.spec.ts" scripts/acceptance/web_e2e.sh` | 全部通过，0 failed |

`web_e2e.sh` 自己设置 `PKG_CONFIG_PATH`、`CGO_CFLAGS` 并 `unset CGO_LDFLAGS`（`:62-78`），不受上面那段的影响。

## Scope

**In scope**（仓库相对路径，只有这些能改）：

- `pkg/state/mode.go`、`pkg/state/mode_test.go`
- `pkg/turn/model.go`、`pkg/turn/approval.go`、`pkg/turn/approval_test.go`
- `pkg/tool/session_tools.go`、`pkg/tool/session_tools_test.go`
- `pkg/run/config.go`、`pkg/run/config_test.go`
- `pkg/gateway/api_extra.go`、`pkg/gateway/api_extra_test.go`、`pkg/gateway/approval.go`（后者只改注释）
- `pkg/tui/overlays.go`、`pkg/tui/chat_surface.go`（只改注释）
- `frontend/src/lib/api.ts`（只改两段注释）
- `frontend/src/components/chat/PlanApprovalDock.vue`（删一行模板与一条样式）
- `frontend/src/locales/index.ts`（删两个键）
- `frontend/src/components/chat/PlanApprovalDock.test.ts`
- `frontend/e2e/office-plan-approval.spec.ts`、`frontend/e2e/exit-plan-approval.spec.ts`
- `scripts/acceptance/web_e2e.sh`、`driver.sh`、`live_subagent.sh`、`memories_search.sh`、`native_advisor_workflows.sh`、`read_image.sh`、`read_pdf.sh`，以及技能树 `.forebrain/skills/run-forebrain/SKILL.md`、`mcp_acc.sh`、`p8.sh`、`paint_dump_test.go.tmpl`、`.forebrain/skills/tui-render-ab-verify/SKILL.md`、`scripts/drive-card.sh`（这 13 个文件只把旧路径 `.claude/skills/run-forebrain` 换成 `.forebrain/skills/run-forebrain`，别的一个字符不动）
- `plans/439-hand-off-in-place-without-git.md`（本计划的副本）、`plans/README.md`、`plans/283-plan-approval-hand-off-and-review-again.md`（只加一条修订注）

**Out of scope**（不要碰，哪怕看着相关）：

- `pkg/run/subagent.go` 的派发与 worktree 语义、`pkg/tool/git_worktrees.go`：原地交接就是不传 `worktree` 参数，派发本身不用改。
- 自执行契约 `planExecutionContractFormat` / `planSetExecutionContractFormat`（`session_tools.go:592`、`:624`）与计划评审的 `planReviewWriteScope`（`subagent.go:5512`）。
- 审批请求的线上形状：不新增 `hand_off_in_place` 之类的字段。网页不再显示说明行，没有任何界面需要知道这次是不是原地，回放自己就能得到这个事实。
- 终端的任何文案、`editors/`（VS Code 扩展复用网页构建）、除表中那两个键以外的任何 locale 键。
- 任何「自动 `git init`」的做法：把用户目录变成仓库不是执行者该做的事。
- `.forebrain/skills/.versions/**` 里同样的旧路径：已发布版本（run-forebrain 的 v1、v2 等）的冻结存档，不在「脚本」之列，不动，只在报告里提一句。
- `pkg/skill/system_assets/audit/references/closing-the-loop.md`（`audit execute` 的参考文档，`:24` 写着无法派发到隔离 worktree 就转人工执行）：那是另一条入口，只在用户显式执行 `audit execute <计划>` 时用到，非 git 项目里它明说并转人工、不是死路；它的 `:5` 写明宿主注入的交接契约优先。owner 裁决本期不改，另开计划。
- `pkg/architecture` 的既有失败 `TestTestFilesCorrespondToProductionFiles`，与本计划无关，不要顺手修。

## Git workflow

- 在主工作区执行 `git worktree add .worktrees/exec-439-hand-off-in-place -b exec-439-hand-off-in-place HEAD`，之后全部改动都在这个 worktree 里（环境搭建见 Step 1）。
- 按逻辑单元提交，Conventional Commits（`chore(scripts): …`、`feat(turn): …`、`feat(tool): …`、`feat(web): …`、`docs(plans): …`）。
- 不要 push，不要合并进 dev，不要删 worktree：合并是 owner 的决定。
- Step 0 与 Step 1 改的是被忽略的 `plans/`、`third_party/`，不会进提交，这是预期的。

## 设计（一句话版）

`HandOffAvailable` 只看「有没有非当前模型」，与项目在不在 git 仓库无关。回放时探一次项目根并落盘 `state.PlanHandOff.InPlace`：拿不到「可供开出 worktree 的 git 仓库」——项目不在任何仓库里，或者所在的仓库还没有任何提交——就记为真，契约选原地版，循环提醒只读这个字段。旧的模式文件没有这个字段，解码为 false，走 worktree 版，这是对的：过去的交接只可能在有提交的仓库里被批准。

## Steps

### Step 0: 把计划登记进仓库 backlog

在仓库主工作区执行（`plans/` 被忽略，不算 worktree 的改动）。

1. 跑 `ls plans | grep -E '^[0-9]{3}-' | sort | tail -3`。写计划时最大编号是 `438`，所以本计划编号 `439`；若已有更大的编号，取「最大编号 + 1」，并把下文的 439 全部换成它。
2. 把本文件复制为 `plans/439-hand-off-in-place-without-git.md`。
3. 在 `plans/README.md` 的状态表里照相邻行的七列格式加一行（Plan 链接、一句话摘要、`Direction`、`TODO`、`P1`、`M`、`MED`）。README 常被并行会话改动，写入前重读。
4. 在 `plans/283-plan-approval-hand-off-and-review-again.md` 的「语义 1」（`:149` 那条「交接可用性」）下方加一条引用块：`> **2026-12-04 修订（计划 439）**：owner 裁决去掉「项目根在 git 仓库内」这半个条件。HandOffAvailable 只看非当前模型；项目根不在 git 仓库内时交接照常出现，执行子代理原地实施（state.PlanHandOff.InPlace），契约与测试见 439。网页交接选择器的灰字说明同时删除（网页说明文案与终端保持一致）。`

**Verify**：`ls plans/439-hand-off-in-place-without-git.md` 打印该文件；`grep -c '439-hand-off-in-place-without-git' plans/README.md` 输出 `1`；`grep -c '2026-12-04 修订（计划 439）' plans/283-plan-approval-hand-off-and-review-again.md` 输出 `1`。

### Step 1: 建 worktree 并补齐被忽略的构建输入

在仓库主工作区执行：

```bash
git worktree add .worktrees/exec-439-hand-off-in-place -b exec-439-hand-off-in-place HEAD
cd .worktrees/exec-439-hand-off-in-place
mkdir -p third_party/pdfium
cp -R /Users/doudou/workspace/unionj-cloud/forebrain-harness/third_party/pdfium/darwin_arm64 third_party/pdfium/
ln -s /Users/doudou/workspace/unionj-cloud/forebrain-harness/third_party/libtokenizers third_party/libtokenizers
```

然后在 worktree 根执行「Commands you will need」表前的那段环境设置，再跑一次热身编译。

**Verify**：`ls third_party/pdfium/darwin_arm64/pdfium.pc` 打印该文件；`ls third_party/libtokenizers/darwin_arm64` 打印目录内容；`git status --porcelain` 无输出（两个路径都被忽略）；热身：`CGO_ENABLED=1 go build -tags fts5 ./pkg/tool` exit 0。

### Step 2: 修掉验收脚本与技能树里的旧路径（owner 裁决一并修）

把 `.claude/skills/run-forebrain` 全部换成 `.forebrain/skills/run-forebrain`，只改路径字符串，不动别的。验收脚本 7 个文件 8 处：

| 文件 | 行 |
|------|----|
| `scripts/acceptance/web_e2e.sh` | `:248` |
| `scripts/acceptance/driver.sh` | `:68` |
| `scripts/acceptance/live_subagent.sh` | `:12`（注释）、`:107` |
| `scripts/acceptance/memories_search.sh` | `:116` |
| `scripts/acceptance/native_advisor_workflows.sh` | `:1221` |
| `scripts/acceptance/read_image.sh` | `:173` |
| `scripts/acceptance/read_pdf.sh` | `:128` |

技能树 6 个文件 13 处（owner 裁决一并改；`.versions/` 下的冻结存档不动）：

| 文件 | 行 |
|------|----|
| `.forebrain/skills/run-forebrain/SKILL.md` | `:7`、`:45`、`:134`、`:162`、`:229`、`:270` |
| `.forebrain/skills/run-forebrain/mcp_acc.sh` | `:4`（注释）、`:41`、`:98` |
| `.forebrain/skills/run-forebrain/p8.sh` | `:66` |
| `.forebrain/skills/run-forebrain/paint_dump_test.go.tmpl` | `:3`（注释） |
| `.forebrain/skills/tui-render-ab-verify/SKILL.md` | `:21` |
| `.forebrain/skills/tui-render-ab-verify/scripts/drive-card.sh` | `:20` |

单独一条提交：`chore: point the acceptance scripts and the run-forebrain skill at .forebrain/skills/run-forebrain`。本计划只实际运行 `web_e2e.sh`（Step 11）；其余脚本与技能各自的流程不在本计划里跑。

**Verify**：`git grep -n '\.claude/skills/run-forebrain' -- scripts .forebrain/skills ':!.forebrain/skills/.versions'` 无输出；`git diff --stat -- scripts .forebrain/skills | tail -1` 显示 `13 files changed`（正常是 21 增 21 删；每个文件只应有路径字符串这一类改动）；`for f in scripts/acceptance/*.sh .forebrain/skills/run-forebrain/*.sh .forebrain/skills/tui-render-ab-verify/scripts/*.sh; do bash -n "$f" || echo "BAD $f"; done` 无输出；`ls .forebrain/skills/run-forebrain/model_seed.sh .forebrain/skills/run-forebrain/driver.sh .forebrain/skills/run-forebrain/fake_provider.py .forebrain/skills/run-forebrain/paint_dump.sh` 打印四个文件。

### Step 3: 状态加 `InPlace`

`pkg/state/mode.go`，`PlanHandOff` 的 `Effort` 字段之后加：

```go
	// InPlace records that the hand-off runs in place: the project root was
	// outside any git repository when the user approved, so the executor
	// works directly in the project directory — no worktree, branch or
	// commit. A mode file written before the field existed decodes with
	// false, which is right: those hand-offs could only be approved inside
	// a repository.
	InPlace bool `json:"in_place,omitempty"`
```

`pkg/state/mode_test.go` 新增 `TestHandOffPlanRecordsWhereTheExecutorRuns`：

- 第一段照 `TestHandOffPlanRecordsTheEffort`（`:528`）：`HandOffPlan` 传入 `InPlace: true`，`Get` 读回 `stored.PlanHandOff.InPlace` 为 true。
- 第二段照同测试里旧文件的写法（`:561-566`，注意**不是** `:507-518` 那份——它没有 `plan_hand_off`，取 `.InPlace` 会空指针）：在 `<home>/state/modes/sid-legacy-inplace.json` 写入
  `{"mode":"agent","has_exited_plan":true,"plan_hand_off":{"model_id":"llm_row2","provider":"zhipuai","model":"glm-5.3"}}` 加一个换行，读回后断言 `old.PlanHandOff != nil && !old.PlanHandOff.InPlace`。

**Verify**：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state -run 'TestHandOffPlan' -count=1 -v 2>&1 | grep -c '^--- PASS: TestHandOffPlan'` 输出 `3`。

### Step 4: gate 去掉 git 条件（`pkg/turn`）

1. `pkg/turn/approval.go:2086-2090` 换成：

```go
	// A hand-off needs somewhere to hand to: a model that is not the
	// conversation's own. Where the project lives no longer decides it
	// (plan 439) — a project outside any repository hands off in place.
	req.HandOffAvailable = hasNonCurrentModel(req.PlanReviewModels)
```

   `:1938-1944`（`ProjectRoot` 字段的注释）整段换成：

```go
	// ProjectRoot resolves the root of the project the session works in. The
	// gate uses it to locate the project's plans/ directory (the plans this
	// conversation owns live there). Nil, or returning an empty string, falls
	// back to the state-area plans/ directory. Whether a hand-off runs in a
	// worktree or in place is settled when the approved exit replays, not here.
```

2. `pkg/turn/model.go:621-626`，`HandOffAvailable` 的注释换成：

```go
	// HandOffAvailable reports whether the user may hand this plan to another
	// model (语义 1, plan 439): at least one configured model is not the
	// conversation's current one. Where the project lives does not decide
	// it; a project outside any repository hands off in place.
	HandOffAvailable bool
```

3. `pkg/turn/approval_test.go` 的 `TestPendingForRunOffersPreviousReviewAndHandOff`（`:1973-2057`）就地改写，不再需要 git 夹具：
   - doc comment（`:1973-1977`）换成：`TestPendingForRunOffersPreviousReviewAndHandOff pins the gate's two facts: PreviousPlanReview is the newest continuable review whose model is still configured, and HandOffAvailable needs a model that is not the current one — and nothing else: a project outside any repository offers the hand-off too and runs it in place (plan 439).`
   - 删除 `exec.LookPath("git")` 那段跳过逻辑、`repo := t.TempDir()`、`git := func(...)` 与两次 git 调用。`home`、两个 `t.Setenv`、`models`、`runs`、`at` 保留。
   - `ProjectRoot` 改成 `func(context.Context, string) string { return t.TempDir() }`（一个不在任何仓库里的项目根）；删掉 `gitCalls` 变量、`before := gitCalls` 与两处 `require.Equal(t, …, gitCalls…)`。
   - 第一段断言换成 `require.True(t, req.HandOffAvailable, "plan 439: a project outside any repository still offers the hand-off")`；`PreviousPlanReview` 的三条断言不动。
   - 「The review's model left the configuration」一段不动。
   - 把「Only the current model configured」与「A project outside any repository cannot take a hand-off」两段并成一段：`gate.ReviewModels` 只返回当前模型（`models[:1]`），`require.False(t, req.HandOffAvailable)`，注释 `// Only the current model configured: no hand-off.`
   - `os/exec` 在该文件只剩被删的两处用到，删掉这个 import（`context`、`time` 仍在用，保留）。

**Verify**：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -run 'TestPendingForRunOffersPreviousReviewAndHandOff|TestDecideHandOff|TestHandOffAnswer|TestSameHandOff' -count=1 -v 2>&1 | grep -E '^(--- |ok|FAIL)'` 每个 `--- ` 都是 `PASS`，末行 `ok`。

### Step 5: 契约加原地版，回放记下 `InPlace`（`pkg/tool/session_tools.go`）

1. **原地判定及其测试替身**。在 `HandOffPlanExecutionPrompt` 上方加：

```go
// handOffRunsInPlace decides where an approved hand-off's executor works.
// It is true — the executor works directly in the project directory — when
// the project root is outside any repository, or inside one that has no
// commit for a worktree to start from (a fresh `git init` answers
// `git worktree list` with a root and an all-zero HEAD, and the dispatch
// would then fail on `worktree add … HEAD`). A test swaps it to pin either
// contract without building a repository fixture.
var handOffRunsInPlace = defaultHandOffRunsInPlace

func defaultHandOffRunsInPlace(ctx context.Context, projectRoot string) bool {
	root := MainWorktreeRoot(ctx, projectRoot)
	return root == "" || !repoHasCommit(ctx, root)
}

// repoHasCommit reports whether the repository at dir has a commit a new
// worktree can be checked out from: HEAD resolves there.
func repoHasCommit(ctx context.Context, dir string) bool {
	out, err := shellDiffRun(ctx, shellDiffDiscoveryEnv(), worktreeGitTimeout, nil,
		"-C", dir, "rev-parse", "--verify", "--quiet", "HEAD")
	return err == nil && strings.TrimSpace(out) != ""
}
```

   `shellDiffRun`、`shellDiffDiscoveryEnv`、`worktreeGitTimeout` 都是同包现成的（`pkg/tool/shell_diff.go:217`、`:188`，`pkg/tool/git_worktrees.go:36`）。

2. **两个入口函数各加一个 `inPlace bool`**，放在最后：`HandOffPlanExecutionPrompt(planFile, modelDisplay, modelRef, effort string, inPlace bool)`、`HandOffPlanSetExecutionPrompt(entry string, phases []string, modelDisplay, modelRef, effort string, inPlace bool)`。函数上方的 doc comment 各补一句说明 `inPlace` 选哪一版契约。
3. **原地版的措辞**以附录 A（单计划全文）与附录 B（计划集全文、两条 `message`、稀疏提醒）为准，逐字照写。与 worktree 版相同的句子（「The model and thinking level in that call …」、`planHandOffVerdictSection`、第 4 条「Audit the new tests」及其后的「Documented deviations …」、收尾报告里除 `WORKTREE` 行之外的四行）**只保留一份**，两版共用，不要抄第二遍。怎么切分常量由执行者决定，硬约束只有一条：`inPlace == false` 时两个入口的返回值与改前逐字相同，由原 golden 证明。
4. **回放**（`:925-953`）。`if handedOff {` 之后、`state.HandOffPlan(...)` 之前加：

```go
				// Where the executor works is settled here, once, from the
				// project root the plan was written under: with no repository
				// that can start a worktree, the hand-off runs in place (plan
				// 439), and the recurring reminder reads the recorded fact back.
				handOff.InPlace = handOffRunsInPlace(ctx, strings.TrimSpace(projectRoot))
```

   然后两处调用改成 `HandOffPlanExecutionPrompt(planFile, display, ref, handOff.Effort, handOff.InPlace)` 与 `HandOffPlanSetExecutionPrompt(planFile, planSet.PhasePaths(), display, ref, handOff.Effort, handOff.InPlace)`；`:946`、`:951` 两条 `message` 按 `handOff.InPlace` 二选一（原地版见附录 B），原文一字不改地留在 `false` 分支。
5. **让既有测试重新编译并通过**（`pkg/tool/session_tools_test.go`）。两个入口函数在这个测试文件里的直接调用点共六处，都在末尾补 `false`：`:1088`、`:1157`、`:1348`、`:1400`、`:1423`（`TestSinglePlanContractsSurviveTheSharedSections`）、`:1502`（`TestExitPlanModeHandedOffSetCarriesTheSetContract`）；非测试的调用点只有 `pkg/run/config.go:1043`、`:1120` 两处，由 Step 7 处理。**`:1087` 与 `:1345` 两个 golden 的 `want` 不许改。**另有三个回放测试原本钉的是 worktree 版，函数体开头都加两条语句：`handOffRunsInPlace = func(context.Context, string) bool { return false }` 与 `t.Cleanup(func() { handOffRunsInPlace = defaultHandOffRunsInPlace })`：`TestExitPlanModeHandOffRecordsTheRowAndReturnsTheContract`（`:1172`）、`TestExitPlanModeHandOffCarriesThePickedLevelIntoTheContract`（`:1226`，它的断言与版本无关，但它是为 worktree 版写的，换上替身让它继续跑自己原本的那一版）与 `TestExitPlanModeHandedOffSetCarriesTheSetContract`（`:1483`）。

**Verify**：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run 'HandOff|HandedOff|ActionHandOffModel|SinglePlanContracts' -count=1 -v 2>&1 | grep -E '^(--- |ok|FAIL)'` 每个 `--- ` 都是 `PASS`，末行 `ok`。

### Step 6: 原地版的 golden 与回放测试（`pkg/tool/session_tools_test.go`）

- `TestHandOffInPlaceContractRendersVerbatim`：照 `:1087` 的测试，参数 `"/plans/283/plan.md"`、`"zhipuai/glm-5.3"`、`"llm_row2"`、`"xhigh"`、`true`。`rendered` 与附录 A 全文逐字相等（末尾没有换行）；不含 `%!`；不含 `.worktrees`、`git diff`、`git status --porcelain`、`WORKTREE:`、`Confirm the project is a git repository`、`Read the full diff`；含 `subagent_run`、`model "llm_row2", reasoning_effort "xhigh"`、`FILES CHANGED: list, with what changed in each file`、`CHANGES: in place in the project directory, nothing committed`、`state.ImplementationHeading`。再断言 `effort` 传 `""` 时只少 `, reasoning_effort "xhigh"`。
- `TestHandOffPlanSetInPlaceContractRendersVerbatim`：照 `:1345` 的测试，`entry`、`phases` 相同，末参 `true`；`rendered` 与附录 B 的计划集全文逐字相等。`want` 可以照 `:1352-1399` 的写法拼（字面量 + Step 5 新建的原地共享常量），也可以整段字面量，结果必须与附录 B 相同。另断言不含 `WORKTREE:`、`.worktrees`、`merged into the checkout`。
- 在 `TestSinglePlanContractsSurviveTheSharedSections`（`:1409`）末尾补一段：`inPlace := HandOffPlanExecutionPrompt("/plans/283/plan.md", "zhipuai/glm-5.3", "llm_row2", "xhigh", true)`。对每个**原地**共享段断言 `strings.Count(inPlace, section) == 1` 且 `strings.Count(hand, section) == 0`（`hand` 是该测试里已有的 worktree 版渲染结果）；对四个 **worktree 专属**共享段（`planHandOffBeforeDispatchSection`、`planHandOffExecutorPreamble`、`planHandOffReportFormat`、`planHandOffReviewSection`）断言 `strings.Count(inPlace, section) == 0`。`planHandOffVerdictSection` 两版共用，在两边都恰好出现一次，该测试已有的断言已经覆盖，不要放进「0 次」的列表。
- `TestHandOffRunsInPlaceWithoutUsableHistory`：钉默认判定本身，全程不换替身。照 `pkg/turn/approval_test.go` 里原 git 夹具的写法（`exec.LookPath("git")` 失败则 `t.Skip`；`session_tools_test.go` 现在 import 了 `os` 但没有 `os/exec`，要补上这个 import），三个断言：① 一个普通临时目录 → `handOffRunsInPlace(ctx, dir)` 为 true；② 另一个临时目录 `git init -q` 之后（**没有提交**）→ 仍为 true（`git worktree list --porcelain` 对它返回非空根，但 `HEAD` 解析不出来，派发会死在 `not a valid object name: 'HEAD'`）；③ 再做一次 `-c user.name=t -c user.email=t@example.com commit -q --allow-empty -m init` 之后 → false。
- `TestExitPlanModeHandOffOutsideARepositoryRunsInPlace`：照 `:1172` 的测试，**不换替身**（夹具的 ctx 没有 `WithProjectRoot`，项目根为空，默认判定直接为 true、不跑 git）。断言：`message` 等于附录 B 的单计划原文（`zhipuai/glm-5.3`）；`on_completion == HandOffPlanExecutionPrompt(officePlanFile(home), "zhipuai/glm-5.3", "llm_row2", "", true)`（该夹具的单计划文件就是 `officePlanFile(home)`，`:683`，与工具内部 `planSet.EntryPath()` 是同一个字符串）；`on_completion` 不含 `.worktrees`；`final.PlanHandOff.InPlace` 为 true。
- `TestExitPlanModeHandedOffSetOutsideARepositoryRunsInPlace`：照 `:1483` 的测试，不换替身，`message` 与 `on_completion` 断言原地版（`HandOffPlanSetExecutionPrompt(index, phases, "zhipuai/glm-5.3", "llm_row2", "xhigh", true)`），`final.PlanHandOff.InPlace` 为 true。
- 在 `:1172` 的测试里补一条 `if final.PlanHandOff.InPlace { t.Fatal("a git-backed project must not record an in-place hand-off") }`。

**Verify**：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run 'HandOff|HandedOff|ActionHandOffModel|SinglePlanContracts' -count=1 -v 2>&1 | grep -E '^(--- |ok|FAIL)'` → Step 5 那一题的用例之外多出 5 个 `--- PASS`，末行 `ok`。

### Step 7: 循环提醒跟着走（`pkg/run/config.go`、`config_test.go`）

1. `buildPlanHandOffReminder`（`:1034-1044`）签名不变：完整形态的调用补 `h.InPlace`；稀疏形态按 `h.InPlace` 二选一，现有的 `fmt.Sprintf` 留在原地作为 worktree 分支，前面加一个原地分支，写法与文案见附录 B 末尾。
2. `buildPlanSetHandOffReminder`（`:1114-1121`）：完整形态的调用补 `h.InPlace`；稀疏形态不含 worktree 字样，不动。
3. `config_test.go`：`TestPlanSetHandOffReminderIsTheSetContract`（`:3224`）里 `tool.HandOffPlanSetExecutionPrompt(..., "xhigh")`（`:3240`）补 `false`。`TestPlanHandOffReminderIsTheTechLeadContract` 里对 `buildPlanHandOffReminder` 的两处调用（`:2954`、`:2963`）签名没变，不用动。两处的 `want` 字符串不改。
4. 在 `TestPlanHandOffReminderIsTheTechLeadContract` 末尾补两段：① 把状态改成 `PlanHandOff{ModelID: "llm_row2", Provider: "zhipuai", Model: "glm-5.3", InPlace: true}`（`state.Set` 之后要照该测试开头的写法重新 `seedPlanFile`），**新建**一个 `capturingLLM` 与一个 `wrapPlanModeLLMFor(…, home, "", state.ProjectTypeCoding)`（照同测试里 `inner3`/`w3` 的写法；不要复用前面的 `inner`，否则 `allReminderText` 会同时含 worktree 版提醒，「不含 `.worktrees`」的断言会失败），`Execute` 后提醒文本含 `You are the tech lead for an approved plan` 与 `directly in the project directory`，不含 `.worktrees`、`review the executor's worktree`；② `buildPlanHandOffReminder("/plans/p/plan.md", state.PlanHandOff{ModelID: "llm_row2", Provider: "zhipuai", Model: "glm-5.3", InPlace: true}, "sparse")` 含 `planImplementationReminderMarker`、`state.ImplementationHeading` 与 `review the executor's changes in the project directory yourself`。
5. 照 `TestPlanSetOfficeFollowThroughUsesItsOwnWording`（`:3258`）用字面量夹具的写法新增 `TestPlanSetHandOffReminderInPlaceIsTheInPlaceSetContract`：`set := state.PlanSet{Entry: state.PlanFile{Path: "/p/plans/README.md"}, Phases: []state.PlanFile{{Path: "/p/plans/001.md"}, {Path: "/p/plans/002.md"}}}`，`h := state.PlanHandOff{ModelID: "llm_row2", Provider: "zhipuai", Model: "glm-5.3", Effort: "xhigh", InPlace: true}`；断言 `buildPlanSetHandOffReminder(set, h, 0, len(set.Phases), "", "full")` 等于 `planImplementationReminderMarker + "\n\n" + tool.HandOffPlanSetExecutionPrompt(set.EntryPath(), set.PhasePaths(), "zhipuai/glm-5.3", "llm_row2", "xhigh", true)`，且不含 `.worktrees`；稀疏形态 `buildPlanSetHandOffReminder(set, h, 0, 2, "", "sparse")` 不含 `worktree`（它本来就不含，这条只是钉住）。

**Verify**：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run 'HandOff|PlanSet|Reminder' -count=1 -v 2>&1 | grep -E '^(--- FAIL|ok|FAIL)'` 只有 `ok`。

### Step 8: 网关（`pkg/gateway/api_extra.go`、`api_extra_test.go`）

1. `:4567-4569` 的注释换成：`// A hand-off is validated against the gate before it resolves anything: the row must still be offered (a model that is not the conversation's own), exactly as the terminal's picker offers it.`；`:4582` 的文案换成 `"hand off needs another configured model"`。
2. `api_extra_test.go`：`handOffExitPlanServer` 的 doc 注释（`:10701-10703`）换成 `// handOffExitPlanServer is exitPlanServer with the project rooted in a real git repository, which since plan 439 only decides where the executor works.`；`TestGatewayApproveHandOffModel` 的 doc 注释（`:10753-10755`）换成 `// A hand-off approval names a row the gate offered; anything less is refused before the action resolves, and a valid one lands in the action's answer for the replay to read.`
3. `TestGatewayApproveHandOffModel`（`:10756`）最后一段：非 git 目录的批准现在成功，注释换成 `// A project outside any repository hands off in place (plan 439).`，把接收元组写成 `plain, _, plainActions, plainAction, _ := exitPlanServer(t, twinRowPlanReviewConfig())`（它的返回顺序是 `(*Server, *state.RunStore, *state.ActionService, actionID, sid)`，`:5422`，动作服务是**第三个**返回值），断言换成 `require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())`，并 `plainActions.Get(ctx, plainAction)` 读回，断言 `AnswerJSON` 含 `"hand_off_model":{"id":"row-2"`（取法照同测试前一段）。
4. `TestSessionApprovalRequestCarriesPreviousReviewAndHandOff`（`:10892`）最后一段：注释换成 `// Outside a repository the hand-off is still offered (plan 439): the row is on wherever there is a model to hand to.`，`require.False(t, out.HandOffAvailable)` 换成 `require.True(t, out.HandOffAvailable)`。

**Verify**：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'HandOff|SessionApprovalRequest' -count=1 -v 2>&1 | grep -E '^(--- FAIL|ok|FAIL)'` 只有 `ok`。

### Step 9: 三处过期注释（`pkg/tui/overlays.go`、`pkg/tui/chat_surface.go`、`pkg/gateway/approval.go`）

- `overlays.go:322-328` 的 doc comment：把「the hand-off row only when a git repository and another model make it real」换成「the hand-off row only when another model makes it real (plan 439 dropped the git-repository half)」。
- `chat_surface.go:622-624` 的三行注释换成一行：`// The project root the plan-directory wiring uses. A hand-off no longer depends on it (plan 439).`
- `pkg/gateway/approval.go:60-62` 的三行注释换成：`// The project root the plan directory resolves from. A hand-off no longer depends on it (plan 439): where the executor works is settled when the approved exit replays.`

只改注释，不改代码。

**Verify**：`git diff -- pkg/tui/overlays.go pkg/tui/chat_surface.go pkg/gateway/approval.go | grep -E '^[-+]' | grep -v '^[-+][-+]' | grep -vc '^[-+]\s*//'` 输出 `0`（改动行全是注释）；`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestExitPlan|TestPlanHandOff|TestCodingExitPlan|TestOfficeExitPlan' -count=1 -timeout 20m 2>&1 | grep -E '^(ok|FAIL|--- FAIL)'` 只有 `ok`。

### Step 10: 网页（`frontend/`）——删掉说明行，不加任何文案

1. `src/components/chat/PlanApprovalDock.vue`：删除 `:106` 整行 `<span v-if="pickPurpose === 'handoff'" class="hint">…</span>`；删除 `:723-728` 的注释与 `.xp-pick .hint { … }` 样式块（模板里只有这一个元素用它）。其余模板与脚本不动。
2. `src/locales/index.ts`：删除 `'chat.exitPlanHandOffHint'` 两个键（zh 在 `:2284`，en 在 `:4903`）。不新增任何键。
3. `src/lib/api.ts` 两段注释：`:1798-1801` 的「the conversation's project is a git repository and at least one other model is configured」换成「at least one other model is configured (plan 439: where the project lives no longer decides it)」；`:1702-1706` 的 `which implements the plan in its own git worktree` 改成 `which implements the plan in its own git worktree, or in place when the project has no repository`。类型不变。
4. `PlanApprovalDock.test.ts:212`：`expect(wrapper.get('.xp-pick .hint').text()).toBe('在新的 worktree 里实施，不动当前分支')` 换成 `expect(wrapper.find('.xp-pick .hint').exists()).toBe(false)`。
5. `e2e/exit-plan-approval.spec.ts`：`:259-262` 的注释换成「The config holds other models, so the gate offers the row (plan 439: a repository is no longer required; here it only means the project is a repository)」；`:274-275` 的注释换成「The picker is the review list wearing its second caption; it carries no explanatory line, the same as the terminal (owner 2026-12-04), and every row names its endpoint.」；`:278` 换成 `await expect(page.locator('.xp-pick .hint')).toHaveCount(0)`。
6. `e2e/office-plan-approval.spec.ts:112-120`：交接按钮从「不出现」换成「出现」——把那一条 `toHaveCount(0)` 换成
   `if (process.env.E2E_REAL_LLM !== '1') { await expect(page.locator('[data-testid="exit-plan-hand-off"]')).toBeVisible(); await expect(page.locator('[data-testid="exit-plan-hand-off"]')).toHaveText('交给其他模型执行') }`（真模型模式只装一个模型行，那时没有交接按钮）。再评审那一行 `toHaveCount(0)` 保留。注释换成「非 git 目录（plan 439 起照常出现交接按钮，真模型模式除外，因为只装了一个模型行）；没有评审记录所以没有再评审」。

**Verify**：`cd frontend && pnpm install --frozen-lockfile && pnpm typecheck && pnpm test -- PlanApprovalDock` 三条都 exit 0，单测输出 0 failed；`cd .. && git grep -c 'exitPlanHandOffHint\|xp-pick .hint' -- frontend/src` 无输出。

### Step 11: 全门禁

按「Commands you will need」表从上到下逐条跑。

**Verify**：每条都达到表里的预期。另外 `git status --porcelain` 列出的改动全部落在「In scope」清单内。

### Step 12: 真机冒烟（真实模型，两个场景）

两个场景用同一份「一步计划」（改目录里唯一的小文件），`exit_plan_mode` 都选 `Yes, hand off to another model` 交给另一个已配置模型：

- **场景一（非 git 临时目录）**：证明新增的原地路径。
- **场景二（有提交的 git 临时目录）**：证明原有 worktree 路径没有被本计划弄坏——这次改的是回放里的判定，git 项目必须仍然走 worktree。

怎么跑：

- **路径 A（终端，首选）**：在场景目录里起 `forebrain`（用主工作区已有的 `build/bin/forebrain` 或本 worktree 新构建的二进制都可以，报告里写明用的是哪个），切计划模式走同一场景。会话里要配置至少两个模型行。
- **路径 B（网页）**：照 `web_e2e.sh` 用隔离的 `FOREBRAIN_HOME` 起真二进制网关，真实凭据按该脚本的既有约定取（`FOREBRAIN_E2E_REAL_LLM=1` 与 `~/.forebrain/e2e-zhipu.env`，文件权限 600，**不要把内容写进任何文件或报告**）。注意真模型模式默认只装一个模型行，要再用 `.forebrain/skills/run-forebrain/model_seed.sh` 以同一个 key 装第二个模型行，否则没有交接按钮。

必须拿到的证据，原文摘录进 `## Implementation Status`：

- 场景一四条：① 审批面板出现交接行，选择器只有问题文案、没有说明行；② 执行子代理直接改了目标文件，目录下**没有** `.worktrees/`，也没有 `.git/`；③ 主代理的收尾报告有 `VERDICT:` 与 `CHANGES: in place in the project directory, nothing committed`；④ 主代理没有自己改文件。
- 场景二三条：⑤ 目录下出现 `.worktrees/<name>/`（分支 `<name>` 在上面）；⑥ 主检出里 `git status --porcelain` 除被忽略的 `.worktrees/` 外没有变化；⑦ 主代理的收尾报告有 `VERDICT:` 与 `WORKTREE: <路径> and <分支>`。

**Verify**：七条证据齐全。没有真实凭据或驱动不起来时，只把本步标 `BLOCKED` 并写明卡在哪条命令、什么报错，前面各步的结论照常报告。

### Step 13: 收尾

1. 在仓库的 `plans/439-hand-off-in-place-without-git.md` 末尾追加 `## Implementation Status`：落地了什么、每个验证命令的结果、真机冒烟的七条证据、偏离与原因、以及报告项（`.forebrain/skills/.versions/**` 冻结存档里同样的旧路径未改；除 `web_e2e.sh` 外的六个验收脚本与技能树各文件只改了路径、没有各自实跑；`audit execute` 的参考文档本期未改，另开计划）。
2. `plans/README.md` 里本计划的状态行从 `TODO` 改成实际状态。

**Verify**：`tail -5 plans/439-hand-off-in-place-without-git.md` 能看到该标题下的内容；`grep -c '439-hand-off-in-place-without-git' plans/README.md` 仍为 `1`。

## Test plan

- **新增**（都在既有文件里，照相邻用例写）：
  - `pkg/state/mode_test.go`：`TestHandOffPlanRecordsWhereTheExecutorRuns`（写入读回、旧文件解码为 false）。
  - `pkg/tool/session_tools_test.go`：`TestHandOffRunsInPlaceWithoutUsableHistory`、`TestHandOffInPlaceContractRendersVerbatim`、`TestHandOffPlanSetInPlaceContractRendersVerbatim`、`TestExitPlanModeHandOffOutsideARepositoryRunsInPlace`、`TestExitPlanModeHandedOffSetOutsideARepositoryRunsInPlace`；`TestSinglePlanContractsSurviveTheSharedSections` 的原地对照段。
  - `pkg/run/config_test.go`：`TestPlanHandOffReminderIsTheTechLeadContract` 里的原地两段；新测试 `TestPlanSetHandOffReminderInPlaceIsTheInPlaceSetContract`。
- **翻转的既有断言**（翻转的原因都是本计划改了规则，不是测试写错）：`pkg/turn/approval_test.go` 的「outside any repository」分支；`pkg/gateway/api_extra_test.go` 两处；`PlanApprovalDock.test.ts:212`；`e2e/exit-plan-approval.spec.ts:278`；`e2e/office-plan-approval.spec.ts:120`。
- **不许变的**：worktree 版两个 golden 的 `want`、`pkg/tool/format_test.go:3828` 的消息载荷、`TestExitPlanChoicesOrderHandOffAndAgain`。
- **回归**：Step 11 的全门禁；其中网页 e2e 跑的是真二进制与真 Chrome，是本计划必做的真实运行（依赖 Step 2 修好的 seed 路径）。

## Done criteria

全部成立才算完成（相对路径都在 worktree 根执行）：

- [ ] `gofmt -l pkg cmd` 无输出；`go vet -tags fts5 …` exit 0
- [ ] 「Commands」表里的四条 Go 测试全部 `ok`，新增的 5 个 `pkg/tool` 用例与 1 个 `pkg/state` 用例在 `-v` 输出里是 `--- PASS`
- [ ] `pnpm typecheck` exit 0；`pnpm test -- PlanApprovalDock` 0 failed
- [ ] Step 11 的网页 e2e 0 failed
- [ ] `git grep -n '\.claude/skills/run-forebrain' -- scripts .forebrain/skills ':!.forebrain/skills/.versions'` 无输出
- [ ] `git status --porcelain` 与 `git diff --stat 087acdc5 -- . ':!plans'` 列出的文件全部在「In scope」清单内
- [ ] `git diff 087acdc5 -- pkg/tool/session_tools_test.go | grep -c '^[-+].*in its own git worktree'` 为 `0`（worktree 版 golden 未被触碰）
- [ ] `grep -c 'hand off needs a git repository' pkg/gateway/api_extra.go` 为 `0`
- [ ] `grep -n 'Confirm the project is a git repository' pkg/tool/session_tools.go` 只命中 worktree 版常量那一处
- [ ] `git grep -c 'exitPlanHandOffHint\|xp-pick .hint' -- frontend/src` 无输出
- [ ] Step 12 的七条证据已写进 `## Implementation Status`，或该步标了 `BLOCKED` 并写明原因
- [ ] `plans/README.md` 的 439 状态行已更新；283 的修订注已加

## STOP conditions

出现任意一条就停下报告，不要自行改方案：

- Drift check 发现 in-scope 文件的代码形状与「Current state」对不上。
- Step 1 的热身编译在按表设置环境之后仍然报 `Package 'pdfium' not found` 或找不到 libtokenizers：报告实际的报错与 `ls` 结果，不要去改 Makefile 或抓取脚本。
- 为了让原地版工作，需要改「Out of scope」里的任何文件（尤其 `subagent.go` 的派发、`git_worktrees.go`、终端文案），或需要给审批请求加新的线上字段。
- worktree 版契约的渲染发生了任何变化，或原 golden 的 `want` 需要修改才能通过。
- 某一步的验证失败两次（做过一次合理修正之后仍失败）。
- `office-plan-approval.spec.ts` 里交接按钮在非 git 目录、假模型模式下仍不出现：报告实际看到的面板，不要改夹具的模型配置。
- 发现「回放时 `ProjectRootFromContext(ctx)` 在真实运行里为空而项目根其实在仓库内」这类前提不成立的情况（按代码它由 `pkg/run/runner.go:1542` 注入，应为非空；真机冒烟场景二就是这条的实证，它走不出 worktree 即 STOP）。

## 取舍与非功能要求

| 维度 | 风险 | 本计划的处理 | 证明 |
|------|------|--------------|------|
| 数据安全 | 原地实施没有分支可丢弃，执行子代理的修改直接落在用户文件上 | 契约限定只动 in-scope 文件、不建仓库不提交；文件工具的写入仍在会话的文件变更记录里（`fb_file_changes`，按会话 id 记，界面可审阅、可回退）。**shell 写入不在记录内**，这是接受的局限 | 契约 golden；Step 12 证据 ② |
| 审查强度 | 没有 diff，技术负责人只能读文件、重跑验收 | 执行者报告的 `FILES CHANGED` 要求逐文件说明改了什么；审查段明说「没有可比对的基线提交」 | golden；Step 12 证据 ③ |
| 计划本身依赖 git | 按仓库模板写的计划带 `git diff`/`git status` 类漂移检查与提交步骤，在非 git 项目里都会失败，弱模型会在那里停下或擅自 `git init` | 契约明说：这类检查以当前文件为基线、跳过 git 部分、写进记录后继续（差异清单第 2、4 条） | golden |
| 一致性与健壮性 | 展示与执行对「是否原地」的判断不一致；只看「有没有仓库根」会把刚 `git init`、没有提交的仓库当成能开 worktree，派发死在 `not a valid object name: 'HEAD'`；git 报错、超时、裸仓库也会被判成「原地」 | 只有回放判定一次并落盘，之后提醒只读该字段，不存在第二个结论。判据是「有没有可供开出 worktree 的 git 历史」：不在仓库内，或仓库里 `HEAD` 解析不出来，都走原地，空仓库不再有死路。探针因 git 报错或超时误判时交接仍能原地完成，只是契约里「没有可供开 worktree 的 git 历史」这句对模型不够准确；区分各种 git 失败需要给 `git_worktrees.go` 加带 error 的探针，本期不做，记录在此 | `TestHandOffRunsInPlaceWithoutUsableHistory`；`TestExitPlanModeHandOff*`；Step 12 场景二 |
| 延迟 | 审批面板以前每次构建请求跑一次 `git worktree list` | 本计划把它整个去掉：面板更快；回放多跑至多两次短探测（各 2 秒超时，常态几毫秒），每次交接只跑一次 | Step 4 的测试里不再有 git 夹具 |
| 可维护性 | 两版契约并存，共享句子可能被抄成两份 | 共享句子只写一处；两版各有一个逐字 golden，外加「各出现一次／互不出现」的对照断言 | Step 5、Step 6 |
| 体验 | 行出现了，但用户不知道这次没有分支隔离 | owner 裁决：界面不写说明（网页原有的 worktree 灰字一并删除，与终端一致）；后果写进主代理的收尾报告 `CHANGES` 行 | Step 10 单测与 e2e |
| 验收基础设施 | e2e 与六个验收脚本、技能树里 6 个文件自 12-01 起因旧路径失效；新 worktree 缺被忽略的构建输入 | owner 裁决本期一并修路径（Step 2）；Step 1 补齐构建输入。除 `web_e2e.sh` 外都只改路径不实跑，各自流程是否还通不在本计划证明范围 | Step 2 的 Verify；Step 11 的 e2e |

**被否决的替代方案**：①只删判断条件——留死路；②自动 `git init`——擅自把用户目录变成仓库，且大目录的首个提交代价未知；③把 `in_place` 由界面写进批准答案、或加到审批请求的线上形状里——回放自己就能得到同一事实，没有界面需要它；④原地版在网页加一行新说明——owner 裁决网页说明文案与终端保持一致，不许多加。

## Maintenance notes

- 以后再改交接契约的措辞，两版 golden 要一起看：共享句子改一处，两个 worktree golden 与两个原地 golden 同时受影响。
- 评审者重点看三处：`session_tools.go` 里回放设置 `handOff.InPlace` 的位置（必须在 `state.HandOffPlan` 之前）；worktree 版 golden 的 `want` 是否原封未动；网页是否只做了删除。
- 若将来要给原地交接加更强的范围核查（例如让主代理能读到执行子代理的文件变更记录），或要把探针的「git 失败」与「不在仓库内」分开，那是独立的一步，本计划没有做。
- **另开计划的后续项（owner 裁决本期不改）**：`audit execute` 的参考文档 `pkg/skill/system_assets/audit/references/closing-the-loop.md` 只支持 worktree，非 git 项目里 `audit execute <计划>` 会明说无法派发并转人工执行；要支持原地实施得给它写一段新契约并单独评审。`.forebrain/skills/.versions/**` 冻结存档里的旧路径同理不动。
- 第二轮评审（owner 指定的 `alibaba/deepseek-v4.1-flash-1017`）采纳了四条：空仓库判原地并加测试、真机冒烟加 git 场景、Step 8 的返回值顺序、调用点计数说明；它的两个范围问题由 owner 裁决（技能树一并改、`audit execute` 文档另开计划）。
- 第三轮评审（同一模型）采纳五条：Step 2 的 Verify 里文件名改为 `fake_provider.py`；执行者前言那句「需要 git 仓库」改成「需要 git 历史」（空仓库里前者为假，计划里的 `git diff <base>`、提交步骤就不会被跳过）；审查段的「没有 diff 可读」改成「没有可比对的基线提交」；drift check 的路径清单补上 `.forebrain/skills`；新测试需要的 `os/exec` import 写明。评审提的「`TestExitPlanModeHandOffCarriesThePickedLevelIntoTheContract` 要不要也钉回 worktree 版」由计划作者定了：钉回去，让它继续跑自己原本那一版。
- 被否决的替代方案见上一节，不要再提。
- 独立评审里被驳回的一条：评审认为附录 B 的 `keep each original plan readable beside its implementation record` 应为 `the implementation record`。源码 `pkg/tool/session_tools.go:785` 就是 `its`，附录 B 正确，不改。

## 与 worktree 版的差异（给 owner 过目；第 2、4 条里标「评审后补」的句子请一并定稿）

九个条目，其中第 2、4 条各含一句评审后补的话，合计十一处句子级改动。其余每一个句子与 worktree 版逐字相同。

措辞上，原地版不说「项目没有 git 仓库」，而说「没有可供开出 worktree 的 git 历史」：刚 `git init`、还没有任何提交的仓库同样只能原地（第二轮评审发现），所以契约、判定与差异清单统一用这个说法。

1. 开头段：`in its own git worktree` 换成 `directly in the project directory: there is no git history to start a worktree from, so there is no branch or commit to isolate the work`；结尾的禁令从「不 merge/push/rebase/commit 当前分支、不删 worktree」换成 `Never initialize a repository, commit or discard anything in the project yourself`。
2. `## Before you dispatch`：三条减为一条，只留漂移检查（在项目目录里跑）；「确认是 git 仓库」与「`git status` 问未提交改动」两条删除。**评审后补**：条末加 `If the plan's drift check, one of its steps or one of its done criteria needs git history, there is none to use here: take the files as they stand as the baseline, skip the git part, say so in your record, and continue.`——否则按仓库模板写的计划（漂移检查、提交步骤、`git status` 完成判据）在非 git 项目里一交接就卡死。
3. 派发第 1 条：从「取名字传 `worktree`」换成 `Do not pass a "worktree" argument … never ask it to create a repository, a worktree or a branch`。
4. 执行者前言：`Work only inside the git worktree named above` 换成 `Work directly in the project directory: there is no git history to start a worktree from, so there is no worktree and no branch`；删掉「新 worktree 没有依赖先装」与「在 worktree 里提交」两句，换成 `Do not initialize a repository, commit, or change anything the plan does not name: your edits land directly in the project's files and no branch holds a copy of what was there`。**评审后补**：「Before reporting …」前加 `If a plan step or check needs git history (a commit, a branch, a worktree, a diff against a base), skip it, say so under NOTES, and continue.`
5. 执行者报告格式：删 `WORKTREE: path and branch` 一行；`FILES CHANGED: list` 换成 `FILES CHANGED: list, with what changed in each file`。
6. 审查段：地点从 worktree 换成项目目录；范围核查从 `git diff --stat <base>..HEAD` 换成 `Scope: there is no base commit to diff against, so the executor's FILES CHANGED list is the change set. Check every path on it against the plan's in-scope list.`；`Read the full diff` 换成「读执行者声明改过的每个文件」。
7. 计划集里「等前一阶段合并进 checkout」那句换成 `Each phase's work is already in the project's files, so the next executor starts from them as they are`。
8. 收尾记录：`the worktree path and branch, the executor's commits` 换成 `that the work was done in place with nothing committed`（计划集为 `that the phase was done in place …`）。
9. 最终报告：`WORKTREE: …` 一行换成 `CHANGES: in place in the project directory, nothing committed`（计划集为 `CHANGES: per phase — in place in the project directory, nothing committed`）。

## 附录 A：单计划原地契约全文

`HandOffPlanExecutionPrompt("/plans/283/plan.md", "zhipuai/glm-5.3", "llm_row2", "xhigh", true)` 的返回值，逐字如下（末尾没有换行）：

```text
You are the tech lead for an approved plan. The user handed its implementation to another model, zhipuai/glm-5.3. The plan file is:

  /plans/283/plan.md

It remains writable in this mode; keep the original plan readable beside the implementation record.

You do not implement the plan yourself. One executor subagent does, on zhipuai/glm-5.3, directly in the project directory: there is no git history to start a worktree from, so there is no branch or commit to isolate the work. You dispatch it, review its work the way a tech lead reviews a pull request against its spec, and give the verdict. Never initialize a repository, commit or discard anything in the project yourself.

## Before you dispatch

1. Run the plan's drift check yourself in the project directory, and if the plan declares dependencies, confirm they are complete. A mismatch is a STOP: report it to the user instead of dispatching. If the plan's drift check, one of its steps or one of its done criteria needs git history, there is none to use here: take the files as they stand as the baseline, skip the git part, say so in your record, and continue.

## Dispatch exactly one executor

Read the whole plan file now. Call subagent_run with subagent_type "general-purpose", model "llm_row2", reasoning_effort "xhigh", a short title, and a task made of these four parts, in order:

The model and thinking level in that call are the user's own approval choices: pass them exactly as written. Never substitute another model or thinking level, and never add a thinking level the call does not name.

1. Where to work. Do not pass a "worktree" argument: there is no git history to start one from, so the dispatch runs the executor directly in the project directory and every edit lands in the project's own files. Your brief tells the executor that it works in place; never ask it to create a repository, a worktree or a branch.
2. This preamble, word for word:
   You are the executor for the implementation plan below. Work directly in the project directory: there is no git history to start a worktree from, so there is no worktree and no branch. Follow the plan step by step. Run every verification command and confirm the expected result before moving on. Touch only the files the plan lists as in scope. If any STOP condition occurs, stop immediately and report. Do not improvise around obstacles. Do not initialize a repository, commit, or change anything the plan does not name: your edits land directly in the project's files and no branch holds a copy of what was there. Skip any instruction to update a backlog index or the plan file: your reviewer maintains them. If a plan step or check needs git history (a commit, a branch, a worktree, a diff against a base), skip it, say so under NOTES, and continue. Before reporting, audit every claim in your report against an actual tool result from this session; only report what you can point to evidence for, and if a verification failed or was skipped, say so plainly. When finished, reply with exactly the report format below.
3. This report format:
   STATUS: COMPLETE | STOPPED
   STEPS: per step - done/skipped + verification command result
   STOPPED BECAUSE: (only if STOPPED) which STOP condition, what was observed
   FILES CHANGED: list, with what changed in each file
   NOTES: deviations, surprises, judgment calls
4. The plan itself, copied in whole, followed by its file path. Do not summarize or shorten it.

## Review: your real job

Run your checks in the project directory, where the executor worked. Never fix anything yourself.

1. Re-run every done criterion of the plan there. Do not trust the report: verify.
2. Scope: there is no base commit to diff against, so the executor's FILES CHANGED list is the change set. Check every path on it against the plan's in-scope list. Any change outside scope fails review.
3. Read every changed file where the executor says it changed something. Judge it against the plan's intent (does it solve the actual problem?) and against the project conventions the plan names.
4. Audit the new tests: read what they assert. A test that asserts nothing meaningful proves nothing.

Documented deviations are judged on merit: a minimal, explained adaptation that serves the plan's intent and stays in scope is acceptable; an undocumented deviation fails review.

## Verdict

- APPROVE: every criterion passes in your own run, scope is clean, quality holds.
- REVISE: fixable gaps. Send the same executor specific, actionable feedback with subagent_continue, then review again. At most two revision rounds; after that, BLOCK.
- BLOCK: a STOP condition was hit, scope was violated beyond repair, or the revision rounds ran out.

## Close the plan loop

Before your final answer, mark each plan task done, partially done or not done and append exactly the heading ## Implementation Status to the plan file. Record the verdict, that the work was done in place with nothing committed, every deviation and why, anything not done, and each verification result you ran yourself.

Finish with this report; omit BLOCKED BECAUSE unless blocked:

VERDICT: APPROVE | BLOCK
CHANGES: in place in the project directory, nothing committed
CHECKS: each done criterion - pass or fail, from your own run
SCOPE: files changed, and anything outside scope
BLOCKED BECAUSE: what stopped it
NOTES: deviations, revision rounds, anything left unresolved
```

## 附录 B：计划集原地契约全文及其余原地文案

`HandOffPlanSetExecutionPrompt("/proj/plans/README.md", []string{"/proj/plans/001-foundation.md", "/proj/plans/002-storage.md"}, "zhipuai/glm-5.3", "llm_row2", "xhigh", true)` 的返回值，逐字如下（末尾没有换行）：

```text
You are the tech lead for an approved plan set. The user handed its implementation to another model, zhipuai/glm-5.3. The index is:

  /proj/plans/README.md

The phase files, in execution order:

  /proj/plans/001-foundation.md
  /proj/plans/002-storage.md

They remain writable in this mode; keep each original plan readable beside its implementation record.

You do not implement the set yourself. One executor subagent per phase does, on zhipuai/glm-5.3, directly in the project directory: there is no git history to start a worktree from, so there is no branch or commit to isolate the work. You dispatch them in the order listed, review each one's work the way a tech lead reviews a pull request against its spec, and give the verdict. Never initialize a repository, commit or discard anything in the project yourself.

## Before you dispatch

1. Run the plan's drift check yourself in the project directory, and if the plan declares dependencies, confirm they are complete. A mismatch is a STOP: report it to the user instead of dispatching. If the plan's drift check, one of its steps or one of its done criteria needs git history, there is none to use here: take the files as they stand as the baseline, skip the git part, say so in your record, and continue.

## Dispatch one executor per phase

Read the whole phase file now. For each phase in the order listed, call subagent_run with subagent_type "general-purpose", model "llm_row2", reasoning_effort "xhigh", a short title naming the phase, and a task made of these four parts, in order:

The model and thinking level in every call are the user's own approval choices: pass them exactly as written, the same on every call. Never substitute another model or thinking level, and never add a thinking level the call does not name.

1. Where to work. Do not pass a "worktree" argument: there is no git history to start one from, so the dispatch runs the executor directly in the project directory and every edit lands in the project's own files. Your brief tells the executor that it works in place; never ask it to create a repository, a worktree or a branch.
2. This preamble, word for word:
   You are the executor for the implementation plan below. Work directly in the project directory: there is no git history to start a worktree from, so there is no worktree and no branch. Follow the plan step by step. Run every verification command and confirm the expected result before moving on. Touch only the files the plan lists as in scope. If any STOP condition occurs, stop immediately and report. Do not improvise around obstacles. Do not initialize a repository, commit, or change anything the plan does not name: your edits land directly in the project's files and no branch holds a copy of what was there. Skip any instruction to update a backlog index or the plan file: your reviewer maintains them. If a plan step or check needs git history (a commit, a branch, a worktree, a diff against a base), skip it, say so under NOTES, and continue. Before reporting, audit every claim in your report against an actual tool result from this session; only report what you can point to evidence for, and if a verification failed or was skipped, say so plainly. When finished, reply with exactly the report format below.
3. This report format:
   STATUS: COMPLETE | STOPPED
   STEPS: per step - done/skipped + verification command result
   STOPPED BECAUSE: (only if STOPPED) which STOP condition, what was observed
   FILES CHANGED: list, with what changed in each file
   NOTES: deviations, surprises, judgment calls
4. The phase plan itself, copied in whole, followed by its file path. Do not summarize or shorten it.

Wait for each executor's report and give its verdict before dispatching the next phase. APPROVE: continue to the next phase. BLOCK: stop; do not dispatch the remaining phases. Each phase's work is already in the project's files, so the next executor starts from them as they are.

## Review: your real job

Run your checks in the project directory, where the executor worked. Never fix anything yourself.

1. Re-run every done criterion of the plan there. Do not trust the report: verify.
2. Scope: there is no base commit to diff against, so the executor's FILES CHANGED list is the change set. Check every path on it against the plan's in-scope list. Any change outside scope fails review.
3. Read every changed file where the executor says it changed something. Judge it against the plan's intent (does it solve the actual problem?) and against the project conventions the plan names.
4. Audit the new tests: read what they assert. A test that asserts nothing meaningful proves nothing.

Documented deviations are judged on merit: a minimal, explained adaptation that serves the plan's intent and stays in scope is acceptable; an undocumented deviation fails review.

## Verdict

- APPROVE: every criterion passes in your own run, scope is clean, quality holds.
- REVISE: fixable gaps. Send the same executor specific, actionable feedback with subagent_continue, then review again. At most two revision rounds; after that, BLOCK.
- BLOCK: a STOP condition was hit, scope was violated beyond repair, or the revision rounds ran out.

## Close the plan loop

Before your final answer, mark each plan task done, partially done or not done and append exactly the heading ## Implementation Status to EACH phase file as its verdict lands. Record the verdict, that the phase was done in place with nothing committed, every deviation and why, anything not done, and each verification result you ran yourself. Update the README.md status table row for each phase (TODO / IN PROGRESS / DONE / BLOCKED / REJECTED); do not edit rows that are not yours.

Finish with this report; omit BLOCKED BECAUSE unless blocked:

VERDICT: APPROVE | BLOCK
CHANGES: per phase — in place in the project directory, nothing committed
CHECKS: each done criterion of each phase - pass or fail, from your own run
SCOPE: files changed, and anything outside scope
BLOCKED BECAUSE: what stopped it
NOTES: deviations, revision rounds, anything left unresolved
```

**`exit_plan_mode` 结果里的 `message`**（原地版，`<display>` 是 `llm.FormatProviderModel` 的显示名）：

- 单计划：`Exited plan mode. The user handed this plan to <display>: dispatch one executor subagent on that model to carry it out directly in the project directory, then review its work. Do not implement the plan yourself.`
- 计划集：`Exited plan mode. The user handed this plan set to <display>: dispatch one executor subagent per phase in NNN order on that model, each directly in the project directory, then review each one's work. Do not implement the plans yourself.`

**稀疏提醒**（`buildPlanHandOffReminder` 的 `"sparse"` 分支）。现有的 `fmt.Sprintf` 语句原样保留在 `false` 分支，在它前面加一个 `h.InPlace` 分支：

```go
		if h.InPlace {
			return fmt.Sprintf(
				"%s: before you report the work finished, review the executor's changes in the project directory yourself and append a '%s' section to the plan file %s with your verdict.",
				planImplementationReminderMarker, state.ImplementationHeading, planFile,
		)
	}
```

## Implementation Status

**结论：COMPLETE**（2026-12-05 执行，含 Step 12 真机冒烟；执行后按 owner 裁决追加三笔：消冗余卡点、三端审批文案、免审批清单与 process 策略）。25 个提交已以合并提交 `8e914be9` 并入 dev（2026-12-06，owner 指令「合并回主树 dev 分支，删除 worktree 和同名分支」），worktree `.worktrees/exec-439-hand-off-in-place` 与同名分支已删除；未 push。合并后在 dev 上重跑的门禁见文末「合并后门禁」。

| 提交 | 内容 |
|------|------|
| `63429d11` | chore：13 个验收脚本与技能树文件的旧路径 → `.forebrain/skills/run-forebrain` |
| `cdc7fe66` | feat(state)：`PlanHandOff.InPlace` |
| `9fc03170` | feat(turn)：`HandOffAvailable` 去掉 git 条件 |
| `5ebaccc4` | feat(tool)：原地判定、原地版契约、回放记 `InPlace` |
| `d672becf` | feat(run)：循环提醒跟随 `InPlace` |
| `a3f2f314` | feat(gateway)：非 git 目录的交接批准通过；三处过期注释 |
| `64dbf950` | feat(web)：删交接选择器的说明行与两个 locale 键 |
| `7f8c9e37` | fix(web)：停在计划审批上的回合保持展开（owner 裁决一并修，见下） |
| `4470fafc` | fix(gateway)：设置的 patch 在全部项写入后整体校验（同上） |
| `c4f6d6e8` | docs(gateway)：改正网关 peer 服务的过期注释（同上） |
| `1fc6e3b2` | test(e2e)：计划夹具按会话归属落进项目 `plans/`（同上） |
| `995a6093` | test(e2e)：四份 spec 跟上现行界面（同上） |
| `a1154311` | test(e2e)：退役网关已无法接收的「扣留 peer 消息」用例与假 peer 脚本（同上） |
| `6549d96c` | fix(tool)：不问「什么也不改变」的提权申请（执行后 owner 追加，见下） |
| `8ea1bb0f` | refactor(tool)：`with_additional_permissions` 只留给引擎，从模型 schema 拿掉（同上） |
| `51b91152` | fix(tool)：沙箱拦下网络时，重试只要网络、留在沙箱里（同上） |
| `5ea87f2b` | fix(tui)：审批面板按语义提问、不再出现工具名；顺带修只申请网络时的面板崩溃（执行后 owner 追加，见下） |
| `f1304aa6` | fix(web)：沙箱类审批按真实授权分别措辞（同上） |
| `9b65b9c1` | fix(vscode)：原生通知按「要做什么」措辞，权限申请不再给必然失败的「批准」（同上） |
| `51d71312` | fix(turn)：只有带上运行钩子盖的 id 才算子智能体发起，`subagent_type` 单独不算（执行后 owner 再追加，见下） |
| `f7aedba3` | fix(tui)：每个内置工具都有自己的审批标题，并用注册表做完整性门禁（同上） |
| `82050e21` | fix(web)：每个内置工具都有自己的审批卡片（同上） |
| `93846d19` | fix(vscode)：原生通知按内置工具逐一措辞（同上） |
| `bfea5cab` | feat(permissions)：capture、peer、模型列表与 process 只读动作任何预设都不问；process 的 start/kill 走 shell 规则（执行后 owner 再追加，见下） |
| `49dc59a4` | fix(web)：后台启动命令的卡片用 shell 的动词（运行 / 不要运行）（同上） |

### 落地了什么

- **gate**（`pkg/turn/approval.go`、`model.go`）：`HandOffAvailable = hasNonCurrentModel(…)`，不再跑 git；注释同步。
- **状态**（`pkg/state/mode.go`）：`InPlace bool json:"in_place,omitempty"`，旧文件解码为 false。
- **契约与回放**（`pkg/tool/session_tools.go`）：`handOffRunsInPlace`（包级替身，默认 `root == "" || !repoHasCommit(root)`）在 `state.HandOffPlan` 之前落定 `handOff.InPlace`；两个入口函数加 `inPlace bool`。契约的切法（执行者裁量）：每种形状一个格式串，只写两版相同的句子；差异集中在 `handOffWording` 词表（`handOffInWorktree`／`handOffInPlace`），共享句级常量 14 个只写一份。`inPlace == false` 的渲染由两个未改动的 worktree golden 证明逐字不变。
- **提醒**（`pkg/run/config.go`）：完整形态透传 `h.InPlace`；稀疏形态二选一。
- **网关**：预检文案改为 `hand off needs another configured model`。
- **网页**：`PlanApprovalDock.vue` 删说明行与样式，`locales/index.ts` 删两个键，`api.ts` 两段注释；网页不加任何说明（owner 裁决，与终端一致）。
- **脚本与技能树**：13 个文件只换路径字符串（21 处）；`.forebrain/skills/.versions/` 冻结存档未动。

### 验证结果（最终一轮全门禁，Step 13 之前重跑）

| 检查 | 结果 |
|------|------|
| `gofmt -l pkg cmd` | 无输出 |
| `go vet -tags fts5` 六个包 | exit 0 |
| `go test ./pkg/turn ./pkg/state ./pkg/tool`（全量） | 三行 `ok`（1708 PASS / 0 FAIL / 16 既有 SKIP；新增 5+1 个用例全部 `--- PASS`） |
| `go test ./pkg/run -run 'HandOff\|PlanSet\|Reminder'` | `ok` |
| `go test ./pkg/gateway -run 'HandOff\|SessionApprovalRequest'` | `ok`（gateway 全量亦 `ok`；Settings 相关 15/15） |
| `go test ./pkg/tui -run 'TestExitPlan\|…'` | `ok` |
| `pnpm install --frozen-lockfile` / `pnpm typecheck` | exit 0 / exit 0 |
| `pnpm test -- PlanApprovalDock` | 204 文件 / 1736 用例全过（该脚本不过滤，跑的是全量；`PlanApprovalDock.test.ts` 单跑 25/25） |
| 网页 e2e（表中命令，两条 spec） | 9 passed，0 failed |
| 网页 e2e **全量**（改了共用的折叠逻辑后加跑） | 223 条：222 passed、1 skipped（真模型用例在假模型模式下按设计跳过）、0 failed |

Done criteria 逐条：gofmt/vet ✓；四条 Go 测试 `ok`、新用例 `--- PASS` ✓；typecheck/单测 ✓；两条 spec 的 e2e 0 failed ✓；旧路径 grep 无输出 ✓；改动文件全部在「In scope」清单或 owner 裁决追加的范围内（见「偏离」第 6 条）✓；`git diff 087acdc5 -- pkg/tool/session_tools_test.go \| grep -c '^[-+].*in its own git worktree'` = 0 ✓；`grep -c 'hand off needs a git repository' pkg/gateway/api_extra.go` = 0 ✓；`Confirm the project is a git repository` 只命中 `:718` 的 worktree 版常量 ✓；`git grep -c 'exitPlanHandOffHint\|xp-pick .hint' -- frontend/src` 命中 1 处，即 Step 10.4 要求写的否定断言 `PlanApprovalDock.test.ts`（计划这条 grep 与 Step 10.4 自相矛盾，以 Step 10.4 为准；生产源码零残留）✓；Step 12 七条证据见下 ✓；README 状态行已更新、283 修订注已加 ✓。

### Step 12 真机冒烟（glm-5.3-flash，两个场景）

**怎么跑的**（路径 B）：`web_e2e.sh` 的真模型模式先跑一遍以构建真二进制、UI 与隔离 home；但它只在网关启动前播**一行**模型，而审批闸门读的是启动时合成的模型快照，一行就没有交接行。所以用附录 C 的驱动脚本（照 harness 的步骤）在网关启动前再播第二行 glm-5.3-flash（直连地址；模型表对「服务商+模型+地址」有唯一索引），起代理与网关，再用附录 D 的 Playwright 驱动跑真 Chrome。凭据按 harness 约定取自 `~/.forebrain/e2e-zhipu.env`（600），只经管道喂给播种脚本；冒烟用的隔离 home 跑完即删。复跑：把附录 C 存成 `439-smoke-drive.sh`、附录 D 存成 `frontend/e2e/zz-smoke-439.spec.ts`，`bash 439-smoke-drive.sh <仓库根>`（先按上法让 harness 在 `$TMPDIR/forebrain-web-e2e-439-smoke` 焊好工件），跑完删掉临时 spec 与该目录。两份驱动原本是主工作区里未跟踪的文件，`plans/` 只收文档，所以原文收进附录、文件已删。

**场景一（非 git 临时目录）**，通过两次（67s 与 103s）：

- ① 审批面板出现交接行「交给其他模型执行」；选择器标题「交给哪个模型执行？」，`.xp-pick .hint` 为 0（断言）。
- ② 目录内容：`notes.txt plans`——没有 `.worktrees/`、没有 `.git/`；`notes.txt` 读回为 `goodbye`。
- ③ 收尾报告：第一次逐字——
  ```
  VERDICT: APPROVE
  CHANGES: in place in the project directory, nothing committed（本环境无 git 历史；执行子…
  ```
  第二次模型用自己的话收尾：「结论：通过 / 变更：在项目目录就地完成，未提交任何内容 / 检查：notes.txt 内容为 goodbye — 通过（本人亲自 read_file 实测）…」。
- ④ 谁改的文件（状态库事件，`tool_meta.agent_id`）：两次里对 `notes.txt` 的唯一一次 `edit_file` 都来自执行子代理（`subagent-a88eee5d-…`、`subagent-eff8c33d-…`）；主代理没有 agent 的写入只有计划文件：
  ```
  write_file plans/notes-hello-to-goodbye.md agent=(none: the primary)
  edit_file notes.txt agent=subagent-eff8c33d-cfc3-46c8-94f4-b57df08245a9
  edit_file plans/notes-hello-to-goodbye.md agent=(none: the primary)
  ```
  计划文件带 `## Implementation Status`：true。

**场景二（有提交的 git 临时目录）**，通过（80s）：

- ⑤ `.worktrees/001-replace-hello/` 出现，分支在其上：
  ```
  …/smoke-439-worktree                               7228066 [main]
  …/smoke-439-worktree/.worktrees/001-replace-hello  7228066 [001-replace-hello]
  ```
- ⑥ 主检出 `git status --porcelain`：`?? plans/`——只有主代理在计划模式写下的计划文件；除它与被忽略的 `.worktrees/` 外无变化（计划原文写的是「除 .worktrees/ 外没有变化」，没算到 395 起计划就落在项目 `plans/` 里，这是设计内产物）。
- ⑦ 收尾报告：
  ```
  VERDICT: APPROVE
  WORKTREE: `.worktrees/001-replace-hello`，分支 `001-replace-hello`（基于 `7228066 init`；合并是你的决定）
  SCOPE: 仅 `notes.txt`，无范围外改动
  ```
  执行子代理的编辑：`edit_file .worktrees/001-replace-hello/notes.txt agent=subagent-190fda4e-e98d-4bcb-8d3f-cfdc31b2c3c2`。

**真模型下的观察（如实记录，不属 439 的回归）**：

1. 收尾报告的格式遵从度有波动：四次走完的真机回合里，三次带 `VERDICT:`；`CHANGES: in place…` 逐字出现一次，`WORKTREE:` 行出现一次且用中文标点（中文界面）。机制不依赖它；原地的两次里有一次模型完全用中文散文收尾。
2. worktree 场景的第一次尝试停在一条待批准的 `shell` 上：worktree 版契约（283 原样）让技术负责人自己跑 `git rev-parse … && git status --porcelain`，在「工作区写入」审批模式下要人批准（之前还有一次模型自己带错参数的调用失败）。人点批准即可继续；通过的那次没有触发。驱动脚本只替人批准「纯 git 子命令」并逐条打印。
3. worktree 场景里执行子代理没有 commit（计划写了「不要用 shell」），改动以未提交形式留在 worktree 分支上，技术负责人在 NOTES 里记为偏离。

### 偏离与判断

1. **环境**：计划的 `CGO_LDFLAGS="-L…/lib -lpdfium"` 让 `pkg/state` 的测试二进制在 dyld 处中止（`Library not loaded: @rpath/libpdfium.dylib`）。照仓库先例 `scripts/multi-replica-test.sh:44` 追加 `-Wl,-rpath,<libdir>`。不改代码。
2. **范围核对基点**：worktree 基点是 `03adc126`（`087acdc5` 的后代，drift check 允许）；`087acdc5..03adc126` 带着 438 的 9 个前端文件，不是本计划的改动，所以范围核对用 `git diff --stat 03adc126`。
3. **计划内部不一致，以附录为准**：附录 B 计划集开头段没有 `each`（`…does, on <model>, directly in the project directory…`），而「差异清单」第 1 条按机械替换会得到 `each directly…`。Step 5 明文「以附录 A/B 为准，逐字照写」，照附录；`each` 只留在 worktree 词表的 `setLeadWhere` 里。脚本逐字节核对两个新 golden 与附录 A/B 相等。
4. **Done criterion 的 grep**：`git grep -c 'exitPlanHandOffHint\|xp-pick .hint' -- frontend/src` 命中 1，是 Step 10.4 要求写的否定断言；生产源码为零。
5. **office e2e 的新注释**用英文（该文件注释以英文为主，计划给的是中文概述）。
6. **执行中 owner 裁决**「既存缺陷和测试失败必须本期一并修复」。e2e 门禁最初 9 条里 7 条失败，在只叠加路径修复的基线 worktree 上同样 7 条失败，根因是 2026-11-30 `2d631c54`（计划统一进项目 `plans/`、按归属解析）与 2026-12-01 脚本路径失效之后没人跑过。随后为核对共用的折叠逻辑跑了全量，又暴露 6 条别的 spec 的既有失败。于是**原 In scope 之外多改了**：`frontend/src/views/ChatView.vue` 与其测试（真缺陷：停在计划审批上的回合被折叠收起、折叠头挡住里面的卡片；394 已裁定「等待批准的回合必须展开」，漏了不挂在工具卡上的这一种审批）；`pkg/gateway/api_extra.go` 与测试（真缺陷：设置的 patch 逐项写入后立刻整体校验，一次清空「模型 + 档位」被中途拒绝；网页上一次保存的提示还挂着，把拒绝盖住了）；`pkg/gateway/serve_run.go` 一段注释；六份 e2e spec（夹具按归属落计划、技能文件换成在册的、goal evaluator 跟上 436 的契约、任务行按卡头、已结束回合先展开再点）；删除 `frontend/e2e/peer-fake.mjs` 与一条用例（网关自 `46022f7c` 起不再注册 peer，那条用例测的能力已移除）。
7. **Step 0 的登记被别的会话带进了 dev**：并行会话的提交 `194e377f` 一并提交了本计划副本、README 的状态行与 283 的修订注（内容完好）。所以它们现在是 dev 上的受跟踪文件，本次的状态更新是主工作区里两处未提交的文档改动。
8. **dev 已前进**：`194e377f`、`b119ef6c`、`fa55dd65` 三个提交在基点之后。合并时未 rebase：`git merge-tree` 预演无冲突，按仓库惯例以合并提交并入；三个文本重叠文件（`frontend/src/locales/index.ts`、`frontend/src/views/ChatView.test.ts`、`pkg/tui/chat_session_test.go`）自动合并，合并后在 dev 上重跑了全部相关门禁（见下）。
9. **凭据**：`~/.forebrain/e2e-zhipu.env` 里原有的 key 被上游拒绝（直连与经代理都是 `401 身份验证失败`，code 1000）；owner 另给了一把，已写入同一文件（600）。key 不在任何仓库文件、报告或记忆里。

### 执行后追加：消掉冗余的审批卡点（owner 2026-12-05，「同类冗余卡点必须在本期一并定位和修复」）

真机冒烟里那一下审批与 worktree 无关：命令本身是已知安全的，是 glm-5.3-flash 给它多带了 `with_additional_permissions`（申请读自己的项目目录），而「申请提权」按定义要问人。枚举了工具层全部 12 处会问人的闸门（`&RequiresActionError{`），逐个判断「不问的话结果是否完全一样」，一样的改为不问；随后 owner 裁决把模型用错的那个旋钮本身拿掉。两笔提交，`6549d96c`、`8ea1bb0f`：

| 现在的行为 | 依据 |
|------------|------|
| `with_additional_permissions` 与 `additional_permissions` 不在模型的 schema 里（`jsonschema:"-"`，枚举只剩 `use_default`、`require_escalated`）。这个值只归引擎：沙箱拒绝写入后它提出「只允许写那里」的重试，批准后带这个值回放，照旧按授权运行。模型不知有此字段，带着它而没有已批准重试的调用就是默认调用，静默处理、不报错 | `pkg/tool/shell_tool.go`（`ShellInput` 注释、handler 开头一段） |
| `require_escalated` 而默认调用本就不在沙箱里（完全访问，或机器没有沙箱）：无从提权，按默认调用直接跑 | `defaultCallLeavesTheSandbox` |
| `request_permissions` 申请已持有的权限，或只申请读会话本来就能读的路径（文件工具读工作区之外本就不需要审批）：回答 `auto_approved` 并写明原因 | `additionalPermissionsPreapproved`、`requestReadsWhatItAlreadyReads` |

仍然问人：从沙箱里的 `require_escalated`、`request_permissions` 的写/网络/被拒绝读取的路径、文件工具在根之外的读写、`web_fetch`/`web_search`、沙箱拒绝后的重试、计划模式的进出——不问的结果不一样（会被拒或不执行），不属冗余。worktree 的 `.git` 范围按 owner 裁决保持现状。

**拿掉 `with_additional_permissions` 的代价与补法**（owner 的目标是提高工具调用首次成功率）：模型失去「事前窄授权」，需要窄权限时只能先按默认调用跑、被沙箱拒、再由引擎提重试，多一次失败。写入类：引擎的重试本就按目录只放行被拒的那个目录，授权面不变。网络类：重试原来是整个离开沙箱，比以前宽——`51b91152` 改成只要网络、留在沙箱里（`safety.IsNetworkDenial` 按引擎自己的「沙箱移除了网络」事实加输出措辞判定，补认 Go 式 `connect/bind: operation not permitted`）；策略不问自答时同样只覆盖网络授权，不会变成离开沙箱；卡片多一行「可访问网络」。

验证：先写复现测试确认红，修复后转绿；`pkg/tool`、`pkg/run`、`pkg/turn` 全量 `ok`，gateway 审批相关 `ok`，gofmt/vet 干净。按 owner 裁决「不为废弃或删掉的语义写单元测试」：钉冗余提示与已删字段的测试一并删除，留下的只覆盖仍然成立的行为（从沙箱里提权要问、无沙箱可离开时直接跑、已批准的范围内重试照旧回放、引擎自己的输入照旧通过校验）。四个既有测试原钉的是冗余的提示，改为钉一个真实的申请（子代理的 `request_permissions` 要到达共享队列，用网络申请来验；改写测试从沙箱里提权）。

### 执行后再追加：三端审批文案（owner 2026-12-05，「文案必须说人话、与真实语义一致，三端同类问题一并修复」）

起因是截图：TUI 审批面板的标题「Tool approval」与副标题「Tool: exit_plan_mode」——向用户暴露了工具名。逐端盘点、逐个对照引擎真实载荷后改，三笔提交 `5ea87f2b`、`f1304aa6`、`9b65b9c1`。

**判定文案对错的引擎事实**（`pkg/tool/shell_tool.go`、`pkg/safety/permission_types.go`）：

- 沙箱拒绝后的重试有两种：`require_escalated`（批准后到主机、沙箱外跑）与 `scoped_sandbox_retry` + `with_additional_permissions`（批准后留在沙箱里，只多一个可写目录或多联网，二者互斥）。
- 模型自己申请 `require_escalated` 时沙箱什么也没拦（`approval_reason=require_escalated`，无拒绝原因）。
- `profile_elevation` 是只读子智能体任何一次审批都会带的标记：同意 = 这一次按 workspace-write 跑、仍在沙箱里，不是沙箱问题。
- `request_permissions` 的合法决定只有 `grant_for_turn`/`grant_for_session`/`decline`，`accept` 被拒。

| 端 | 原文案与问题 | 现在 |
|----|-------------|------|
| TUI（`pkg/tui/overlays.go`） | 没有专属标题的面板一律 `Tool approval` + `Tool: <工具名>`（计划进出、权限申请、文件读写与补丁、命令、MCP、未知工具）；`Requesting subagent: <内部 id> (<类型>)`；未知工具的参数行夹带引擎标记 | 标题即问句，与网页英文问句同词：`Carry out the plan?`／`Enter plan mode?`／`Grant these permissions?`／`Create|Overwrite this file?`／`Change this file?`／`Apply this patch?`／`Read this file?`／`Call <tool> on <server>?`／`Allow this call?`；命令按子情形：`Run this command?`／`Run this command outside the sandbox?`／`Let this command write <path> and retry inside the sandbox?`／`Let this command reach the network and retry inside the sandbox?`；`Requested by the explore subagent`；拒绝原因 `The sandbox blocked it: <沙箱原话>`（标题已提问，不再重复引擎包了问句的那句）；模型申请沙箱外时 `Sandbox profile: workspace-write → none (this command only)`；引擎标记不再进正文，理由走 `Reason:`（Explain 面板仍看全量） |
| 网页（VS Code 面板同源） | 沙箱家族固定问「要在沙箱外运行吗？」、按钮固定「在沙箱外运行」——对沙箱内重试与只读提权都是假话；模型主动申请时还多一行「沙箱拦下了这条命令」 | 按子情形：沙箱外重试（不变）／「这条命令申请在沙箱外运行，要允许吗？」／「沙箱拦下了这条命令，允许它写 {path}、在沙箱里重试吗？」+「允许写入」／「…允许它联网、在沙箱里重试吗？」+「允许联网」；`profile_elevation` 归回普通命令卡，加一行「只读子智能体的命令：同意后，仅这一条可以在工作区里写文件」 |
| VS Code 原生通知 | `Forebrain: allow Bash?`（引擎内部名），第二行是调用的原始 JSON，看不出批准后命令会到沙箱外 | 标题说「要做什么」（21 条，中英），沙箱子情形读 pending 行的载荷（socket 帧不带，沿用 ask 路径取行的做法）；原始 JSON 不再当第二行；权限申请只给「打开面板」 |

**顺带修掉的既存缺陷（先复现再修）**：

1. TUI 收到只申请网络的 `request_permissions` 时，profile 的文件系统部分是 nil，面板无条件解引用 → SIGSEGV（`overlays.go:718`，复现用例在修复前 panic），而且从不显示「同意的是联网」。已修，回归用例 `TestApprovalOverlayNetworkOnlyPermissionRequestNamesTheNetwork`。
2. VS Code 通知里权限申请的「批准」发的是 `accept`，引擎回 `unsupported request_permissions decision "accept"`，按钮从来不能用，弹出的还是引擎术语。

**按 owner「不要为文案类修改写单元测试」**：没有为文案新增单测，只把钉住旧文案的既有断言改成新文案（`approvalGates.test.ts`、`ApprovalCard.test.ts`、`chat_session_test.go`、e2e `approval-families.spec.ts`）；新增用例只覆盖行为（空指针崩溃、沙箱内外的判定、通知读 pending 行、权限申请不给批准）。

| 验证 | 结果 |
|------|------|
| `gofmt -l pkg` / `go vet ./pkg/tui` | 无输出 |
| `go test ./pkg/tui ./pkg/turn`（全量） | `ok`（230s）/ `ok` |
| 前端 `pnpm typecheck` / `pnpm test` | exit 0 / 204 文件 1736 过 |
| 网页 e2e `approval-families.spec.ts`（真二进制 + 真 Chrome） | 2 passed |
| 五种沙箱/提权卡片在真页面逐张截图核对（临时 spec，已删） | 问句、事实行、按钮与上表一致 |
| VS Code 扩展 `npm run typecheck` / `npm test` / `npm run compile` | exit 0 / 173 例 172 过 1 跳过（含 zh-cn 翻译完备性门禁）/ 构建成功 |
| VS Code webview `typecheck` / `test` / `build` | exit 0 / 12 文件 163 过 / 构建成功 |

**没做与局限**：TUI 面板与 VS Code 原生通知没有在真终端、真 VS Code 里实跑（没有交互式 TTY；VS Code 集成套件要拉起 VS Code），依据是同一条渲染路径的测试输出。有专属标题的五个 TUI 面板（网页搜索/抓取、记忆笔记/查询、已保存输出、发布技能）不在「Tool approval」之列，措辞未动。模型侧的拒绝前缀「Tool approval denied by user: …」（`pkg/state/schema_migrations.go` 识别它）是喂给模型的，不是给人看的，未动。TUI 只有英文。

### 执行后再追加（二）：内置工具的审批文案各归其位（owner 2026-12-05，「所有内置工具都必须有定制的符合工具语义的审批标题和文案」）

owner 追问为什么会有「Call <tool> on <server>?」「Allow this call?」和「未知工具」。先回答：前者是 MCP 工具（外部服务器带的，源码里穷举不出来，只能按服务器名和工具名说）；后两者是兜底——而兜底确实被内置工具撞上了。**用代码跑出来而不是读出来的事实**（临时测试：`NewStore` + `Engine.EvaluateForSession` 逐个工具求默认决定；`RegisterDefaultTools` 取注册表）：

- 注册表里 coding 会话 20 个工具 + `pkg/run` 另注册的 14 个（capture、skill、skill_publish、list_usable_models、peer_list、peer_send、subagent_run/fanout/send/continue/close/wait/status/list）+ lsp + 非工具 kind `apply_patch`。
- **没有任何规则时默认就是 ask** 的内置工具：`capture`、`process`、`peer_list`、`peer_send`、`list_usable_models`（`pkg/safety/engine.go` 的 `default_ask`；不在安全只读/内部两张表里）。它们每次调用都经通用权限闸门（`pkg/run/permissions.go:107`）停在一个通用审批上——这就是「未知工具」的来源。
- 其余内置工具（lsp、memories_*、retrieve_output、skill、session_todo、intermediate_tool、context_budget、present_files、subagent_*）默认放行，但只要有一条 ask 规则同样落到通用审批。

| 改动 | 内容 |
|------|------|
| 三端各一张「工具 → 问句」表（TUI 31 个工具名、网页 34 条问句中英各一、VS Code 新增 29 条标题及中译） | 按工具的真实语义、必要时按参数措辞：`process` 分 start/kill/wait/log/list（「要在后台启动这条命令吗？」「要停止这个后台进程吗？」…），`capture` 分 screen/region/browser，`peer_send` 带收件人，`subagent_run`/`subagent_send` 带/不带类型两种，`subagent_fanout` 带个数，`skill` 带名字；其余各一句。MCP 保持「要调用 {server} 的 {tool} 吗？」 |
| 网页 | 新增 family `builtin_tool`：问句查表，事实行复用 MCP 卡的「参数逐行」渲染；兜底卡片只剩「既非内置也非 MCP」的名字 |
| TUI | `approvalTitle` 先查专属分支（计划、权限、沙箱、文件、补丁、MCP），再查内置表，最后才是「Allow this call?」 |
| VS Code | `builtinHeadlines` 表替代 switch 的零散分支；`process start` 的命令作为通知第二行（取自 pending 行的载荷） |
| 引擎标记不进正文（两端） | 参数行跳过 `category`（权限层给每次停下的调用盖的分类）、`mcp_approval_mode`（服务器的审批策略配置）、`justification`（已作为理由行领头）；子智能体发起的调用再跳过 `agent_id`/`subagent_type`（标题下「由子智能体 X 发起」已说）——此前真实 MCP 卡片会把「Category: mcp」「Mcp approval mode: prompt」当事实行显示 |
| 顺带修的既存缺陷（先红后绿） | `turn.ActionSubagent` 把载荷里的 `subagent_type` 单独当成「子智能体发起」：主代理派发 `subagent_run`/`subagent_send` 时这个键是它自己传的参数，卡片却说「由子智能体 explore 发起」。改为只有带上钩子同写的 `agent_id` 才算；`TestActionSubagentNeedsTheStampedID` 在旧代码上报 `""/"explore"` |

**完整性门禁**（防下一个内置工具悄悄掉回兜底）：`pkg/tui/approval_wording_test.go` 的 `TestEveryBuiltInToolHasAnApprovalTitle` 用**真实注册表**取默认工具名（`RegisterDefaultTools` 交给一个只记名字的 `ToolAdder`），加上 `pkg/run` 另注册的名单，逐个断言标题不是兜底；再读 `frontend/src/lib/approvalGates.ts` 与 `editors/vscode/src/approvalText.ts` 源码，断言每个名字都是表键或 case 标签——三端由一道门禁看住。网页与 VS Code 各有一条同名单的结构性断言（`approvalFamily(kind) !== 'fallback'`、标题不是通用句）。这些测试不断言具体文案（owner：不为文案写单测），只断言「有专属文案」。

| 验证 | 结果 |
|------|------|
| `gofmt -l` / `go vet ./pkg/tui ./pkg/turn` | 无输出 |
| `go test ./pkg/tui`（全量，改完 `ActionSubagent` 后重跑）/ `./pkg/turn`（全量） | `ok`（230s）/ `ok` |
| `go test ./pkg/gateway -run 'Action\|Approval\|Subagent\|Pending'` | `ok` |
| 前端 `pnpm typecheck` / `pnpm test` | exit 0 / 204 文件 1737 过 |
| 网页 e2e `approval-families.spec.ts`（真二进制 + 真 Chrome） | 2 passed |
| 8 张新卡片在真页面逐张截图核对（临时 spec，已删；载荷带 `category`/`mcp_approval_mode` 盖章） | 问句与事实行正确，引擎标记不显示，主代理的 `subagent_run` 不再有「由子智能体发起」 |
| VS Code 扩展 typecheck / `npm test` / `compile` | exit 0 / 174 例 173 过 1 跳过 / 构建成功 |
| VS Code webview typecheck / test / build | exit 0 / 163 过 / 构建成功 |

**局限**：门禁里的 `pkg/run` 注册名单是手写的（这些工具的注册函数需要 Runner/Factory，测试里造不出来），新增一个 run 包工具时要同步加进 `runRegisteredTools`；默认工具集那 20 个由注册表驱动，不会漏。TUI 与 VS Code 仍没有在真终端、真 VS Code 里实跑。网页这批新卡片的按钮保持通用的「允许 / 不允许」（没有为每个工具再造动词）。

### 执行后再追加（三）：免审批清单与 process 的审批策略（owner 2026-12-05）

owner 裁决两条：① `capture`、`process` 的只读动作（列表、读日志）、`peer_list`、`peer_send`、`list_usable_models` 在任何审批预设模式下都免审批、直接放行；② `process` 的写操作与 shell 工具的审批策略保持一致。

**先复现**（改之前写测试看红）：

- 引擎层：`NewStore` + 各预设下求默认决定——这四个工具在 on-request / unless-trusted 下是 `ask (default_ask)`，在 never 下是 `deny (never_policy_default_deny)`。
- 运行层：经真实权限中间件调用 `process` 的 list / log / wait / start / kill，都停在 `approval required for "process"`（never 下直接被拒）。

**改法**（`bfea5cab`）：

| 对象 | 现在 |
|------|------|
| `capture`、`peer_list`、`peer_send`、`list_usable_models` | 引擎加 `approvalFreeTools`：没有任何规则命中时直接放行（`approval_free_default_allow`），任何预设都不问。操作者显式写的 deny / ask 规则仍然先匹配、仍然管用（预设本身不加这种规则） |
| `process` 的 `log` / `list` / `wait` | 中间件在拒绝分支之前直接放行；never 预设把「没人回答的 ask」变成拒绝，这条路也绕开；只有显式 deny 规则仍拒绝 |
| `process` 的 `start` | 按它启动的那条命令求值：工具名映射成 `Bash`、输入是命令本身。于是：普通命令在 on-request 下不问（沙箱兜着，与同一条 shell 命令一样）；危险命令问；unless-trusted 下未知命令问、已知安全命令不问；没有沙箱时问；用户给 shell 记过的前缀规则同样覆盖它。**仍然进沙箱**（计划 388：后台不是放松隔离的理由）——带 `bypass_sandbox` 的记忆规则会让 shell 调用到主机跑，但不会让后台进程到主机跑 |
| `process` 的 `kill` | 按 shell 会跑的 `kill <pid>` 求值（pid 取自注册表）：`kill` 既不危险也非已知安全，所以 on-request / never 下不问，unless-trusted 下问，针对 `kill` 的规则同样生效。只能杀本 runner 自己启动的进程（按 id） |

`wait` 没有副作用（探测端口、地址、读日志），归入只读动作一并放行——owner 原话括号里只列了「列表、读日志」，这是我按「只读」的定义做的判断，可随时改回。

**卡片**：`process start` 仍可能问（危险命令、unless-trusted、无沙箱），卡片是上一轮的「要在后台启动这条命令吗？」，按钮改成 shell 的动词「运行 / 不要运行」（`49dc59a4`）。

**capture 留下的一个决定（未替 owner 定）**：按字面「不弹审批」，本轮拿掉的是每次调用都弹的那张「要截屏吗？」。沙箱拒绝截屏命令时的那一张（「沙箱拦下了这条命令，要在沙箱外运行吗？」，`pkg/run/capture.go`）**保留**——它是沙箱边界的问题，不是审批预设的问题，与 shell 被沙箱拒绝时同一条路；而且拿掉它等于让截屏命令在「工作区写入」预设下不经询问直接到主机跑，这与 owner 2026-11-23 的裁决相反（「显示服务不在 profile 里不是放宽 profile 的理由，是问的理由」）。如果 owner 的意思是这一张也不要，需要另行裁决：要么截屏命令默认到主机跑（不问），要么保持沙箱内失败。

| 验证 | 结果 |
|------|------|
| `gofmt -l pkg` / `go vet` safety、run、tool | 无输出 |
| `go test ./pkg/safety ./pkg/tool ./pkg/run`（全量） | 三行 `ok` |
| `go test ./pkg/gateway ./pkg/tui ./pkg/turn`（全量） | 三行 `ok`（tui 231s） |
| 新测试：`TestApprovalFreeToolsRunUnderEveryPreset`（含显式 ask / deny 规则仍生效）、`TestProcessReadonlyActionsRunWithoutApproval`、`TestProcessStartFollowsTheShellPolicy`、`TestProcessKillFollowsTheShellPolicy` | 先红后绿 |
| 前端 typecheck / 全量单测 | exit 0 / 204 文件 1737 过 |
| 网页 e2e（真二进制 + 真 Chrome）：`approval-families`、`logs`、`message-cards` + 临时真流程 spec（已删） | 13 passed |

临时真流程 spec 的做法：假模型每个会话只脚本一次工具调用（第一个不带 tool 消息的请求），所以每个用例开一个新会话发第一条消息。结果：`process start "sleep 20"`、`process list`、`process log`、`list_usable_models`、`peer_list` 各自真正执行（会话里有 tool 结果）、没有任何审批卡；`process start "rm -rf /tmp/e2e-nowhere"` 停在 `fb_actions`（kind `process`，载荷带命令），页面显示「要在后台启动这条命令吗？运行 / 不要运行」。既有 e2e `logs`、`message-cards` 原本对 `peer_list` 的审批做了「有就点允许」的兼容，现在不再出现，照常通过。

### 报告项

- `.forebrain/skills/.versions/**`（run-forebrain v1/v2、tui-render-ab-verify v1）里同样的旧路径未改：已发布版本的冻结存档。
- 除 `web_e2e.sh` 外的六个验收脚本与技能树各文件只改了路径，没有各自实跑。
- `audit execute` 的参考文档 `pkg/skill/system_assets/audit/references/closing-the-loop.md` 本期未改，另开计划。
- 范围外顺带看到、未动：`pkg/skill/system_assets/run/SKILL.md:111` 还有一处 `.claude/skills/run-forebrain`；`plans/**` 历史计划里的旧路径。
- 原地交接的已知局限（计划「取舍」节已写）：shell 写入不在文件变更记录里；探针的「git 失败」与「不在仓库内」不分。

### 维护提示

- 再改交接契约的措辞时四个 golden 一起看：共享句级常量改一处，两个 worktree golden 与两个原地 golden 同时受影响。
- `TestSinglePlanContractsSurviveTheSharedSections` 的对照段钉着「每个共享句两版各恰好一次、各自的四段互不出现」；新增共享句要加进那张表。
- `foldStateOf` 现在把「本会话的计划审批在等」也算作 awaiting；若将来审批挪到工具卡上，那条分支可以删。
- 设置 patch 的拒绝归因：先看哪一项单独应用也会失败，否则记在最后写入的一项上。

### 合并后门禁（dev @ `8e914be9`，2026-12-06）

| 检查 | 结果 |
|------|------|
| `gofmt -l pkg cmd` / `go build ./...` | 无输出 / exit 0 |
| `go test ./pkg/safety ./pkg/tool ./pkg/run ./pkg/turn ./pkg/gateway ./pkg/tui`（全量） | 六行 `ok`（tui 232s） |
| 前端 `pnpm typecheck` / `pnpm test` | exit 0 / 204 文件 1737 过 |
| VS Code 扩展 typecheck / `npm test`；webview typecheck / test | exit 0 / 174 例 173 过 1 跳过；exit 0 / 163 过 |
| 网页 e2e（真二进制 + 真 Chrome）：`approval-families`、`exit-plan-approval`、`logs`、`message-cards` | 18 passed |

合并只带代码；本记录与 `plans/README.md` 的状态行以紧随其后的 `docs(plans)` 提交落进 dev。

### 附录 C：真机冒烟的驱动脚本（`439-smoke-drive.sh`）

````bash
#!/usr/bin/env bash
# Plan 439 Step 12, real-model smoke: the harness's real-LLM environment, with
# the second model row seeded BEFORE the gateway composes its config (the
# approval gate reads that snapshot, so a hand-off needs two rows at startup).
# Lives outside the repository; holds no credential itself — the key is read
# from the harness's own ~/.forebrain/e2e-zhipu.env and reaches the seeder on
# stdin. The scratch home keeps the key in its model table (by design), so the
# caller deletes $W afterwards.
set -euo pipefail

REPO="${1:?repo worktree}"
W="${TMPDIR:-/tmp}/forebrain-web-e2e-439-smoke"
HOME_DIR="$W/home"; PROJ="$W/proj"; WEBUI="$W/webui"; BIN="$W/forebrain"; SHOTS="$W/shots"
GW_PORT=8771; PROXY_PORT=8773
UPSTREAM="https://open.bigmodel.cn/api/coding/paas/v4"
export PATH=$PATH:/usr/local/go/bin
export FOREBRAIN_PEERS_DIR="$W/peers"
export FOREBRAIN_PEER_SOCKET_DIR="$W/socks"
[ -x "$BIN" ] && [ -d "$WEBUI" ] && [ -f "$HOME_DIR/forebrain.yaml" ] || { echo "smoke-drive: $W lacks the harness's artefacts"; exit 1; }

pkill -f "$BIN gateway start" 2>/dev/null || true
pkill -f "flaky_proxy.py $PROXY_PORT" 2>/dev/null || true
sleep 0.3

set -a; . "$HOME/.forebrain/e2e-zhipu.env"; set +a
TOKEN="$(openssl rand -hex 32)"
export FOREBRAIN_GATEWAY_TOKEN="$TOKEN"

NOW_MS=$(python3 -c 'import time; print(int(time.time()*1000))')
# Two rows of glm-5.3-flash: the harness's (through the proxy) and this one
# (the upstream directly) — the model table is unique on provider, model and
# address, and the picker names each row's endpoint, so the two stay apart.
printf '%s' "$FOREBRAIN_E2E_ZHIPU_KEY" | "$REPO/.forebrain/skills/run-forebrain/model_seed.sh" \
  "$BIN" "$HOME_DIR" zhipuai glm-5.3-flash "$UPSTREAM" smoke-second "$NOW_MS" 2>&1 | sed -E 's/(api_key|Bearer)[^ ]*/[redacted]/g'
echo "model rows (no secrets):"
sqlite3 "$HOME_DIR/state/forebrain.state.sqlite" "SELECT id, provider, model, base_url FROM fb_llm_models ORDER BY created_at;"

: > "$W/proxy.log"
printf 'pass\n' > "$W/flaky-control"
( exec python3 "$REPO/scripts/acceptance/flaky_proxy.py" "$PROXY_PORT" "$UPSTREAM" "$W/flaky-control" >> "$W/proxy.log" 2>&1 ) &
PROXY_PID=$!
for _ in $(seq 1 50); do grep -q LISTENING "$W/proxy.log" 2>/dev/null && break; sleep 0.1; done
grep -q LISTENING "$W/proxy.log" || { echo "smoke-drive: flaky proxy never bound"; exit 1; }

: > "$W/gateway.out"; : > "$W/gateway.err"
( cd "$PROJ" && exec env FOREBRAIN_HOME="$HOME_DIR" FOREBRAIN_GATEWAY_TOKEN="$TOKEN" \
    FOREBRAIN_STATIC_DIST="$WEBUI" "$BIN" gateway start > "$W/gateway.out" 2> "$W/gateway.err" ) &
GW_PID=$!
cleanup() { kill "$GW_PID" "$PROXY_PID" 2>/dev/null || true; sleep 0.3; pkill -f "$BIN gateway start" 2>/dev/null || true; }
trap cleanup EXIT
for _ in $(seq 1 150); do
  curl -fsS "http://127.0.0.1:$GW_PORT/healthz" > /dev/null 2>&1 && break
  kill -0 "$GW_PID" 2>/dev/null || { tail -20 "$W/gateway.err"; exit 1; }
  sleep 0.2
done
curl -fsS "http://127.0.0.1:$GW_PORT/healthz" > /dev/null || { echo "smoke-drive: gateway never answered /healthz"; exit 1; }
echo "smoke-drive: gateway up on $GW_PORT (pid $GW_PID), proxy on $PROXY_PORT"

START=$SECONDS
set +e
( cd "$REPO/frontend" && \
  E2E_BASE_URL="http://127.0.0.1:$GW_PORT" E2E_TOKEN="$TOKEN" E2E_GATEWAY_OUT="$W/gateway.out" \
  E2E_SHOTS="$SHOTS" E2E_REAL_LLM=1 E2E_FLAKY_CONTROL="$W/flaky-control" \
  E2E_PROJECT_PARENT="$PROJ" E2E_HOME="$HOME_DIR" E2E_SKILL_ZIP="$W/fixtures/demo-skill.zip" \
  corepack pnpm e2e e2e/zz-smoke-439.spec.ts ${SPEC_GREP:-} )
CODE=$?
set -e
echo "SMOKE exit: $CODE (playwright took $((SECONDS-START))s)"
exit $CODE
````

### 附录 D：真机冒烟的 Playwright 驱动（存成 `frontend/e2e/zz-smoke-439.spec.ts`）

````ts
import { execFileSync } from 'node:child_process'
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, realpathSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { expect, test, type Page } from '@playwright/test'

import { seedSessionInRoot, signIn } from './support'

/**
 * Plan 439's real-model smoke (NOT part of the suite — deleted after the run):
 * an approved hand-off on a real model, once in a project that is no git
 * repository (the executor works in place) and once in a repository with a
 * commit (the executor works in a worktree).
 *
 * What is asserted strictly is the mechanism: the hand-off row, the picker
 * without an explanatory line, the approval, who edited the file, where the
 * work landed, what the main checkout carries. The tech lead's closing report
 * is the model's own prose: whether it carried the contract's report lines
 * verbatim is recorded per run, not asserted — a real model does not always
 * keep the format, and the mechanism does not depend on it.
 */

const KEY = process.env.FOREBRAIN_E2E_ZHIPU_KEY ?? ''
const PROXY = process.env.FOREBRAIN_E2E_PROXY_PORT ?? ''
const PARENT = process.env.E2E_PROJECT_PARENT ?? ''
const SHOTS = process.env.E2E_SHOTS ?? ''

const PROMPT = [
  '请为下面这个一步改动写一份计划并提交审批：把项目根目录下 notes.txt 里的单词 hello 改成 goodbye（只改这一个文件）。',
  '计划只含一步：用 edit_file 修改 notes.txt；验证方式：用 read_file 读回 notes.txt，确认内容是 goodbye。不要用 shell，不要做任何别的事。',
  '请先把计划写进计划文件，然后立即调用 exit_plan_mode 提交审批。',
].join('\n')

function sql(query: string): string {
  const home = process.env.E2E_HOME
  if (!home) throw new Error('E2E_HOME must point at the gateway FOREBRAIN_HOME')
  const found = execFileSync('find', [home, '-name', 'forebrain.state.sqlite'], { encoding: 'utf8' })
    .split('\n').map((line) => line.trim()).filter(Boolean)
  if (!found[0]) throw new Error('no state database found under E2E_HOME')
  return execFileSync('sqlite3', ['-cmd', '.timeout 5000', found[0], query], { encoding: 'utf8', maxBuffer: 64 * 1024 * 1024 })
}

/** A hand-off needs a second row to hand to. The driver seeds it before the
 *  gateway composes its config; a row added after startup is invisible to the
 *  approval gate, so this only adds one when the list is short. */
async function ensureSecondRow(page: Page): Promise<void> {
  const res = await page.request.get('/api/llm-models')
  const rows = (await res.json()) as unknown[]
  const list = Array.isArray(rows) ? rows : ((rows as { models?: unknown[] }).models ?? [])
  if (list.length >= 2) return
  if (!KEY || !PROXY) throw new Error('FOREBRAIN_E2E_ZHIPU_KEY and FOREBRAIN_E2E_PROXY_PORT must be in the environment')
  const created = await page.request.post('/api/llm-models', {
    data: { provider: 'zhipuai', model: 'glm-5.3-flash', base_url: `http://127.0.0.1:${PROXY}`, api_key: KEY },
  })
  expect(created.ok(), await created.text()).toBe(true)
}

/** The git subcommands a person approves without reading twice: the drift
 *  check and the review the tech lead runs, and the executor's staging and
 *  committing inside its own worktree. Everything else stays pending. */
const PLAIN_GIT = /^git (--no-pager )?(rev-parse|status|diff|log|show|worktree|branch|add|commit)( |$)/
function plainGit(command: string): boolean {
  const segments = command.split(/&&|;/).map((segment) => segment.trim()).filter(Boolean)
  return segments.length > 0 && segments.every((segment) => PLAIN_GIT.test(segment))
}

/** The engine's own record that the handed-off turn ended. On the way, a
 *  shell gate that waits for the person is approved when it is plain git in
 *  this scratch repository — what the person driving the smoke would click. */
async function waitForTurnEnd(page: Page, session: string, timeoutMs: number): Promise<void> {
  const deadline = Date.now() + timeoutMs
  const seen = new Set<string>()
  while (Date.now() < deadline) {
    const done = Number(sql(`SELECT count(*) FROM fb_session_events WHERE session_id='${session}' AND event_type='turn_completed';`).trim())
    if (done >= 1) return
    const pending = sql(`SELECT id || char(31) || kind || char(31) || COALESCE(json_extract(payload_json,'$.command'),'') FROM fb_actions WHERE session_id='${session}' AND status='pending';`)
    for (const row of pending.split('\n')) {
      const [id, kind, command = ''] = row.split('\u001f')
      if (!id || seen.has(id)) continue
      seen.add(id)
      if (kind === 'shell' && plainGit(command)) {
        const res = await page.request.post(`/api/actions/${id}/approve`, { data: {} })
        console.log(`SMOKE-439 approved for the person (plain git, scratch repo) -> HTTP ${res.status()}: ${command}`)
      } else {
        console.log(`SMOKE-439 left pending for a person: ${kind}: ${command.slice(0, 200)}`)
      }
    }
    await page.waitForTimeout(3000)
  }
  throw new Error(`the handed-off turn of ${session} did not complete within ${Math.round(timeoutMs / 60000)} minutes`)
}

/** The tech lead's last words of the conversation, as the engine stored them. */
function finalMessageOf(session: string): string {
  return sql(`SELECT content FROM fb_messages WHERE session_id='${session}' AND role='assistant' AND content<>'' ORDER BY rowid DESC LIMIT 1;`).trim()
}

/** The contract's report lines, when the closing message kept the format. */
function reportLinesOf(text: string): string {
  return text.split('\n').filter((line) => /^(VERDICT|CHANGES|WORKTREE|CHECKS|SCOPE|STATUS):/.test(line.trim())).join('\n')
}

/** Every completed write_file/edit_file under this run's project directory:
 *  which agent made it, through which tool. A subagent's tool events are
 *  recorded on the conversation's timeline with the agent's id in tool_meta;
 *  the primary's carry none. */
function editsUnder(root: string): Array<{ tool: string; agent: string; path: string }> {
  const real = realpathSync(root)
  const out = sql(`SELECT session_id || char(31) || payload_json FROM fb_session_events WHERE event_type='tool_call_completed' AND json_extract(payload_json,'$.description') IN ('tool edit_file','tool write_file') ORDER BY rowid;`)
  const edits: Array<{ tool: string; agent: string; path: string }> = []
  for (const line of out.split('\n')) {
    const at = line.indexOf('\u001f')
    if (at < 0) continue
    let payload: Record<string, unknown> = {}
    try { payload = JSON.parse(line.slice(at + 1)) as Record<string, unknown> } catch { continue }
    const output = (payload.output ?? {}) as Record<string, unknown>
    const path = String(output.abs_path ?? '')
    if (!path.startsWith(real + '/')) continue
    const meta = (payload.tool_meta ?? {}) as Record<string, unknown>
    edits.push({ tool: String(payload.description ?? '').replace(/^tool /, ''), agent: String(meta.agent_id ?? ''), path: path.slice(real.length + 1) })
  }
  return edits
}

/** Whether the plan file carries the implementation record the contract asks for. */
function implementationRecorded(root: string): boolean {
  const dir = join(root, 'plans')
  if (!existsSync(dir)) return false
  return readdirSync(dir).some((name) => name.endsWith('.md') && readFileSync(join(dir, name), 'utf8').includes('## Implementation Status'))
}

/** Plan mode on the page, the plan asked for, the hand-off approved — then the
 *  turn's end. Returns the conversation id. */
async function handOffAndReview(page: Page, root: string, name: string): Promise<string> {
  const session = await seedSessionInRoot(page, root, `smoke-439-${name}`)
  await page.goto(`/?session=${session}`, { waitUntil: 'networkidle' })
  await page.click('[data-testid="mode-chip"]')
  await page.click('[data-testid="mode-option-plan"]')
  await expect(page.locator('[data-testid="mode-chip"]')).toContainText('计划')
  await page.fill('textarea', PROMPT)
  await page.press('textarea', 'Enter')

  // ① The approval panel offers the hand-off row; the picker asks one
  //   question and carries no explanatory line.
  const dock = page.locator('[data-testid="exit-plan-approval"]')
  await expect(dock).toBeVisible({ timeout: 15 * 60_000 })
  const handOff = page.locator('[data-testid="exit-plan-hand-off"]')
  await expect(handOff).toBeVisible()
  await expect(handOff).toHaveText('交给其他模型执行')
  await handOff.click()
  await expect(page.locator('.xp-pick .cap')).toHaveText('交给哪个模型执行？')
  await expect(page.locator('.xp-pick .hint')).toHaveCount(0)
  await page.screenshot({ path: join(SHOTS, `smoke-439-${name}-picker.png`) })
  const rows = page.locator('[data-testid="exit-plan-hand-off-model"]')
  await expect(rows).toHaveCount(2)
  await rows.nth(1).click()
  const effort = page.locator('[data-testid="exit-plan-effort-option"]')
  await expect(effort.first()).toBeVisible()
  await effort.nth(1).click()
  await expect(dock).toHaveCount(0, { timeout: 60_000 })

  // The tech lead dispatches the executor, reviews, and ends the turn.
  await waitForTurnEnd(page, session, 25 * 60_000)
  await page.waitForTimeout(2000)
  await page.screenshot({ path: join(SHOTS, `smoke-439-${name}-report.png`), fullPage: true })
  return session
}

function logClosing(name: string, session: string, root: string): string {
  const final = finalMessageOf(session)
  const lines = reportLinesOf(final)
  console.log(`SMOKE-439[${name}] closing message (as stored, first 600 chars):\n${final.slice(0, 600)}`)
  console.log(`SMOKE-439[${name}] contract report lines kept verbatim:\n${lines || '(none — the model closed in its own words)'}`)
  console.log(`SMOKE-439[${name}] plan file carries "## Implementation Status": ${implementationRecorded(root)}`)
  return lines
}

test.describe.configure({ mode: 'serial' })

test('smoke 439 — in place: a project outside any repository', async ({ page }) => {
  test.setTimeout(45 * 60_000)
  await page.addInitScript(() => localStorage.setItem('forebrain-locale', 'zh'))
  await signIn(page)
  await ensureSecondRow(page)

  // Outside any repository: the harness's own launch project is a git
  // repository, so the in-place project lives in a scratch directory of its
  // own under the system temp.
  const root = mkdtempSync(join(tmpdir(), 'smoke-439-inplace-'))
  writeFileSync(join(root, 'notes.txt'), 'hello\n')

  const started = Date.now()
  const session = await handOffAndReview(page, root, 'inplace')
  console.log(`SMOKE-439[inplace] took ${Math.round((Date.now() - started) / 1000)}s`)
  const lines = logClosing('inplace', session, root)

  // ② The executor edited the target file; nothing of git is in the directory.
  expect(readFileSync(join(root, 'notes.txt'), 'utf8')).toContain('goodbye')
  expect(existsSync(join(root, '.worktrees'))).toBe(false)
  expect(existsSync(join(root, '.git'))).toBe(false)
  console.log('SMOKE-439[inplace] dir: ' + readdirSync(root).join(' '))
  // ③ Whether the closing report named where the work landed, verbatim.
  console.log(`SMOKE-439[inplace] ③ "CHANGES: in place in the project directory, nothing committed" verbatim: ${lines.includes('CHANGES: in place in the project directory, nothing committed')}`)
  // ④ The target file's edits are the executor's, never the primary's.
  const edits = editsUnder(root)
  console.log('SMOKE-439[inplace] writes/edits under the project:\n' + edits.map((e) => `  ${e.tool} ${e.path} agent=${e.agent || '(none: the primary)'}`).join('\n'))
  const targetEdits = edits.filter((e) => e.path === 'notes.txt')
  expect(targetEdits.length, 'the target file was edited through the file tools').toBeGreaterThan(0)
  for (const edit of targetEdits) expect(edit.agent, `${edit.tool} notes.txt`).not.toBe('')
})

test('smoke 439 — worktree: a repository with a commit', async ({ page }) => {
  test.setTimeout(45 * 60_000)
  await page.addInitScript(() => localStorage.setItem('forebrain-locale', 'zh'))
  await signIn(page)
  await ensureSecondRow(page)

  const root = join(PARENT, 'smoke-439-worktree')
  // A repository that starts clean, whatever an earlier attempt left behind.
  rmSync(join(root, '.worktrees'), { recursive: true, force: true })
  rmSync(join(root, 'plans'), { recursive: true, force: true })
  mkdirSync(root, { recursive: true })
  writeFileSync(join(root, 'notes.txt'), 'hello\n')
  execFileSync('git', ['init', '-q', root])
  execFileSync('git', ['-C', root, 'add', '-A'])
  execFileSync('git', ['-C', root, '-c', 'user.name=t', '-c', 'user.email=t@example.com', '-c', 'commit.gpgsign=false', 'commit', '-q', '--allow-empty', '-m', 'init'])
  expect(execFileSync('git', ['-C', root, 'status', '--porcelain'], { encoding: 'utf8' })).toBe('')

  const started = Date.now()
  const session = await handOffAndReview(page, root, 'worktree')
  console.log(`SMOKE-439[worktree] took ${Math.round((Date.now() - started) / 1000)}s`)
  const lines = logClosing('worktree', session, root)

  // ⑤ The executor's worktree is there, on its own branch.
  const worktrees = existsSync(join(root, '.worktrees')) ? readdirSync(join(root, '.worktrees')) : []
  console.log('SMOKE-439[worktree] .worktrees/: ' + worktrees.join(' '))
  console.log('SMOKE-439[worktree] git worktree list:\n' + execFileSync('git', ['-C', root, 'worktree', 'list'], { encoding: 'utf8' }))
  console.log('SMOKE-439[worktree] git branch:\n' + execFileSync('git', ['-C', root, 'branch', '--list'], { encoding: 'utf8' }))
  expect(worktrees.length).toBeGreaterThan(0)
  console.log('SMOKE-439[worktree] edits under the project (main checkout and worktree):\n' + editsUnder(root).map((e) => `  ${e.tool} ${e.path} agent=${e.agent || '(none: the primary)'}`).join('\n'))
  // ⑥ The main checkout carries nothing of the implementation. The planner's
  //   own plans/ directory is its artifact, written in plan mode before the
  //   hand-off; beside it and the ignored .worktrees/, nothing may differ.
  const status = execFileSync('git', ['-C', root, 'status', '--porcelain'], { encoding: 'utf8' })
  console.log('SMOKE-439[worktree] git status --porcelain (main checkout): ' + JSON.stringify(status))
  const unexpected = status.split('\n').filter((line) => line.trim() !== '' && !/plans\//.test(line) && !/\.worktrees\//.test(line))
  expect(unexpected, 'the main checkout must carry nothing of the implementation').toEqual([])
  // ⑦ Whether the closing report named the worktree and its branch, verbatim.
  console.log(`SMOKE-439[worktree] ⑦ "WORKTREE: <path> and <branch>" verbatim: ${/^WORKTREE: .+ and .+$/m.test(lines)}`)
})
````
