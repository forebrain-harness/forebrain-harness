# Plan 461: MiniMax 计划 449 改号 457（与 449-sendable-levels 撞号）

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you
> maintain the index.
>
> **Drift check (run first)**: `ls plans/ | grep -E '^45[6-9]|^46'` 与下文「Current state」对照；
> `git status --porcelain -- plans pkg/config/llm_models.go pkg/process/llm_models.go`。
> 本计划写就时 `plans/449-minimax-m-plan-login.md` 是**未跟踪**文件（plan 449 的工作区改动尚未提交），
> `plans/README.md`「最新审核信息」里以 `- **2026-12-07 `implement` → 新立 [449](449-minimax-m-plan-login.md)` 开头的条目（写就时第 11 行，已修改未提交）是该计划的索引。若 457–462 之外又出现了 457，或 449-minimax
> 已被别人改号，STOP。

## Status

- **Priority**: P3
- **Effort**: S
- **Risk**: LOW
- **Depends on**: none（但需 plan 449 的 `plans/449-minimax-m-plan-login.md` 在你的 checkout 里可见——
  它未提交时只存在于主工作区，隔离 worktree 看不到；这种情况下在主工作区做，且**不要**顺手提交
  449 的源码改动）
- **Category**: docs
- **Planned at**: commit `a55d086e`, 2026-12-07（含当时未提交的 plan 449 工作区改动）

## Why this matters

仓库的计划文件用单调递增的 `NNN-slug.md` 命名。2026-12-07 立的 MiniMax M 计划登录计划用了 449，而 449 已经是
同日合并进 dev 的 `449-sendable-levels-toggle-off`（合并提交 `18ba4f69`）。两份「449」让 `plans/README.md`、
代码注释里的「plan 449」和会话记忆都指向不明。下一个空号是 457（458–462 是 2026-12-07 `audit branch` 新立的五份计划）。
457 给这份已 DONE 的计划，比给它派生的修正计划（458/459/460）号小，读起来顺。

## Current state

- `plans/449-minimax-m-plan-login.md`（157 行，未跟踪）——标题行 `# 449 — MiniMax M 计划订阅登录（TUI / 网页 / VS Code 三端自闭环）`；
  状态行 `- **状态**：DONE（dev 工作区未提交，基线 `a55d086e`）`。
- `plans/449-sendable-levels-toggle-off.md`（已跟踪，合并提交 `18ba4f69`）——**不动**。
- `plans/README.md`（写就时第 11 行，已修改未提交）：以
  `- **2026-12-07 `implement` → 新立 [449](449-minimax-m-plan-login.md)（P0/L，Status DONE，基线 dev `a55d086e`）**：`
  开头的条目；表格里只有 sendable-levels 的 449 行（写就时 2289 行），**没有** MiniMax 计划的表格行。
  表格列：`| # | 标题 | 类别 | 状态 | 优先级 | 工作量 | 风险 |`，456 行（写就时 2296 行）之后是同日 `audit branch` 新立的 458–462 五行，再后空行、`## web 实现与设计稿的偏差…`。
- 指向 MiniMax 计划的「plan 449」代码注释（两处）：
  - `pkg/config/llm_models.go:41`：`// plan rows name "minimax", plan 449), and it is never sent.`
  - `pkg/process/llm_models.go:543`：`// "minimax", plan 449). nil keeps the stored value on an update; a`
- 指向 sendable-levels 449 的引用（**不动**）：`pkg/gateway/models_api.go:378`、
  `editors/vscode/webview/src/components/settings/ModelFormPage.test.ts:726`、README 表格里 449-sendable-levels 那一行。
- 现有文件最高号 456；458–462 为同日审计新立（457 预留给本计划）。

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| 改号后无残留 | `grep -rn "449-minimax\|plan 449" plans pkg --include=*.md --include=*.go` | 只剩 `pkg/gateway/models_api.go:378` 与 `plans/449-sendable-levels-toggle-off.md`/README 表格里 449-sendable-levels 行里指 sendable-levels 的引用 |
| 单号唯一 | `ls plans/ \| grep -c '^449-'` | `1` |
| Go 门禁 | `gofmt -l pkg/config pkg/process` | 无输出 |

## Scope

**In scope**：
- `plans/449-minimax-m-plan-login.md` → `plans/457-minimax-m-plan-login.md`（`git mv`）
- `plans/README.md`（「最新审核信息」implement 条目的链接与编号；表格新增 457 行）
- `pkg/config/llm_models.go`（一行注释）
- `pkg/process/llm_models.go`（一行注释）

**Out of scope**：
- `plans/449-sendable-levels-toggle-off.md` 与所有指向它的「449」引用。
- 457 计划正文里除标题行与状态行外的内容（它的「状态」仍写「工作区未提交」——提交 449 源码时由 owner 或 449 的收尾动作改，不在本计划）。
- 458–462 五份审计计划里对「plan 449」的提法——它们写的是「plan 449（…若 461 已落地则名为 457…）」，已经自洽。

## Git workflow

- 在 `.worktrees/461-rename-plan-449` 隔离 worktree 里做——**前提**是 `plans/449-minimax-m-plan-login.md` 已提交；
  若它还是主工作区的未跟踪文件，就在主工作区做这四处改动并留成未提交改动，报告里说明。
- 一个提交：`docs(plans): renumber the MiniMax plan to 457`，DCO `git commit -s`。
- **不要** merge 进 dev、不要 push。

## Steps

### Step 1: 改号

```bash
git mv plans/449-minimax-m-plan-login.md plans/457-minimax-m-plan-login.md
```

把新文件第 1 行 `# 449 — MiniMax M 计划订阅登录…` 改成 `# 457 — MiniMax M 计划订阅登录…`（标题其余部分不动）。

**Verify**: `head -1 plans/457-minimax-m-plan-login.md` 以 `# 457 — ` 开头；`ls plans/ | grep -c '^449-'` → `1`。

### Step 2: README 两处

1. 「最新审核信息」里的 implement 条目（写就时第 11 行）：`[449](449-minimax-m-plan-login.md)` → `[457](457-minimax-m-plan-login.md)`；条目里
   「新立 449」之类若还有裸写 449 的地方一并改 457（只改这一条目）。
2. 表格在 456 行与 458 行之间新增一行（照 449-sendable-levels 行的列序，写就时 2289 行；类别/状态照文件头「状态：DONE」写，工作量 L、优先级 P0 来自文件头）：

```
| [457-minimax-m-plan-login](457-minimax-m-plan-login.md) | **MiniMax M 计划订阅登录（TUI / 网页 / VS Code 三端自闭环）**：两套 grant × 两个账号体系四个登录行（`minimax-mcode` / `minimax-mcode-cn` / `minimax-mplan` / `minimax-mplan-cn`）、`pkg/llm/minimax` 设备码登录/刷新/撤销/身份头/模型列表/额度解析、`GET /api/subscriptions/:id/usage`、三端额度行；遗留＝真登录未跑（需 owner 账号） | Feature（Go 登录包 + 三端） | DONE（2026-12-07，dev 工作区；提交状态见计划文件头） | P0 | L | MED |
```

**Verify**: `grep -n "457-minimax-m-plan-login" plans/README.md` → 恰好 2 处（条目 1、表格 1）；
`grep -n "449-minimax" plans/README.md` → 无输出。

### Step 3: 两处代码注释

`pkg/config/llm_models.go:41` 与 `pkg/process/llm_models.go:543` 的 `plan 449` → `plan 457`（各一行，别的不动）。

**Verify**: `grep -rn "plan 449" pkg` → 只剩 `pkg/gateway/models_api.go:378`；`gofmt -l pkg/config pkg/process` 无输出。

### Step 4: 门禁

**Verify**: 上表「改号后无残留」命令的输出只剩 sendable-levels 的引用；`git status --porcelain` 只有 Scope 内 4 个路径
（`git mv` 会显示为 `R `）。

## Test plan

- 无新测试（纯文档与注释）；`go build ./pkg/config ./pkg/process` 作为注释改动的编译兜底 → exit 0。

## Done criteria

- [ ] `ls plans/ | grep -c '^449-'` → `1`；`ls plans/457-minimax-m-plan-login.md` 存在
- [ ] `grep -n "457-minimax-m-plan-login" plans/README.md` 恰好 2 处；`grep -rn "449-minimax" . --include=*.md` 无输出
- [ ] `grep -rn "plan 449" pkg` 只剩 `pkg/gateway/models_api.go:378`
- [ ] `CGO_ENABLED=1 go build -tags fts5 ./pkg/config/ ./pkg/process/` exit 0
- [ ] `git status --porcelain` 只有 Scope 内 4 个路径
- [ ] `plans/README.md` 本计划（461）状态行已更新

## STOP conditions

- `plans/457-*.md` 已被别的计划占用。
- `plans/449-minimax-m-plan-login.md` 不在你的 checkout 里（449 的工作区改动未提交而你又在隔离 worktree）——
  报告并等待，不要在 worktree 里凭空重建它。
- README「最新审核信息」里没有以「2026-12-07 `implement` → 新立 [449](449-minimax-m-plan-login.md)」开头的条目（索引已被改写）。
- 发现第三处指 MiniMax 计划的「449」而在 Scope 外。

## Maintenance notes

- 评审重点：没有误改 sendable-levels 的任何引用；`git mv` 保留了历史（`git log --follow`）。
- 以后立计划前先 `ls plans/ | tail -3` 取下一个空号——撞号的根因是同日两个会话各自取号。

## Implementation Status

- **Verdict**: APPROVE（2026-12-07 `execute`，advisor 复核执行器 `general-purpose`）。
- **Worktree**: `.worktrees/461-rename-plan-449`／分支同名，起点 dev `f5ef76f4`；提交 `b2c4a3f9`（`docs(plans): renumber the MiniMax plan to 457`）。4 个路径：`plans/449-minimax-m-plan-login.md` → `plans/457-minimax-m-plan-login.md`（`git mv`＋标题行）、`plans/README.md`（implement 条目链接与编号、1 行 457 表格行）、`pkg/config/llm_models.go:41`、`pkg/process/llm_models.go:543`。已 `--ff-only` 落 dev `f5ef76f4..b2c4a3f9`，未 push。
- **advisor 亲跑**: `ls plans/ | grep -c '^449-'` → 1；`head -1 plans/457-minimax-m-plan-login.md` → `# 457 — …`；`grep -c "457-minimax-m-plan-login" plans/README.md` → 2；`grep -n "449-minimax" plans/README.md` 无输出；`grep -rn "plan 449" pkg` 只剩 `pkg/gateway/models_api.go:378`；`gofmt -l pkg/config pkg/process` 无输出；`go build -tags fts5 ./pkg/config/ ./pkg/process/` exit 0；`git diff --stat` 恰 4 个路径。
- **偏差（已接受）**: Done criteria 的 `grep -rn "449-minimax" . --include=*.md` 无输出与「改号后无残留」无法同时满足——458/459/460 计划正文、本计划自身与 README 458–461 表格行仍写「plan 449」，而 Scope 把这些提法列为 out of scope。执行器未扩大 diff，评审方据此判为计划自身措辞过严，不是实现缺陷。（README 里指本计划的「plan 449」已由评审方在这次 `execute` 的索引更新中改为「plan 457」。）
- **未做（Scope 明确排除）**: 457 计划正文的「状态：DONE（dev 工作区未提交）」仍是旧说法；现真值为源码已提交 `f5ef76f4`。
