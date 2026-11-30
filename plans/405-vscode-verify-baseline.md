# Plan 405: 一条命令验证整个 VS Code 插件（扩展宿主 + webview 的类型检查与测试都进打包脚本与 CI）

> **Executor instructions**: 按步执行，每步先跑验证命令并确认预期结果再进下一步。命中「STOP conditions」就停下报告，不要即兴改设计。完成后更新 `plans/README.md` 里本计划的状态行（若你是评审派出的执行器、评审负责维护索引，则不要改索引）。
>
> **Drift check（先跑）**：
> - `git diff --stat b9554901 -- scripts/build-vscode-forebrain-ext.sh .github/workflows/ci.yml` → 必须为空
> - `git status --porcelain -- scripts/build-vscode-forebrain-ext.sh .github/workflows/ci.yml` → 必须为空
>
> 只覆盖这两个文件。`plans/`、`frontend/`、`editors/vscode/` 下的其它改动是并行会话的，不是 drift。内容不符才是 STOP。

## Status

- **Priority**: P1（其余 VS Code 插件计划都以它为验证基线）
- **Effort**: S
- **Risk**: LOW
- **Depends on**: none
- **Category**: dx / tests
- **Planned at**: commit `b9554901`，2026-11-30

## Why this matters

插件分两层：扩展宿主（`editors/vscode/src`，Node/TS，`npm test` 94 例）与 webview（`editors/vscode/webview/src`，Vue/TS，`vitest` 74 例 + `vue-tsc`）。今天没有任何一条命令或 CI 任务同时验证两层：

- `scripts/build-vscode-forebrain-ext.sh` 只跑 webview 的 `build`，扩展宿主的 `typecheck`/`test`/`compile`——**没有** webview 的 `vue-tsc` 与 `vitest`。
- `.github/workflows/ci.yml` 的 `frontend` job 只在 `frontend/` 目录跑 `pnpm typecheck/test/build`，**不递归**，碰不到 `editors/vscode/webview`；CI 里根本没有 VS Code 插件的 job。

结果是：VSIX 可以在 webview 的类型检查或 74 例测试从未跑过的情况下被打包发布，回归静默合入。补上这条基线，后面 406/407/408/409 的每一步才有可信的验证闸门。

## Current state

- `scripts/build-vscode-forebrain-ext.sh`（仓库根 `scripts/`）现状（逐字）：

  ```bash
  ( cd "$root/frontend" && corepack pnpm install --frozen-lockfile && corepack pnpm --filter @forebrain/vscode-webview build )
  cd "$pkg"
  if [ -f package-lock.json ]; then npm ci --no-audit --no-fund; else npm install --no-audit --no-fund; fi
  npm run typecheck
  npm test
  npm run compile
  ```
- webview 包脚本（`editors/vscode/webview/package.json`）：`typecheck`: `vue-tsc --noEmit`；`test`: `vitest run`；`build`: `vite build`。
- 扩展宿主脚本（`editors/vscode/package.json`）：`compile`: `node build.mjs`；`typecheck`: `tsc --noEmit`；`test`: `node --test 'dist-test/*.test.js'`（`pretest` 先 `node build.mjs --test`）。
- `.github/workflows/ci.yml` 的 `frontend` job 在 `working-directory: frontend` 下跑 `pnpm install --frozen-lockfile && pnpm typecheck && pnpm test && pnpm run build`；文件里没有 vscode/webview 相关 job。
- 基线实测（2026-11-30）：`cd editors/vscode && npm test` → 94 例 93 pass/1 skip/0 fail；`cd editors/vscode/webview && ./node_modules/.bin/vitest run` → 74 pass；`npm run typecheck` → exit 0；`cd editors/vscode/webview && ./node_modules/.bin/vue-tsc --noEmit` → exit 0。**基线是绿的**，本计划只是把已经绿的东西接进门禁。

## Commands you will need

| 用途 | 命令 | 预期 |
|---|---|---|
| 整插件验证（本计划新增） | `bash scripts/verify-vscode-ext.sh` | exit 0 |
| 扩展宿主类型检查 | `cd editors/vscode && npm run typecheck` | exit 0 |
| 扩展宿主测试 | `cd editors/vscode && npm test` | 全 pass（基线 94 例，1 skip 属正常） |
| webview 类型检查 | `cd editors/vscode/webview && ./node_modules/.bin/vue-tsc --noEmit` | exit 0 |
| webview 测试 | `cd editors/vscode/webview && ./node_modules/.bin/vitest run` | 全 pass（基线 74 例） |
| webview 构建 | `cd frontend && corepack pnpm --filter @forebrain/vscode-webview build` | exit 0，产出 `editors/vscode/webview/dist/` |

## Scope

**In scope**（只改这些）：
- `scripts/build-vscode-forebrain-ext.sh`
- `scripts/verify-vscode-ext.sh`（新建）
- `.github/workflows/ci.yml`

**Out of scope**：
- `editors/vscode/**`、`editors/vscode/webview/**` 的任何源文件（本计划不动插件代码）。
- `.github/workflows/release.yml`（发布流程另议）。
- `frontend/` 根包的 CI 行为（保持现状）。

## Git workflow

- 分支：`advisor/405-vscode-verify-baseline`（或仓库惯例）。
- 提交：按步提交，消息风格用仓库惯例（`git log --oneline -20` 看，形如 `feat(vscode): …` / `chore: …`）。
- 不 push、不开 PR，除非操作者明说。
- 若被派到隔离工作区，分支在 `.worktrees/<short-kebab-name>`，绝不 push/合并到用户分支。
- 若项目规则禁止提交，把改动留在工作区并报告。

## Steps

### Step 1: 新建 `scripts/verify-vscode-ext.sh`——一条命令跑完两层

逐字写这个脚本（`chmod +x`；`root`/`pkg` 的取法与 `scripts/build-vscode-forebrain-ext.sh:6-7` 一致——**`pkg` 必须自己定义**，否则 `set -u` 下 `cd "$pkg"` 立刻 `unbound variable`；webview 的四条命令包在一个子 shell 里，不依赖调用者的 cwd）：

```bash
#!/usr/bin/env bash
# One door for the whole plugin: the extension host (typecheck/test/compile) and
# the webview (vue-tsc/vitest/build). The packager and CI both call this.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
pkg="$root/editors/vscode"
( cd "$root/frontend" && corepack pnpm install --frozen-lockfile \
  && corepack pnpm --filter @forebrain/vscode-webview typecheck \
  && corepack pnpm --filter @forebrain/vscode-webview test \
  && corepack pnpm --filter @forebrain/vscode-webview build )
cd "$pkg"
if [ -f package-lock.json ]; then npm ci --no-audit --no-fund; else npm install --no-audit --no-fund; fi
npm run typecheck
npm test
npm run compile
echo "vscode ext verified"
```

**Verify**：`bash scripts/verify-vscode-ext.sh` → exit 0，末尾打印 `vscode ext verified`。

（已实测：`corepack pnpm --filter @forebrain/vscode-webview run typecheck` 在仓库根也能解析到 `editors/vscode/webview`；仍按上面的子 shell 写法把 cwd 钉在 `frontend/`，不依赖 pnpm 的工作区搜索。）

### Step 2: 让打包脚本也走这条基线

把 `scripts/build-vscode-forebrain-ext.sh` 里原来那段 webview `build` + 扩展 `typecheck`/`test`/`compile` 替换为对 `scripts/verify-vscode-ext.sh` 的调用（保留脚本前半段 `root`/`pkg` 的定义与 `vsce package` 的后半段）。不要改变 `vsce package` 的参数与产物路径。

**Verify**：`bash -n scripts/build-vscode-forebrain-ext.sh` → 无输出；再 `bash scripts/verify-vscode-ext.sh` → exit 0。

### Step 3: 加 CI job

在 `.github/workflows/ci.yml` 末尾新增一个 job `vscode`（与既有 job 同风格：`runs-on: ubuntu-latest`、`timeout-minutes`、`actions/checkout@v4`、`actions/setup-node@v4` with `node-version: "22"`、`pnpm/action-setup` 固定 SHA 与 `version: 10.24.0`），运行 `bash scripts/verify-vscode-ext.sh`。

**Verify**：`python3 -c "import yaml,sys; yaml.safe_load(open('.github/workflows/ci.yml'))"` → 无异常（若环境无 PyYAML，改用 `ruby -ryaml -e 'YAML.load_file(".github/workflows/ci.yml")'` 或跳过并说明）；`git diff --stat` 只显示这三个文件。

## Test plan

- 本计划的“测试”就是脚本本身。额外加一条人工回归：在 `editors/vscode/webview/src/transport.test.ts` **之外**不需要改测试；但执行器应在 Step 1 后临时把 webview 一个测试改坏（例如把某个断言取反）→ 跑 `verify` 必须非 0 → 改回 → 再跑必须 0，以此证明门禁真的拦得住。这一步只做在临时副本或直接改后还原，**不要留下改动**。
- 验证：`bash scripts/verify-vscode-ext.sh` → exit 0。

## Done criteria

- [ ] `scripts/verify-vscode-ext.sh` 存在、可执行，`bash scripts/verify-vscode-ext.sh` exit 0
- [ ] `scripts/build-vscode-forebrain-ext.sh` 调用它，`bash -n` 通过
- [ ] `.github/workflows/ci.yml` 有 `vscode` job 且 YAML 可解析
- [ ] `git status --porcelain` 只出现这三个文件（+ 执行器自己的临时还原无残留）
- [ ] `plans/README.md` 本计划状态行更新为 DONE（或按派发约定不改）

## STOP conditions

- 基线命令里任一在**改动前**就不绿（先跑一遍 `npm test`/`vitest`/`vue-tsc` 确认；基线实测是绿的）。
- 某步验证失败两次后仍不绿。
- 需要改 `editors/vscode/**` 或 `frontend/**` 才能让验证通过。
- `vsce package` 的产物路径或参数被迫改变。

## Maintenance notes

- 以后给插件加一层新的验证（lint、e2e），加进 `scripts/verify-vscode-ext.sh` 即可，CI 与打包脚本自动跟随。
- 评审重点：CI job 是否真的跑了 webview 的 **typecheck 与 test**（不只是 build）；`pnpm --filter` 的过滤名是否与 `editors/vscode/webview/package.json` 的 `name`（`@forebrain/vscode-webview`）一致。
- 明确推迟：Windows runner 上的插件验证（本计划只做 ubuntu）；`release.yml` 是否也该调用 `verify`（另议）。
