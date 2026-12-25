# Plan 577: 前端运行时依赖去掉高危告警并收敛到一份 `lucide-vue-next`，安全任务覆盖 `dev` 且版本可复现

- **Generated and delivered by**: qkey/kmodel_latest
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in "STOP conditions" occurs, stop and report. When done, update this
> plan's status row in `plans/README.md` unless your reviewer maintains it.
>
> **Drift check (run first)**: `git diff --stat 26983161 -- frontend/package.json frontend/pnpm-workspace.yaml frontend/pnpm-lock.yaml .github/workflows/security.yml .github/dependabot.yml Makefile`
> and `git status --porcelain -- <same paths>`; on content mismatch, STOP.

## Status

- **Priority**: P2
- **Effort**: M
- **Risk**: LOW
- **Depends on**: none
- **Category**: dx
- **Planned at**: commit `26983161`, 2026-12-25

## Why this matters

三件互不相干但同样便宜修好的事，都在依赖/CI 层：

1. **运行时依赖有高危告警，且版本被钉了两次**。`frontend/package.json:37,43,44` 写着
   `"axios": "1.20.0"`、`"lucide-vue-next": "^0.460.0"`、`"nanoid": "^5.1.6"`，而
   `frontend/pnpm-workspace.yaml:37` 的 catalog 已经钉了 `lucide-vue-next: ^0.555.0`，
   并且 `:74` 用 `trustPolicyExclude: lucide-vue-next@0.460.0` 给这个过期版本开了后门 ——
   lockfile 里因此同时装着两份图标库。`axios` 是整条控制面请求的传输层
   （`frontend/src/lib/api.ts`），`@milkdown/crepe`（编辑器）带进 `dompurify`。
   在 2026-12-25 的 `pnpm audit --prod` 里它们各有 high 级告警（以你实跑的输出为准）。
2. **安全任务只跑 `main` 且工具版本浮动**。`.github/workflows/security.yml:2-5` 只在 `main`
   上触发，而所有改动实际落在 `dev`；`:31` 用
   `go run golang.org/x/vuln/cmd/govulncheck@latest ./...`，扫描器自身版本每天可能变。
3. **四个 JS 清单不在自动化里**。`.github/dependabot.yml` 只有一个 `npm` 条目且 `directory: /frontend`；
   `editors/vscode/package-lock.json`、`editors/chrome/package-lock.json`、
   `ai-elements-vue/pnpm-lock.yaml`、`npm/package.json` 都不在 Dependabot 里，也没有任何
   `pnpm audit` / `npm audit` 步骤。

## Current state

- `frontend/package.json:37-44`：

```
    "axios": "1.20.0",
    ...
    "lucide-vue-next": "^0.460.0",
    "nanoid": "^5.1.6",
```

- `frontend/pnpm-workspace.yaml`：`:37` `lucide-vue-next: ^0.555.0`（catalog）、
  `:69` `trustPolicy: no-downgrade`、`:71-74` `trustPolicyExclude: - lucide-vue-next@0.460.0`。
- `.github/workflows/security.yml:1-6` 与 `:30-31`（见上）。
- `.github/dependabot.yml`：四条 `updates:`（gomod `/`、npm `/frontend`、github-actions `/`、docker `/`）。

## Commands you will need

| Purpose | Command | Expected on success |
|---------|---------|---------------------|
| 现状审计 | `cd frontend && pnpm audit --prod --audit-level=high` | 现在会列出 high 项；修完后 exit 0 |
| 安装 | `cd frontend && pnpm install` | exit 0 |
| 类型检查 | `cd frontend && pnpm typecheck` | exit 0 |
| 前端测试 | `cd frontend && pnpm test`（约 2098 用例） | 全过 |
| 前端构建 | `cd frontend && pnpm build` | exit 0 |
| webview 检查 | `cd editors/vscode/webview && pnpm typecheck && pnpm test` | 全过 |

## Scope

**In scope**:
- `frontend/package.json`、`frontend/pnpm-workspace.yaml`、`frontend/pnpm-lock.yaml`
- `.github/workflows/security.yml`、`.github/dependabot.yml`
- `Makefile`（新增一个前端聚合目标）

**Out of scope**:
- 任何 Go 依赖升级（`go.mod`）。
- 前端源码改动（除因依赖升级必须修的图标名/类型）。
- 新增浏览器 e2e 的 CI 任务（owner 已裁定维持现状，见 `plans/README.md` 里 174 REJECTED）。
- 给 `editors/vscode` / `editors/chrome` 加审计步骤时的 `package-lock` 长期漂移治理（只加 Dependabot 条目，不重写 lockfile）。

## Git workflow

- Worktree: `.worktrees/577-frontend-deps-and-ci-hygiene`，从 `dev` HEAD 建。
- 三个逻辑单元各一个提交；不要 push。

## Steps

### Step 1: 合掉 `lucide-vue-next` 的双版本

- `frontend/package.json` 里把 `"lucide-vue-next": "^0.460.0"` 改成 `"lucide-vue-next": "catalog:"`
  （与同文件其它 catalog 依赖一致）。
- 从 `frontend/pnpm-workspace.yaml` 的 `trustPolicyExclude` 里删掉 `- lucide-vue-next@0.460.0`。
- `cd frontend && pnpm install`，然后确认只有一份：
  `grep -c "lucide-vue-next@" frontend/pnpm-lock.yaml` 或 `pnpm ls lucide-vue-next` 只显示 0.555.x。
- `pnpm typecheck && pnpm test && pnpm build` 全过；若有图标改名导致类型失败，照 0.555 的导出名改（只改改动点，写进报告）。

**Verify**: `cd frontend && pnpm typecheck && pnpm build` → exit 0

### Step 2: 清掉运行时依赖的高危告警

- 跑 `cd frontend && pnpm audit --prod --audit-level=high`，把列出的每个 high 项的包名记下来。
- 逐个升到修复版本：
  - 直接依赖（`axios`、`nanoid`）→ 在 `frontend/package.json` 改成 `audit` 建议的已修复版本（写死具体版本号，不用 `^`，与现有精确钉法一致）。
  - 传递依赖（例如 `dompurify` 这类经 `@milkdown/crepe` 带进来的）→ 在 `frontend/package.json` 加
    `"pnpm": { "overrides": { "<pkg>": "<已修复版本>" } }`，不要改 `@milkdown/crepe` 自身版本。
- 重跑 `pnpm install`，再跑 `pnpm audit --prod --audit-level=high` 直到 exit 0（若某项没有已修复版本，
  把它保留在报告里，不要用 `--force` 硬升大版本）。
- `pnpm typecheck && pnpm test && pnpm build` 全过。

**Verify**: `cd frontend && pnpm audit --prod --audit-level=high` → exit 0（或只剩报告里写明的无修复项）

### Step 3: 安全任务覆盖 `dev` 并固定工具版本

- `.github/workflows/security.yml`：`on.push.branches` 与 `on.pull_request.branches` 都加 `dev`
  （写 `[main, dev]`）。
- 把 `go run golang.org/x/vuln/cmd/govulncheck@latest ./...` 改成固定版本（`@v1.x.y`，查当前最新稳定 tag 并写死），
  在紧邻的注释里写一句「pinned so a new scanner release cannot turn an unrelated change red」。
- 新增一个 job `npm-audit`（ubuntu-latest，30 分钟超时以内）：`cd frontend && pnpm install --frozen-lockfile && pnpm audit --prod --audit-level=high`。
  先在真 PR 上确认它绿；若因环境原因无法固定 lockfile，改用 `pnpm install` 并在注释里说明。

**Verify**: `grep -n "@latest" .github/workflows/security.yml` → 无输出；`grep -n "dev" .github/workflows/security.yml` 命中的是 branches 行

### Step 4: Dependabot 覆盖其余 JS 清单 + 一个本地聚合目标

- `.github/dependabot.yml` 增加四条 `npm` 条目，`directory` 分别为 `/editors/vscode`、`/editors/chrome`、
  `/ai-elements-vue`、`/npm`，`schedule`、`commit-message`、`labels` 与现有 `/frontend` 条目同形
  （分组名各自不同，例如 `vscode-minor-and-patch`）。
- `Makefile` 增加 `test-web`（`cd frontend && pnpm install && pnpm typecheck && pnpm test && pnpm build`）
  与 `test-all: test test-web` 两个目标；不要改现有目标的行为，也不要把它写进 `all`。
  在 `FOREBRAIN.md` 的 Commands 小节里补两行说明（若该文件在 scope 内的话 —— 不在，就不要改，写进报告）。

**Verify**: `grep -n "^test-web:\|^test-all:" Makefile` 命中两行；`grep -c "package-ecosystem: npm" .github/dependabot.yml` → 5

## Test plan

- 前端：`pnpm typecheck`、`pnpm test`（全量）、`pnpm build` 全过。
- VS Code webview：`pnpm typecheck && pnpm test` 全过（它通过 alias 复用 `frontend/src`）。
- CI 配置改动没有本地验证途道：本报告里写明「需 push 后看首次运行」，这是本计划唯一无法本地证明的部分。

## Done criteria

- [ ] `cd frontend && pnpm audit --prod --audit-level=high` exit 0（或只剩报告列出的无修复项）
- [ ] `cd frontend && pnpm typecheck && pnpm test && pnpm build` 全过
- [ ] `cd editors/vscode/webview && pnpm typecheck && pnpm test` 全过
- [ ] `grep -c "lucide-vue-next@" frontend/pnpm-lock.yaml` 对应的版本只有一份（`pnpm ls lucide-vue-next` 单一版本）
- [ ] `grep -n "trustPolicyExclude" -A4 frontend/pnpm-workspace.yaml` 里没有 lucide
- [ ] `grep -n "@latest" .github/workflows/security.yml` 无输出
- [ ] `plans/README.md` 状态行更新

## STOP conditions

Stop and report if:

- `pnpm audit` 给出的修复版本需要跨大版本升级（例如 `axios` 需要 2.x）—— 那是另一件事，改回第一步的钉法并报告。
- 升级 `lucide-vue-next` 后图标改名导致改动超过 10 个文件 —— 先报告再定。
- `frontend/package.json` 里没有 `pnpm` 字段且加 `overrides` 会破坏现有 workspace 结构（先看 `pnpm-workspace.yaml` 是否已定义 overrides 位置）。
- `pnpm install` 需要联网而当前环境拿不到 registry。

## Maintenance notes

- 之后新增前端依赖一律写成 `"catalog:"` 并在 `pnpm-workspace.yaml` 的 catalog 里钉版本；不要再出现「catalog 里一个版本、package.json 里另一个」。
- `trustPolicy: no-downgrade` 是刻意开的守卫，`trustPolicyExclude` 里的每一条都要有理由；本次删掉了唯一一条 JS 的。
- 评审重点：lockfile 的 diff 是否只含被升级的那几个包；CI 的新增 job 是否会在没有 lockfile 变更的 PR 上误红。

## Implementation record

- **Verdict**: APPROVE, zero revision rounds (advisor review, 2026-12-25).
- **Executor**: isolated worktree `.worktrees/577-frontend-deps-and-ci-hygiene`,
  branch of the same name from `26983161`, three commits
  (`715f4374` frontend deps, `644ee739` security workflow,
  `86cc0776` dependabot + make target), rebased onto `dev` `f411ac50` with no
  conflict, 7 files +167/−118; landed on `dev` by `git merge --ff-only`
  (`f411ac50..86cc0776`); worktree and branch removed; not pushed.
- **Checks re-run by the reviewer after the rebase**:
  `cd frontend && pnpm audit --prod --audit-level=high` → exit 0 (2 low +
  1 moderate remain, all below the gate) · `pnpm typecheck` exit 0 ·
  `pnpm test` 219 files / 2098 tests passed · `pnpm build` exit 0 ·
  `cd editors/vscode/webview && pnpm typecheck` exit 0, `pnpm test` 13 files /
  211 tests passed · `grep -n "@latest" .github/workflows/security.yml` no
  output · `grep -c "package-ecosystem: npm" .github/dependabot.yml` → 5 ·
  `grep -n "^test-web:\|^test-all:" Makefile` → 160 and 164 ·
  `grep -n "lucide-vue-next@" frontend/pnpm-lock.yaml` → two lines, both
  `0.555.0` · `trustPolicyExclude` no longer lists lucide ·
  `python3 -c yaml.safe_load` on the three edited YAML files parses, and
  dependabot now carries 8 `updates` entries.
- **Red-first / before-state evidence (executor)**: before the change
  `pnpm audit --prod --audit-level=high` exited 1 with 6 high + 1 critical
  (axios, nanoid ×2, zod, follow-redirects, dompurify, vite); the executor
  compared the 0.460.0 and 0.555.0 `.d.ts` export names (5218 → 5682) and found
  none removed, so no icon rename was needed.
- **Documented deviations, accepted**: (a) `editors/vscode/webview/package.json`
  was outside the plan's in-scope list but is a member of the same pnpm
  workspace and the same lockfile, and it carried the second
  `lucide-vue-next 0.460.0` pin plus `axios 1.20.0` — without it the single
  version and `audit` exit 0 criteria cannot hold and the new `npm-audit` job
  would fail the very PR that adds it; only four version pins changed and the
  webview typecheck/test pass. (b) `dompurify` override went into the existing
  `overrides:` block in `frontend/pnpm-workspace.yaml` instead of a new `pnpm`
  field in `frontend/package.json`, keeping one source of overrides.
  (c) `zod` and `vite` (critical, via `@repo/shadcn-vue > @tailwindcss/vite`)
  were fixed too although the plan named only axios/nanoid/dompurify.
- **Known limits**: only the `--prod` audit gate is met — auditing
  devDependencies still reports 12 high / 3 critical (vitest browser, ws,
  brace-expansion, undici, parse5), out of scope here. CI changes
  (`security.yml` `npm-audit` job, dependabot entries) cannot be verified
  locally; they need a first run on a pushed branch. `FOREBRAIN.md`'s Commands
  section was left alone (not in scope), so `test-web`/`test-all` are described
  only in the Makefile comments. Pre-existing, not touched: `ci.yml`,
  `lint-workflows.yml` and `pr-title.yml` still trigger on `main` only.
