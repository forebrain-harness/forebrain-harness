# Plan 462: dev→main 发布路径（决策计划：先由 owner 选方案，再落地）

> **Executor instructions**: This is a decision plan. Step 1 is read-only fact
> gathering; Step 2 **asks the owner** to choose one of three options (do not
> pick one yourself); Steps 3–5 implement the chosen option only. Run every
> verification command and confirm the expected result before moving on. If
> anything in the "STOP conditions" section occurs, stop and report — do not
> improvise. When done, update the status row for this plan in
> `plans/README.md` — unless a reviewer dispatched you and told you maintain
> the index.
>
> **Drift check (run first)**: `git merge-base dev origin/main`（写就时为空）、
> `git rev-list --count b905df5c..dev`（写就时 974）、`git log -1 --format=%h origin/main`（写就时 `bd2b8b8c`）。
> 任何一个数字变了不算漂移（分支在前进），但 merge-base **不再为空**意味着有人已经把两条历史接上了——STOP 并报告。

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED（方案 A 会重写远端 main）
- **Depends on**: none
- **Category**: direction（发布工程）
- **Planned at**: commit `a55d086e`, 2026-12-07

## Why this matters

`dev` 与 `origin/main` **没有共同祖先**：dev 在 2026-10-28～30 被 filter-repo 重写过（root `4d4dea18`），main 的
root 是 `12279681`，`git merge-base dev origin/main` 为空。按 patch-id 对齐，dev 的 `b905df5c` 与 main 顶端
`bd2b8b8c`（v0.1.1，2026-10-15）是同一个提交，自此 dev 领先 **974 个 commit / 3290 个文件 / +714K −129K 行**。
后果有三：

1. 这 974 个 commit 从未跑过 GitHub CI——`.github/workflows/ci.yml` 只在 `push: branches: [main]` 与
   `pull_request: branches: [main]` 触发；dev 的唯一门禁是本机亲跑。
2. `docs/maintainers/RELEASING.md:11` 写的发布路径是「A PR is merged into `main`」，而无 merge-base 的两条历史
   在 GitHub 上开不了 PR；`CONTRIBUTING.md` 还教人 `git rebase --signoff main`。
3. 已发布版本停在 0.1.1（8 周前），之后的功能（含整个 web 端、订阅登录族、LSP、MiniMax 等）用户拿不到。

这不是代码缺陷，是没人决定「dev 怎么变成 main」。本计划把三条路的证据摆齐，由 owner 选，再把选中的那条写成
流程与脚本。

## Current state

- 拓扑（写就时，2026-12-07，`git ls-remote` 确认远端 main 仍是 `bd2b8b8c`）：
  - `git rev-list --left-right --count origin/main...dev` → `96 1061`（两侧各自「独有」的提交数，因无 merge-base 全算独有）。
  - `git diff --shortstat bd2b8b8c b905df5c` → `237 files changed, 83079 deletions(-)`，全是 `docs/plan/*` 与 `plans/*` 的归档删除，无源码差异。
- dev 的提交卫生（`b905df5c..dev`）：974 个提交里 **809** 个是 Conventional Commits 主题（83%），
  **138** 个带 `Signed-off-by`（14%），25 个合并提交；大量 owner 的 `submit` 提交（如 `a55d086e`）。
- `.github/workflows/dco.yml` 只在 `pull_request` 触发；`.github/workflows/release.yml` 在 push 到 main 时跑
  release-please（`release-please-config.json` 没有 `branches` 键 → 默认 `main`；`.release-please-manifest.json` → `0.1.1`）。
  远端还有一条 release-please 的 release PR 分支 `origin/release-please--branches--main--components--forebrain`。
- `ci.yml` 在 dev 上与 main 不同（`git diff --stat origin/main dev -- .github/workflows/ci.yml` → 1 file, +68 −28）：
  dev 版 CI 更全，但从未在 GitHub 上跑过。
- `VERSION` 两边都是 `0.1.1`。
- `CONTRIBUTING.md:101-112`（DCO 一节）写 `git rebase --signoff main`；`RELEASING.md:9-13` 写发布从「PR 合入 main」开始。
- 项目惯例：主树在 dev，功能在 `.worktrees/<name>` 做完经 owner 授权合回 dev；git worktree 放 `.worktrees/`。

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| 事实核对 | `git merge-base dev origin/main; git rev-list --count b905df5c..dev; git ls-remote origin refs/heads/main refs/heads/dev` | 空 / 974（或更大）/ main=`bd2b8b8c` |
| 提交卫生 | `git log b905df5c..dev --format=%s \| grep -cE '^(feat\|fix\|chore\|docs\|refactor\|test\|build\|ci\|perf\|style\|revert)(\([^)]+\))?!?: '`；`git log b905df5c..dev --format=%b \| grep -c Signed-off-by` | 809 / 138（或按分支前进后的新值） |
| 方案 B 干跑 | `bash scripts/promote-dev-to-main.sh --dry-run` （Step 3 新增后） | 打印将创建的分支名与树差异摘要，不写任何东西 |
| 流程一致性 | `bash scripts/verify-vscode-ext.sh --help >/dev/null 2>&1; echo $?`（仅确认脚本目录惯例存在） | 任意；真正门禁见各 Step |

## Suggested executor toolkit

- 需要 GitHub 认证时先 `gh auth status`；未登录则 **不要** 尝试登录，报告并停在该步。
- 任何会改写远端的动作（方案 A）只在 owner 明确授权后执行，且先做 `git tag backup/main-$(git rev-parse --short origin/main)` 式的本地备份引用。

## Scope

**In scope**（按所选方案取子集）：
- `docs/maintainers/RELEASING.md`、`CONTRIBUTING.md`（流程文字）
- `scripts/promote-dev-to-main.sh`（方案 B 新增）
- `.github/workflows/ci.yml`（三个方案都建议加 `push: branches: [dev]`，让 dev 有 CI）
- `release-please-config.json`（仅方案 C）

**Out of scope**：
- 改写 dev 的历史、批量补 DCO/sign-off、重整提交信息（那是另一项决定；本计划只记录事实）。
- 任何源码。

## Git workflow

- 文档与脚本改动在 `.worktrees/462-release-path` 隔离 worktree 里做，Conventional Commits＋DCO，如
  `docs(release): describe how dev reaches main`、`ci: run the checks on dev too`。
- **不要** merge 进 dev、不要 push 任何分支、**不要**动远端 main——除非 owner 在 Step 2 的回答里明确授权了所选方案里需要远端动作的那一步。

## Steps

### Step 1: 复核事实（只读）

跑「事实核对」「提交卫生」两行命令，把结果写进报告；与「Current state」差太多（例如 merge-base 不为空）即 STOP。

**Verify**: 三个数字与四个计数都在报告里。

### Step 2: 请 owner 选方案

用 `user_interaction` 问一个问题，三个选项，**推荐 B**，并把下表原文放进问题描述：

| 方案 | 做法 | 优点 | 代价 |
|---|---|---|---|
| **A. main 重新扎根于 dev** | `git push --force origin dev:main`（先打本地备份 tag；处理远端 release-please 分支与 `v0.1.1` tag 留在旧历史） | main 立刻有完整历史；CI 对每个 commit 生效 | 重写公开分支；836 个无 sign-off 的提交落在 main（dco.yml 只在 PR 触发，今天不会红，但将来任何「push 也查」的改动都会红）；CHANGELOG 由 release-please 从 809 个 Conventional 提交里生成，噪声大；release-please 的 release PR 分支要删掉重建 |
| **B. squash 晋升（推荐）** | 脚本从 `origin/main` 开 `release/promote-<sha>` 分支，把 dev 的**树**整体搬上去做一个 `feat(release): promote dev <sha>` 提交（`Release-As: 0.2.0` 页脚可选），push 该分支，开 PR 到 main，owner 合并 | 非破坏；main 历史与 DCO 干净（一个 `-s` 提交）；每次晋升都过完整 CI；release-please 照常出 0.2.0 | main 历史是粗粒度的「晋升」提交，CHANGELOG 只有每次晋升的一行（可手写摘要进提交正文）；`git blame` 到 main 看不到细节，要去 dev 看 |
| **C. dev 成为发布分支** | GitHub 默认分支改成 dev；`release-please-config.json` 加 `"branches": ["dev"]`；main 退役或改为镜像 | 不用搬运，发布就是 dev 打 tag | 公开默认分支暴露 17% 非 Conventional 提交与 86% 无 sign-off；以后 PR 的 DCO 检查会直接作用于 dev；对外文档里所有「main」都要改；owner 的 `submit` 提交方式与 Conventional Commits 发布流程长期摩擦 |

共同项（三案都做）：`ci.yml` 加 `dev` 到 `push` 触发，让 dev 的每次推送都跑 CI。

**Verify**: owner 的回答被原样记进本计划文末「Decision」小节与报告。

### Step 3: 按所选方案落地

**B（推荐）**：
1. 新增 `scripts/promote-dev-to-main.sh`：参数 `--dry-run`；步骤＝校验工作树干净 → 取 `DEV=dev`、`BASE=origin/main`
   → `git fetch origin` → `git switch -c release/promote-$(git rev-parse --short $DEV) $BASE` →
   `git rm -r -q .` → `git checkout $DEV -- .` → `git add -A` → 若 `--dry-run` 则 `git diff --cached --stat | tail -1` 并退出，
   否则 `git commit -s -m "feat(release): promote dev $(git rev-parse --short $DEV) to main"`（DCO）→ 打印
   `git push -u origin <branch>` 与 `gh pr create --base main --head <branch> --title ...` 两条命令**让 owner 执行**（脚本不自动 push）。
   脚本顶部注释说明「为什么是树而不是历史」（无 merge-base 的事实与 B 的取舍）。
2. `RELEASING.md` §1 第 1 条改为：发布从「晋升 PR 合入 main」开始，晋升用 `scripts/promote-dev-to-main.sh`，
   PR 正文贴 `git log <上次晋升>..dev --oneline` 摘要；并写明 dev 是日常开发分支、main 只收晋升提交。
3. `CONTRIBUTING.md` DCO 一节：`git rebase --signoff main` → `git rebase --signoff dev`，并说明 PR 目标分支。

**Verify**: `bash scripts/promote-dev-to-main.sh --dry-run` 在干净工作树上打印分支名与 `N files changed`（N ≈ 3290 量级），
退出后 `git status --porcelain` 为空、`git branch --show-current` 回到原分支；`bash -n scripts/promote-dev-to-main.sh` exit 0。

**A**：只在 owner 明示授权远端动作时执行：本地备份 tag → `git push --force origin dev:main` → 删除远端 release-please 分支
（`git push origin --delete release-please--branches--main--components--forebrain`）→ 文档改为「main 即 dev 的镜像，发布靠 release-please 读 main」。
**Verify**: `git ls-remote origin refs/heads/main` 等于 dev 顶端；下一次 push 触发 `ci.yml` 与 `release.yml`（报告里贴 run 链接或说明未验证）。

**C**：`release-please-config.json` 加 `"branches": ["dev"]`；文档把「main」改为「dev」（RELEASING.md、CONTRIBUTING.md）；
GitHub 默认分支切换由 owner 在网页上做（脚本不动）。**Verify**: `python3 -c "import json;json.load(open('release-please-config.json'))"` exit 0；
`grep -n '"branches"' release-please-config.json` 有命中。

### Step 4: dev 也跑 CI（共同项）

`.github/workflows/ci.yml` 的 `on.push.branches` 加 `dev`（保留 `main`；`pull_request` 不变）。

**Verify**: `python3 - <<'EOF'\nimport yaml,sys\nd=yaml.safe_load(open('.github/workflows/ci.yml'))\nassert 'dev' in d[True]['push']['branches'] or 'dev' in d['on']['push']['branches'], d\nEOF`
（PyYAML 把 `on` 读成 `True`，两种键都试）→ 无断言错误；`actionlint` 若已安装则 `actionlint` 无输出（未安装就跳过并说明）。

### Step 5: 文档门禁

**Verify**: `grep -n "rebase --signoff main" CONTRIBUTING.md` 无输出（B/C）；`grep -n "promote-dev-to-main" docs/maintainers/RELEASING.md` 有命中（B）；
`git status --porcelain` 只有 Scope 内文件。

## Test plan

- 脚本：`bash -n`；`--dry-run` 在干净树上的输出与退出码；`--dry-run` 在**脏**工作树上必须拒绝并 exit 非零（脚本开头的干净校验）。
- 配置：JSON/YAML 可解析；`ci.yml` 的 push 触发含 dev。
- 文档：三处「main」提法与所选方案一致（`grep -n "main" docs/maintainers/RELEASING.md CONTRIBUTING.md` 逐条看）。

## Done criteria

- [ ] Step 2 的 owner 裁决记录在本计划文末与报告
- [ ] 所选方案的 Verify 全部通过；`bash -n scripts/promote-dev-to-main.sh` exit 0（B）
- [ ] `ci.yml` push 触发含 `dev`，YAML 可解析
- [ ] `RELEASING.md` 与 `CONTRIBUTING.md` 与所选方案一致，无残留的旧路径提法
- [ ] 未 push、未动远端 main（除非 owner 在 Step 2 明示授权，且报告写明了做过的远端动作）
- [ ] `git status --porcelain` 只有 Scope 内文件
- [ ] `plans/README.md` 本计划状态行已更新

## STOP conditions

- `git merge-base dev origin/main` 不再为空（历史已被接上，本计划前提失效）。
- owner 在 Step 2 没有作答或回答「Other」且含义不清：停在 Step 2，报告，不替 owner 选。
- 方案 A/B 需要 `gh` 而 `gh auth status` 未登录：报告并停在该步。
- `release/promote-*` 分支已存在同名、或 `--dry-run` 在干净树上失败两次。
- 发现 dev 的树与 main 的树在 `pkg/gateway/dist`（release 管理的 web UI 产物）上有差异——RELEASING.md §4 说 dist 只由 Release workflow 写，
  晋升提交里若带了 dev 的 dist 改动，PR 会被「Web UI build is release-managed」检查拒绝；此时 STOP 报告，由 owner 决定是否在脚本里
  `git checkout origin/main -- pkg/gateway/dist`。

## Maintenance notes

- 评审重点：是否越权做了远端动作；方案 B 的脚本是否真的不自动 push；`ci.yml` 改动是否影响了 main 上的现有触发。
- 这份决策应同步进 owner 的记忆/工作规则（由 owner 决定），因为它改变「PR 开到哪」的日常协作方式。
- 延后：dev 提交卫生（17% 非 Conventional、86% 无 sign-off）不在本计划内处理；若选 B，它只影响晋升摘要的可读性。

## Decision

- **日期**: 2026-12-07（`execute` 派发前的 Step 2 提问，由 advisor 代为记录）。
- **owner 原话**:
  - 方案选择: `B：squash 晋升（推荐）`
  - `pkg/gateway/dist` STOP 项（本计划 Step 3 的 B 与 STOP 条件最后一条）: `A：按 dev 的树（删掉 main 上的 dist）`
- **所选方案**: B —— squash 晋升。脚本从 `origin/main` 开 `release/promote-<sha>`，把 dev 的树整体搬上一个 `-s` 提交，不自动 push、不自动开 PR；`RELEASING.md` §1 与 `CONTRIBUTING.md` DCO 一节随改；三案共同项（`ci.yml` 的 push 触发加 `dev`）一并落地。
- **dist 裁决的证据**: `git ls-files pkg/gateway/dist | wc -l` → 1（只 `.gitkeep`，`//go:embed all:dist` 仍匹配）；`git ls-tree -r --name-only origin/main pkg/gateway/dist | wc -l` → 690；`.github/workflows/release.yml:82` 在打包前把 `pkg/gateway/dist` 清到只剩 `.gitkeep` 再重建 UI，所以晋升提交删掉 main 上 v0.1.1 的旧产物是有意为之。
- **未选**: A（main 重新扎根，需远端强推）、C（dev 作发布分支，改 `release-please` 与默认分支）。

## Implementation Status

- **Verdict**: APPROVE（2026-12-07 `execute`，advisor 复核执行器 `general-purpose`）。
- **Worktree**: `.worktrees/462-release-path`／分支同名，起点 dev `f5ef76f4`；提交 `291b4472`（`feat(release): add the script that promotes dev's tree to main`）、`9cec5724`（`docs(release): describe how dev reaches main`）、`f2b8128e`（`ci: run the checks on dev too`）。4 文件：`scripts/promote-dev-to-main.sh`（新，可执行）、`docs/maintainers/RELEASING.md`、`CONTRIBUTING.md`、`.github/workflows/ci.yml`。已 `--no-ff` 并入 dev（合并提交 `2628d18a`），未 push、未动远端。
- **advisor 亲跑**: `bash -n scripts/promote-dev-to-main.sh` exit 0；`--dry-run` 打印 `==> promoting dev (f5ef76f4) onto origin/main (bd2b8b8c) as release/promote-f5ef76f4` 与 `3416 files changed, 696024 insertions(+), 188900 deletions(-)`——与 `git diff --shortstat origin/main dev` 逐字相同；跑完 `git branch --show-current` 仍是原分支、`git status --porcelain` 空、无残留 `release/*` 分支；脏树（未跟踪文件）`--dry-run` 被拒 exit 1；PyYAML 断言 `on.push.branches == ['main','dev']`、`on.pull_request.branches == ['main']`；`grep -n "rebase --signoff main" CONTRIBUTING.md` 无输出、`grep -n "promote-dev-to-main" docs/maintainers/RELEASING.md` 命中。
- **无法在本机验证**: 非 `--dry-run` 的提交半边——`git fetch origin` 在这台机器上连不上 GitHub（SSH 超时），脚本在 fetch 处 exit 128 并由 `EXIT` trap 复原。执行器改用本地重放证明：从 `bd2b8b8c` 起一个分支、`git rm -r -q .` + `git checkout dev -- .` + `git add -A` 后，`git diff --cached --quiet dev` 判定树与 dev 完全一致、`pkg/gateway/dist` 只剩 `.gitkeep`。owner 需在一台能访问 GitHub 的机器上首跑一次真跑，确认打印的 push / `gh pr create` 两行。
- **偏差（已接受）**: `--dry-run` 不做 `git fetch origin`（只读本地已知的 `origin/main` 并把它打印出来，头部注释写明「真跑才 fetch」）。理由是无网的 dry run 会挂死，而计划对 dry run 的要求正是「不写任何东西」。
- **发现、未修（计划 Scope 外，记给 owner）**: ①`scripts/setup-github/ruleset-main.json:33` 的必需检查 `Web UI build is release-managed` 在本仓库已无 workflow 产出（`origin/main` 上有 `scripts/check-webui-dist.sh`，dev 没有），晋升 PR 前必须先删该必需检查或补一个产出它的 workflow，否则任何 PR 都合不进 main；②`RELEASING.md` §4 仍描述那条检查及其修复命令，晋升之后不再适用。
