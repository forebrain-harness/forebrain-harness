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
- **Planned at**: commit `a7d769d8`（dev），2026-12-09。下文行号均指该提交。

## Why this matters

owner 2026-12-08 常设规则：「本项目 go 代码必须保证兼容 windows/macos/linux 操作系统，
必须保证同一套代码在三个平台语义和功能完全一致，不降级」。
owner 2026-12-09 裁决方案 1：**先修 Windows 装载缺陷让作业转绿，再删 `continue-on-error`
变成硬门禁**。

plan 473 的取证（`gh run view 48219365931`，dev 最近一次 CI）：

- 作业「Windows test suite (non-blocking)」→ **failure**，**28 个包失败**：
  12 个 `[build failed]` + 16 个测试失败。
- 构建失败原因（日志原话）：「go test runs every package's binary from a temporary
  directory, where the loader cannot see `third_party/pdfium/windows_amd64/bin` …
  The export is bash-local so the POSIX spelling never reaches a cmd/pwsh step.」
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

**本机是 macOS，无法运行 Windows 测试。** 因此：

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

**Step 0 — 基线。** 跑 drift check；用 `gh run view 48219365931`（或最近的 run）
把 28 个失败包与原因**完整列进报告**（这是后续 triage 的基线）。
若 `gh` 不可用，**停下报告**，不要凭记忆编。

**Step 1 — 修装载缺陷。** 按 Approach A。验证：YAML 可解析；`git diff` 只动 `ci.yml`。

**Step 2 — 报告并停下。** 把改动、12 个 build failed 的静态归因、
以及「第二段需要 CI 迭代、需 owner 推分支」写进报告，**结束**。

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

- `gh` 不可用、拿不到 CI 基线——停下报告，不要编造失败清单。
- 需要改 Go 源码才能让 Windows 测试转绿——停下报告（属「不降级」规则的代码修复，另立计划）。
- 改动会让其它 CI 作业（`windows` build、`windows-peer-tests`、Linux/macOS）行为变化——停下报告。
- 第一段结束时你发现自己删了 `continue-on-error`——**立刻恢复**，那是最后一步且有条件。

## Maintenance

- **本计划无法本地验证**，这是它与 468–474 的根本区别：验收靠 CI 迭代，
  而推分支是 owner 的决定。
- 若 triage 结论是「存在真实平台差异」，那属于 owner 2026-12-08 的三平台不降级规则范围，
  应另立计划逐条修，**不要**为了让 CI 变绿而放宽断言或加平台分支降级。
- 删 `continue-on-error` 的前提是**真的全绿**，不是「红得少了」。
