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
