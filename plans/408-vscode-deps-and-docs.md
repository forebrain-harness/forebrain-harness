# Plan 408: 清掉 VS Code 插件的死依赖 `ws`，并把 README 与代码对齐

> **Executor instructions**: 按步执行，每步先跑验证命令并确认预期结果再进下一步。命中「STOP conditions」就停下报告。完成后更新 `plans/README.md` 里本计划的状态行（评审派出且评审维护索引时不要改）。
>
> **Drift check（先跑）**：
> ```
> git diff --stat b9554901 -- editors/vscode/package.json editors/vscode/package-lock.json editors/vscode/build.mjs editors/vscode/README.md
> git status --porcelain -- editors/vscode/package.json editors/vscode/package-lock.json editors/vscode/build.mjs editors/vscode/README.md
> ```
> 必须为空。内容不符才是 STOP。

## Status

- **Priority**: P2
- **Effort**: S
- **Risk**: LOW
- **Depends on**: none
- **Category**: deps / docs
- **Planned at**: commit `b9554901`，2026-11-30

## Why this matters

- **`ws` 是死运行时依赖**：`package.json` 声明 `"dependencies": { "ws": "8.23.0" }`，`build.mjs` 还把它列入 `external`，但 `src/**` 与 `webview/src/**` 对 `ws` 零 import（`npm ls ws` 只有这一条直接依赖；chat socket 走的是 app-server 的 stdio `ws.open/send/close`）。它会被 vsce 打进 VSIX，并且卡在一条 high 公告（`ws < 8.23.1`）的版本上——而 `npm audit` 却因依赖树干净报 0，容易误导。
- **README 与代码脱节**：`## Development` 的代码块在 `# The webview app (from frontend/, the pnpm workspace root):` 处**没有闭合**（后面没有内容也没有 ` ``` `）；安装命令写 `forebrain-vscode-0.2.1.vsix` 而 `package.json` 是 `0.2.2`；设置表只列了 9 项里的 4 项。
- **lock 版本漂移**：`package-lock.json` 的 `version` 还是 `0.2.0`，`package.json` 是 `0.2.2`。

## Current state

- `editors/vscode/package.json`：`"version": "0.2.2"`；`"dependencies": { "ws": "8.23.0" }`；`devDependencies` 含 `"@types/ws": "8.18.2"`。
- `editors/vscode/build.mjs:20-27`：注释「`ws` stays external so the tests (and the extension itself) load it from node_modules」，两处 `external: ['ws', 'vscode']`。
- `editors/vscode/README.md`：
  - `:27` `code --install-extension editors/vscode/out/forebrain-vscode-0.2.1.vsix`
  - `:63-69` 设置表 4 行（表头 :64-65，`binaryPath`/`selectionTarget`/`includeDiagnostics`/`approvalNotifications` :66-69）
  - `:164-173` Development 块未闭合，最后一行是 `# The webview app (from frontend/, the pnpm workspace root):`
- `package-lock.json:3,9` `"version": "0.2.0"`。
- `package.nls.json` / `package.nls.zh-cn.json` 里可取的设置描述（补表用）：`config.followUpQueueMode`、`config.followUpQueueMode.steer`/`queue`、`config.composerEnterBehavior`、`config.composerEnterBehavior.send`/`newline`、`config.openOnStartup`、`config.localeOverride`、`config.reviewDelivery`、`config.reviewDelivery.inline`/`separate`。
- 基线（2026-11-30）：`cd editors/vscode && npm run typecheck && npm test && npm run compile` 全绿；`bash scripts/build-vscode-forebrain-ext.sh` 可产出 VSIX。

## Commands you will need

| 用途 | 命令 | 预期 |
|---|---|---|
| 类型检查 | `cd editors/vscode && npm run typecheck` | exit 0 |
| 测试 | `cd editors/vscode && npm test` | 全 pass（基线 94，1 skip 正常） |
| 编译 | `cd editors/vscode && npm run compile` | exit 0，产出 `dist/extension.js` 与 `dist-test/*.test.js` |
| 依赖树 | `cd editors/vscode && npm ls ws` | 空（无 `ws`） |
| 打包 | `bash scripts/build-vscode-forebrain-ext.sh` | 产出 `editors/vscode/out/forebrain-vscode-0.2.2.vsix` |

## Scope

**In scope**：
- `editors/vscode/package.json`（删 `dependencies.ws`；若 `dependencies` 变空则删掉该块；删 `devDependencies.@types/ws`）
- `editors/vscode/build.mjs`（`external` 去掉 `'ws'`，并更新那段注释）
- `editors/vscode/package-lock.json`（`npm install --package-lock-only` 重生）
- `editors/vscode/README.md`

**Out of scope**：
- `editors/vscode/src/**`、`editors/vscode/webview/**` 的任何源文件。
- CI / 打包脚本（见 plans/405）。

## Git workflow

- 分支：`advisor/408-vscode-deps-docs`（或仓库惯例）。按步提交，消息风格见 `git log`。
- 不 push、不开 PR。隔离工作区派发时分支在 `.worktrees/<short-kebab-name>`。

## Steps

### Step 1: 删掉 `ws` 与 `@types/ws`

- `package.json`：删除 `dependencies` 整块（删掉 `ws` 后为空）与 `devDependencies` 里的 `"@types/ws": "8.18.2"`。
- `build.mjs`：两处 `external: ['ws', 'vscode']` → `external: ['vscode']`；把 `:20-21` 那段解释 `ws` 的注释改成只说明 `vscode`（`vscode` 只存在于扩展宿主内，故 externalize）。

**Verify**：`cd editors/vscode && npm install --package-lock-only --no-audit --no-fund` → exit 0；`npm ls ws` → 空；`grep -n '"ws"\|@types/ws' package.json` → 0 命中；`grep -n "'ws'" build.mjs` → 0 命中。

### Step 2: 验证删依赖没有破坏构建与测试

**Verify**：`cd editors/vscode && npm run typecheck && npm test && npm run compile` → 全绿；`bash scripts/build-vscode-forebrain-ext.sh` → 产出 VSIX（若环境缺 vsce 网络，记录并跳过打包，但前三条必须绿）。

### Step 3: 修 README

- **安装版本**：`:27` 的 `forebrain-vscode-0.2.1.vsix` 改为 `forebrain-vscode-0.2.2.vsix`（与 `package.json` 一致；也可写「按当前 `package.json` 版本」）。
- **Development 块**：在 `# The webview app (from frontend/, the pnpm workspace root):` 之后补齐并闭合围栏：
  ```bash
  cd frontend
  corepack pnpm install
  corepack pnpm --filter @forebrain/vscode-webview typecheck   # vue-tsc --noEmit
  corepack pnpm --filter @forebrain/vscode-webview test        # vitest run
  corepack pnpm --filter @forebrain/vscode-webview build       # vite build → editors/vscode/webview/dist
  ```
  再补一行 `bash scripts/build-vscode-forebrain-ext.sh   # 打 VSIX 到 editors/vscode/out/`，然后闭合 ` ``` `。
- **设置表**：在既有 4 行后按 `package.nls.json` 的描述补 5 行：`followUpQueueMode`（默认 `steer`）、`composerEnterBehavior`（默认 `send`）、`openOnStartup`（默认 `true`）、`localeOverride`（默认空）、`reviewDelivery`（默认 `inline`）。

**Verify**：`grep -c '^```' README.md` → 偶数；`sed -n '160,190p' README.md` 目视围栏闭合；设置表行数 = 9。

## Test plan

- 无新增用例（本计划是依赖与文档）。回归靠 Step 2 的 `npm test`/`compile` 与 `npm ls ws`。
- 验证：`cd editors/vscode && npm test` → 全 pass；`npm ls ws` → 空；`bash scripts/build-vscode-forebrain-ext.sh` → 产出 0.2.2 的 VSIX。

## Done criteria

- [ ] `package.json` 无 `ws`/`@types/ws`，`build.mjs` 的 `external` 无 `'ws'`
- [ ] `npm ls ws` 空；`package-lock.json` 的 `version` = `0.2.2`
- [ ] `cd editors/vscode && npm run typecheck && npm test && npm run compile` 全绿
- [ ] README 围栏闭合、安装版本 0.2.2、设置表 9 行
- [ ] `git status --porcelain` 只出现 in-scope 文件
- [ ] `plans/README.md` 本计划状态行更新

## STOP conditions

- 删 `ws` 后 `npm run compile` 或 `npm test` 变红（说明确有使用点）→ 停下报告，不要强行删。
- `npm install --package-lock-only` 大幅改写 lock（超出删 `ws` 与版本号）→ 停下报告。
- 打包脚本因环境（无网络/无 vsce）跑不通 → 记录为未验，不要改打包脚本。
- 需要改 `src/**` 或 `webview/**`。

## Maintenance notes

- 以后加运行时依赖前，先确认它真的被 import；`build.mjs` 的 `external` 列表要与 `dependencies` 一致。
- 评审重点：`dependencies` 整块删除后 `package.json` 是否仍合法（无空对象）；lock 是否只动了该动的。
- 明确推迟：`npm audit` 与 `pnpm audit` 的口径差异（本计划只删死依赖，不加审计门禁）。
