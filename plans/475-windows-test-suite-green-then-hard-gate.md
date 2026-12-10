# Plan 475: Windows 测试套件转绿——修装载缺陷，然后删 `continue-on-error` 变硬门禁

> **Executor instructions**: Follow this plan step by step. **本计划无法在本机验证**
> （见「验证模型」）。如果任何一步要求你在 macOS/Linux 上「跑 Windows 测试」，那是错的，
> 停下报告。When done, update the status row in `plans/README.md` — unless a reviewer
> dispatched you and told you maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch .github/workflows/ci.yml`
> 成功后跑 `git status --porcelain -- .github/workflows/ci.yml`，必须**为空**。
> 再确认 `grep -n 'continue-on-error' .github/workflows/ci.yml` 仍命中 `windows-tests`
> 那一处（`:96`）。任一不符即 STOP。

## Status

- **Priority**: P1
- **Effort**: L（且**不可本地验证**，只能靠 CI 迭代）
- **Risk**: HIGH（改 CI 门禁；红着删 `continue-on-error` 会卡死所有 PR）
- **Depends on**: 468–474 已全部合入 dev `a7d769d8`。
- **Category**: ci / build
- **Planned at**: commit `d6e13c74`（dev），2026-12-10。下文行号均指该提交。
- **Reconciled**: `0e9a171f` 已落地 `shell: bash` + bash-local PDFium bin `PATH`；本机为 Windows，但第一阶段只做 CI 配置静态修正。完整基线已由 reviewer 通过 owner 授权、已登录的 Chrome 取得，见「CI baseline」。

## Why this matters

owner 2026-12-08 常设规则：「本项目 go 代码必须保证兼容 windows/macos/linux 操作系统，
必须保证同一套代码在三个平台语义和功能完全一致，不降级」。
owner 2026-12-09 裁决方案 1：**先修 Windows 装载缺陷让作业转绿，再删 `continue-on-error`
变成硬门禁**。

plan 473 的取证（`gh run view 48219365931`，dev 最近一次 CI）：

- 作业「Windows test suite (non-blocking)」→ **failure**，**28 个包失败**：
  12 个 `[build failed]` + 16 个测试失败。
**原报告认为 28 个包失败；登录后的实际日志是 18 build failed + 10 测试失败，以「CI baseline」为准。**
- 阻塞作业「Windows peer and process tests」**也是红的**（pkg/peer watch-dir + pkg/process）。
- 只有「Windows build test (CGO)」绿。

## Current state（已核实）

`.github/workflows/ci.yml:88-131` 的 `windows-tests` 作业：

- `:92` `name: Windows test suite (non-blocking)`；`:96` **`continue-on-error: true`**。
- 注释（`:88-91`）自陈：「The full Windows suite is not green yet（**POSIX file-mode assertions
  and similar platform gaps**, never exercised before this repository had CI）」——
  **即红的原因不止装载缺陷**。
- `:114-120` 「Install pkg-config」用**默认 shell（pwsh）**。
- `:121-131` 「Fetch PDFium and the CJK fonts」用 **`shell: bash`**：
  ```bash
  scripts/fetch-pdfium.sh windows/amd64
  scripts/fetch-pdfium-fonts.sh
  dir="$PWD/third_party/pdfium/windows_amd64"
  if command -v cygpath >/dev/null 2>&1; then dir="$(cygpath -w "$dir")"; fi
  echo "PKG_CONFIG_PATH=$dir" >> "$GITHUB_ENV"
  ```
  **只写了 `PKG_CONFIG_PATH`，没有把 `third_party/pdfium/windows_amd64/bin` 放进 `PATH`。**
- `:132-135` 「go test」用**默认 shell（pwsh）**：`go test -tags fts5 ./... -count=1 -timeout 30m`。

**两个独立缺陷**：

1. **装载器找不到 PDFium DLL**：`go test` 把每个包的测试二进制编到**临时目录**再从那里运行，
   而 DLL 在 `third_party/pdfium/windows_amd64/bin`——既不在 `PATH` 上，也不在临时目录旁边。
   → 12 个包 `[build failed]`。
2. **路径拼写跨 shell 丢失**：`PKG_CONFIG_PATH` 由 bash 步骤写入，若 `cygpath` 不可用则留下
   POSIX 拼写；而消费它的 `go test` 步骤是 pwsh。

## 验证模型（**本计划与 468–474 最大的不同**）

**本机是 Windows，但本计划第一阶段仅做静态 CI 配置修正；完整 Windows runner 的 CGO 环境仍需远端 CI。** 因此：

- 本计划的任何一步都**不能**以「本地跑通」作为验证。
- 验证只能靠**读 CI 运行结果**（`gh run view` / `gh run list`），且需要把改动推到
  一个能被 CI 跑到的分支——**推送由 owner 决定，执行器不得 push**。
- 所以本计划分两段：**第一段（可本地做的静态修正）** 与 **第二段（需 CI 迭代的 triage）**。
  **第一段做完就停下报告**，由 owner 决定是否推分支让 CI 跑第二段。

## Approach

**A. 修装载缺陷（第一段，可本地完成）**
让测试二进制能找到 PDFium DLL。做法（按可靠性排序，执行时选最稳的一个并说明理由）：
1. 把 `third_party/pdfium/windows_amd64/bin` **写进 `PATH`**（经 `GITHUB_ENV`），
   使加载器在任何工作目录下都能找到 DLL——这是对「临时目录运行」最直接的解；
2. 或在 `go test` 之前把 DLL 复制到 `go test` 会用的输出目录（脆弱，不推荐）。
**同时修路径拼写**：确保写入 `GITHUB_ENV` 的是 **Windows 拼写**（`cygpath -w`），
且 `cygpath` 不可用时**显式失败**而不是静默留下 POSIX 路径。

**B. 复查 12 个 `[build failed]` 是否全部由 A 解释**（第一段只能静态判断，不能证实）。
把 12 个包名与失败原因列进报告。

**C. triage 16 个测试失败（第二段，需 CI）**
注释自陈有「POSIX file-mode assertions and similar platform gaps」——
**这可能是真实的三平台不一致缺陷，不是装载问题**。
逐个分类：①装载导致的连带失败（A 修好后自然消失）；
②**真实平台差异**（需要改代码——**这属于「不降级」规则的范围，可能要另立计划**）；
③CI 环境/时序问题。
**分类结果交给 owner**：若是 ②，本计划**不修**，只在报告里列出清单。

**D. 删 `continue-on-error`（最后一步，条件性）**
**仅当** `windows-tests` 在 CI 上**确实全绿**才删。
若仍有 ② 类真实平台差异，**不删**，并把该作业的注释改成如实描述剩余缺口。

## Files to change

| 文件 | 改动 |
|---|---|
| `.github/workflows/ci.yml` | A：PDFium bin 进 `PATH` + Windows 路径拼写；D：条件性删 `continue-on-error` |

**不改**：任何 Go 源码（除非 C 的 triage 结论是「必须改代码」，那时**停下报告**，
由 owner 决定是否另立计划）、其它 CI 作业、`scripts/fetch-*.sh` 的语义。

## Verification

```bash
# 本机只能做静态检查：
python3 -c "import yaml,sys; yaml.safe_load(open('.github/workflows/ci.yml'))" && echo YAML_OK
grep -n 'continue-on-error' .github/workflows/ci.yml      # 第一段后应仍存在
```

> **真正的验证在 CI 上**，且需要 owner 推分支。第一段完成后停下报告。

## Steps

## CI baseline（run 48219365931，已登录 Chrome 实测）

**真实基线为 18 build failed + 10 测试失败，不是原计划的 12+16。**

18 build failed 完整清单：`cmd/cachebaseline`；`cmd/forebrain`；`pkg/appserver`；`pkg/assembly`；`pkg/gateway`；`pkg/lsp`；`pkg/mcp`；`pkg/migrate`；`pkg/pdf`；`pkg/process`；`pkg/run`；`pkg/skill`；`pkg/subscription`；`pkg/tool`；`pkg/tui`；`pkg/turn`；`plugins/subscriptions/qodercn`；`plugins/subscriptions/workbuddy`。共同构建诊断：`# github.com/klippa-app/go-pdfium/internal/implementation_cgo`，`Can't find C:\Strawberry\perl\bin\pkg-config.bat on PATH, '.' not in PATH.`

10 测试失败包及命名测试：
- `pkg/architecture`：`TestEveryPackageIsInTheLayerTable`（缺 `testkit`）；`TestImportsAreGroupedStdlibFirst`（两个 gateway 测试 std | ext | ext）；`TestWebBuildLoadsNoExternalAsset`（dist 为空）。
- `pkg/home`：`TestEnsureWorkspaceRootRejectsSymlinkParent`；`TestLoadWorkspaceBootstrapFilesFromDirsRejectsSymlinkParent`；`TestEnsureWorkspaceRefusesASymlinkedSeed`。
- `pkg/hook`：`TestToolMiddlewarePassesActualPermissionMode`。
- `pkg/llm`：`TestResolveReportsTheShippedCatalogPrecisely`（错误中 Windows 路径反斜杠转义）。
- `pkg/llm/openai`：`TestSaveRoundTripsInTheCodexShape`；`TestResolvePathRules`；`TestCredentialsPathUsesTheInstalledOverride`；`TestStoredCredentialsDefaultToFile`。
- `pkg/llm/opencode`：`TestSaveLoadRoundTrips`。
- `pkg/memory`：`TestCaptureInstructionRendersBeforeAnyMemoryExists`；`TestProjectKeyEncodesTheWholeRoot`；`TestProjectKeyIsTheDirectoryItselfNotItsGitRoot`；`TestProjectKeyTreatsAWorktreeAsItsOwnProject`。
- `pkg/peer`：`TestWindowsServerServesOnlyThisUsersPipe`；`TestWindowsAliveUsesPipeProbe`；`TestServerReceivesAnUnauthenticatedFrame`；`TestServerAuthentication`；`TestInboundLocalIdentifiesTheSocket`；`TestControlFramesSkipTheSerialQueue`。
- `pkg/safety`：`TestConvertToRuntimeConfigAlwaysAllowsWorkspaceTempRoots`；`TestMarkTrustedLoadsLegacyStateAndWritesSortedAtomically`；`TestClassifyShellCommandBoundsPathsToAllowedRoots`；`TestClassifyShellCommandMatchesRootsAcrossSymlinkedNames`；`TestClassifyShellCommandSupportsGitCOptions`（含 outside_path 子测）。
- `pkg/state`：`TestFileReadStateMigrationFromV24AddsTheTable`；`TestFileReadStateRoundTrip`；`TestFileReadStateRepeatedReadOverwrites`；`TestFileReadStateIsSessionScoped`；`TestFileReadStateIsTenantData`；`TestFileReadStateCascadesWithSession`。

**Step 0 — 基线。** 跑 drift check。完整 CI 基线已由 reviewer 于 2026-12-10 通过 owner 授权的 Chrome 登录态读取（run `48219365931` / job `148015294265`）；**完整包清单与诊断见下方「CI baseline」**，直接纳入报告，不需要 `gh`，不要凭记忆改名单。

**Step 1 — 修装载与工具链缺陷（仅 `windows-tests`）。** 保留现有 bash-local PDFium bin `PATH`；把 fetch 步骤的 `cygpath` 可选分支改为找不到即显式失败，保证 `PKG_CONFIG_PATH` 使用 Windows 拼写。CI 基线显示 `Install pkg-config` 因 pwsh `Get-Command pkg-config` 命中 Strawberry Perl 的同名入口而跳过安装，实际 go test 报 `Can't find C:\Strawberry\perl\bin\pkg-config.bat on PATH, '.' not in PATH.`。在此作业的 Install 步骤中使用 `Get-Command pkg-config.exe -ErrorAction SilentlyContinue` 判定，找不到则执行既有 Chocolatey 安装命令；安装后用 `pkg-config.exe --version` 证明可执行入口有效（exit 0），不要猜 runner 的 Chocolatey 绝对路径。go test 步骤增加 `command -v pkg-config.exe` 前置检查，以阻止 bash 误选 `.bat`。**不要**改其他 CI 作业、Go 源码或 fetch 脚本。验证：YAML 可解析；`git diff` 只动 `ci.yml`。

**Step 2 — 报告并停下。** 把改动、18 个 build failed 的静态归因（pkg-config 入口错误，PDFium 运行时装载问题尚无独立证据）、10 个测试失败包的清单，以及「第二段需要 CI 迭代、需 owner 推分支」写进报告，**结束**。提交时使用 `git add -- .github/workflows/ci.yml && git commit -m "ci: fix Windows test toolchain resolution"`，只允许此文件进入提交。

## Test plan

1. YAML 可解析。
2. `PATH` 写入的是 Windows 拼写；`cygpath` 不可用时显式失败。
3. `continue-on-error` 在第一段**未被删除**（那是最后一步，且有条件）。
4. （第二段，需 CI）12 个 build failed 消失；16 个测试失败逐个分类。

## Done criteria

- 第一段：YAML 可解析；`git diff` 只动 `.github/workflows/ci.yml`；
  `continue-on-error` **仍在**；Step 0 的 28 个失败清单贴进报告。
- **未做**：删 `continue-on-error`（条件未满足前不得删）。
- 只改 `.github/workflows/ci.yml`。

## STOP conditions

- 基线已有 reviewer 的登录态日志证据，无需 `gh`。不得改名单或改用未经读取的历史记录。
- 需要改 Go 源码才能让 Windows 测试转绿——停下报告（属「不降级」规则的代码修复，另立计划）。
- 改动会让其它 CI 作业（`windows` build、`windows-peer-tests`、Linux/macOS）行为变化——停下报告。
- 第一段结束时你发现自己删了 `continue-on-error`——**立刻恢复**，那是最后一步且有条件。

## Maintenance

- **本计划无法本地验证**，这是它与 468–474 的根本区别：验收靠 CI 迭代，
  而推分支是 owner 的决定。
- 若 triage 结论是「存在真实平台差异」，那属于 owner 2026-12-08 的三平台不降级规则范围，
  应另立计划逐条修，**不要**为了让 CI 变绿而放宽断言或加平台分支降级。
- 删 `continue-on-error` 的前提是**真的全绿**，不是「红得少了」。

## Implementation Status

**2026-12-10 第一阶段 APPROVE；完整计划等待 CI，不标 DONE。**

- Worktree `.worktrees/475-windows-suite`，分支 `plan-475-windows-suite`，基线 `d6e13c74` → 提交 `277f350f`（`ci: fix Windows test toolchain resolution`）。未 push、未 merge。
- 仅 `.github/workflows/ci.yml` +24/−3，全部位于 `windows-tests`；`continue-on-error: true` 仍在 `:96`，`windows` 与 `windows-peer-tests` 未改，Go 源码零改动。
- 修改：Install 步骤按 `pkg-config.exe` 检测并在安装后执行 `--version`；`cygpath` 缺失显式失败、`PKG_CONFIG_PATH` 强制 Windows 拼写；go test 前置检查 `pkg-config.exe`；既有 bash-local PDFium bin `PATH` 保留。
- Reviewer 独立验证：PyYAML（隔离目录安装）`YAML_OK`；PowerShell Parser `POWERSHELL_OK`；两个 bash 步骤 `bash -n` 通过；`git diff --check` 空；提交后 worktree 干净。
- CI 基线实为 18 build failed + 10 测试失败，完整清单见上；日志中的共同构建诊断为 Strawberry Perl `pkg-config.bat` 不可执行。第二阶段须由 owner 推分支触发 CI，再判断真实平台差异，不能据此静态检查宣称 Windows 已绿。
- 2026-12-10 第二阶段实跑 Run 198（`d29c62a1`）：18 个 `[build failed]` 已全部消失，`Install pkg-config` 实测 Chocolatey 0.28 成功，Windows suite 进入真实测试阶段但仍有 17 个包失败；其中 malformed-JSON 类由 [plan 476](476-windows-json-path-escaping.md) 修复，其余为 Windows 路径/权限/文件语义。`continue-on-error` 仍保留，未达全绿条件。
