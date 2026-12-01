# Plan 423: VS Code 插件自带二进制、可配 home，成为独立自闭环产品

> **Executor instructions**: 按步执行，每步先跑验证命令并确认预期结果再进下一步。命中「STOP conditions」就停下报告，不要即兴改设计。完成后更新 `plans/README.md` 里本计划的状态行（若你是评审派出的执行器、评审负责维护索引，则不要改索引）。
>
> **基线**: dev `6a60e71b`。工作树里已有 plan 422 及其前置的未提交改动（`editors/vscode/webview/`、`frontend/src/components/models/`、`pkg/process`、`pkg/tui`）；本计划**不碰那些文件**（唯一交集是 `editors/vscode/src/extension.ts` 的 `boot()` 与 `readAppServerConfig()`，改动不与 422 的步骤重叠——422 不改宿主 `boot`）。执行前 `git status --porcelain` 记下现状；本计划文件若被第三方改动先对账。
>
> **Drift check 用内容锚点**（并行会话持续提交，不写会过期的 SHA）：逐条 `grep -n` 核对「Current state」里的引文仍逐字存在；任何一条对不上才是 STOP。

## Status

- **Priority**: P0（owner 原话：「vscode插件必须自带二进制，不依赖用户本机预装的forebrain harness二进制……必须作为独立产品自闭环」）
- **Effort**: XL（宿主解析 + 设置项 + 五平台打包线 + release 流水线 + 市场/Release 发布）
- **Risk**: HIGH（发布路径、平台矩阵、安装体积、CI 时间；不改网关与核心，但改 release.yml）
- **Depends on**: none（与 422 并行；422 不改 `boot()`）
- **Category**: Feature + Release（插件自闭环）
- **Planned at**: 2026-12-01
- **Status**: **APPROVED 并已落 dev**（2026-12-01：rebase 到 `12e1cf6e`（含 422）后 ff-only 合入 → dev `95629be9`；与 422 同处一条 dev，合并态门禁全绿；worktree `.worktrees/exec-423-vscode-bundled-binary` 与同名分支已清理）

## Rulings this plan obeys（owner，2026-12-01，四条 user_interaction 全选推荐）

1. **二进制分发 = 平台专属 VSIX，二进制打进去**：五个 `target` 各一个 VSIX（darwin-arm64 / darwin-x64 / linux-x64 / linux-arm64 / win32-x64），每个带对应 `vendor/<triple>/bin/`（二进制 + `libpdfium` + `tokenizers/` + `dict/` + `fonts/` + `models.json`）。零下载、离线可用，与 npm 平台包**同一套产物**（`npm/scripts/build-platform-packages.sh` 已经验证过这套 vendor 布局能跑）。
2. **home 默认 = `~/.forebrain`**：插件与用户本机装的 forebrain 共用 home（配置、模型、会话、凭据互通）；设置项 `forebrain.home` 留空即此。
3. **`forebrain.home` 放原生设置页**（`contributes.configuration`），与 `forebrain.binaryPath` 并列。它是真配置，不是 422 裁决里禁的"假设置"。
4. **`forebrain.binaryPath` 保留作为覆盖项**：描述改为「留空：用插件自带的二进制」；开发、集成测试、企业内网替换二进制仍走它。

## Why this matters

今天插件**不是**自闭环产品：
- `editors/vscode/src/appServer.ts:79`：`candidates = binaryPath ? [binaryPath] : PATH 上的 forebrain`——用户没装 forebrain 就「No forebrain binary found」，插件是本机安装的附属品。
- `editors/vscode/package.json` 没有 `files`，`.vscodeignore` 没有vendor，VSIX 里没有二进制。
- `.github/workflows/release.yml:104-108`：`FOREBRAIN_SKIP_VSCODE_EXT: "1"`，注释原话「no release package carries it, and no runner here has a VS Code」——VSIX 只在本地 `scripts/build-vscode-forebrain-ext.sh` 产出，从未进过 Release。
- 宿主 spawn 时**不传 `FOREBRAIN_HOME`**（`appServer.ts:209` 直接 `env: this.env` = `process.env`），home 只能靠用户 shell 里的环境变量；集成测试是自己 `process.env.FOREBRAIN_HOME = home`（`runTests.ts:44`）。

## Current state（逐字摘录；执行前逐条 grep 复核）

- `editors/vscode/src/appServer.ts:73-91`：
  ```ts
  export async function findForebrainBinary(
    binaryPath: string,
    env: NodeJS.ProcessEnv = process.env,
  ): Promise<string | undefined> {
    const candidates = binaryPath ? [binaryPath] : (env.PATH ?? '').split(path.delimiter).filter(Boolean).map((dir) => path.join(dir, 'forebrain'));
  ```
- `appServer.ts:123-126`：`const binary = await findForebrainBinary(this.binaryPath, this.env);` / `const detail = 'No forebrain binary found. Set forebrain.binaryPath or put forebrain on PATH.';`
- `appServer.ts:207-209`：`private async spawn(binary: string)` → `spawn(binary, [...this.args], { stdio: […], env: this.env })`
- `appServer.ts:114-116`：构造参数 `binaryPath: string, log, args, env: NodeJS.ProcessEnv = process.env`
- `editors/vscode/src/config.ts:13-15`：
  ```ts
  export function readAppServerConfig(config = vscode.workspace.getConfiguration('forebrain')): AppServerConfig {
    return { binaryPath: (config.get<string>('binaryPath', '') ?? '').trim() };
  ```
- `extension.ts:566-567`：`const config = readAppServerConfig(); server = new AppServerLink(config.binaryPath, log);`
- `extension.ts:619`：`if (!e.affectsConfiguration('forebrain.binaryPath')) return;`
- `package.json` `contributes.configuration.properties`：`forebrain.binaryPath` 描述 `%config.binaryPath%`（zh-cn：「此窗口使用的 forebrain app-server 二进制路径。留空：在 PATH 中查找 `forebrain`。」）。
- `editors/vscode/.vscodeignore` 全文：`.vscode/** src/** build.mjs tsconfig.json **/*.ts **/*.map dist-test/** out/** webview/src/** webview/node_modules/** webview/index.html webview/sessions.html webview/*.config.* webview/tsconfig.json`
- `scripts/build-vscode-forebrain-ext.sh`：`bash verify-vscode-ext.sh` → `npx --yes @vscode/vsce@2.32.0 package --allow-missing-repository --out "$tmp/$vsix"` → `mv` 到 `editors/vscode/out/`。
- `npm/scripts/build-platform-packages.sh:4-10`（注释）：vendor 布局 `vendor/{triple}/bin/forebrain{,.exe}`、`dict/`、`models.json`、`tokenizers/`；`:256-267` VSIX 段（`FOREBRAIN_SKIP_VSCODE_EXT=1` 跳过；否则 `build-vscode-forebrain-ext.sh` + `code --install-extension`）。
- 本机 `npm/dist/@forebrain-harness/forebrain-darwin-arm64/vendor/aarch64-apple-darwin/bin/`：`forebrain`（113MB）、`libpdfium.dylib`（7MB）、`models.json`、`dict/`、`fonts/`、`tokenizers/`；vendor 合计 **167MB**。
- `pkg/llm/assets.go:45-61`：`AssetsDir()` 先读 `FOREBRAIN_ASSETS_DIR`，否则 `os.Executable()` 解析 symlink 后所在目录。
- `pkg/home/data.go:29-41`：`Root()` 先读 `FOREBRAIN_HOME`，否则 `~/.forebrain`。
- `pkg/home/envguard.go:44-52`：`explicitRuntimeAllow` 含 `"FOREBRAIN_HOME"`（核心自己往下传）。
- `.github/workflows/release.yml`：`build` job matrix 五个 target（`:46-52`）；每条腿 `build-platform-packages.sh` 产出 `npm/dist/@forebrain-harness/*`（`:98-115`）并以 `upload-artifact` 上传 `build-${index}`（`:122-130`）；`npm` job（`:175-`）下载 artifact 后 publish 平台包与 launcher。
- `editors/vscode/src/integration/runTests.ts:38-44`：`binary = resolve(root,'..','..','build','bin','forebrain')`；若存在则写 `settings.json` 的 `forebrain.binaryPath`；`process.env.FOREBRAIN_HOME = home`。
- `editors/vscode/src/integration/suite.ts:74-75`：断言 `binaryPath` 非空，否则「this run needs the backend: build it with `make build`」。
- `editors/vscode/src/l10n.test.ts`：`package.nls.json` 与 `package.nls.zh-cn.json` 键集相同；每个 `l10n.t('…')` 有 zh-cn 翻译。
- `editors/vscode/src/manifest.test.ts` 存在（断言 contributes 形状）。

## Approach

**A. 宿主：解析顺序 = 设置 → 自带 vendor → PATH；spawn 时注入 `FOREBRAIN_HOME`**

- `config.ts`：`AppServerConfig` 加 `home: string`（`forebrain.home`，trim）；`binaryPath` 描述改（见 D）。新增纯函数：
  ```ts
  /** The binary this window runs: the setting when it names a file, else the
   *  vendor copy shipped beside the extension for this platform, else the first
   *  `forebrain` on PATH (the pre-vendor path, kept for dev shells). */
  export function binaryCandidates(binaryPath: string, extensionDir: string, platform: NodeJS.Platform, arch: string, env: NodeJS.ProcessEnv): string[]
  ```
  平台 → triple 表与 `npm/bin/forebrain.js:20-40` 同一张（`aarch64-apple-darwin` / `x86_64-apple-darwin` / `x86_64-unknown-linux-gnu` / `aarch64-unknown-linux-gnu` / `x86_64-pc-windows-gnu`），**抄一份到 `src/platform.ts` 并留注释指向来源**（宿主不能 import `npm/bin`）。候选顺序：`[binaryPath?, <extDir>/vendor/<triple>/bin/forebrain[.exe], ...PATH]`。
- `appServer.ts`：`findForebrainBinary(candidates: string[])`（签名改为接候选列表，纯函数，仍 `stat().isFile()`）；`spawn` 时 `env` 合并 `{ FOREBRAIN_HOME: home }`，仅当 `home !== ''`；留空则**不设**该变量，让核心走 `~/.forebrain`（这样用户 shell 里若真有 `FOREBRAIN_HOME` 仍被尊重，与 CLI 一致——owner 裁决 2 的「共享默认」靠核心默认实现，不靠宿主硬编码 `~/.forebrain`）。未找到时的 detail 改成：`No forebrain binary: the extension's vendor copy is missing (reinstall the extension) and forebrain is not on PATH. Or set forebrain.binaryPath.`。
- `extension.ts`：`boot()` 里 `const config = readAppServerConfig(); const candidates = binaryCandidates(config.binaryPath, vscode.extensions.getExtension(id)?.extensionPath ?? '', process.platform, process.arch, process.env); server = new AppServerLink(candidates, log, undefined, childEnv(config.home))`；配置监听加 `forebrain.home`：改了 home 与改了 binaryPath 同样处理（dispose 旧 link、重 boot——home 变了核心必须重启，与 CLI `--home` 语义一致）。

**B. 设置项**（`package.json` + 两份 nls）

- `forebrain.home`：`type: string`，`default: ""`，`scope: application`（home 是机器级，不是工作区级），`description: %config.home%`。`binaryPath` 的 `scope` 若当前是 window/undefined，保持不变。
- nls：`config.home` zh-cn「forebrain 的数据目录（会话、配置、模型、凭据）。留空：`~/.forebrain`，与本机安装的 forebrain 共用。」/ en「Forebrain's data directory (sessions, config, models, credentials). Empty: `~/.forebrain`, shared with a locally installed forebrain.」；`config.binaryPath` 两语言删掉「在 PATH 中查找」改为「留空：用插件自带的二进制」。
- `l10n.test.ts` 自动覆盖新键；`manifest.test.ts` 若断言 properties 数量则 +1。

**C. 本地打包线：vendor 进 VSIX**

- `editors/vscode/.vscodeignore`：**不改默认**（默认仍不带 vendor，`build-vscode-forebrain-ext.sh` 产出的「开发 VSIX」与今天一样小）。新增 **`scripts/build-vscode-release-ext.sh`**：
  1. `verify-vscode-ext.sh`（红则不出包）；
  2. 对每个 `npm/dist/@forebrain-harness/forebrain-<platform>-<arch>/`：`rm -rf editors/vscode/vendor && cp -R <pkg>/vendor editors/vscode/vendor`（只放**一个**平台的 vendor，VSIX 按平台出）；
  3. `vsce package --target <target> --allow-missing-repository --out out/forebrain-vscode-<version>-<target>.vsix`（`--target` 让市场按平台分发；`vsce ls` 之前先确认 `.vscodeignore` 不排 `vendor/**`）；
  4. 包完 `rm -rf editors/vscode/vendor`（工作树干净，下一个平台从空开始）；
  5. 产物：`out/forebrain-vscode-<v>-darwin-arm64.vsix`、`-darwin-x64`、`-linux-x64`、`-linux-arm64`、`-win32-x64`。
  - **可执行位**：`vsce` 保留文件 mode；集成测试里 `chmod +x` 那条（release.yml:188）是给 upload-artifact 丢 mode 的，本脚本在 macOS/Linux 本地跑不经过 artifact，直接保留。Windows 无此问题。
  - **体积**：darwin-arm64 预计 ≈ 167MB（vendor）+ 16MB（webview）+ 0.3MB（host）；VSIX 是 zip，二进制压缩率低，**预期 100–130MB**。市场单扩展上限远高于此；记录实测值进 README。
- `npm/scripts/build-platform-packages.sh`：VSIX 段（`:254-267`）改为调新脚本（本地一次性出五平台 VSIX，因为本机 `npm/dist` 只有本平台时只出本平台那个——脚本按存在的 vendor 目录出）。`FOREBRAIN_SKIP_VSCODE_EXT=1` 语义不变。

**D. Release 流水线**（`.github/workflows/release.yml`）

- `build` job 每条腿：`FOREBRAIN_SKIP_VSCODE_EXT=1` **保留**（那条腿只产 npm 平台包，已有）；`upload-artifact` 已带 `npm/dist/@forebrain-harness/*`。
- 新增 job `vsix`（`needs: [release-please, build]`，`runs-on: ubuntu-latest`，`if: release_created == 'true'`）：
  1. checkout tag；node 22 + pnpm；`pnpm install --frozen-lockfile` + `pnpm build`（webview 要在 Linux 上重建一次——或复用 build 腿上传的 `pkg/gateway/dist` artifact，二选一，**执行者选省时的并在报告里写明**）；
  2. `download-artifact` 五个 `build-*` → `artifacts/`；
  3. `scripts/build-vscode-release-ext.sh --from artifacts`（脚本接一个根目录参数，默认 `npm/dist`）；
  4. **smoke**：对每个 VSIX `unzip -l` 断言含 `extension/vendor/<triple>/bin/forebrain`（`.exe` on win32）；对**本 runner 的平台**（linux-x64）再 `unzip` 后 `extension/vendor/x86_64-unknown-linux-gnu/bin/forebrain --version` = tag；
  5. `upload-artifact`/Release asset：五个 VSIX + `sha256sums`。Release 资产上传段（`:157-`）追加 `out/*.vsix` 与校验和。
- **市场发布不在本计划**：`publisher: forebrain`、无 PAT。计划在 Release 资产里出 VSIX；上市场需要 owner 提供 PAT 与 publisher，另立（见 Maintenance notes）。

**E. 集成测试与文档**

- `runTests.ts`：**不再依赖 `binaryPath`**——改为把本 checkout 的 `build/bin/forebrain` 及其 assets **软链/复制到 `editors/vscode/vendor/<host triple>/bin/`**（测试前建、测试后删），让宿主走「自带 vendor」这条路（这才是产品路径）；仍写 `settings.json` 的 `forebrain.home` = scratch home（替代现在的 `process.env.FOREBRAIN_HOME`，验证设置项真的生效）。`suite.ts:74-75` 的 `binaryPath` 断言改为断言 `api` 能起来（`chatReady()`），并新增断言：核心 `Root()` == scratch home（通过一条现成的 RPC 读 home，若没有就加 `home` 到 `extension.ts` 的 api 导出：`api.home()`）。
- `editors/vscode/README.md`：安装段改写（五平台 VSIX、无需本机 forebrain、home 默认与自定义、`binaryPath` 是覆盖项）。
- `FOREBRAIN.md` 的「Two runtime surfaces」段后加一句：VS Code 扩展自带 per-platform 二进制，与 CLI 共享 `~/.forebrain`。

## Files to change

- `editors/vscode/src/config.ts` + 新 `src/config.test.ts`（现在没有）；新 `src/platform.ts` + `.test.ts`
- `editors/vscode/src/appServer.ts` + `appServer.test.ts`（`findForebrainBinary` 新签名、env 合并）
- `editors/vscode/src/extension.ts`（`boot()`、配置监听、api.home）
- `editors/vscode/package.json`、`package.nls.json`、`package.nls.zh-cn.json`；`src/manifest.test.ts`
- 新 `scripts/build-vscode-release-ext.sh`；改 `npm/scripts/build-platform-packages.sh`（VSIX 段）
- `.github/workflows/release.yml`（新 `vsix` job、Release 资产）
- `editors/vscode/src/integration/runTests.ts`、`suite.ts`
- `editors/vscode/README.md`、`FOREBRAIN.md`（一句）
- `editors/vscode/.gitignore`：加 `vendor/`（本地产物不进 git；release 脚本临时放）
- 不动：网关、核心 Go（`pkg/home`、`pkg/llm/assets.go` 已经支持需要的一切）、`npm/bin/forebrain.js`、webview、422 的文件。

## Verification（命令与预期）

- 宿主：`cd editors/vscode && npm run typecheck && npm test`——`config.test.ts`：`home` 读到、trim、空串；`platform.test.ts`：五个平台 → triple，`win32` 加 `.exe`，未知平台 → 空候选；`appServer.test.ts`：候选列表顺序（设置 > vendor > PATH）、vendor 文件存在即选中、`spawn` env 含 `FOREBRAIN_HOME=home` 当且仅当 `home !== ''`；`l10n.test.ts`、`manifest.test.ts` 绿。
- 本地打包：`npm/scripts/build-platform-packages.sh`（或只 `scripts/build-vscode-release-ext.sh`）→ `editors/vscode/out/forebrain-vscode-<v>-darwin-arm64.vsix`；`unzip -l … | grep extension/vendor/aarch64-apple-darwin/bin/forebrain` 命中；`unzip -p … extension/package.json | jq .contributes.configuration.properties.forebrain.home.default` = `""`；`ls -lh` 记录体积。
- **装机冒烟（owner 真机，必须）**：`code --uninstall-extension forebrain.forebrain-vscode`（若有）→ `code --install-extension out/…-darwin-arm64.vsix` → **把 PATH 里的 forebrain 临时挪走** → 打开 Forebrain 面板：能起来、能对话；设置页把 `forebrain.home` 填成 `/tmp/fb-vscode-home` → 重载窗口 → `ls /tmp/fb-vscode-home` 出现 `state/ workspace/` 等目录（证明设置项生效）；清空 home → 重载 → `~/.forebrain` 里的会话列表在面板里可见（证明共享默认）。
- 集成：`cd editors/vscode && npm run test:integration`——走 vendor 路径（不写 `binaryPath`），`chatReady()` 成立，`api.home()` == scratch home。
- CI：`scripts/verify-vscode-ext.sh` 绿（不变）；release 的 `vsix` job 在 tag 上跑一次（owner 推 tag 后看 Actions；**本计划不以推 tag 为验收前提**，以本地五平台脚本 + 本机冒烟为准）。

## Tasks（有序，每步带验证）

0. **核对前置**：`git status --porcelain`；逐条 grep「Current state」引文；本机 `npm/dist/@forebrain-harness/forebrain-darwin-arm64/vendor/aarch64-apple-darwin/bin/forebrain` 存在（否则先 `npm/scripts/build-platform-packages.sh` 出本平台）。
1. `src/platform.ts`（平台→triple 表 + `hostTriple()`）+ `.test.ts`。验证：`npm test` 新用例绿。
2. `src/config.ts`：`home` 字段；`binaryCandidates()` 搬进来（或 platform.ts，二选一，别放两处）+ `config.test.ts`。验证：`npm run typecheck && npm test`。
3. `appServer.ts`：`findForebrainBinary(candidates)`、`spawn` env 合并、detail 文案；`appServer.test.ts` 三条新用例。验证：`npm test`。
4. `package.json` + 两份 nls + `manifest.test.ts`（若有计数断言）。验证：`npm test`（`l10n.test.ts` 绿）。
5. `extension.ts`：`boot()` 接候选与 home；监听 `forebrain.home`；`api.home()`。验证：`npm run typecheck && npm run compile`。
6. **本机冒烟（先做，再动打包线）**：`mkdir -p editors/vscode/vendor/aarch64-apple-darwin && cp -R npm/dist/…/vendor/aarch64-apple-darwin/bin editors/vscode/vendor/aarch64-apple-darwin/`；临时在 `.vscodeignore` 末尾加 `!vendor/**` 不行（vscodeignore 是排除表，默认不排 vendor，不用加）；`npx @vscode/vsce@2.32.0 package --allow-missing-repository --out /tmp/fb-test.vsix`；装到本机 VS Code，按「装机冒烟」走三步。**任一步不成立 → STOP 报告现象**（多半是 `AssetsDir` 在 VSIX 安装目录下解析不到——VS Code 安装扩展会解到 `~/.vscode/extensions/forebrain.forebrain-vscode-<v>-darwin-arm64/`，`os.Executable()` 是 vendor 里的二进制，`filepath.Dir` 就是 vendor bin，理论上成立；不成立就查 symlink）。
7. `scripts/build-vscode-release-ext.sh`（五平台、`--from`、smoke 内建）；`.gitignore` 加 `vendor/`；`build-platform-packages.sh` VSIX 段改调它。验证：本机跑一次出 darwin-arm64 VSIX；`unzip -l` 断言；体积记录。
8. `runTests.ts` / `suite.ts` 改走 vendor + `forebrain.home`；`test:integration` 绿。
9. `release.yml` 加 `vsix` job 与 Release 资产；用 `act` 或本地 `bash -x` 等价命令干跑脚本的 `--from` 路径（CI 真跑要 tag，不在验收前提里）。
10. README / FOREBRAIN.md 一句；`plans/README.md` 状态行写实测体积与冒烟结论；`present_files` 全部改动 + VSIX 路径。

## Done criteria

- `grep -n '"forebrain.home"' editors/vscode/package.json` 命中 1；`jq -r .contributes.configuration.properties.\"forebrain.home\".scope` = `application`。
- `grep -n "config.home" editors/vscode/package.nls.json editors/vscode/package.nls.zh-cn.json` 各命中 1。
- `grep -n "在 PATH 中查找" editors/vscode/package.nls.zh-cn.json` 零命中。
- `ls editors/vscode/out/forebrain-vscode-*-darwin-arm64.vsix` 存在；`unzip -l` 含 `extension/vendor/aarch64-apple-darwin/bin/forebrain` 与 `extension/vendor/aarch64-apple-darwin/bin/models.json`。
- `git check-ignore -q editors/vscode/vendor && echo ignored` 输出 `ignored`。
- `grep -n "FOREBRAIN_HOME" editors/vscode/src/appServer.ts` ≥ 1；`grep -n "forebrain.home" editors/vscode/src/extension.ts` ≥ 1。
- `cd editors/vscode && npm run typecheck && npm test && npm run test:integration` 全绿；`bash scripts/verify-vscode-ext.sh` 绿。
- 本机冒烟三步结论写进执行报告（vendor 路径能起、`home` 设置项生效、留空共享 `~/.forebrain`）。

## STOP conditions

- Step 0 的 vendor 不在且 `build-platform-packages.sh` 失败（本机构建环境问题，不属本计划）。
- Step 6 冒烟任一步不成立且原因不在 `appServer.ts`/`config.ts` 可改范围内（例如核心在 VSIX 安装目录下找不到 `tokenizers/`——那要动 `pkg/llm/assets.go`，超出本计划）。
- `vsce --target` 对某个平台报错或 `.vscodeignore` 需要放宽到排除 `src/**` 以外的东西。
- 需要改 `pkg/*`、网关或 webview。
- 需要在 release.yml 之外新增 secret（PAT）——本计划不做市场发布。

## Maintenance notes

- **市场发布另立计划**：需要 owner 提供 publisher 与 PAT，用 `vsce publish --target …` 五次；Release 资产路线（本计划）先让用户能手动下载安装。
- 五个 VSIX 的版本必须同号：`scripts/check-release-versions.sh` 已校 `npm/package.json` 与 `editors/vscode/package.json`，新增的 `out/*-<target>.vsix` 命名要含同一 `$version`，脚本里用 `node -p require(…).version`。
- `forebrain.home` 与 `binaryPath` 一样是 `affectsConfiguration` 触发重 boot；若将来加了「运行中改 home 需确认」，放在 `extension.ts` 同一监听里。
- vendor 的 triple 表与 `npm/bin/forebrain.js` 是两份拷贝：改一处要改两处，`platform.test.ts` 里放一条断言「五个 triple 与 npm/bin/forebrain.js 的字面量一致」（读文件比对），防止漂移。
- 安装体积：五个平台各 ~100–130MB；若市场反馈体积问题，再议「通用 VSIX + 首启下载」（owner 已在本轮裁决里否掉，作为将来选项）。

## 执行与评审记录（2026-12-01）

- **执行器**：`general-purpose` subagent，隔离 worktree `.worktrees/exec-423-vscode-bundled-binary`，分支同名，从 `dbdd80c0` 起步（= dev `6a60e71b` + plan 422 的前置提交 + 两份计划与原型文件），4 个提交 `07134bad..45b070f8`。
- **评审裁决（派发时书面下达）**
  - **R1 不劫持 owner 的机器**：Step 6 的「装进本机 VS Code 并把 PATH 上的 forebrain 挪走」改成等价证明——VSIX 内容断言 + 把 VSIX 解包到临时目录、从解包后的 `extension/vendor/<triple>/bin/` 直接起 `forebrain app-server`（临时 `FOREBRAIN_HOME`，并在真实 RPC 上验证 assets 从二进制身边解析）+ 集成测试里证明 `api.home()` 与 `FOREBRAIN_HOME` 注入。真机 `code --install-extension` 是 owner 的验收项。
  - **R2** 设置项计数由宿主下发（plan 422 的分类树读它），本计划只让 `forebrain.home` 成为其中一项，不改 webview。
  - **R3** 与 422 共用的三个清单文件只做 `forebrain.home` 与 `config.binaryPath` 文案两处改动，不重排键序。
- **评审自查（worktree 内重跑）**：宿主 typecheck 净 + 164 测试（163 过 / 1 既有 `FOREBRAIN_E2E_BINARY` skip）；`bash scripts/verify-vscode-ext.sh` → `vscode ext verified`；`npm run test:integration` 绿（真 VS Code，输出 `… the session pick and the home setting are live in a real VS Code`）；VSIX 自查：`editors/vscode/out/forebrain-vscode-0.2.2-darwin-arm64.vsix` **86 MB**（解包 190MB / 699 文件），含 `extension/vendor/aarch64-apple-darwin/bin/{forebrain,models.json,libpdfium.dylib,dict/,fonts/,tokenizers/}`，打包后的 `package.json` 里 `forebrain.home` = `{type:string,default:"",scope:"application"}`，设置项共 10 项。Done criteria 逐条命中。
- **接受的偏差（执行器声明，评审认可）**
  - `readAppServerConfig(section)` 不再自己取 `vscode.workspace.getConfiguration`（`vscode` 在 `dist-test` 里必须是 external，无法单测），改由 `extension.ts` 传段进来。
  - `AppServerLink` 第一个参数改成候选列表，home 合并做成导出的 `childEnv(home)` 走既有 `env` 形参（计划里 `new AppServerLink(candidates, log, undefined, childEnv(...))` 的形参位置写错了，执行器按实际签名落地）。
  - `src/testing/appServerChild.cjs` 加 `env` 模式（9 行），让注入在 spawn 处被证明，而不只在纯函数层。
- **未做/留给 owner**：① 真机 `code --install-extension` 冒烟（含把 PATH 上的 forebrain 挪走）；② 本机只产了 darwin-arm64 一个目标，另外四个 target 的 `vsce --target` 与 linux/win32 二进制要等 tag 触发的 `vsix` job 首次真跑；③ 市场发布另立计划（要 publisher 与 PAT）。
- **已知小债（不阻塞）**：triple 表在 `src/platform.ts` 之外，`src/integration/runTests.ts` 还有一份测试脚手架副本（可改成 import `../platform`）；`platform.test.ts` 已守住 `platform.ts` 与 `npm/bin/forebrain.js` 的一致性。
- **合入提示**：先合 422 再合 423；两个分支在 `package.json` / 两份 nls 上改动相邻但不重叠（已按 R3 保持键序）。
- **已落 dev（2026-12-01）**：422 先 ff 进 dev（`12e1cf6e`），本分支 rebase 到该提交后 ff-only 合入 → dev `95629be9`，rebase 无冲突；两个 worktree 与同名分支已删除，未 push。**合并态门禁**：宿主 169 测试（168 过 / 1 既有 skip）、`verify-vscode-ext.sh` 绿、`npm run test:integration` 绿（真 VS Code「… the home setting are live」），422 的布局门禁 78 条在合并态同样全过。
