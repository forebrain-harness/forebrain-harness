# Plan 635: 修复 instruction.go middleLines 单行超预算越界 panic（既有缺陷，630 相邻报告）

- **Generated and delivered by**: qkey/deepseek-flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (第 1 轮冷读直接 APPROVE；CR635-01..03 文档级 MINOR 已修/说明)

> **Executor instructions**: 逐步执行本计划，每一步的 Verify 都要看到预期结果再进下一步。遇到 `STOP conditions` 任何一条立即停止，在报告里附上命令与完整输出，不得自行发挥、不得顺手改别的文件/别的符号。不要改 `plans/README.md` 与本计划文件（由 reviewer 维护状态）。不要 `git stash` / `git checkout --` / `git worktree` / `git push` / `git merge`。所有补丁都以「EDIT 块」的形式写在 Steps 里，逐块照抄执行（`replay.py` 可机械回放）。
>
> **Drift check (run first)**:
> `git status --porcelain -- pkg/memory/instruction.go pkg/memory/instruction_test.go`
> 必须为空（干净 worktree；若派发简报说明主检出里有别的未提交修复，那些文件不在本清单里，属预期）。
> 再对照 `## Current state` 的逐段函数摘录（`func` 签名 + 摘录文本）核对这两个文件；摘录内容（不是行号）对不上 → `STOP 1`。
> `Depends on: plans/620-memories-settings-atomic-contract.md`：620 已合入，因此 `pkg/memory/instruction_test.go` 的 import 块里**有** `errors`（620 补的那行），且 `TestThreadMemoryModeIsTenantScoped` 期望 `ErrThreadNotFound` —— 这些是**预期状态**，Step 0 有逐条核对命令；缺失 → `STOP 2`。本计划 `Current state` 摘录刻意避开 620 改过的那个测试函数与会话域代码，也不碰 `excerptOf` 段。
> 从 `7d193fea` 切出的干净 worktree 不含主检出里未提交的「Recall 未引用 Excerpt 单行改多行」修复（`pkg/memory/recall.go`、`pkg/tui/recall_panel.go`、`frontend/...`）属**预期**；本计划不碰这三个文件。

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW（只在一个包内未导出函数 `middleLines` 的 `hidden` 计算之前加一个边界守卫，不改预算语义、不改渲染、不改模板文案、不改模型可见文本；三条既有调用点语义不变，唯一行为变化是「单行自身超过预算」时不再 panic 而是整行可见；回归面 = `./pkg/memory` 整包（`instruction_test.go` 61 条既有 `func Test` 全部必须仍绿）+ `./pkg/run` 5 条 `TestMemoryInstruction*` + `./pkg/architecture`）
- **Depends on**: `plans/620-memories-settings-atomic-contract.md`
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树 `/private/tmp/memory-plans-gen/base/post-633` = w1-src + 已 APPROVE 的 605–633 全部 29 份计划最终块 + 再生的 `pkg/architecture/testdata/sqlite_sql_snapshot.json`（299 语句））

## Owner decisions

- **缺陷归属**：本计划修 630 作者/评审作为相邻发现报出的那条：`pkg/memory/instruction.go` 的 `middleLines` 在「单行自身字节数超过预算」时越界 panic。契约逐字定死，**不给执行器二选一**：
  1. **修法**：在 `hidden := startAt[tailStart] - startAt[headCount] - len(lines[headCount])` 之前加守卫 `if headCount >= len(lines) || tailStart >= len(lines) { return len(lines), len(lines), "" }`。理由：`startAt` 长度 = `len(lines)`，`headCount` 的循环 `for headCount < len(lines) && startAt[headCount] < leftBudget` 可以走到 `len(lines)`，`tailStart` 的循环在「没有一行起点 `>= tailTarget`」时会停在初值 `len(lines)` —— 这两种情形下 `startAt[...]` 与 `lines[headCount]` 都越界。守卫把这两种情形收敛到既有「无中段可藏」的答案（`return len(lines), len(lines), ""`），与紧邻的 `if hidden <= 0` 分支同一个返回形态。
  2. **边界语义（这就是契约）**：**整行可见、无截断标记** —— 返回 `(len(lines), len(lines), "")`，即 `renderInjectedLines` 渲染文件的每一行、`summaryManifestEntry` 记录每一行、prompt 里不出现 ` tokens truncated` 标记。**不允许**把超预算的那一行按字节切开（`renderInjectedLines` 的每行带文件绝对行号与 `RecallSnapshotLine` 快照，切开的一行无法对应任何文件行，会破坏引用/清单契约），**不允许**丢掉整段内容（记忆宁可长也不可无声丢失）。
  3. **预算语义不变**：`maxBytes = max(0, budget) * approxBytesPerToken`、`leftBudget/rightBudget` 的 50/50 切分、`maxBytes == 0` 的早退分支、`hidden <= 0` 的既有放弃分支、`tokenMarker(approxTokens(hidden))` 的算法全都不动；正常输入（能切出中段的文件）返回的 `(headCount, tailStart, marker)` 一个字节不变。
  4. **只改 `instruction.go` 的 `middleLines` 一处**：不改它的签名与三个返回值含义；不改三个调用点（`readSummaryWithManifest` 的整文件回退、`tieredSummarySelection` 的分段切分）；不改 `headLinesWithinTokens`（它已用 `return i` / `return len(lines)` 收敛，不会越界）；不改 `renderInjectedLines`、`tieredSummarySelection` 的 `keep(...)`、`summaryManifestEntry*`、`approxTokens`/`tokenMarker`/`MiddleTokens`（`pkg/memory/truncate.go` 的 `MiddleTokens`/`split` 按字节/rune 切片且已 `max(0, …)` 钳制，无同类越界）；不改任何模型可见文案与模板。
  5. **测试写法**：panic 型缺陷的回归测试必须让**每一条边界自己报出 panic 原因**而不是第一条 panic 就把测试进程打死，所以用 `middleLinesOutcome`/`readSummary` 两个 `recover` 包装 helper：panic 被转成 `t.Errorf("... panicked: %v", r)`。**这不是把 panic 藏起来**——红态输出里每个 case 各自一条失败行，正文里写明 panic 原文（`runtime error: index out of range [1] with length 1` / `[2] with length 2`）。
  6. **不改 `pkg/memory/truncate.go`、不改 `recall.go`、不新增文件/依赖/测试文件**（新测试追加到既有 `pkg/memory/instruction_test.go`）。
  7. **已知并且刻意保留**：一条自身超过预算的长行整行可见意味着该次 prompt 会超预算，上界是「摘要文件里最长的一行的字节数」。这是行级切分模型下唯一不破坏行号/引用契约的取舍，与既有 `hidden <= 0` 分支的行为同类；摘要文件本身由阶段二写入（`Summary*TokenBudget` 管着写入侧，见 `pkg/memory/summary_budget.go:15/18/21/24`），本计划不加新的总量上限。

## Why this matters

`middleLines` 是每个回合给模型注入「已存记忆」时必经的一条路：`RenderTurnInstruction` → `renderRecallSectionWithManifest` → `readSummaryWithManifest`（`instruction.go:188`/`202`）→ 无 `## ` 标题的摘要走整文件中段切分（`:487`），有标题的核心段走分段预算切分（`:545`）。当 `memory_summary.md`（或其中某一段）里**有一行自身就超过字节预算**时（模型写出的一行长条目、用户手写的一行长偏好、中断在一次写入中间产生的超长行），`middleLines` 在算 `hidden` 时去读 `startAt[len(lines)]`，直接 `index out of range` panic——用户在同一会话里发一条消息就撞上，整个回合（在 TUI 里是整个进程）崩在组装 prompt 的路上，而触发它的是记忆数据本身，重启后依旧复现。修后：这种摘要照常渲染（整行可见、行号与清单一致、无假标记），回合不再因为记忆文件的形状崩掉。

## Root cause and evidence

**触发 → 中间函数 → 症状（逐环源码，均在基线树核对；行号取自基线树，只作参考）**：

1. **触发（两个入口，都通到 `middleLines`）**：
   - 无 `## ` 标题的摘要整文件回退：`pkg/memory/instruction.go:481-493`（`splitSummarySections` 只有一个 `preamble` 段时）`headCount, tailStart, marker := middleLines(lines, budget)`（`:487`），`budget` = `ReadPathProjectTokenBudget`（1900，`:24`）或 `ReadPathGlobalTokenBudget`（600，`:25`）→ `maxBytes` 7600 / 2400 字节。
   - 有标题的摘要的分段预算：`tieredSummarySelection`（`:514-557`）`head, tail, _ := middleLines(section.lines, allowance)`（`:545`）。
2. **中间函数**：`pkg/memory/instruction.go:260-296` 的
   ```go
   func middleLines(lines []string, budget int) (headCount, tailStart int, marker string)
   ```
   先算 `content := strings.Join(lines, "\n")`、`maxBytes := max(0, budget) * approxBytesPerToken`（`approxBytesPerToken = 4`，`pkg/memory/truncate.go:9`），`len(content) <= maxBytes` 或 `maxBytes == 0` 早退；否则建 `startAt := make([]int, len(lines))`（各行起始字节偏移），并做两个循环：
   ```go
   headCount = 0
   for headCount < len(lines) && startAt[headCount] < leftBudget {
       headCount++
   }
   tailStart = len(lines)
   for i := len(lines) - 1; i >= 0; i-- {
       if startAt[i] >= tailTarget {
           tailStart = i
           continue
       }
       break
   }
   hidden := startAt[tailStart] - startAt[headCount] - len(lines[headCount])   // :291
   ```
3. **缺陷本体**：两个循环的终值都允许等于 `len(lines)` ——
   - `headCount == len(lines)`：每行的起点都 `< leftBudget`（所有行都从很靠前的地方开始）；
   - `tailStart == len(lines)`：没有任何一行的起点 `>= tailTarget`（最后一行自己就跨过了右预算）。
   而以 `len(content) > maxBytes` 为前提时，「所有行起点都 `< leftBudget`」与「没有行起点 `>= tailTarget`」**同时**发生，正是「有一行自身长度就超过预算」：单行摘要、或**最后一行**超预算、或某段只有一行且该行超预算。此时第 291 行读 `startAt[len(lines)]`（越界 1）——若 `headCount == len(lines)` 还会先读 `lines[len(lines)]`。第 292 行的 `if hidden <= 0` 放弃分支**在越界之后**，所以它保护不到这两种情形。
4. **症状**：`panic: runtime error: index out of range [1] with length 1`（单行摘要）/ `[2] with length 2`（最后一行或两行段）。panic 发生在组装本回合记忆指令的过程中（`instruction.go:188`/`202` 的调用链），调用方没有任何 `recover`，因此整条 `RenderTurnInstruction` 调用栈崩掉：TUI 回合崩在发消息的路上，`pkg/run` 的 `RunMemoryInstruction` 亦然；只要 `memory_summary.md` 的形状不变，重启后每个回合都复现。
5. **作者在基线树上的探针复现**（基线 = `/private/tmp/memory-plans-gen/base/post-633` 的 `/tmp` 副本树，生产代码当时还是基线行为；探针直接调 `middleLines` 与 `readSummaryWithManifest`，每个 case 自己 `recover` 并打印）：

   ```
   $ go test -tags fts5 ./pkg/memory -run 'TestProbeMiddleLines|TestProbeReadSummary|TestProbeTieredSection' -count=1 -v   # 历史探针（临时测试文件已删，非交付测试）
   single-long: PANIC runtime error: index out of range [1] with length 1          # middleLines([400 字节一行], budget 5)
   last-long: PANIC runtime error: index out of range [2] with length 2            # middleLines(["a", 400 字节], budget 5)
   first-long-plus-tail: head=2 tail=2 marker="" len=2                             # 既有放弃分支，不 panic
   many: head=1 tail=199 marker="…2020 tokens truncated…" len=200                 # 正常文件照常切
   empty: head=0 tail=0 marker="" len=0
   zero-budget: head=0 tail=2 marker="…1 tokens truncated…" len=2
   headingless summary PANIC: runtime error: index out of range [1] with length 1   # readSummaryWithManifest，摘要正文 = 9000 字节单行
   tiered section PANIC: runtime error: index out of range [2] with length 2        # `## General Tips` 段只有一行 20000 字节
   ```
   即：同一条越界在**两个真实入口**（无标题摘要的整文件回退 + 有标题摘要的核心段预算）都能触发，不只在直接调 `middleLines` 时。
6. **竞争解释已排除**：
   - 「是不是 `budget` 传了负数/0」—— 不是：`budget=5`（`maxBytes=20`）就复现；`budget=0` 走 `maxBytes == 0` 早退分支，探针里 `zero-budget` 正常返回 `(0, 2, "…1 tokens truncated…")`。
   - 「是不是 `strings.Split` 出了空行导致偏移算错」—— 不是：`startAt` 按 `len(line)+1` 累积，与 `strings.Join(lines,"\n")` 逐字节一致；复现用例里 `lines` 非空、无空行。
   - 「是不是调用方把 `tailStart` 当成了 `len(lines)` 之外的东西」—— 不是：三个调用点都只把返回的 `headCount`/`tailStart` 当切片下标用（`lines[:head]`、`lines[tail:]`、`renderInjectedLines`），panic 在 `middleLines` 内部就已经发生。
   - 「是不是 630/620 引入的」—— 不是：`middleLines` 在 `7d193fea` 就是这段（`pkg/memory/instruction.go` 与基线逐字一致，620 只改 `instruction_test.go` 的 `TestThreadMemoryModeIsTenantScoped` 期望与 import，630 只改读行对齐截断）。
7. **同族路径清点**（同一个「行数组 + 字节预算」模式在本包里的其它实现都已被逐一核对，无同一缺陷）：
   - `headLinesWithinTokens`（`instruction.go:716-733`）：`max(0, budget)`、`len(lines) == 0 || maxBytes == 0` 早退、循环体只在 `i < len(lines)` 内、越界前 `return i`、末尾 `return len(lines)` —— 返回值恒在 `[0, len(lines)]`，调用点 `keep(0, headLinesWithinTokens(...))` 的 `keep` 又用 `min(to, len(section.lines))` 钳过，安全。
   - `MiddleTokens` / `split`（`pkg/memory/truncate.go:13-52`）：按字节/rune 遍历字符串、`tailTarget := max(0, len(value)-rightBudget)`、结束有 `if rightStart < leftEnd { rightStart = leftEnd }` —— 无数组下标越界。
   - `middleLines` 的三个调用点（`:487`、`:545` 与 `instruction_test.go:2777`）都在守卫之后由调用方正常取值，本计划不改它们。

## Current state

### 目标文件角色

- `pkg/memory/instruction.go`：每回合记忆指令的渲染（回顾段 `renderRecallSection*`、摘要切分与行号渲染 `middleLines`/`renderInjectedLines`/`tieredSummarySelection`/`headLinesWithinTokens`、捕获段与模板）。本计划只改 `middleLines` 的一处（在 `hidden` 计算前加边界守卫）。
- `pkg/memory/instruction_test.go`：上面这些的测试集（基线 61 条 `func Test...`，其中 `TestTieredSummaryRenderFallsBackForAHeadinglessSummary`（`:2760`）直接对拍 `middleLines` 与 `readSummaryWithManifest` 的整文件回退渲染，`TestTieredSummaryRenderKeepsProfileAndCutsCoreAndIndex`（`:2522`）钉分段预算渲染，`injectedSummaryLines`（`:2495`）把渲染结果拆回「行号 / 文本 / 标记数」）。

### `pkg/memory/instruction.go`（基线摘录，行号只作参考）

`middleLines`（`:260-296`，本计划要改的就是第 291 行之前）：

```go
func middleLines(lines []string, budget int) (headCount, tailStart int, marker string) {
	content := strings.Join(lines, "\n")
	maxBytes := max(0, budget) * approxBytesPerToken
	if len(content) <= maxBytes {
		return len(lines), len(lines), ""
	}
	if maxBytes == 0 {
		return 0, len(lines), tokenMarker(approxTokens(len(content)))
	}
	leftBudget := maxBytes / 2
	rightBudget := maxBytes - leftBudget
	tailTarget := len(content) - rightBudget

	startAt := make([]int, len(lines))
	offset := 0
	for i, line := range lines {
		startAt[i] = offset
		offset += len(line) + 1 // the newline the join put back
	}
	headCount = 0
	for headCount < len(lines) && startAt[headCount] < leftBudget {
		headCount++
	}
	tailStart = len(lines)
	for i := len(lines) - 1; i >= 0; i-- {
		if startAt[i] >= tailTarget {
			tailStart = i
			continue
		}
		break
	}
	hidden := startAt[tailStart] - startAt[headCount] - len(lines[headCount])
	if hidden <= 0 {
		return len(lines), len(lines), ""
	}
	return headCount, tailStart, tokenMarker(approxTokens(hidden))
}
```

三个调用点（只读参考，不修改）：

```go
	// :487, readSummaryWithManifest —— 无 `## ` 标题的摘要走整文件回退
		budget := ReadPathProjectTokenBudget
		if scope == ScopeGlobal {
			budget = ReadPathGlobalTokenBudget
		}
		headCount, tailStart, marker := middleLines(lines, budget)
		content, snapshot := renderInjectedLines(lines, lineOffset, headCount, tailStart, marker)
	// :545, tieredSummarySelection —— 核心段按 allowance 中段切分
		head, tail, _ := middleLines(section.lines, allowance)
		keep(0, head)
		keep(tail, len(section.lines))
```

相关常量与邻居（只读）：

```go
	// instruction.go:24-25
	ReadPathProjectTokenBudget = 1900
	ReadPathGlobalTokenBudget  = 600
	// summary_budget.go:15-24
	SummaryProfileTokenBudget = 700 ; SummaryCoreTokenBudget = 1_200 ; SummaryGlobalCoreTokenBudget = 600 ; SummaryIndexTokenBudget = 400
	// truncate.go:9-10, 54-60
	approxBytesPerToken = 4
	func approxTokens(bytes int) int { return (bytes + approxBytesPerToken - 1) / approxBytesPerToken }
	func tokenMarker(removed int) string { return fmt.Sprintf("…%d tokens truncated…", removed) }
	// instruction.go:716（已安全，仅对照）
	func headLinesWithinTokens(lines []string, budget int) int
```

### `pkg/memory/instruction_test.go`（基线摘录，行号只作参考）

import 块（**含 620 补的 `errors`**，属预期；本计划不新增 import）：

```go
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	state "github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
)
```

文件末尾的收尾（本计划第二个 EDIT 块的 `Find` 锚点，全文唯一）：

```go
	if strings.Contains(string(encoded), "sections") {
		t.Fatalf("manifest section accounting leaked into the API: %s", encoded)
	}
}
```

测试片段用到的真实 helper 签名与行为（都已在基线树读到）：

```go
func newInstructionRoots(t *testing.T) (Roots, string)                       // instruction_test.go:26，建 project memory 目录，projectKey="-Test-project"
func writeSummary(t *testing.T, root Root, body string)                      // instruction_test.go:41，写 SummaryPath(root)
func injectedSummaryLines(t *testing.T, content string) (numbers []int, texts []string, markers int)   // instruction_test.go:2495，把 `12| text` 行拆回行号/文本，其余行必须是 tokenMarkerContents()
func tokenMarkerContents() string { return " tokens truncated…" }             // instruction_test.go:2321
func readSummaryWithManifest(root Root, scope ScopeKind, budgets summaryBudgets) (string, *ManifestEntry, error)  // instruction.go:465
func projectSummaryBudgets() summaryBudgets                                  // instruction.go:49 → {700, 1200, 400}
func *Roots.Scope(Scope{Kind: ScopeProject, Key: projectKey}) Root           // 现有测试写法：roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
```

### 项目约定

- Go 侧 `gofmt -l <改动的 .go>` 必须无输出；`go vet -tags fts5 ./pkg/memory` 必须 exit 0。
- 注释用英文（沿用文件风格），说清「为什么」；不要写中点 `·`。
- 本计划**不改任何模型可见文本**（`readPathInstruction`/`writeInstruction` 等模板、截断标记 `…N tokens truncated…`、行号前缀 `12| ` 一律不动）。
- 测试失败信息沿用本文件风格：`t.Errorf("... = %v, want ...")`，带 case 名。
- Conventional Commits + `git commit -s`（DCO）+ footer `Executed-by: <UI footer 模型显示名>@<effort>`（须过 `scripts/check-commit-message.sh`）。
- 本计划不新建文件（`TestFileNamesHaveAtMostTwoUnderscores` 不受影响）。

## Commands you will need

设 `WT` 为派发方给你的 worktree 根（如 `.worktrees/plan-635`），`MAIN_CHECKOUT` 为主检出路径（派发方告知；命令里不要写死 `/Users/...`）。

```bash
# worktree 准备（只在缺件时做一次）：Go 侧 go:embed 要 pkg/gateway/dist，third_party 是软链
cd "$WT"
cp -R "$MAIN_CHECKOUT/pkg/gateway/dist/." pkg/gateway/dist/    # 缺它 ./pkg/architecture 的 TestWebBuildLoadsNoExternalAsset 会红
for n in libtokenizers pdfium; do [ -e "third_party/$n" ] || ln -sfn "$MAIN_CHECKOUT/third_party/$n" "third_party/$n"; done
```

```bash
# Go 测试的公共环境前缀。TREE / PKG_CONFIG_PATH / go_env 都是 shell 状态：
# 每开一个新 shell 都要先跑一遍这三行，下面全部命令都依赖它们。
export TREE="$WT"
export PKG_CONFIG_PATH="$TREE/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
go_env() { FOREBRAIN_HOME="$(mktemp -d)" GOTMPDIR="${TMPDIR:-/tmp}" CGO_ENABLED=1 "$@"; }
```

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `cd "$TREE" && gofmt -l pkg/memory/instruction.go pkg/memory/instruction_test.go` | 无输出（exit 0） |
| vet | `cd "$TREE" && go_env go vet -tags fts5 ./pkg/memory` | exit 0，无输出 |
| 记忆整包回归 | `cd "$TREE" && go_env go test -tags fts5 ./pkg/memory -count=1` | `ok  .../pkg/memory`（无 FAIL；约 20–90 秒，若超时把同一命令再跑一次） |
| 摘要渲染既有用例 | `cd "$TREE" && go_env go test -tags fts5 ./pkg/memory -run '<摘要渲染既有两条正则，见下方 REG2>' -count=1 -v` | `--- PASS` 计数 = 2、`no tests to run` 计数 = 0 |
| `pkg/run` 指令冒烟 | `cd "$TREE" && go_env go test -tags fts5 ./pkg/run -run '^TestMemoryInstruction.*$' -count=1 -v` | `--- PASS` 计数 = 5、`no tests to run` 计数 = 0 |
| 架构门禁 | `cd "$TREE" && go_env go test -tags fts5 ./pkg/architecture -count=1` | `ok  .../pkg/architecture`（本计划不改 SQL/分层/文件名，整包应绿） |

新增测试的精确 `-run` 正则（GFM 表格会吞裸竖线，所以统一放这里）：

```bash
NEW2='^TestMiddleLinesNeverCutsOutsideItsLines$|^TestSummaryRenderSurvivesALineOverBudget$'
# 摘要渲染既有两条（表格行 REG2 用）
REG2='^TestTieredSummaryRenderFallsBackForAHeadinglessSummary$|^TestTieredSummaryRenderKeepsProfileAndCutsCoreAndIndex$'
# 红态（Step 1 之后）与绿态都跑这同一个正则：预期红 2 FAIL / 0 PASS，绿 2 PASS / 0 FAIL
```

## Scope

**In scope**（只许修改这些文件）：

- `pkg/memory/instruction.go`
- `pkg/memory/instruction_test.go`

**Out of scope**（不要碰）：

- `plans/README.md` 与本计划文件（由 reviewer 维护状态）。
- `pkg/memory/instruction.go` 里除 `middleLines` 的那一个守卫之外的一切（`renderInjectedLines`、`readSummaryWithManifest`、`tieredSummarySelection`、`renderTieredSummaryLines`、`headLinesWithinTokens`、`renderTemplate` 与全部模板字符串、`ReadPath*TokenBudget` 常量、`InstructionOptions`）。
- `pkg/memory/truncate.go`（`MiddleTokens`/`split`/`approxTokens`/`tokenMarker` 已安全，且不在清单里）、`pkg/memory/summary_budget.go`、`pkg/memory/recall.go`、`pkg/memory/storage.go`、`pkg/memory/store.go`、`pkg/memory/pipeline.go`。
- 同领域兄弟计划的文件：`pkg/memory/jobs.go`（634）、`pkg/tui/*`、`pkg/gateway/*`、`frontend/*`、`editors/*`。
- `pkg/architecture` 的任何门禁与 `scripts/`。

## Git workflow

在派发方提供的 worktree（形如 `.worktrees/<name>`，已含 605–633 的提交或由其 HEAD 切出）内工作，**不要自己创建 worktree**。按逻辑单元提交（Conventional Commits，建议一条提交：`fix(memory): keep every summary line when one line alone exceeds the cut budget`），提交用 `git commit -s`（DCO）并带 footer `Executed-by: <你的 UI footer 模型显示名>@<effort>`（必须能过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。本计划不改 SQL 字面量，**不要**把 `pkg/architecture/testdata/sqlite_sql_snapshot.json` 带进提交。**永不 push、永不 merge 到用户分支**。若派发简报要求留工作区不提交则按简报执行。

```bash
git status --porcelain -- pkg/memory/instruction.go pkg/memory/instruction_test.go
git diff --name-only
```

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

在 worktree 根（`$TREE`）逐条实跑，输出必须与右列一致（计数均已在基线树实跑核对）：

```bash
git status --porcelain -- pkg/memory/instruction.go pkg/memory/instruction_test.go        # 空
grep -c 'func middleLines' pkg/memory/instruction.go                                     # 1
grep -c 'startAt\[tailStart\] - startAt\[headCount\] - len(lines\[headCount\])' pkg/memory/instruction.go   # 1
grep -c 'headCount >= len(lines)' pkg/memory/instruction.go                              # 0
grep -c 'tailStart >= len(lines)' pkg/memory/instruction.go                              # 0（守卫写入后为 1，见 Step 2）
grep -c 'if hidden <= 0' pkg/memory/instruction.go                                       # 1
grep -c 'middleLines(' pkg/memory/instruction.go                                         # 3（定义 1 + 调用 2）
grep -c 'func headLinesWithinTokens' pkg/memory/instruction.go                           # 1
grep -c 'func Test' pkg/memory/instruction_test.go                                       # 61
grep -c 'func TestMiddleLinesNeverCutsOutsideItsLines' pkg/memory/instruction_test.go    # 0
grep -c 'func TestSummaryRenderSurvivesALineOverBudget' pkg/memory/instruction_test.go   # 0
grep -c 'middleLinesOutcome' pkg/memory/instruction_test.go                              # 0
grep -c 'manifest section accounting leaked into the API' pkg/memory/instruction_test.go # 1（第二块 Find 锚点唯一）
wc -l pkg/memory/instruction.go pkg/memory/instruction_test.go                           # 855 / 2925
grep -c '^func TestMemoryInstruction' pkg/run/memory_llm_test.go                         # 5
```

前置计划契约（缺失 → `STOP 2`）：

```bash
grep -c '"errors"' pkg/memory/instruction_test.go          # 1（620 给测试文件补的 import）
grep -c 'ErrThreadNotFound' pkg/memory/instruction_test.go # ≥1（620 改的 TestThreadMemoryModeIsTenantScoped 期望）
```

再逐段对照 `## Current state` 的摘录：`middleLines` 全文（含 `hidden := ...` 那一行与 `if hidden <= 0` 分支）、`readSummaryWithManifest` 里 `middleLines(lines, budget)` 那几行、`tieredSummarySelection` 里 `middleLines(section.lines, allowance)` 那几行、`instruction_test.go` 的 import 块与文件末尾的三行收尾。摘录内容对不上（不是行号移动）→ `STOP 1`。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

本步只有 **1 个 EDIT 块**（`pkg/memory/instruction_test.go`：在文件末尾的 `TestManifestSectionAccounting...` 收尾之后追加 `middleLinesOutcome` helper 与两条测试）。本步结束后**累计补丁块数 = 1**（= `K_red`），包可编译，这两条必红（红的是 `middleLines` 的越界 panic，被 `recover` 包装成每个 case 各自的 `t.Errorf`）。

<!-- EDIT pkg/memory/instruction_test.go -->
Find:
```go
	if strings.Contains(string(encoded), "sections") {
		t.Fatalf("manifest section accounting leaked into the API: %s", encoded)
	}
}
```
Replace:
```go
	if strings.Contains(string(encoded), "sections") {
		t.Fatalf("manifest section accounting leaked into the API: %s", encoded)
	}
}

// middleLinesOutcome calls middleLines and reports a panic as a test failure
// instead of letting it abort the binary: the defect these tests pin is a
// panic, so every case gets to report itself rather than the first one killing
// the run.
func middleLinesOutcome(t *testing.T, name string, lines []string, budget int) (headCount, tailStart int, marker string, ok bool) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("%s: middleLines(%d lines, budget %d) panicked: %v", name, len(lines), budget, r)
		}
	}()
	headCount, tailStart, marker = middleLines(lines, budget)
	return headCount, tailStart, marker, true
}

// TestMiddleLinesNeverCutsOutsideItsLines pins middleLines' boundary: whatever
// the input — no lines, every line fitting, exactly at the budget, and above
// all a single line that alone exceeds the budget — the returned head and tail
// index into the slice it was given. A line too long to cut leaves nothing
// hidden between the two runs, so the whole file stays visible with no marker,
// the same answer an overlapping cut already gets.
func TestMiddleLinesNeverCutsOutsideItsLines(t *testing.T) {
	long := strings.Repeat("x", 400)
	many := make([]string, 200)
	for i := range many {
		many[i] = strings.Repeat("q", 40)
	}
	cases := []struct {
		name       string
		lines      []string
		budget     int
		wantHead   int
		wantTail   int
		wantMarker bool
	}{
		{"single line over budget", []string{long}, 5, 1, 1, false},
		{"last line over budget", []string{"a", long}, 5, 2, 2, false},
		{"first line over budget with a tail", []string{long, "tail"}, 5, 2, 2, false},
		{"wide line over budget", []string{"第一行", "second\r", strings.Repeat("宽", 100)}, 5, 3, 3, false},
		{"over budget then blank lines", []string{strings.Repeat("z", 100), "", ""}, 5, 3, 3, false},
		{"no lines", nil, 5, 0, 0, false},
		{"empty lines", []string{"", ""}, 5, 2, 2, false},
		{"fits", []string{"one", "two"}, 5, 2, 2, false},
		{"exactly at the budget", []string{strings.Repeat("y", 40)}, 10, 1, 1, false},
		{"zero budget", []string{"a", "b"}, 0, 0, 2, true},
		{"long file still cut", many, 20, 1, 199, true},
	}
	for _, tc := range cases {
		headCount, tailStart, marker, ok := middleLinesOutcome(t, tc.name, tc.lines, tc.budget)
		if !ok {
			continue
		}
		if headCount < 0 || tailStart < 0 || headCount > len(tc.lines) || tailStart > len(tc.lines) {
			t.Errorf("%s: headCount=%d tailStart=%d, want both inside [0,%d]", tc.name, headCount, tailStart, len(tc.lines))
			continue
		}
		if headCount != tc.wantHead || tailStart != tc.wantTail || (marker != "") != tc.wantMarker {
			t.Errorf("%s: middleLines = head=%d tail=%d marker=%q, want head=%d tail=%d marker=%v",
				tc.name, headCount, tailStart, marker, tc.wantHead, tc.wantTail, tc.wantMarker)
		}
	}
}

// TestSummaryRenderSurvivesALineOverBudget pins the same boundary where the
// turn's prompt actually reaches it: a headingless summary falls back to the
// whole-file middle cut, and a core section is cut with the allowance the
// section budget hands it. A single line longer than either budget used to
// panic while the memory instruction was being assembled, aborting the turn
// instead of rendering the line.
func TestSummaryRenderSurvivesALineOverBudget(t *testing.T) {
	readSummary := func(name string, root Root) (string, *ManifestEntry, bool) {
		t.Helper()
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("%s: reading the summary panicked: %v", name, r)
			}
		}()
		content, entry, err := readSummaryWithManifest(root, ScopeProject, projectSummaryBudgets())
		if err != nil {
			t.Errorf("%s: readSummaryWithManifest: %v", name, err)
			return "", nil, false
		}
		return content, entry, true
	}
	long := strings.Repeat("x", ReadPathProjectTokenBudget*approxBytesPerToken+1000)
	roots, projectKey := newInstructionRoots(t)
	root := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	writeSummary(t, root, long)
	content, entry, ok := readSummary("headingless single line", root)
	if ok {
		if entry == nil {
			t.Errorf("headingless single line: no manifest entry, want one for the line that was shown")
		}
		numbers, texts, markers := injectedSummaryLines(t, content)
		if len(numbers) != 1 || numbers[0] != 1 || texts[0] != long {
			t.Errorf("headingless single line: rendered lines = %v, want the whole line under number 1", numbers)
		}
		if markers != 0 {
			t.Errorf("headingless single line: %d cut markers, want none over a file with nothing to hide: %s", markers, content)
		}
	}

	sectionRoots, sectionKey := newInstructionRoots(t)
	sectionRoot := sectionRoots.Scope(Scope{Kind: ScopeProject, Key: sectionKey})
	lines := []string{"v1 summary", "", "## User Profile", "- profile line", "", "## General Tips", strings.Repeat("g", 20000)}
	writeSummary(t, sectionRoot, strings.Join(lines, "\n"))
	content, entry, ok = readSummary("section with one long line", sectionRoot)
	if ok {
		if entry == nil {
			t.Errorf("section with one long line: no manifest entry")
		}
		numbers, texts, _ := injectedSummaryLines(t, content)
		found := false
		for i, number := range numbers {
			if number == 7 && texts[i] == lines[6] {
				found = true
			}
		}
		if !found {
			t.Errorf("section with one long line: line 7 was not rendered whole, rendered lines = %v", numbers)
		}
	}
}
```

**Verify**（此时是**预期失败**，不是 build failed / 不是 no tests to run）：

```bash
cd "$TREE" && gofmt -l pkg/memory/instruction_test.go      # 无输出
cd "$TREE" && go_env go test -tags fts5 ./pkg/memory -run "$NEW2" -count=1 -v > /tmp/p635-red.log 2>&1; echo "exit=$?"
grep -c '^--- FAIL:' /tmp/p635-red.log                     # 2
grep -c '^--- PASS:' /tmp/p635-red.log                     # 0
grep -c 'no tests to run' /tmp/p635-red.log                # 0
grep -c 'build failed' /tmp/p635-red.log                   # 0
grep -c 'panicked: runtime error: index out of range' /tmp/p635-red.log   # 5（矩阵 3 条 + 渲染 2 条，各一行）
```
预期 `exit=1`：两条测试各一条 `--- FAIL`，失败行形如
`single line over budget: middleLines(1 lines, budget 5) panicked: runtime error: index out of range [1] with length 1`。
任何编译错误或 `no tests to run` → `STOP 5`。

### Step 2: 生产修复（在 hidden 计算前加边界守卫）

本步只有 **1 个 EDIT 块**（`pkg/memory/instruction.go`）。本步结束后**累计补丁块数 = 2**（= `K_total`）。

<!-- EDIT pkg/memory/instruction.go -->
Find:
```go
	tailStart = len(lines)
	for i := len(lines) - 1; i >= 0; i-- {
		if startAt[i] >= tailTarget {
			tailStart = i
			continue
		}
		break
	}
	hidden := startAt[tailStart] - startAt[headCount] - len(lines[headCount])
```
Replace:
```go
	tailStart = len(lines)
	for i := len(lines) - 1; i >= 0; i-- {
		if startAt[i] >= tailTarget {
			tailStart = i
			continue
		}
		break
	}
	// A line that alone exceeds the budget leaves nothing to hide between the
	// two runs: the head already covers every line, or no line starts late
	// enough to open the tail. Cutting there would have to split a line in
	// half, which the numbered rows below cannot express, so the whole file
	// stays visible — the answer the overlapping cut gets below, too.
	if headCount >= len(lines) || tailStart >= len(lines) {
		return len(lines), len(lines), ""
	}
	hidden := startAt[tailStart] - startAt[headCount] - len(lines[headCount])
```

**Verify**：

```bash
cd "$TREE" && gofmt -l pkg/memory/instruction.go pkg/memory/instruction_test.go    # 无输出
cd "$TREE" && go_env go vet -tags fts5 ./pkg/memory                                # exit 0，无输出
cd "$TREE" && go_env go test -tags fts5 ./pkg/memory -run "$NEW2" -count=1 -v > /tmp/p635-green.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/p635-green.log      # 2
grep -c '^--- FAIL:' /tmp/p635-green.log      # 0
grep -c 'no tests to run' /tmp/p635-green.log # 0
grep -c 'if headCount >= len(lines) || tailStart >= len(lines)' pkg/memory/instruction.go   # 1
grep -c 'func Test' pkg/memory/instruction_test.go             # 63
grep -c 'middleLinesOutcome' pkg/memory/instruction_test.go    # 3（helper 文档注释 1 + 定义 1 + 调用 1）
wc -l pkg/memory/instruction.go                                # 863（基线 855）
```
预期 `exit=0`、`--- PASS` 计数 **2**、`--- FAIL` 计数 **0**、`no tests to run` 计数 **0**、`panicked:` 计数 **0**、vet 无输出。任一计数不符 → `STOP 5`。

### Step 3: 回归与收尾

```bash
cd "$TREE" && gofmt -l pkg/memory/instruction.go pkg/memory/instruction_test.go        # 无输出
cd "$TREE" && go_env go vet -tags fts5 ./pkg/memory                                    # exit 0
cd "$TREE" && go_env go test -tags fts5 ./pkg/memory -count=1                          # ok .../pkg/memory（无 FAIL）
cd "$TREE" && go_env go test -tags fts5 ./pkg/memory -run '^TestTieredSummaryRenderFallsBackForAHeadinglessSummary$|^TestTieredSummaryRenderKeepsProfileAndCutsCoreAndIndex$' -count=1 -v > /tmp/p635-tiered.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/p635-tiered.log          # 2
grep -c 'no tests to run' /tmp/p635-tiered.log     # 0
cd "$TREE" && go_env go test -tags fts5 ./pkg/run -run '^TestMemoryInstruction.*$' -count=1 -v > /tmp/p635-run.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/p635-run.log             # 5
grep -c 'no tests to run' /tmp/p635-run.log        # 0
cd "$TREE" && go_env go test -tags fts5 ./pkg/architecture -count=1                    # ok .../pkg/architecture
git status --porcelain -- pkg/memory/instruction.go pkg/memory/instruction_test.go     # 这两个文件
git diff --name-only                                                                   # 只有这两个文件
```
`./pkg/memory` 整包出现 FAIL → 若失败点落在本计划改的两个文件上按 `STOP 5` 停手；若落在 Out of scope 的 peer 文件上按 `STOP 6` 原样上报（不修、不回退、不绕过）。

## Test plan

参照 `instruction_test.go` 既有两条模式：`TestTieredSummaryRenderFallsBackForAHeadinglessSummary`（`:2760`，用 `newInstructionRoots` + `writeSummary` + `readSummaryWithManifest` 走真实入口）与 `TestTieredSummaryRenderKeepsProfileAndCutsCoreAndIndex`（`:2522`，替身摘要分段 + `injectedSummaryLines` 校验渲染出的行号与标记数）。不引 fake、不新建测试文件、不新增 import。

1. `TestMiddleLinesNeverCutsOutsideItsLines`（Step 1，红→绿）—— **缺陷回归 + 边界矩阵**：11 个 case，逐条 compare `(headCount, tailStart, marker)` 的期望值，并额外断言两个返回值都落在 `[0, len(lines)]`（越界即 `t.Errorf`）。
   - **缺陷回归（红态必崩溃的三条）**：`single line over budget`（`[400 字节]`，budget 5 → 期望 `(1,1,"")`）、`last line over budget`（`["a", 400 字节]` → `(2,2,"")`）、`wide line over budget`（`["第一行","second\r", 100 个宽字符]` → `(3,3,"")`：宽字符 3 字节/个，最后一行 300 字节，`headCount=1` 而 `tailStart` 停在 `len(lines)`）。
   - **既有语义不许变（绿态与红态都应 PASS 的对照 case）**：`fits`（(2,2,"")）、`exactly at the budget`（(1,1,"")）、`no lines`（(0,0,"")）、`empty lines`（(2,2,"")）、`first line over budget with a tail`（(2,2,"")：既有 `hidden <= 0` 放弃分支）、`over budget then blank lines`（(3,3,"")）、`zero budget`（(0,2,有标记)）、`long file still cut`（200 行 × 40 字节、budget 20 → `(1,199,有标记)`：证明守卫没有把所有正常切分都变成「全显示」）。
2. `TestSummaryRenderSurvivesALineOverBudget`（Step 1，红→绿）—— **真实调用链回归（两个入口各一条）**：
   - **无 `## ` 标题的单行摘要**：`writeSummary(root, strings.Repeat("x", ReadPathProjectTokenBudget*approxBytesPerToken+1000))`（8600 字节 > 1900×4 预算）→ `readSummaryWithManifest(root, ScopeProject, projectSummaryBudgets())`：不得 panic；`entry != nil`；`injectedSummaryLines` 拆回的行号恰 `[1]`、正文等于那整行、`markers == 0`（无假截断标记）。红态：`reading the summary panicked: runtime error: index out of range [1] with length 1`（接着的断言不再执行，所以 `ok=false` 分支跳过两者）。
   - **有标题摘要里一个核心段只有一行且超预算**：`["v1 summary","","## User Profile","- profile line","","## General Tips", 20000 个 g]` → 走 `tieredSummarySelection` 的 `middleLines(section.lines, allowance)`（`allowance` 来自 `SummaryCoreTokenBudget=1200` → 4800 字节）：不得 panic；`entry != nil`；`injectedSummaryLines` 里存在 `number == 7 && text == lines[6]`（整行可见，行号仍是文件的第 7 行）。红态：`reading the summary panicked: runtime error: index out of range [2] with length 2`。

边界与失败路径覆盖：`lines` 为空/全空串/恰好等于预算/远超预算的单行（首行、末行、中间、含 `\r`、含宽字符）/超预算后跟空行/零预算/正常长文件。三条既有调用点由 `TestSummaryRenderSurvivesALineOverBudget`（`:487` 与 `:545` 两个入口）+ 既有 `TestTieredSummaryRender*` 用例覆盖；`instruction_test.go:2777` 的直接调用点由 `./pkg/memory` 整包覆盖。

回归包与预期：`./pkg/memory` 整包 `ok`（63 条 `func Test` 全绿，含 630 的读行对齐截断用例、620 的 `TestThreadMemoryModeIsTenantScoped`、619 的阶段二隔离用例）；`./pkg/run -run '^TestMemoryInstruction.*$'` 恰 5 条 `--- PASS`（`RenderTurnInstruction` 的上层消费方）；`./pkg/architecture` 整包 `ok`。

## Done criteria

- [ ] 只有 2 个 In scope 文件被改动：`git status --porcelain -- pkg/memory/instruction.go pkg/memory/instruction_test.go` 只列出这两个（提交后为空）；`git diff --name-only` 里没有任何 Scope 外的文件。
- [ ] `gofmt -l pkg/memory/instruction.go pkg/memory/instruction_test.go` 无输出；`go vet -tags fts5 ./pkg/memory` exit 0。
- [ ] 新测试 2 条全绿：`-run "$NEW2"` 后 `grep -c '^--- PASS:'` = **2**、`grep -c '^--- FAIL:'` = **0**、`grep -c 'no tests to run'` = **0**、`grep -c 'panicked:'` = **0**；树内 `grep -c 'func TestMiddleLinesNeverCutsOutsideItsLines' pkg/memory/instruction_test.go` = **1**、`grep -c 'func TestSummaryRenderSurvivesALineOverBudget' pkg/memory/instruction_test.go` = **1**、`grep -c 'func middleLinesOutcome' pkg/memory/instruction_test.go` = **1**、`grep -c 'func Test' pkg/memory/instruction_test.go` = **63**。
- [ ] 生产侧计数：`grep -c 'if headCount >= len(lines) || tailStart >= len(lines)' pkg/memory/instruction.go` = **1**；`grep -c 'func middleLines' pkg/memory/instruction.go` = **1**；`grep -c 'middleLines(' pkg/memory/instruction.go` = **3**（定义 1 + 调用 2，调用点未变）；`grep -c 'startAt\[tailStart\] - startAt\[headCount\] - len(lines\[headCount\])' pkg/memory/instruction.go` = **1**；`grep -c 'if hidden <= 0' pkg/memory/instruction.go` = **1**；`wc -l pkg/memory/instruction.go` = **863**（基线 855，+8 行 = 5 行注释 + 3 行守卫，零删除）；`git diff --stat` 只显示这两个文件。
- [ ] 回归：`./pkg/memory` 整包 `ok`（无 FAIL）；`./pkg/memory -run '^TestTieredSummaryRenderFallsBackForAHeadinglessSummary$|^TestTieredSummaryRenderKeepsProfileAndCutsCoreAndIndex$' -v` 恰 **2** 条 `--- PASS`、`no tests to run` = **0**；`./pkg/run -run '^TestMemoryInstruction.*$' -v` 恰 **5** 条 `--- PASS`、`no tests to run` = **0**；`./pkg/architecture` 整包 `ok`。
- [ ] 未新增文件、未新增 import（`git diff --stat` 只有 `pkg/memory/instruction.go` 与 `pkg/memory/instruction_test.go`）、未改 `pkg/architecture/testdata/sqlite_sql_snapshot.json`。
- [ ] 提交按 `## Git workflow`：Conventional Commit + `git commit -s` + footer `Executed-by: <显示名>@<effort>`；未 push。

## STOP conditions

1. Step 0 的锚点/摘录与 `## Current state` 不符（内容漂移，不是行号移动）：例如 `middleLines` 的循环或 `hidden := ...` 那一行、`headLinesWithinTokens` 的守卫、`instruction_test.go` 的 import 块或文件末尾收尾三行与摘录对不上。
2. 前置计划 620 的契约缺失：`pkg/memory/instruction_test.go` 的 import 里没有 `errors`，或 `TestThreadMemoryModeIsTenantScoped` 不再断言 `ErrThreadNotFound`（说明 worktree 不含 620）。
3. 需要修改 Out of scope 文件才能让测试变绿 —— 尤其 `pkg/memory/truncate.go`（`MiddleTokens`/`tokenMarker`/`approxTokens`）、`pkg/memory/summary_budget.go`（想调预算常量）、`pkg/memory/recall.go`、`pkg/memory/instruction.go` 里 `middleLines` 之外的任何函数（想改渲染或模板）、`pkg/memory/jobs.go`（634 的文件）。**发现必须改它们 → 停下来报告，不要越界**。
4. 需要改模型可见文本/模板/截断标记文案、或需要改 `summaryBudgets` 常量/预算分配才能实现 —— 停止并报告；本计划契约是「行级切分下无中段可藏时整行可见」，不改文案、不改预算。
5. 同一处 Verify 修一次后第二次仍失败（例如两条新测试仍 panic、`--- PASS` 计数不是 2、`gofmt`/`vet` 不干净）→ 停止并附两次完整输出。
6. 回归失败点落在非本计划改动的 peer 文件上（`instruction_test.go` 里 620/630 的用例、`recall_test.go`、`pipeline_test.go`、`store_test.go`，或 `pkg/run` 的用例）→ 原样上报，不修、不回退、不绕过。
7. 发现 `middleLines` 或它的调用点还有第二处越界/错算（例如 `renderInjectedLines` 在返回 `(len,len,"")` 时也越界、或 `summaryManifestEntry` 对 `headCount==tailStart==len` 的处理不对）→ 停止并报告，不要顺手改 `renderInjectedLines`/`summaryManifestEntry*`（不在本计划契约内）。
8. 发现 `headLinesWithinTokens`（`instruction.go:716`）也有同类越界并想一起修 → 停止并报告：它按现有读码返回值恒在 `[0, len(lines)]`，若你实测到它真的越界，把复现输入与输出一并发回，不要自行扩大 scope。

## Maintenance notes

- **非功能权衡**：守卫只在既有「无中段可藏」的两种退化输入上生效，正常摘要的渲染路径与成本一字不变（无新增分配、无新增 I/O、无循环次数变化）；`middleLines` 仍是 O(len(lines)) 的两趟扫描，无时间/内存回归。
- **内存与 prompt 体积**：一条自身超过预算的长行会整行注入 prompt（上界 = 摘要文件里最长那一行的字节数）。这是行级切分模型下的刻意取舍（见 Owner decisions 第 2、7 条）：切开一行会破坏「渲染行 = 文件绝对行号」的引用与 `RecallSnapshotLine` 契约，丢掉整段则会让已存记忆无声消失。摘要的写入侧预算由 `pkg/memory/summary_budget.go` 管着，本计划不加新上限。
- **健壮性**：新守卫覆盖 `lines` 为空、全空串、超预算单行（首/末/中间/宽字符/`\r`）、超预算后跟空行、零预算；`recover` 包装只存在于测试里，生产代码不吞 panic。
- **跨平台**：纯字节/切片算术，无路径、无换行、无大小写敏感分支；`\r` 与多字节宽字符已在矩阵里覆盖（`startAt` 按字节累积，与 `strings.Join` 一致）。
- **reviewer 必查点**：① 守卫是否**在** `hidden := ...` **之前**且条件为 `headCount >= len(lines) || tailStart >= len(lines)`；② 返回 `(len(lines), len(lines), "")` 是否同时满足「整行可见 + 无标记 + 清单一致」（`renderInjectedLines` 在 `headCount==tailStart==len(lines)` 下渲染全部行、`summaryManifestEntry` 记录全部行）；③ 正常切分是否未改（`long file still cut` case 与既有 `TestTieredSummaryRenderKeepsProfileAndCutsCoreAndIndex` 的 3 个标记）；④ Step 1 红态是否是真实 panic 文案而不是 no tests；⑤ 是否没碰 `truncate.go`/模板/预算常量。
- **刻意延后**：给超预算单行加一个「按字节切行」的降级渲染（会牵动 `renderInjectedLines`、`RecallSnapshotLine`、引用/清单契约与 `pkg/memory/recall.go`，属于另一份计划）；`tieredSummarySelection` 里 `allowance` 的 `remaining -= approxTokens(...)` 记账在使用「整行可见」兜底时会少扣超预算那段的字节（该段实际被注入但没有从 `remaining` 里扣除）——只在病态单行输入下出现，且下一个段的 `allowance` 只会更宽松而不会崩溃，本计划按契约不改预算记账，留给后续预算收敛计划。
- **回滚**：单条提交，`git revert` 即可；回滚后那两条新测试会重新 panic（属预期）。

## 评审记录

### 起草 dry-run 自验（作者实跑）

- **作者隔离树**：`python3 /tmp/memory-plans-gen/mktree.py /tmp/mem635 --from-tree /private/tmp/memory-plans-gen/base/post-633 --go`（真实路径 `/private/tmp/mem635`）。环境：`PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`、`FOREBRAIN_HOME="$PWD/.home"`、`GOTMPDIR="$PWD/.gotmp"`、`CGO_ENABLED=1`、`-tags fts5`，默认共享 `GOCACHE`。
- **块清单**（`replay.py --list-blocks` 实跑）：`1: edit pkg/memory/instruction_test.go (append helper + 2 tests)`、`2: edit pkg/memory/instruction.go (guard before hidden)` —— 共 **2 块**，目标文件全部在 In scope 内；`K_red = 1`、`K_total = 2`。
- **红态验证**（干净基线副本 + `replay.py --upto-block 1`，`OK 635-middle-lines-single-line-panic.md: edits=1 new_files=0 files=pkg/memory/instruction_test.go`）：
  ```
  gofmt -l pkg/memory/instruction_test.go  → 无输出
  go test -tags fts5 ./pkg/memory -run "$NEW2" -count=1 -v  → exit=1
  --- FAIL 计数 2 / --- PASS 计数 0 / 'no tests to run' 0 / 'build failed' 0
  instruction_test.go:2935: single line over budget: middleLines(1 lines, budget 5) panicked: runtime error: index out of range [1] with length 1
  instruction_test.go:2935: last line over budget: middleLines(2 lines, budget 5) panicked: runtime error: index out of range [2] with length 2
  instruction_test.go:2935: wide line over budget: middleLines(3 lines, budget 5) panicked: runtime error: index out of range [3] with length 3
  --- FAIL: TestMiddleLinesNeverCutsOutsideItsLines (0.00s)
  instruction_test.go:3001: headingless single line: reading the summary panicked: runtime error: index out of range [1] with length 1
  instruction_test.go:3001: section with one long line: reading the summary panicked: runtime error: index out of range [2] with length 2
  --- FAIL: TestSummaryRenderSurvivesALineOverBudget (0.00s)
  ```
  五条 panic 行对应三处越界形态（单行超预算 / 最后一行超预算 / 宽字符末行）与两个真实入口（整文件回退、核心段预算），失败原因就是根因本身；矩阵里其余 8 个对照 case 在红态下没有报错（它们走的是既有分支）。
- **绿态验证**（把两文件恢复成基线内容后 `replay.py` 全量回放：`OK ...: edits=2 new_files=0 files=pkg/memory/instruction.go,pkg/memory/instruction_test.go`）：
  - `gofmt -l pkg/memory/instruction.go pkg/memory/instruction_test.go` → 无输出；`go vet -tags fts5 ./pkg/memory` → exit 0；
  - `go test -tags fts5 ./pkg/memory -run "$NEW2" -count=1 -v` → `exit=0`、`--- PASS` **2**、`--- FAIL` **0**、`no tests to run` **0**、`panicked` 0；
  - `./pkg/memory` 整包 → `ok  github.com/forebrain-harness/forebrain-harness/pkg/memory  9.096s`（63 条 `func Test` 无 FAIL）；
  - `./pkg/memory -run '^TestTieredSummaryRenderFallsBackForAHeadinglessSummary$|^TestTieredSummaryRenderKeepsProfileAndCutsCoreAndIndex$' -v` → `exit=0`、`--- PASS` **2**、`no tests to run` **0**（既有分段预算渲染与整文件回退渲染一字未变）；
  - `./pkg/run -run '^TestMemoryInstruction.*$' -v` → `exit=0`、`--- PASS` **5**、`no tests to run` **0**；
  - `./pkg/architecture` 整包 → `ok  github.com/forebrain-harness/forebrain-harness/pkg/architecture  2.901s`；
  - 计数实跑：`if headCount >= len(lines) || tailStart >= len(lines)` = 1、`func Test` = 63、`middleLinesOutcome` = 3（注释 1 + 定义 1 + 调用 1）、`wc -l pkg/memory/instruction.go` = 863（基线 855，`diff` 只有 8 行新增 0 行删除：5 行注释 + 守卫 3 行）；`pkg/memory/instruction_test.go` = 3049 行（基线 2925，+124 行）。
- **反证（2 组 mutation，都在绿树上改生产代码、跑 `$NEW2` 后恢复）**：
  1. 把守卫条件改成 `headCount > len(lines) || tailStart > len(lines)`（等价于没有守卫）→ **2 FAIL**，panic 原文与红态逐字一致（`single line over budget: ... index out of range [1] with length 1` 等 5 行）。证明守卫条件的 `>=` 是承重的：边界正好落在「下标 == 长度」。
  2. 守卫里返回未夹紧的下标（`return headCount, tailStart, ""` 而不是 `len(lines), len(lines), ""`）→ **1 FAIL / 1 PASS**：`instruction_test.go:2984: wide line over budget: middleLines = head=1 tail=3 marker="", want head=3 tail=3 marker=false`。这一组同时说明：矩阵里逐 case 的期望值断言是承重的（半截隐藏被它抓到）；而渲染用例只钉「不 panic + 整行可见」，对「返回 (1,3)」这种半截答案不敏感（单行摘要 `len=1` 时 `(1,1)` 与 `(1,1)` 无差别；核心段 `len=2` 时 `keep(0,2)` 也全可见）——所以两条测试都要留，缺一不可。
- **测试片段三问自检**：
  1. helper 签名实读：`newInstructionRoots(t) (Roots, string)`（`instruction_test.go:26`）、`writeSummary(t, root Root, body string)`（`:41`）、`injectedSummaryLines(t, content) (numbers []int, texts []string, markers int)`（`:2495`，非 `N| text` 的行必须是 `tokenMarkerContents()`）、`readSummaryWithManifest(root, scope, budgets) (string, *ManifestEntry, error)`（`instruction.go:465`）、`projectSummaryBudgets() summaryBudgets`（`instruction.go:49` → `{700, 1200, 400}`）、`roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})`（既有用例用法）、`ReadPathProjectTokenBudget` = 1900（`instruction.go:24`）、`approxBytesPerToken` = 4（`truncate.go:9`，本包内可见）。
  2. fake/触发前置：两条测试都走**真实**的渲染链（真写 `memory_summary.md` 到 `t.TempDir()` 里的 project memory 根，再调 `readSummaryWithManifest`），不引 fake、不 stub；单位矩阵直接调包内 `middleLines`（未导出，但缺陷本体就在这里，且两条渲染用例证明它被真实入口到达）；`recover` 包装只用于把 panic 变成可读的失败行（见 Owner decisions 第 5 条），不修改被测函数的输入输出。
  3. 默认值不顶掉被测对象：`long` / `many` 夹具按「字节数确定」构造（`strings.Repeat`），预算按 `budget*4` 显式算，不依赖环境；渲染用例的长行长度写成 `ReadPathProjectTokenBudget*approxBytesPerToken+1000`（8600 字节 > 7600 字节预算），核心段长行固定 20000 字节（> `SummaryCoreTokenBudget*4 = 4800`），都刻意留出余量；case 名字写进失败信息，红态能一眼看出是哪条边界。
- **未跑项及原因**：`./...` 全仓全量（只按风险跑了 `./pkg/memory`、`./pkg/run` 的 5 条指令用例、`./pkg/architecture`；本机数据卷配额紧张，全仓耗时与体积不成比例）；TUI / Gateway / 前端（本计划只涉及 `pkg/memory` 的摘要渲染，TUI 与 Web 通过同一 `RenderTurnInstruction` 上层消费，未起真机）；`./pkg/memory -race`（不改并发结构）；真实模型会话（不改 prompt 文案）；Windows / Linux 真机（纯字节算术，无平台分支）。

### 第 1 轮独立冷读评审（VERDICT: APPROVE）

- **独立评审员（未参与起草）**：`VERDICT: APPROVE`，无 BLOCKER/MAJOR。独立在 `/tmp/p635-rv` 建树复跑：2 块/K_red=1/目标 ⊆ 2 文件；红态 `--upto-block 1` 2 FAIL/0 PASS/0 no-tests，5 条 panic 行与计划逐字一致（`[1] with length 1` / `[2] with length 2` / `[3] with length 3`，矩阵 3 条 + 渲染 2 条）；绿态 2 PASS、`TestTieredSummaryRender*` 2 PASS、`./pkg/memory` ok 9.480s、`./pkg/run -run '^TestMemoryInstruction.*$'` 5 PASS、`./pkg/architecture` ok 3.145s、`gofmt`/`go vet` 空；Step 0 计数逐条实跑全中；mutation 3 组（`>`→2 FAIL/5 panic、未夹紧返回→1 FAIL、守卫后移→2 FAIL）各自承重；语义穷举 193,260 组 `(shape,budget)`：基线 panic 条件 == 守卫条件、panic 输入修后恒返 `(len,len,"")`、非 panic 输入输出与基线逐字相同（0 例不符）；`grep startAt[` 只命中 `instruction.go`、无第二个调用方/同族实现；check_plan `ok=true errors=[]`。
- **CR635-01（MINOR，行号引用）**：已修 `pkg/memory/truncate.go:10`→`:9`、`TestTieredSummaryRenderKeepsProfileAndCutsCoreAndIndex` 的 `:2519`→`:2522`（两处）、`injectedSummaryLines` 的 `:2485`→`:2495`（三处）；不改任何回放块/计数。
- **CR635-02（MINOR，`middleLines` 文档注释旧口径）**：选方案 ①（不改函数级文档注释，保留守卫上方 5 行内联注释的承重说明），避免为纯注释更动生产行与 Done criteria 多处 `wc -l` 计数；已在此记录理由。
- **CR635-03（MINOR，守卫第一个析取被第二个蕴含）**：保持现状（与文档化的两个越界读点 `startAt[headCount]`/`lines[headCount]`、`startAt[tailStart]` 一一对应，且 Done criteria grep 串依赖完整条件）；评审穷举实测 `headCount == len(lines) && tailStart < len(lines)` 出现 0 次，无功能影响。
- **评审轮次**：full round = 1（首次冷读直接 APPROVE），无需闭环轮；3 条均为文档级/说明性。未跑项：`./...` 全仓、`-race`（不改并发结构）、真机 TUI/Web（只改 `pkg/memory` 摘要渲染）。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。两条新测试 2 PASS 且 `panicked:` 0（红态时正是 `index out of range`）、`pkg/memory` `ok 8.722s`、`pkg/architecture` `ok 2.571s`、两条分层摘要回归 2 PASS、`pkg/run -run '^TestMemoryInstruction.*$'` 5 PASS；计数全中（守卫行 1、`func middleLines` 1、`middleLines(` 3（调用点未变）、原式 1、`if hidden <= 0` 1、`instruction.go` 855→863 行、`instruction_test.go` `func Test` 63）。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-635-middle-lines-panic`，提交 `602ee7a7`（`fix(memory): keep every summary line when one line alone exceeds the cut budget`）。
- **收口**：ff-only 落 dev `602ee7a7`（未 push）；worktree/分支已删。
