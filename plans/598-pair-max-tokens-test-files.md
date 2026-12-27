# Plan 598: 把 max_tokens 测试并入配对的生产测试文件，修复 `pkg/architecture` 基线红

- **Generated and delivered by**: zhipuai/glm-5.4@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in the "STOP conditions" section occurs, stop and report — do not
> improvise.
>
> **Drift check (run first)**:
> `git diff --stat d21589fd -- pkg/llm/anthropic/max_tokens_test.go pkg/llm/google/max_tokens_test.go pkg/llm/openai/max_tokens_test.go pkg/llm/anthropic/agent_llm_test.go pkg/llm/google/agent_llm_test.go pkg/llm/openai/compat_llm_test.go pkg/llm/openai/responses_llm_test.go`
> and `git status --porcelain` on the same paths. Content mismatch → STOP.

## Status

- **Priority**: P0（CI/门禁红：`pkg/architecture` 在 dev 上失败，阻塞 583/584/587 的 Done 判据）
- **Effort**: S
- **Risk**: LOW（只移动测试函数，不改生产代码）
- **Depends on**: none
- **Category**: test / tooling
- **Planned at**: commit `d21589fd`（dev，2026-12-27；Wave 1 的 583 已落地）

## Why this matters

`dev` 的 `5a43e2ca`（`fix(compaction): bound request max_tokens to remaining context room`）新增了三个测试文件
`pkg/llm/anthropic/max_tokens_test.go`、`pkg/llm/google/max_tokens_test.go`、`pkg/llm/openai/max_tokens_test.go`，
三个包都没有名为 `max_tokens.go` 的生产文件。`pkg/architecture` 的
`TestTestFilesCorrespondToProductionFiles`（`pkg/architecture/cache_test.go:1585-1612`）要求每个声明了
`Test` 入口的 `X_test.go` 旁边有同名 `X.go`，于是在干净的 `dev` 上就红：

```
pkg/llm/anthropic/max_tokens_test.go has no max_tokens.go beside it
pkg/llm/google/max_tokens_test.go has no max_tokens.go beside it
pkg/llm/openai/max_tokens_test.go has no max_tokens.go beside it
```

这是 2026-12-27 执行 plan 583/587 时发现的基线缺陷（两份计划的 Done 都要求 `go test ./pkg/architecture` ok），
owner 裁决立本计划修复。修法只有一种符合规则：把这三个文件里的测试函数**原样**并入各包已有的、与生产文件配对的测试文件，然后删除这三个文件。不新建 `max_tokens.go`（没有对应的独立生产单元），不改任何生产代码。

## Current state

全部摘录来自 `d21589fd`（与 `5a43e2ca` 在这些路径上相同）。

- `pkg/llm/anthropic/max_tokens_test.go`：仅一个测试 `TestAnthropicRequestClipsMaxTokensAndContinuationGrowth`（`:18`），测的是 `agent_llm.go` 的请求 max_tokens 裁剪与续写增长；该包已有配对测试 `agent_llm_test.go`（生产文件 `agent_llm.go`）。
- `pkg/llm/google/max_tokens_test.go`：仅一个测试 `TestGoogleRequestClipsMaxOutputTokensAndContinuationGrowth`（`:18`），测的是 `agent_llm.go`；该包已有 `agent_llm_test.go`。
- `pkg/llm/openai/max_tokens_test.go`：三个测试——`TestCompatRequestClipsMaxTokensToRequestBound`（`:19`）与 `TestCompatContinuationShrinksOutputBudgetByGrowth`（`:53`）测 `compat_llm.go`；`TestResponsesRequestClipsMaxOutputTokensToRequestBound`（`:104`）测 `responses_llm.go`。该包已有 `compat_llm_test.go` 与 `responses_llm_test.go`。
- 三个文件的 import 块都是标准库 + `github.com/forebrain-harness/forebrain-harness/pkg/llm`；合并时按目标文件现有 import 块去重整理。
- 规则原文：`want := strings.TrimSuffix(rel, "_test.go") + ".go"; if !production[want] { violations = append(...) }`。

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/llm/...` | exit 0 |
| 被移动的测试 | Step 1 Verify 里的 `-run` 命令（表格单元放不下未转义的竖线，故不在此重复） | 五个测试名全部 PASS |
| 包全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/llm/... -count=1` | ok |
| Architecture | `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 -run 'TestTestFilesCorrespondToProductionFiles' -v` | `--- PASS`，且整个 `./pkg/architecture` 也 ok |
| 文件已删 | `ls pkg/llm/anthropic/max_tokens_test.go pkg/llm/google/max_tokens_test.go pkg/llm/openai/max_tokens_test.go` | 三条 `No such file or directory` |

## Scope

**In scope**（只有测试文件，没有生产文件）：
- 删除：`pkg/llm/anthropic/max_tokens_test.go`、`pkg/llm/google/max_tokens_test.go`、`pkg/llm/openai/max_tokens_test.go`
- 追加：`pkg/llm/anthropic/agent_llm_test.go`、`pkg/llm/google/agent_llm_test.go`、`pkg/llm/openai/compat_llm_test.go`、`pkg/llm/openai/responses_llm_test.go`

**Out of scope**：任何 `.go` 非测试文件；新建 `max_tokens.go`；改测试断言或被测行为；`pkg/architecture` 的规则本身。

## Steps

### Step 1: 移动测试函数

- `anthropic/max_tokens_test.go` → `anthropic/agent_llm_test.go`：把 `TestAnthropicRequestClipsMaxTokensAndContinuationGrowth` 整个函数（含其上的文档注释）原样追加到目标文件末尾，把所需 import 并入目标文件的 import 块（去重，保持 gofmt 分组：标准库一组、`pkg/llm` 一组）。
- `google/max_tokens_test.go` → `google/agent_llm_test.go`：同样处理 `TestGoogleRequestClipsMaxOutputTokensAndContinuationGrowth`。
- `openai/max_tokens_test.go` → 两个目标：`TestCompatRequestClipsMaxTokensToRequestBound`、`TestCompatContinuationShrinksOutputBudgetByGrowth` 并入 `openai/compat_llm_test.go`；`TestResponsesRequestClipsMaxOutputTokensToRequestBound` 并入 `openai/responses_llm_test.go`。若这些测试共用文件内的 helper（如构造 httptest 服务的小函数），helper 跟着使用它的测试走；若两个目标都需要，helper 放在 `compat_llm_test.go`（同包可见），不要复制两份。
- 函数体逐字节不变（只移动，不改断言、不改名）；目标文件已有的内容不改。
- 删除三个 `max_tokens_test.go`。

**Verify**：`gofmt -l cmd pkg third_party plugins` → 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/llm/...` → exit 0；

```
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/llm/anthropic ./pkg/llm/google ./pkg/llm/openai -run 'TestAnthropicRequestClipsMaxTokensAndContinuationGrowth|TestGoogleRequestClipsMaxOutputTokensAndContinuationGrowth|TestCompatRequestClipsMaxTokensToRequestBound|TestCompatContinuationShrinksOutputBudgetByGrowth|TestResponsesRequestClipsMaxOutputTokensToRequestBound' -count=1 -v
```

（`-run` 是 RE2，交替用未转义的 `|`，不要写成 `\|`。模式写成五个精确名字，是因为短模式如 `MaxTokens` 还会命中各包既有的 `TestGoogleMaxTokensContinues`、`TestGoogleStreamingMaxTokensContinues`、`TestOpenAIChatCompletionRequestMerged{Ignores,Keeps}MaxTokens*`。）→ 恰好五个测试 `--- PASS`：`TestAnthropicRequestClipsMaxTokensAndContinuationGrowth`、`TestGoogleRequestClipsMaxOutputTokensAndContinuationGrowth`、`TestCompatRequestClipsMaxTokensToRequestBound`、`TestCompatContinuationShrinksOutputBudgetByGrowth`、`TestResponsesRequestClipsMaxOutputTokensToRequestBound`（不是 `no tests to run`）。

### Step 2: 架构守卫转绿

**Verify**：`CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` → `ok`（`TestTestFilesCorrespondToProductionFiles` 不再列出三个 `max_tokens_test.go`）；
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/llm/... -count=1` → ok；
`ls pkg/llm/anthropic/max_tokens_test.go pkg/llm/google/max_tokens_test.go pkg/llm/openai/max_tokens_test.go` → 三个 `No such file or directory`。

## Test plan

- 不新增测试：被移动的五个测试本身即回归（名字、断言与基线 `5a43e2ca` 逐字相同）。
- `pkg/architecture` 的 `TestTestFilesCorrespondToProductionFiles` 由红转绿是本计划的验收核心。

## Done criteria

- [ ] `ls pkg/llm/*/max_tokens_test.go` → 无输出（三个文件已删）。
- [ ] `grep -c "func TestAnthropicRequestClipsMaxTokensAndContinuationGrowth" pkg/llm/anthropic/agent_llm_test.go` → `1`；`grep -c "func TestGoogleRequestClipsMaxOutputTokensAndContinuationGrowth" pkg/llm/google/agent_llm_test.go` → `1`；`grep -c "func TestCompatRequestClipsMaxTokensToRequestBound\|func TestCompatContinuationShrinksOutputBudgetByGrowth" pkg/llm/openai/compat_llm_test.go` → `2`；`grep -c "func TestResponsesRequestClipsMaxOutputTokensToRequestBound" pkg/llm/openai/responses_llm_test.go` → `1`。
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` → ok。
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/llm/... -count=1` → ok；`gofmt -l cmd pkg third_party plugins` → 无输出；`go vet ./pkg/llm/...` → exit 0。
- [ ] `git status --porcelain -- pkg/` 只列出 Scope 内的 7 个文件；没有生产文件改动（主树 `plans/` 下既有的未提交文档与本计划无关，不在该判据范围内）。

## STOP conditions

- 某个测试实际测的是本计划未点名的生产文件（例如它直接调用 `client_version.go` 的函数）；报告该函数，并把测试并入**那一个**生产文件配对的测试文件。
- 两个目标测试文件里已有同名 helper 或同名测试，移动会导致重复声明且无法通过"只移动"解决；报告冲突，不要改名或改断言。
- `pkg/architecture` 在移动后仍以**其他**文件名失败；那是另一个基线问题，报告即可，不要扩围。

## Maintenance notes

- 新建测试文件时以生产文件命名（`X.go` ↔ `X_test.go`），这是 `pkg/architecture` 的硬规则；跨多个生产文件的测试集应按生产文件拆分，而不是以主题命名。
- 本计划不改 `pkg/architecture` 规则；若将来允许主题命名的测试文件，需在规则里显式豁免并另立计划。

## 评审记录（execute 前独立冷读门禁，2026-12-27；文件头 Review rounds 由写入钩子维护，以本节为准）

- 第 1 轮（zhipuai/glm-5.3-flash 冷读）：REVISE，P598-1 MAJOR（`-run 'MaxTokens|…'` 还会命中 4 个既有测试，"恰好五个"是假红）→ 改为五个精确测试名；P598-2 MINOR（`git status --porcelain` 未限定路径，主树 plans/ 脏文档会误红）→ 改为 `-- pkg/`。评审员另核实：五个测试分别落在 `agent_llm.go`/`compat_llm.go`/`responses_llm.go`，目标文件无同名 helper/测试冲突，import 块已覆盖，基线红度恰为三个文件。
- 第 2 轮：P598-1、P598-2 全部 CLOSED，无新发现 → **APPROVE**，可派发执行器。

## Implementation Status（2026-12-27，execute）

- 执行器 `zhipuai/glm-5.3-flash@max`，worktree `.worktrees/exec-593-pair-max-tokens-tests`，分支同名，提交 `c69bd1e8`（基线 `a39700d7`，7 文件 +208/−248，仅测试文件）。
- 评审 **APPROVE**（tech lead 亲跑）：四段被移动代码与 `a39700d7` 原文件逐字节 `diff` 一致；`./pkg/architecture` 由红转 `ok`（2.3s）；`./pkg/llm/...` 8 包全 ok；gofmt 空、vet 0；Done 四条 grep 计数 `1/1/2/1`；`ls pkg/llm/*/max_tokens_test.go` 无匹配。
- 已 ff-only 落 dev（`c69bd1e8`）；落地后主树 `./pkg/architecture ./pkg/llm/...` 复跑全 ok。主树全量 `go test ./...`（46 包 ok，唯一失败是 593 落地前运行中的 architecture 配对项，落地后已复绿）、gofmt/vet/build 全绿。
