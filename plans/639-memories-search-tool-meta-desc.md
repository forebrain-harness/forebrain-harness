# Plan 639: 修正 memories_search 的 ToolMeta 过期 substring 描述（626 上报的既有缺陷）

- **Generated and delivered by**: qkey/deepseek-flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (第 1 轮冷读直接 APPROVE；CR639-01/02 两条非阻塞记录均按「不改」处理)

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in the "STOP conditions" section occurs, stop and report — do not
> improvise. 不改 `plans/README.md`，不改本计划文件（状态由 reviewer 维护）。本计划是**既有缺陷补立**：626 计划在 Owner decisions #5 里上报、明确「非注释、只上报」的那条过期描述，由本计划收口——只改 `memoryMeta` 里 `memories_search` 的一句 `desc`（外加 1 条钉住它的回归测试）。
>
> **Drift check (run first)**:
> `git status --porcelain -- pkg/tool/session_tools.go pkg/tool/session_tools_test.go`
> 在从 `7d193fea` 切出的干净 worktree 里应为**空输出**。对照 `Current state` 逐段核对 `registerSessionAndMemoryTools` 里 `memoryMeta` 表的逐字摘录（`memories_search` 那条 `desc` 必须是 `Use when searching memories for a substring`）与 `TestMemoriesReadCapsOneCallAtToolReadMaxTokens` 的文件尾锚点（允许行号移动，也允许**前置计划** 626/630 在该文件其它段带来的变化——626 的两块是注释改写、630 的一块在 `session_tools_test.go`）。本计划要改的这一句与 `Current state` 内容不符 → `STOP 1`。

## Status

- **Priority**: P3
- **Effort**: S
- **Risk**: LOW（改的是工具元数据里的一句英文说明，不动工具行为、参数、schema、权限位或任何路由；只影响工具表显示与搜索）
- **Depends on**: `plans/626-memory-doc-and-dead-wrappers-cleanup.md`、`plans/630-memories-read-line-aligned-truncation.md`（两者改过 `pkg/tool/session_tools.go` / `pkg/tool/session_tools_test.go`）
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树为 Wave 6 公共基线 `/private/tmp/memory-plans-gen/base/post-633`，已含 605–633 全部最终块）

## Owner decisions

本批定死的契约（逐字执行，不给执行器留二选一）：

1. **新 `desc` 逐字定稿**（`pkg/tool/session_tools.go` 的 `memoryMeta` 表 `memories_search` 条目）：

   `Use when searching memories for the words a memory would contain`

   理由与用词约束：① 与同一张表里另外两个读者条目的句式一致（`Use when listing what memory files exist` / `Use when reading a specific memory file`），也直接对上模型可见的工具描述首句 `Search memories by the words a memory would contain, not an exact phrase`；② 不许出现 `substring`、不许用中点 `·`、不许暴露内部字段/SQL 表名/JSON 片段/工具名（`memories_read` 之类）；③ 这句是 `event.ToolMeta.Description`，被工具表（TUI 配置面板的工具选项、网关 `/tools` 列表的搜索框）读，所以必须是给用户看的话。
2. **`event.ToolMeta` 的其余字段一个都不动**：`ReadOnly: true`、`ConcurrencySafe: true` 保留；`Category` 仍由 `registerToolMeta(…, "memory", …)` 写成 `"memory"`。
3. **不改模型可见的工具描述**（`pkg/tool/session_tools.go:1306` 的 `llm.NewTool("memories_search", "Search memories by the words a memory would contain, not an exact phrase: …")`）：它本来就写对了「words … not an exact phrase」，本计划只改元数据里那句过期的话。若执行时发现它也有错（例如又出现 `substring`），停下按 `STOP 2` 上报，**不要在 `STOP 1` 之外的自行发挥**。
4. **回归测试逐字钉住新句子并反向断言不含 `substring`**：新增 `TestMemoriesSearchMetaDescribesTheWordSearch`（`pkg/tool/session_tools_test.go` 末尾追加），断言 `ToolMetaByName("memories_search")` 的 `Description` 逐字等于新句子、`NotContains "substring"`（用 `strings.Contains` 判）、`ReadOnly`/`ConcurrencySafe`/`Category` 不变。
5. **只改这一句 + 1 个测试**：不改 `memoryMeta` 表里其它条目、不改 `registerToolMeta`、不改 `pkg/gateway` / `pkg/tui` 里读 `meta.Description` 的消费者（它们读的是同一份 `event.ToolMeta`，值变了就对上了，无代码改动）。

## Why this matters

- **用户看得见的错话**：`event.ToolMeta.Description` 是工具表给用户看和给用户搜的那句话——TUI 配置面板的工具选择器（`pkg/tui/config_panel.go` 的 `configToolOptions` 把 `meta.Description` 放进每个 `configToolOption`）和网关 `/tools` 列表的搜索框（`pkg/gateway/api_extra_workspace.go` 的 `toolMetaMatches` 就在 `meta.Description` 上做子串匹配）都读它。今天它写着 `Use when searching memories for a substring`，而 `memories_search` 早已是**按词召回 + 相关度排序**（整词/分词 term 命中、BM25、弱匹配丢弃）的搜索，不是子串扫描：用户在工具表上读到一句与工具真实行为相反的话，在搜索框里按 `substring` 也搜得到这个工具，但工具根本不做子串搜索。
- **同时是模型侧与界面侧的口径来源**：同一份 meta 被 `pkg/tool/state.go` 的 `ToolMetas()` 排序后交付给所有读取方；描述与工具自身描述（`llm.NewTool` 那句「by the words a memory would contain, not an exact phrase」）互相打架，会让界面与模型看到两种说法。改一句话就消除这处矛盾，行为零风险。

## Root cause and evidence

因果链（每环都在基线树 `pkg/tool` 逐字核实）：

1. `pkg/tool/session_tools.go` 的 `registerSessionAndMemoryTools` 里，记忆工具注册前有一张 `memoryMeta` 表（形如 `map[string]struct { desc string; flags event.ToolMeta }`），第 103 行的 `memories_search` 条目 `desc` 逐字是 `"Use when searching memories for a substring"`（基线行号 `:103`）。
2. 注册循环（同一函数，`:110-115`）对表里的每个工具调用 `registerToolMeta(st, t, meta.desc, "memory", meta.flags)`。
3. `pkg/tool/registry.go:84-95` 的 `registerToolMeta` 把 `desc` 直接写进 `flags.Description`（`flags.Description = desc`），再从工具自身的 `InputSchema()` 填 `InputSchema`，最后 `st.RegisterToolMeta(flags)` 存进 `pkg/tool/state.go` 的 `s.toolMetas[name]`（`:1799-1806`）。
4. 读到它的人：`st.ToolMetaByName(name)`（`pkg/tool/permissions.go:880-888`）、`st.ToolMetas()`（`pkg/tool/state.go:1808-1820`）；下游 `pkg/tui/config_panel.go:157-166` 的 `configToolOptions` 与 `pkg/gateway/api_extra_workspace.go:289-295` 的 `toolMetaMatches` 都读 `meta.Description`。
5. 但 `memories_search` 的真实实现与模型可见描述（`pkg/tool/session_tools.go:1306`）说的是另一件事：`Search memories by the words a memory would contain, not an exact phrase: any shared word recalls it, the most relevant few return and weak matches are dropped, …`；搜索走的是检索索引（同一文件 `:1535-1542`：`backend.WithSearchIndex(runtime.Sess.DB())`，注释明说「a query recalls the memories that share a term with it, most relevant first」并「rather than falling back to substring matching」）。所以 `memoryMeta` 里这句 `desc` 是**旧实现的残留**，与现行语义相反。

基线树实跑复现（本计划 Step 1 的回归测试就是探针：它在改代码之前跑一次即可看到旧值）：

```
--- FAIL: TestMemoriesSearchMetaDescribesTheWordSearch
    session_tools_test.go:NNNN: memories_search meta description = "Use when searching memories for a substring", want "Use when searching memories for the words a memory would contain"
```

（同一句在全仓的唯一出现处：`grep -rn 'searching memories for a substring' pkg frontend editors` → **1 行**，就是 `pkg/tool/session_tools.go:103`（不含 `plans/` 目录里该既有缺陷的记录）。因此没有第二处要一起改。）

**竞争解释与排除**：

- 「`memories_search` 现在真的还是子串搜索」：排除。同一文件 `:1535-1542` 的注释与 `memory.NewScoped(...).WithSearchIndex(runtime.Sess.DB())` 说明它在 BM25 检索索引上按 term 召回；模型可见描述 `:1306` 也写「not an exact phrase」。而 `pkg/memory` 的检索实现在 626 计划后被整理过，`substring` 只剩在 `session_tools.go:1539` 这句「不再回退到子串匹配」的注释里。
- 「这句话是给模型看的工具描述，不是元数据」：排除。模型读到的是 `llm.NewTool(...)` 的整段描述（`:1306`），而 `memoryMeta` 的 `desc` 只经 `registerToolMeta` 进 `event.ToolMeta.Description`（`registry.go:89`），没有任何路径把它写给模型。

## Current state

`pkg/tool/session_tools.go` 是会话级工具（plan mode、todo、记忆工具、引用工具）的注册层；`pkg/tool/session_tools_test.go` 是它的单测（同包、无 testify，用 `t.Fatalf`）。以下摘录全部来自基线树。

- `pkg/tool/session_tools.go` 的 import 块（`:3-22`）——**本计划不改 import**：

```go
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/telemetry"
)
```

- `func registerSessionAndMemoryTools(a ToolAdder, st *State, rt *AgentToolRuntime) error`（`pkg/tool/session_tools.go:24`）里要改的那张表与注册循环（`:95-116`，本计划只改 `:103` 那一行的一个字符串）：

```go
		// The three readers are pure reads over the memories store: without
		// metadata the scheduler cannot see that and serializes every call.
		memoryMeta := map[string]struct {
			desc  string
			flags event.ToolMeta
		}{
			"memories_list":            {"Use when listing what memory files exist", event.ToolMeta{ReadOnly: true, ConcurrencySafe: true}},
			"memories_read":            {"Use when reading a specific memory file", event.ToolMeta{ReadOnly: true, ConcurrencySafe: true}},
			"memories_search":          {"Use when searching memories for a substring", event.ToolMeta{ReadOnly: true, ConcurrencySafe: true}},
			"memories_add_ad_hoc_note": {"Use when the user asks Forebrain Harness to remember, forget, or update something, or states a standing rule about how to work that outlives the current task", event.ToolMeta{}},
			// The citation tool writes no memory: it records provenance and
			// bumps usage counters. Bookkeeping, not a mutation — it never
			// prompts and never serializes behind other reads.
			memory.MemoryCitationToolName: {"Report the memory files your answer actually used, once per answer", event.ToolMeta{ReadOnly: true, ConcurrencySafe: true}},
		}
		for _, t := range tools {
			if meta, ok := memoryMeta[t.Name()]; ok {
				registerToolMeta(st, t, meta.desc, "memory", meta.flags)
			}
			_ = st.Register(a, t)
		}
```

- 模型可见的工具描述（`pkg/tool/session_tools.go:1306`，**本计划不改**，只作为口径依据）：

```go
	search, err := llm.NewTool("memories_search", "Search memories by the words a memory would contain, not an exact phrase: any shared word recalls it, the most relevant few return and weak matches are dropped, so an empty result means nothing is stored on the subject. Each hit shows three lines around the match; read the file with memories_read for more.", func(ctx context.Context, input *memoriesSearchInput) (memory.SearchResponse, error) {
```

- `desc` 的去向：`pkg/tool/registry.go:84-95` 的 `registerToolMeta`（不改）：

```go
func registerToolMeta(st *State, tool *llm.Tool, desc, category string, flags event.ToolMeta) {
	if st == nil || tool == nil {
		return
	}
	flags.Name = tool.Name()
	flags.Description = desc
	flags.Category = category
	if schema, err := json.Marshal(tool.InputSchema()); err == nil {
		flags.InputSchema = schema
	}
	st.RegisterToolMeta(flags)
}
```

- 读取方（不改，只说明影响面）：`pkg/tool/state.go:1799-1806` 的 `RegisterToolMeta` 与 `:1808-1820` 的 `ToolMetas()`（按 `Name` 排序返回全部 meta）、`pkg/tool/permissions.go:880-888` 的 `ToolMetaByName`；下游 `pkg/tui/config_panel.go:163` 的 `out = append(out, configToolOption{Name: meta.Name, Description: meta.Description})`、`pkg/gateway/api_extra_workspace.go:291-295` 的 `toolMetaMatches`（在 `meta.Name` 与 `meta.Description` 上做子串匹配）。
- `pkg/tool/session_tools_test.go` 的 import 块（`:3-22`）逐字——**注意：本文件没有 testify**，新测试只用 `t.Fatalf` 与已 import 的包（`strings` 已导入）：

```go
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/testkit"
)
```

- 可复用的现有测试 helper（都在同包 `tool` 的既有测试文件里，**不改**它们）：
  - `func memoryEnabledRuntime(t *testing.T) (*AgentToolRuntime, *State)`（`pkg/tool/memory_citation_test.go:20-33`）：真 sqlite（`state.OpenStateForTest`）+ `cfg.Features.Memories = boolRef(true)` + `ProjectKey: testMemoryProjectKey`，返回的 `*State` 记着 meta、`rt` 是记忆工具注册的闸门。
  - `type toolCollector struct { tools []*llm.Tool }` 与 `func (c *toolCollector) AddTool(tool *llm.Tool) error`（`pkg/tool/memory_citation_test.go:246-254`）：记录注册进去的工具，当 `ToolAdder` 用。
  - 参照写法（本计划照抄这一条的结构）：`TestMemoryCitationToolMetaIsReadOnlyAndConcurrencySafe`（`pkg/tool/memory_citation_test.go:123-139`）：`rt, st := memoryEnabledRuntime(t)` → `registerSessionAndMemoryTools(adder, st, rt)` → `st.ToolMetaByName(...)` 取 meta 断言。
  - 本文件已有的 `-run` 目标：`TestMemoriesReadCapsOneCallAtToolReadMaxTokens`（`pkg/tool/session_tools_test.go:1936`，文件最后一个函数）——新测试追加在它之后。
- 项目约定：`gofmt` 干净是硬要求；Conventional Commits + `git commit -s`（DCO）+ footer `Executed-by: qkey/deepseek-flash@max`；面向用户的文案一律英文短句、**不用中点 `·`**、不暴露内部字段/SQL/JSON 片段；注释沿用文件风格（英文）。

## Commands you will need

设 `WT` 为派发方给你的 worktree 根（如 `.worktrees/plan-639`），`MAIN_CHECKOUT` 为主检出路径（派发方告知；命令里不要写死绝对家目录）。

```bash
# worktree 准备（只在缺件时做一次）：third_party 取回件是软链（本计划不碰 gateway embed，但 ./pkg/architecture 会读）
cd "$WT"
for n in libtokenizers pdfium; do [ -e "third_party/$n" ] || ln -sfn "$MAIN_CHECKOUT/third_party/$n" "third_party/$n"; done
```

```bash
# Go 测试的公共环境前缀。TREE / PKG_CONFIG_PATH / go_env 都是 shell 状态：
# 每开一个新 shell 都要先跑一遍这三行，下面 A/B 与表格里的命令都依赖它们。
export TREE="$WT"
export PKG_CONFIG_PATH="$TREE/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
go_env() { FOREBRAIN_HOME="$(mktemp -d)" GOTMPDIR="${TMPDIR:-/tmp}" CGO_ENABLED=1 "$@"; }
```

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l pkg/tool/session_tools.go pkg/tool/session_tools_test.go` | 无输出（exit 0） |
| vet | `cd "$TREE" && go_env go vet -tags fts5 ./pkg/tool` | exit 0，无输出 |
| 焦点测试（本计划新增 1 条） | 下方代码块 A 的命令 | exit 0；`grep -c '^--- PASS:'` 恰等于 1，`! grep -q 'no tests to run'` |
| 同族回归（记忆工具 meta 与记忆工具用例） | 下方代码块 B 的命令 | exit 0；`grep -c '^--- PASS:'` 恰等于 4，`grep -c '^--- FAIL:'` 为 0 |
| 归属包回归 | `cd "$TREE" && go_env go test -tags fts5 ./pkg/tool -count=1` | `ok`（约 35–60s，单条 < 3 分钟） |
| 架构门禁 | `cd "$TREE" && go_env go test -tags fts5 ./pkg/architecture -count=1` | `ok`（约 4–14s） |

```bash
# A：焦点（1 个用例）
cd "$TREE" && go_env go test -tags fts5 ./pkg/tool -count=1 -v \
  -run '^TestMemoriesSearchMetaDescribesTheWordSearch$' > /tmp/plan639-focus.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan639-focus.log; grep -c '^--- FAIL:' /tmp/plan639-focus.log; ! grep -q 'no tests to run' /tmp/plan639-focus.log

# B：同族回归（记忆工具 meta 的既有守卫 + 本计划新增）
cd "$TREE" && go_env go test -tags fts5 ./pkg/tool -count=1 -v \
  -run '^TestMemoryCitationToolMetaIsReadOnlyAndConcurrencySafe$|^TestMemoryCitationToolRegisteredUnderMemoryGate$|^TestMemoriesReadCapsOneCallAtToolReadMaxTokens$|^TestMemoriesSearchMetaDescribesTheWordSearch$' \
  > /tmp/plan639-family.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan639-family.log; grep -c '^--- FAIL:' /tmp/plan639-family.log; ! grep -q 'no tests to run' /tmp/plan639-family.log
```

## Scope

**In scope**（只许修改这两个文件，硬边界）：

- `pkg/tool/session_tools.go`
- `pkg/tool/session_tools_test.go`

**Out of scope**（不要碰，哪怕看起来相关）：

- `plans/README.md` 与本计划文件（状态由 reviewer 维护）。
- `pkg/tool/session_tools.go:1306` 的 `llm.NewTool("memories_search", …)` 模型可见描述（见 Owner decisions 3）；任何工具的参数、schema、handler、`enum`、`jsonschema_description`。
- `pkg/tool/registry.go` 的 `registerToolMeta`、`pkg/tool/state.go` 的 `RegisterToolMeta`/`ToolMetas`、`pkg/tool/permissions.go` 的 `ToolMetaByName`（读侧一律不改）。
- `pkg/tui/config_panel.go`、`pkg/gateway/api_extra_workspace.go`（读 `meta.Description` 的消费者，值变了就自动对上，无需改代码，`STOP 3` 覆盖）。
- `pkg/tool/memory_citation_test.go`、`pkg/tool/request_permissions_test.go`、`pkg/tool/registry_test.go` 等提供 helper（`memoryEnabledRuntime`、`toolCollector`、`boolRef`）的既有测试文件：**只调用、不修改**。
- 其它 `memoryMeta` 条目（`memories_list` / `memories_read` / `memories_add_ad_hoc_note` / citation）的 `desc`：一个字都不改。

## Git workflow

在派发方提供的 worktree（形如 `.worktrees/plan-639`）内工作，**不要自己创建 worktree**。按逻辑单元提交（Conventional Commits，例如 `fix(tool): describe memories_search as a word search in its tool meta`），提交用 `git commit -s`（DCO）并带 footer `Executed-by: qkey/deepseek-flash@max`（必须能过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。**永不 push、永不 merge 到用户分支**。本计划不涉及 SQL 字面量与状态库结构，**不需要**再生 `pkg/architecture/testdata/sqlite_sql_snapshot.json`。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

```bash
cd "$WT"
git status --porcelain -- pkg/tool/session_tools.go pkg/tool/session_tools_test.go
grep -n 'searching memories for a substring' pkg/tool/session_tools.go
grep -rn 'searching memories for a substring' pkg frontend editors | wc -l
grep -c '"memories_search":' pkg/tool/session_tools.go
grep -c '^func registerSessionAndMemoryTools' pkg/tool/session_tools.go
grep -c '^func registerToolMeta' pkg/tool/registry.go
grep -c '^func (s \*State) ToolMetaByName' pkg/tool/permissions.go
grep -c '^func (s \*State) ToolMetas' pkg/tool/state.go
grep -c '^func memoryEnabledRuntime' pkg/tool/memory_citation_test.go
grep -c '^type toolCollector' pkg/tool/memory_citation_test.go
grep -c '^func TestMemoriesReadCapsOneCallAtToolReadMaxTokens' pkg/tool/session_tools_test.go
grep -c '^func Test' pkg/tool/session_tools_test.go
grep -c 'require\.' pkg/tool/session_tools_test.go
```

在干净 worktree 上的实跑期望（作者在基线树 post-633 核过）：

- 第一条：空输出。
- `grep -n 'searching memories for a substring' pkg/tool/session_tools.go` → **恰 1 行**（基线是 `:103`，整行逐字为 `\t\t\t"memories_search":          {"Use when searching memories for a substring", event.ToolMeta{ReadOnly: true, ConcurrencySafe: true}},`）。
- `grep -rn … | wc -l` → **1**（全仓唯一出现处；`plans/` 目录下的计划记录不算）。
- `grep -c '"memories_search":'` → **1**（`memoryMeta` 表里那一条目）。
- 第 5–10 条（符号存在性）→ 各 **1**：`registerSessionAndMemoryTools`、`registerToolMeta`、`ToolMetaByName`、`ToolMetas`、`memoryEnabledRuntime`、`toolCollector` 都只有一个定义；`grep -c '^func TestMemoriesReadCapsOneCallAtToolReadMaxTokens'` 也是 **1**（本计划的追加锚点就在这个函数结尾）。
- `grep -c '^func Test' pkg/tool/session_tools_test.go` → **46**（本计划新增后为 47）。
- `grep -c 'require\.' pkg/tool/session_tools_test.go` → **0**（这个测试文件不用 testify，新测试必须用 `t.Fatalf`，别引入 `require`）。

任何一条与上面不符（内容不符，不是行号移动）→ `STOP 1`。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

1 个 EDIT 块：在 `pkg/tool/session_tools_test.go` 文件末尾的 `TestMemoriesReadCapsOneCallAtToolReadMaxTokens` 结尾之后追加 `TestMemoriesSearchMetaDescribesTheWordSearch`。

**本步只加测试，验证预期失败**；本步结束后累计补丁块数 = **K_red = 1**（`python3 /tmp/memory-plans-gen/replay.py --plan <本计划> --tree <副本> --upto-block 1` 机械验证：只回放这 1 个测试块，不含任何生产块）。

<!-- EDIT pkg/tool/session_tools_test.go -->
Find:
```go
	if !part.Truncated {
		t.Fatal("a line range leaving the rest of the file behind must report truncated")
	}
}
```
Replace:
```go
	if !part.Truncated {
		t.Fatal("a line range leaving the rest of the file behind must report truncated")
	}
}

// The memories_search tool meta is what the tool table shows and searches, so
// it says what the search does: it recalls the words a memory contains, not a
// substring inside one (plan 639).
func TestMemoriesSearchMetaDescribesTheWordSearch(t *testing.T) {
	rt, st := memoryEnabledRuntime(t)
	if err := registerSessionAndMemoryTools(&toolCollector{}, st, rt); err != nil {
		t.Fatalf("registerSessionAndMemoryTools: %v", err)
	}
	meta, ok := st.ToolMetaByName("memories_search")
	if !ok {
		t.Fatal("memories_search missing from the tool metadata")
	}
	const want = "Use when searching memories for the words a memory would contain"
	if meta.Description != want {
		t.Fatalf("memories_search meta description = %q, want %q", meta.Description, want)
	}
	if strings.Contains(meta.Description, "substring") {
		t.Fatalf("memories_search meta description still claims a substring search: %q", meta.Description)
	}
	// The flags the scheduler and the mode guard read stay as they were.
	if !meta.ReadOnly || !meta.ConcurrencySafe || meta.Category != "memory" {
		t.Fatalf("memories_search metadata = %+v, want read-only, concurrency-safe, category memory", meta)
	}
}
```

**Verify（红态）**——此步必须失败，且失败必须是**断言失败**（`t.Fatalf` 打出的旧值原文），不是 `build failed`、不是 `no tests to run`：

```bash
cd "$TREE" && go_env go test -tags fts5 ./pkg/tool -count=1 -v -run '^TestMemoriesSearchMetaDescribesTheWordSearch$' > /tmp/plan639-red.log 2>&1; echo "exit=$?"
grep -c '^--- FAIL:' /tmp/plan639-red.log   # 期望 1
grep -c '^--- PASS:' /tmp/plan639-red.log   # 期望 0
grep -q 'build failed' /tmp/plan639-red.log && echo "BAD: build failed"
! grep -q 'no tests to run' /tmp/plan639-red.log
grep -F 'memories_search meta description = "Use when searching memories for a substring"' /tmp/plan639-red.log
```

红态失败原文必须是（作者在基线树实测；`NNNN` 是行号，以你的树为准，其余逐字）：

```
--- FAIL: TestMemoriesSearchMetaDescribesTheWordSearch (0.00s)
    session_tools_test.go:NNNN: memories_search meta description = "Use when searching memories for a substring", want "Use when searching memories for the words a memory would contain"
```

### Step 2: 改 `memoryMeta` 里的那一句 `desc`

1 个 EDIT 块（只改字符串；同一行里的 `ReadOnly`/`ConcurrencySafe` 与表里其它条目一个字不动）。本步完成后**全部块数 = K_total = 2**。

<!-- EDIT pkg/tool/session_tools.go -->
Find:
```go
			"memories_search":          {"Use when searching memories for a substring", event.ToolMeta{ReadOnly: true, ConcurrencySafe: true}},
```
Replace:
```go
			"memories_search":          {"Use when searching memories for the words a memory would contain", event.ToolMeta{ReadOnly: true, ConcurrencySafe: true}},
```

**Verify**（焦点转绿）：

```bash
cd "$TREE" && go_env go test -tags fts5 ./pkg/tool -count=1 -v \
  -run '^TestMemoriesSearchMetaDescribesTheWordSearch$' > /tmp/plan639-green.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/plan639-green.log   # 期望 1
grep -c '^--- FAIL:' /tmp/plan639-green.log   # 期望 0
! grep -q 'no tests to run' /tmp/plan639-green.log
gofmt -l pkg/tool/session_tools.go pkg/tool/session_tools_test.go   # 无输出
```

### Step 3: 回归与门禁

```bash
cd "$TREE"
go_env go test -tags fts5 ./pkg/tool -count=1 -v \
  -run '^TestMemoryCitationToolMetaIsReadOnlyAndConcurrencySafe$|^TestMemoryCitationToolRegisteredUnderMemoryGate$|^TestMemoriesReadCapsOneCallAtToolReadMaxTokens$|^TestMemoriesSearchMetaDescribesTheWordSearch$' \
  > /tmp/plan639-family.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/plan639-family.log   # 期望 4
grep -c '^--- FAIL:' /tmp/plan639-family.log   # 期望 0
go_env go test -tags fts5 ./pkg/tool -count=1          # ok（约 35–60s）
go_env go test -tags fts5 ./pkg/architecture -count=1  # ok（约 4–14s）
go_env go vet -tags fts5 ./pkg/tool                   # exit 0，无输出
grep -c 'searching memories for a substring' pkg/tool/session_tools.go   # 期望 0
```

（`Commands you will need` 的代码块 B 用的是 4 个用例的同一条 `-run`；若你只想跑其中的记忆 meta 守卫，可把 B 整段照抄即可，PASS 计数以本步的 **4** 为准。）

## Test plan

| 测试名 | 覆盖 |
|---|---|
| `TestMemoriesSearchMetaDescribesTheWordSearch` | 缺陷回归：走真实注册路径（`memoryEnabledRuntime` + `registerSessionAndMemoryTools` → `registerToolMeta` → `st.RegisterToolMeta`），断言 `ToolMetaByName("memories_search")` 的 `Description` 逐字等于 `Use when searching memories for the words a memory would contain`、**不含** `substring`、且 `ReadOnly`/`ConcurrencySafe`/`Category == "memory"` 三项不变（钉住 flags 没被顺手改） |

侧护栏（两侧都必须绿）：`TestMemoryCitationToolMetaIsReadOnlyAndConcurrencySafe`（同族 meta 守卫：citation 的只读 + 并发安全 + category 仍是 `memory`，并确认 `memories_read` 仍登记着）、`TestMemoryCitationToolRegisteredUnderMemoryGate`（记忆闸门：memory 开 → 注册，关 → 不注册）、`TestMemoriesReadCapsOneCallAtToolReadMaxTokens`（630 刚钉住的读上限行为，即本文件里 `memories_search` 的同族工具没有被本计划误伤）。

参照的现有测试模式：`TestMemoryCitationToolMetaIsReadOnlyAndConcurrencySafe`（`pkg/tool/memory_citation_test.go:123`）——同一个 `memoryEnabledRuntime` + `toolCollector` + `registerSessionAndMemoryTools` + `ToolMetaByName` 组合。

回归包与预期：`./pkg/tool` 全量 `ok`（约 35–60s）、`./pkg/architecture` 全量 `ok`（约 4–14s）、`go vet -tags fts5 ./pkg/tool` exit 0、两个目标文件 `gofmt -l` 无输出。

## Done criteria

- [ ] `git status --porcelain -- pkg/tool/session_tools.go pkg/tool/session_tools_test.go` 恰为 2 行（这两个文件）；`git diff --name-only -- pkg/tool` 不含这两个文件以外的路径。
- [ ] `grep -c '^func Test' pkg/tool/session_tools_test.go` → **47**（既有 46 + 新增 1）。
- [ ] `grep -cE '^func TestMemoriesSearchMetaDescribesTheWordSearch\(t \*testing\.T\) \{$' pkg/tool/session_tools_test.go` → **1**。
- [ ] `grep -Fc 'searching memories for a substring' pkg/tool/session_tools.go` → **0**；`grep -rn 'searching memories for a substring' pkg frontend editors | wc -l` → **0**（全仓无残留）。
- [ ] `grep -Fc '"Use when searching memories for the words a memory would contain"' pkg/tool/session_tools.go` → **1**；同一句在 `pkg/tool/session_tools_test.go` → **1**（测试里逐字钉住同一句）。
- [ ] `grep -Fc 'memories_search' pkg/tool/session_tools.go` → **2**（`memoryMeta` 的 key 与 `llm.NewTool("memories_search", …)`；两条都在，本计划不增删出现次数）。
- [ ] 焦点测试：`-run` 见 Commands 代码块 A，`grep -c '^--- PASS:'` = **1**、`grep -c '^--- FAIL:'` = **0**、`no tests to run` 为 0、命令 exit 0。
- [ ] 同族回归：Step 3 的 4 个用例，`grep -c '^--- PASS:'` = **4**、`grep -c '^--- FAIL:'` = **0**、`no tests to run` 为 0、命令 exit 0。
- [ ] `go test -tags fts5 ./pkg/tool -count=1` → `ok`；`go test -tags fts5 ./pkg/architecture -count=1` → `ok`；`go vet -tags fts5 ./pkg/tool` exit 0 无输出；`gofmt -l pkg/tool/session_tools.go pkg/tool/session_tools_test.go` 无输出。
- [ ] 只改了两处：`git diff -U0 -- pkg/tool/session_tools.go | grep -c '^-[^-]'` → **1**（唯一被删的行就是那条 `"memories_search"` 条目）；`git diff -U0 -- pkg/tool/session_tools_test.go | grep -c '^-[^-]'` → **0**（纯追加，既有用例一行未改）。
- [ ] 未改 Out of scope：`git status --porcelain -- pkg/tool/memory_citation_test.go pkg/tool/registry.go pkg/tool/state.go pkg/tool/permissions.go pkg/tui/config_panel.go pkg/gateway/api_extra_workspace.go` → 空输出；`grep -Fc 'not an exact phrase' pkg/tool/session_tools.go` → **1**（模型可见描述原样未动）。

## STOP conditions

1. Step 0 的锚点/摘录与 `Current state` 不符（内容漂移，不是行号移动），或任一条计数与 Step 0 的期望不符（`searching memories for a substring` 不是 1 行、`^func Test` 不是 46、`require.` 不是 0 等）。
2. `memories_search` 的模型可见描述（`pkg/tool/session_tools.go:1306` 一带的 `llm.NewTool("memories_search", …)`）与 `Current state` 摘录不符，或它里面出现 `substring`/`exact phrase` 以外的旧口径——停在 `STOP 2` 报告，不要顺手改它（改它属 Out of scope）。
3. 完成本计划必须改 Out of scope 文件（例如要动 `pkg/tui/config_panel.go`、`pkg/gateway/api_extra_workspace.go`、`pkg/tool/memory_citation_test.go` 才能让测试或界面正确）——停下报告，不要偷偷改。
4. 架构门禁（`fanOutBudgets`/分层/SQL 快照/schema 迁移）或任何仓库守卫要求超出本计划契约（本计划不涉及 SQL 与状态库结构；若为此要你改快照或加迁移，停下）。
5. 同一 Verify 命令修一次后第二次仍失败 → 停止并附两次完整输出。
6. 回归失败点落在非本计划改动的 peer 文件上（例如别人正在改的 `pkg/tui/*`、`pkg/tool/memory_citation_test.go`、`pkg/run/*`）→ 原样上报，不修、不回退、不绕过。

## Maintenance notes

- **文案口径**：`memoryMeta` 的 `desc` 是 `event.ToolMeta.Description`，同时被 TUI 配置面板的工具选择器与网关 `/tools` 列表的搜索框（在 `meta.Description` 上做子串匹配）读取。以后 `memories_search` 的检索语义再变（例如改回子串、或改成向量检索），必须同步这一句和 `llm.NewTool` 的描述——两者说的是同一件事，本计划的回归测试只钉元数据那句（模型描述由别的测试覆盖）。
- **同族边界**：本计划只改这一句。`memoryMeta` 的其它 4 条（`memories_list` / `memories_read` / `memories_add_ad_hoc_note` / citation）的 `desc` 与 `ToolMeta` flags 都没问题，未改；`pkg/tool` 之外没有别处缓存或复制这句话（全仓 `grep -rn 'searching memories for a substring'` 只有这一处；`pkg/tui/overlays.go` 的 `"searching memories for " + queries` 是审批卡片的另一句，语义正确、不属于本缺陷）。
- **非功能面**：
  - 延迟/资源：无（一句常量字符串，注册期就已经在写 `ToolMeta` 了，长度从 40 字符变 63 字符）。
  - 健壮性/并发/取消：无改动；`registerToolMeta` 与 `state.toolMetas` 的加锁路径一字未动。
  - 跨平台：纯字符串，三种 OS 一致；无路径、无编码问题。
  - 用户可见文案：长度仍在同表其它条目同一量级（`memories_read` 那句 `Use when reading a specific memory file` 的 1.6 倍），英文短句、无中点、无内部字段；TUI/网关按 `meta.Description` 直接渲染，不需要新翻译键（这几条 `desc` 本身就是英文）。
- **刻意延后**：不把 `memoryMeta` 里 5 条 `desc` 抽成常量或做集中校验；没有第二处同型过期描述，加守卫属投机抽象。
- **回滚**：两个文件同一提交，`git revert <sha>` 即回滚；无数据、无迁移、无缓存残留。
- **reviewer 必查点**：① 新句子逐字是 `Use when searching memories for the words a memory would contain`（不含 `substring`、不含中点）；② flags 未变；③ 测试走真实注册路径而不是直接断言源码字符串；④ 模型可见的 `llm.NewTool` 描述没被顺手动过。

## 评审记录

### 起草 dry-run 自验（作者实跑）

- **基线树与副本**：公共基线 `/private/tmp/memory-plans-gen/base/post-633`（= `7d193fea` + 605–633 全部最终块）。专属副本都用 `python3 /tmp/memory-plans-gen/mktree.py <树> --from-tree /private/tmp/memory-plans-gen/base/post-633 --go` 建在 `/tmp` 内（`a639r` 做红态、`a639g` 做绿态与 mutation），跑完已删。
- **红态验证（`--upto-block 1`）**：干净副本 `a639r`，`python3 /tmp/memory-plans-gen/replay.py --plan plans/639-memories-search-tool-meta-desc.md --tree <a639r> --upto-block 1` → `OK …: edits=1 new_files=0 files=pkg/tool/session_tools_test.go`（只有测试块，无生产块）；`go test -tags fts5 ./pkg/tool -count=1 -v -run '^TestMemoriesSearchMetaDescribesTheWordSearch$'` → **exit=1，`--- FAIL:` 1，`--- PASS:` 0，`build failed` 0，`no tests to run` 0**，失败原文（作者实测 `session_tools_test.go:1999`）：
  - `session_tools_test.go:1999: memories_search meta description = "Use when searching memories for a substring", want "Use when searching memories for the words a memory would contain"`（旧值原文，证明基线里 `ToolMeta.Description` 确实还是那句过期的 substring 描述）
- **绿态验证（全量 2 块）**：干净副本 `a639g`，`replay.py --plan … --tree <a639g>` → `OK …: edits=2 new_files=0 files=pkg/tool/session_tools.go,pkg/tool/session_tools_test.go`（目标文件恰为两个 In scope 文件）；`gofmt -l` 对这两个文件无输出；结果：
  - 焦点 A → exit 0，`--- PASS:` **1**，`--- FAIL:` 0，`no tests to run` 0。
  - 同族回归（Step 3 的 4 个用例）→ exit 0，`--- PASS:` **4**（`TestMemoryCitationToolMetaIsReadOnlyAndConcurrencySafe`、`TestMemoryCitationToolRegisteredUnderMemoryGate`、`TestMemoriesReadCapsOneCallAtToolReadMaxTokens`、`TestMemoriesSearchMetaDescribesTheWordSearch`），`--- FAIL:` 0，`no tests to run` 0。
  - `go test -tags fts5 ./pkg/tool -count=1` → `ok …/pkg/tool 35.456s`；`go test -tags fts5 ./pkg/architecture -count=1` → `ok …/pkg/architecture 2.916s`（SQL 快照未变）；`go vet -tags fts5 ./pkg/tool` → exit 0，无输出。
  - Done criteria 里全部 grep 计数在 `a639g` 上逐条实跑并等于计划写的数字（`^func Test`=47、新函数精确模式=1、`searching memories for a substring`=0、全仓 grep=0、新句子在 `session_tools.go`/测试里各 1、`memories_search`=2、`not an exact phrase`=1）；两个目标文件的被删行计数（副本非 git 仓，用 `diff -u base <green> | grep -c '^-[^-]'` 代替 `git diff -U0`）：`session_tools.go` = **1**、`session_tools_test.go` = **0**（纯追加）。
- **反证（mutation）**：在绿态副本上故意改坏 2 处、跑焦点测试、跑完立即从备份恢复（每次 `diff -q` 确认已还原）：
  1. 把新 `desc` 改回 `Use when searching memories for a substring` → `TestMemoriesSearchMetaDescribesTheWordSearch` **FAIL**（`session_tools_test.go:1999: memories_search meta description = "Use when searching memories for a substring", want "…for the words a memory would contain"`）。
  2. 把该条目的 `event.ToolMeta{ReadOnly: true, ConcurrencySafe: true}` 改成 `event.ToolMeta{ReadOnly: true}`（丢掉并发安全位，句子仍是新的）→ 同一用例 **FAIL**（`session_tools_test.go:2006: memories_search metadata = {Name:memories_search Description:… Category:memory ReadOnly:true Destructive:false ConcurrencySafe:false … InputSchema:[…]}, want read-only, concurrency-safe, category memory`），证明确实钉住了 flags 没被顺手改。
- **测试片段三问自检**：① helper 签名实读——`memoryEnabledRuntime(t) (*AgentToolRuntime, *State)`（`pkg/tool/memory_citation_test.go:20`）、`type toolCollector` + `AddTool(tool *llm.Tool) error`（`:247`/`:251`）、`registerSessionAndMemoryTools(a ToolAdder, st *State, rt *AgentToolRuntime) error`（`pkg/tool/session_tools.go:24`）、`func (s *State) ToolMetaByName(name string) (event.ToolMeta, bool)`（`pkg/tool/permissions.go:880`）；新测试只用已 import 的 `strings` 与 `testing`，**无新增 import**、**不引入 testify**（该文件 `require.` 计数为 0）；② fake/触发前置——没有 fake：`memoryEnabledRuntime` 建真 sqlite（`state.OpenStateForTest`）并把 `Features.Memories` 打开（`boolRef(true)`），`ProjectKey: testMemoryProjectKey` 让 `batchProject(rt)` 为假，记忆工具才会进 `memoryMeta` 注册分支；`&toolCollector{}` 只做收集，不参与断言；③ mount/stub 默认值——`memoryEnabledRuntime` 的 `Home`/`WorkspaceRoot` 都是 `t.TempDir()`，不会顶掉被测对象，也不会写用户的真实 home；断言的 `meta.Description` 由被测的 `registerToolMeta` 写入，不是测试自己塞的值。
- **未跑及原因**：`go test ./...` 全仓全量（耗时超单条 3 分钟上限，按规则只跑受影响包 `./pkg/tool` 与 `./pkg/architecture`）；`./pkg/tui`、`./pkg/gateway` 全量未跑（读 `meta.Description` 的消费者只做渲染/子串匹配，无断言钉住这句旧文案：全仓 `grep -rn 'searching memories for a substring' pkg frontend editors` 只有 `session_tools.go:103` 一处，消费者测试里也没有该串）；前端未跑（本计划不触及 `frontend/`、`editors/`）；Windows/Linux 真机未跑（纯字符串常量，无平台相关逻辑）；真实模型会话（本改动不涉及模型行为，只改工具元数据里的英文说明）。

### 第 1 轮独立冷读评审（VERDICT: APPROVE）

- **独立评审员（未参与起草）**：`VERDICT: APPROVE`，无 BLOCKER/MAJOR。独立在 `/tmp/r639-*` 复跑：根因成立（`session_tools.go:103` 旧句 `"Use when searching memories for a substring"` 与 `:1306` 模型描述/`:1535-1542` `WithSearchIndex`+「no substring matching」注释及 `pkg/memory/backend.go:503-560` 语义相反）；影响面真实（`registerToolMeta` → `event.ToolMeta.Description` → `pkg/tui/config_panel.go:163/1840` 工具选择器渲染、`pkg/gateway/api_extra_workspace.go:291-295/340` `/tools` 搜索框按 meta.Description 过滤）；全仓 grep 旧句仅 `session_tools.go:103` 一处、绿树 0，无 fixture/golden 依赖；新句 `Use when searching memories for the words a memory would contain` 与同表兄弟句式一致、无中点/内部字段，flags 与 `:1306` 未动；新测试走真实注册路径 `memoryEnabledRuntime` → `registerSessionAndMemoryTools` → `registerToolMeta` → `ToolMetaByName` 且含反断言（不含 `substring`），mutation（去掉 `ConcurrencySafe`）→ `session_tools_test.go:2006` FAIL；2 块/K_red=1/目标 ⊆ 2 文件；红态 `--upto-block 1` 1 FAIL/0 PASS（原文行号 1999 与计划一致）、绿态焦点 1 PASS、同族 4 PASS、`./pkg/tool` ok 34.674s、`./pkg/architecture` ok 2.761s、vet 0、gofmt 空；check_plan 独立重跑 `ok=true errors=[] warnings=[]`；Done criteria 9 条 grep 绿树全对；STOP 1–6 闭合、无 `/Users/`、worktree 准备正确。
- **CR639-01（MINOR，非阻塞，不改）**：`pkg/gateway/api_extra_workspace.go:289-295` 注释口径不准（`toolMetaMatches` 实际读 `event.ToolMeta.Description`）——属既有注释问题，Out of scope 已排除 `pkg/gateway`，本计划不动；如需修另立计划。
- **CR639-02（MINOR，非阻塞，不改）**：`memoryMeta` desc 与 `:1306` `llm.NewTool` 描述是同一事实的两份文本（无集中校验守卫）——Maintenance notes 已如实说明并刻意不加守卫；若后续再改检索语义另起关联校验测试。
- **评审轮次**：full round = 1（首次冷读直接 APPROVE），无需闭环轮。未跑项：`./pkg/tui`、`./pkg/gateway` 全量（全仓无测试钉住旧文案，改动不改渲染/匹配代码）、全仓 `./...`、前端、真机界面（纯常量字符串）。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。新测试 1 PASS、`pkg/tool` `ok 34.467s`、`pkg/architecture` `ok 2.944s`、schema tag 守卫 `TestJSONSchemaDescriptionTagsSurviveReflection` PASS（`./pkg/llm` `ok 0.450s`）；grep 门全中（`^func Test` 47、旧文案全仓 0、新句源码与测试各 1、`memories_search` 2、`not an exact phrase` 1（模型可见描述原样）、删行 `session_tools.go` 恰 1 / 测试 0）。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-639-search-tool-desc`，提交 `ce796384`（`fix(tool): describe memories_search as a word search in its tool meta`）。
- **收口**：ff-only 落 dev `ce796384`（未 push）；worktree/分支已删。
