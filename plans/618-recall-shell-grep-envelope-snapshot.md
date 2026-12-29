# Plan 618: 修复 shell grep 真实 JSON 信封采集、跨平台命中解析与 grep 快照

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (round 1 REVISE → 修订 → 独立闭环评审 APPROVE)

> **Executor instructions**: 逐步执行本计划，每条 **Verify** 都跑并确认预期结果后再进入下一步。
> 遇到 `STOP conditions` 里的任何一条立即停止并原样上报，不得自行发挥或绕过。
> 不要修改 `plans/README.md` 与本计划文件（由 reviewer 维护状态）；不要动 Scope 之外的文件。
>
> **Drift check (run first)**:
> `git status --porcelain -- pkg/memory/recall.go pkg/memory/recall_test.go pkg/tool/semantic.go`
> 以及逐段对照本文 `## Current state` 的摘录（锚点是 `func 精确签名` + 短逐字摘录，`file:line` 只作参考，允许行号移动）。
> 本计划 **`Depends on` `plans/605-recall-path-manifest-readfile.md`**：605 已定稿并改动 `pkg/memory/recall.go` 的 `pathClean` / `collectManifests` / `parseNumberedLines` / `recordFileRead`，以及 `pkg/memory/recall_test.go` 的末尾新测试与 `TestMemoryRecallCitationAliasMatch` 夹具一行；**605 没有碰 `recordShellGrep`、grep 解析 helper、`mergeRecalled` 或 `pkg/memory/turn_reads_test.go`**。你的 worktree 必须从**已含 605 的 HEAD** 切出（或先把 605 合入），`Current state` 的摘录即按「已含 605」的树写就；`git status` 里 605 带来的改动属**预期**。
> 主树那份未提交的「Recall 未引用 Excerpt 单行改多行」修复与本计划**无关**：本计划不碰 `excerptOf` 本体，新测试只断言 `Snapshot.Lines` 与 `Tokens`，两种树都能精确回放。
> `## Current state` 里本计划**直接要改**的代码块摘录（`looksLikeGrepCommand`、`recordShellGrep`、`mergeRecalled` 尾部、`parseGroupedGrepHits` 循环头、`parseGrepHitLine`、`matchGrepCommand`、`semantic.go` import 块）：任一与你的树对不上（**内容漂移**，不是行号移动）→ 触发 STOP 1。

## Status

- **Priority**: P0
- **Effort**: M
- **Risk**: MED（改动落在召回收集器与 `pkg/tool` 语义过滤共用的命令判定：一处判定改错会同时影响「shell 输出压缩」与「召回采集」两侧；好在两侧逻辑等价由 `pkg/tool/semantic_test.go`（不改一字）与 `pkg/architecture` 门禁共同兜底；不写库、不迁数据、不改 schema、不改 SQL 字面量；回滚 = 回退提交）
- **Depends on**: `plans/605-recall-path-manifest-readfile.md`
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树含 605 已回放的 11 块补丁）

## Owner decisions（审计发现 F02、F05 的定死契约，不给执行器留二选一）

1. **共享命令判定（F02）**：`pkg/memory/recall.go` 导出 `func LooksLikeGrepCommand(command string) bool`（替换原私有的 `looksLikeGrepCommand`），语义与 `pkg/tool/semantic.go` 的 `matchGrepCommand` **逐字等价**：取 `lastPipelineSegment` 末段（含 pager 回退）、跳过 `VAR=val` 前缀与 `sudo`/`command`/`time` wrapper、取 `/` basename；`grep/egrep/fgrep/ack` 恒 true；`rg` 按 `hasGrepPattern`（含 `--files-with-matches` 或 `-l ` 或不含 `--files`）。`pkg/tool/semantic.go` 的 `matchGrepCommand` 改为 `return memory.LooksLikeGrepCommand(cmd)`（`pkg/tool` 已 import `pkg/memory`，无环、无新 fan-out 边）。`pkg/memory` 内新增三个私有 helper `grepLeadingUtilIs` / `grepHasPattern` / `grepLastPipelineSegment`（改名避免包内同名冲突）。`semantic.go` 的 `leadingUtilIs` / `hasGrepPattern` / `lastPipelineSegment` 仍各有其它调用点（见 Step 0 计数），**全部保留不动**。
2. **shell 结果解 JSON 信封（F02）**：`recordShellGrep` 先过 `LooksLikeGrepCommand(input.Command)`，不通过直接 `return nil`；随后取文本：`strings.TrimSpace(result)` 以 `{` 开头时 `json.Unmarshal` 出 `stdout`（解析失败 `return nil`，不把半段 JSON 当裸文本猜命中）；**不以 `{` 开头则原样使用 `result`**（裸文本兼容，`pkg/memory/recall_test.go` 与 `pkg/memory/turn_reads_test.go` 的既有裸 fixture 因此不改也全绿）。
3. **跨平台 `file:line:text` 拆分（F02）**：`parseGrepHitLine` 先 `strings.TrimSuffix(line, "\r")`；`strings.Cut(line, ":")` 后若 file 是**单字母**（Windows 盘符 `C:/...` / `C:\...`），再 Cut 一次把盘符冒号留在路径里；file 非空且**不以 `"` 开头**（挡 JSON 片段），**不再拒绝含空格路径**；行号仍取路径后第一个冒号段并 `Atoi`（≥1）。`parseGroupedGrepHits` 每行先 `strings.TrimSuffix(line, "\r")`。`parseGrepHits` / `parseRawGrepHits` 判据与代码不动。
4. **grep 快照与 Tokens（F05）**：`recordShellGrep` 按 `(scope|path)` 聚合本次**所有** shown hit（同 `(scope|path|line)` 去重保首个文本，按行号升序，上限 `RecallMaxSnapshotLines`），直接构造 `&RecallSnapshot{StartLine: lines[0].Number, Lines: []RecallSnapshotLine{{Number: hit.line, Text: clipLine(hit.text)}, ...}}`（**非连续、不重编号**）；`Excerpt: excerptOf(texts)`，`Tokens: approxTokens(len(strings.Join(texts, "\n")))`（>0）；`Scope`/`Path`/`Kind`/`Source: RecallSourceSearch`/`FirstSeen` 与现状一致；文件顺序按 hit 首现顺序输出（确定性）。`mergeRecalled` 在合并 Snapshot 与「最早到达者胜」那段之后补 `if existing.entry.Tokens == 0 && record.entry.Tokens > 0 { existing.entry.Tokens = record.entry.Tokens }`（只填 0，不动非零口径）。
5. **不改的契约**：`recordOfToolCall` 签名与 `case "shell"` 分派行不动；605 已改好的 `recordMemoryRead` / `parseNumberedLines` / `collectManifests` / `recordFileRead` / `pathClean` 不动，兄弟计划负责的 `unionSnapshots` 也不动；`pkg/tool/semantic_test.go` 与 `pkg/memory/turn_reads_test.go` 一字不改，作为外部回归尺。

## Why this matters

- **F02（P0，召回几乎全盲）**：`shell` 工具把结果持久化成 JSON 信封（`pkg/tool/shell_tool.go:711-715` 的 `{ "stdout": ..., "stderr": ..., "exit_code": ... }`，换行在 JSON 里是字面 `\n`），而 `recordShellGrep` 把这整串 JSON 直接丢给 `parseGrepHits`：结果只有一行且以 `{` 开头，裸行切分切不出行号、grouped 分支找不到行首两空格 → **0 命中**。真实库统计：6,107 条满足 grep 命令的 JSON 信封 shell 结果，命中记忆文件的 **0 条**。今天模型用 `grep` 读到的记忆全部不计入 recalled，`TurnMemoryReads`（同一条 `recordOfToolCall` 路径）也看不见 shell grep。修后：真实 grep 命中重新进召回账本，并可按行号引用高亮。
- **F05（P0，引用变 `Location not recorded`）**：即使解开了信封，grep-only 条目今天 `Snapshot == nil`、`Tokens == 0`、同文件只留第一条 hit，于是 `citationWindow` 对 `Snapshot == nil` 恒返回 `available=false`（模型引用它亲眼看到的行却被判不可用），UI 以 `Tokens > 0` 决定是否画 token，也永远不画；`mergeRecalled` 只在「更早到达」时改 `Tokens`，grep 先到（0）后全量读到达 → Snapshot 合并了但 `Tokens` 永远 0。修后：同文件所有 shown hit 都进快照（真实行号、非连续）、`Tokens > 0`、合并后不再被 0 覆盖。
- **F02 附带**：命令判定今天只认 `strings.Fields(cmd)[0]`，`/usr/bin/grep`、`FOO=1 grep`、`sudo grep`、`cmd | grep` 与 FilterGrep 真实压缩出来的 grouped 形状已经漂移；`C:/...:4:text` 被切在盘符 `C` 上、含空格路径被拒、CRLF grouped 头解析失败。修后两侧共用一把尺，路径解析跨平台对齐。

## Root cause and evidence

审计发现编号：**F02**（shell grep 采集没解 JSON 信封 + 命令判定/命中解析漂移）与 **F05**（grep 条目无 Snapshot、只留第一行、Tokens 恒 0 且合并后不刷新）。主控已实跑复现（全库 6,107 条信封结果命中 0）；本计划把它们固化成先红后绿的回归测试（见 `## 评审记录`）。

**F02 因果链**

1. 触发：`shell` 工具 handler 用 `json.Marshal(map[string]any{"stdout": ..., "stderr": ..., "exit_code": ...})` 返回结果（`pkg/tool/shell_tool.go:711-715`，`:749` `b, _ := json.Marshal(resultPayload)`）。持久化后 `state.ParseMessage` 的 `parsed.TextContent()` 得到的就是这串 JSON 文本。
2. 中间函数：`collectSession`（`recall.go:672-687`）把每个 assistant 消息的 tool call 交给 `recordOfToolCall`（`:790-804`）；`case "shell"`（`:799-800`）调 `recordShellGrep`（`:906-942`）。
3. `recordShellGrep` 只从 `args` 解 `command`（`:907-912`，`looksLikeGrepCommand` 只认 `strings.Fields(cmd)[0]` 是否 `grep/egrep/fgrep/ack/rg`），然后把**整串信封** `result` 交给 `parseGrepHits(result)`（`:913`）。
4. `parseGrepHits`（`:1023-1028`）判 grouped 靠 `strings.Contains(result, "matches in ") && strings.Contains(result, " files")` — 信封里 `"stdout": "3 matches in 1 files\n..."` 在 JSON 里含字面 `matches in ` 与 ` files`，反而**误判成 grouped**；随后 `parseGroupedGrepHits`（`:1044-1077`）按 `\n` 切分得到的是一行（JSON 转义没有真换行），行首不是两空格、`CutSuffix(")")` 也不成立 → 0 命中。非 grouped 的信封则走 `parseRawGrepHits` → `parseGrepHitLine`（`:1080-1094`）在第一个冒号处切出 `{"stdout"` 这类含空格/引号的「file」→ 拒绝 → 0 命中。
5. 症状（主控实测）：真实信封结果 `{"exit_code":0,"stderr":"","stdout":"<root>/MEMORY.md:10:rule ten\n..."}` → `recalled = 0`（见 Step 1 红态第一条断言原文 `recalled = 0, want the one grepped memory file: []`）。
6. 掩盖测试：`pkg/memory/recall_test.go:476` `TestMemoryRecallCollectShellGrep` 与 `pkg/memory/turn_reads_test.go:75-86` 都把**裸 grep 文本**（不是信封）塞进 `toolResult`，一直假绿。
7. 同族缺陷（同一函数，一并修）：① 命令判定漏 `/usr/bin/grep`、`FOO=1 grep`、`sudo grep`、`cat f | grep`，且把 `rg --files`（列路径不是命中）当 grep；② `parseGrepHitLine` 用 `strings.Cut(line, ":")` 切第一个冒号：`C:/memories/MEMORY.md:4:x` 解出 file=`C`、行号 `Atoi("/memories/MEMORY.md")` 失败 → 漏；且 `strings.Contains(file, " ")` 直接拒掉含空格路径；③ grouped 解析 `CutSuffix(line, ")")` 遇 CRLF 的 `\r` 失败。

**F05 因果链**

1. 触发：即使信封解开（或裸文本），`recordShellGrep` 用 `seen` 每个 `(scope|path)` 只保留**第一条** hit（`:917-924`），只填 `Excerpt: clipLine(hit.text)`（`:936`），`Snapshot` 为 nil、`Tokens` 为 0（`:925-939` 的 `RecalledEntry` 字面量里没有这两个字段）。
2. `citationWindow`（`:1214-1235`）第一行 `if entry.Snapshot == nil || len(entry.Snapshot.Lines) == 0 { return nil, false, "no source snapshot was recorded for this entry" }` → 引用被判 `Available=false`、`Window=nil`（UI 显示 `Location not recorded`）。
3. `mergeRecalled`（`:578-594`）只在 `record.at < existing.at` 时把 `record.entry.Tokens` 写进 existing：grep 先到（`Tokens=0`，at 更早）→ 后来的全量读 `at` 更大，那段不执行 → `Snapshot` 经 `unionSnapshots` 合并了，`Tokens` 永远 0。
4. 症状（主控实测）：引用模型刚 grep 到的第 10 行 → `Cited=1` 但 `Available=false`；`Tokens` 恒 0。
5. 掩盖测试：既有 shell grep 测试只断言 `Source` 与 `Excerpt`（`recall_test.go:494-529`），从不看 `Snapshot`/`Tokens`。

**已排除的竞争解释**：不是 `resolveFileToolPath` / `isMemoryFile` 的拒绝（同一路径在裸文本 fixture 下能进 recalled，既有 `TestMemoryRecallCollectShellGrep` 绿）；不是 `parseGrepHits` 的 grouped 判据写错（真实 FilterGrep 输出 `pkg/tool/semantic.go:280` 写作 `%d matches in %d files\n`，判据与它一致）；不是 `toolResultsOf` 没取到结果（`recordFileRead`/`memories_read` 走同一 map 正常）；不是 `TurnMemoryReads` 另一条路径（它调同一个 `recordOfToolCall`）。

## Current state

目标文件角色：`pkg/memory/recall.go` 是召回视图的唯一收集器（`MemoryRecall` 类型 + `NormalizeMemoryPath` 别名映射 + `RecallCollector` 与各 `record*` 采集函数 + grep 解析 helper）；`pkg/tool/semantic.go` 是模型可见输出压缩的语义过滤注册表（`matchGrepCommand` 决定 grep 输出是否被 `FilterGrep` 改写成 grouped 形状）；`pkg/memory/recall_test.go` 是收集器的夹具与回归集。以下摘录均实读自**已含 605 11 块补丁**的基线树（行号只作参考）：

- **`pkg/memory/recall.go`**（本计划直接要改的段）
  - import 块（`:14-27`）：`context`, `encoding/json`, `fmt`, `path`, `path/filepath`, `sort`, `strconv`, `strings`, `time`，空行后 `pkg/llm`、`pkg/state`。**本计划不需要新增 import**（不用 `regexp`，详见 Owner decisions 3）。
  - `mergeRecalled` 尾部（`:578-594`，F05 改动点）：
    ```go
    func mergeRecalled(merged map[string]*recalledSeed, record recalledSeed) {
    	name := record.entry.Scope + "|" + record.entry.Path
    	existing, ok := merged[name]
    	if !ok {
    		merged[name] = &record
    		return
    	}
    	existing.entry.Snapshot = unionSnapshots(existing.entry.Snapshot, record.entry.Snapshot)
    	if record.at > 0 && (existing.at <= 0 || record.at < existing.at) {
    		existing.entry.FirstSeen = record.entry.FirstSeen
    		existing.entry.Source = record.entry.Source
    		existing.entry.Kind = record.entry.Kind
    		existing.entry.Tokens = record.entry.Tokens
    		existing.entry.Excerpt = record.entry.Excerpt
    		existing.at = record.at
    	}
    }
    ```
  - `recordOfToolCall`（`:790-804`，**不改**，仅说明 `case "shell"` 已分发到 `recordShellGrep`）：
    ```go
    	case "shell":
    		return c.recordShellGrep(ctx, node, projectKey, agent, call.Function.Arguments, result, at, cwds)
    	default:
    		return nil
    	}
    }
    ```
  - `recordShellGrep`（`:900-942`，F02+F05 主改动点）：
    ```go
    func (c *RecallCollector) recordShellGrep(ctx context.Context, node sessionNode, projectKey string, agent, args, result string, at int64, cwds map[string]*sessionDir) []recalledSeed {
    	var input struct {
    		Command string `json:"command"`
    	}
    	if err := json.Unmarshal([]byte(args), &input); err != nil || !looksLikeGrepCommand(input.Command) {
    		return nil
    	}
    	hits := parseGrepHits(result)
    	if len(hits) == 0 {
    		return nil
    	}
    	seen := make(map[string]bool)
    	var records []recalledSeed
    	for _, hit := range hits {
    		scope, path, ok := c.resolveFileToolPath(ctx, node, projectKey, hit.file, cwds)
    		if !ok || seen[string(scope)+"|"+path] {
    			continue
    		}
    		seen[string(scope)+"|"+path] = true
    		records = append(records, recalledSeed{
    			entry: RecalledEntry{
    				Scope:  string(scope),
    				Path:   path,
    				Kind:   RecallKindForPath(path),
    				Source: RecallSourceSearch,
    				FirstSeen: RecallFirstSeen{
    					At:        rfc3339(at),
    					SessionID: node.id,
    					Agent:     agent,
    				},
    				Excerpt: clipLine(hit.text),
    			},
    			at: at,
    		})
    	}
    	return records
    }
    ```
    其文档注释（`:900-905`）现为：
    ```go
    // recordShellGrep folds a shell grep's shown hits. The command text decides
    // whether the result is grep output at all (the persisted arguments are the
    // only evidence); hit paths are filesystem paths and are resolved as such — a
    // hit that cannot be resolved from persisted data is skipped, never guessed.
    // Only the hits the result actually shows are recorded: the sampling caps mean
    // everything else never entered context.
    ```
  - `looksLikeGrepCommand`（`:994-1010`，F02 改动点）：
    ```go
    // looksLikeGrepCommand mirrors the semantic filter's own match: grep, egrep,
    // fgrep, ack, or ripgrep with a pattern. pkg/tool cannot be imported here (it
    // imports this package), so the small predicate is restated.
    func looksLikeGrepCommand(command string) bool {
    	fields := strings.Fields(strings.TrimSpace(command))
    	if len(fields) == 0 {
    		return false
    	}
    	switch fields[0] {
    	case "grep", "egrep", "fgrep", "ack":
    		return true
    	case "rg":
    		return len(fields) > 1
    	default:
    		return false
    	}
    }
    ```
  - `grepHit` / `parseGrepHits` / `parseRawGrepHits`（`:1013-1040`，**不改**，只为定位）：
    ```go
    // grepHit is one shown `file:line:text` hit.
    type grepHit struct {
    	file string
    	line int
    	text string
    }
    ```
  - `parseGroupedGrepHits` 循环头（`:1044-1050`，F02 CRLF 改动点）：
    ```go
    func parseGroupedGrepHits(result string) []grepHit {
    	var hits []grepHit
    	file := ""
    	for _, line := range strings.Split(result, "\n") {
    		if strings.HasPrefix(line, "  ") {
    ```
  - `parseGrepHitLine`（`:1079-1094`，F02 跨平台改动点）：
    ```go
    // parseGrepHitLine reads one `file:line:text` line.
    func parseGrepHitLine(line string) (grepHit, bool) {
    	file, rest, ok := strings.Cut(line, ":")
    	if !ok || file == "" || strings.Contains(file, " ") {
    		return grepHit{}, false
    	}
    	numberText, text, ok := strings.Cut(rest, ":")
    	if !ok {
    		return grepHit{}, false
    	}
    	number, err := strconv.Atoi(strings.TrimSpace(numberText))
    	if err != nil || number < 1 {
    		return grepHit{}, false
    	}
    	return grepHit{file: file, line: number, text: text}, true
    }
    ```
  - 可直接复用的同包既有 helper（**不要新写**）：`snapshotFromNumbered(lines []RecallSnapshotLine) *RecallSnapshot`（`pkg/memory/instruction.go:326`）；`snapshotLinesOf(lines []RecallSnapshotLine) []string`（`instruction.go:369`）；`clipLine(text string) string`（`recall.go:392`）；`excerptOf(lines []string) string`（`recall.go:405`）；`approxTokens(bytes int) int`（`pkg/memory/truncate.go:53`，`approxBytesPerToken = 4`）；常量 `RecallMaxSnapshotLines = 500`（`recall.go:161`）；`resolveFileToolPath`（`recall.go:977`，含记忆根包含判定）；`unionSnapshots`（`recall.go:599`，**不改**）；`sortedRecalled`（`recall.go:632-656`，会把有 Snapshot 的条目 `Excerpt` 重算为 `excerptOf(snapshotLinesOf(...))`，本计划依赖它保持既有测试 `TestMemoryRecallCollectShellGrep` 的 `Excerpt == "also standalone"` 断言）。
- **`pkg/tool/semantic.go`**（只改 `matchGrepCommand` 与其 import 块）
  - import 块（`:4-12`，全 stdlib，无 ext 组）：
    ```go
    import (
    	"fmt"
    	"path"
    	"regexp"
    	"runtime"
    	"sort"
    	"strconv"
    	"strings"
    )
    ```
  - 注册表里的 grep 行（`:32`，**不改**）：`{Name: "grep", Version: "1", Match: matchGrepCommand, Apply: FilterGrep},`
  - `matchGrepCommand`（`:135-138`，改动点）：
    ```go
    func matchGrepCommand(cmd string) bool {
    	return leadingUtilIs(cmd, "grep", "egrep", "fgrep", "ack") ||
    		(leadingUtilIs(cmd, "rg") && hasGrepPattern(cmd))
    }
    ```
  - `hasGrepPattern` / `leadingUtilIs` / `lastPipelineSegment`（`:146-217`，**全部保留不动**，迁移逻辑到 `pkg/memory` 时逐字对齐它们的实现）：
    ```go
    func hasGrepPattern(cmd string) bool {
    	return strings.Contains(cmd, "--files-with-matches") ||
    		strings.Contains(cmd, "-l ") ||
    		(!strings.Contains(cmd, "--files") && leadingUtilIs(cmd, "rg"))
    }
    ```
    ```go
    func leadingUtilIs(cmd string, names ...string) bool {
    	seg := lastPipelineSegment(cmd)
    	fields := strings.Fields(seg)
    	for len(fields) > 0 {
    		word := fields[0]
    		// Skip `VAR=value` prefixes and simple wrappers.
    		if strings.Contains(word, "=") && !strings.HasPrefix(word, "-") {
    			fields = fields[1:]
    			continue
    		}
    		if word == "sudo" || word == "command" || word == "time" {
    			fields = fields[1:]
    			continue
    		}
    		break
    	}
    	if len(fields) == 0 {
    		return false
    	}
    	base := fields[0]
    	if i := strings.LastIndexByte(base, '/'); i >= 0 {
    		base = base[i+1:]
    	}
    	for _, n := range names {
    		if base == n {
    			return true
    		}
    	}
    	return false
    }
    ```
    `lastPipelineSegment`（`:189-217` 的 `|` 切段 + 尾段 pager 回退 `{"head", "tail", "cat", "more", "less", "tee", "sort", "uniq"}`）在 Step 3 的 `grepLastPipelineSegment` 里逐字搬运，执行前请直接读 `pkg/tool/semantic.go:187-217` 核对。
- **`pkg/tool/shell_tool.go`（只读参照，不在 Scope）**：`:711-715` `resultPayload := map[string]any{"stdout": stdout, "stderr": stderr, "exit_code": exitCode}`；`:747` 可能追加 `approval_bypassed_by_yolo`；`:749` `b, _ := json.Marshal(resultPayload)`。信封里 `stdout` 是唯一承载 hit 的键。
- **`pkg/tool/semantic.go:232-314` `FilterGrep`（只读参照）**：`:280` `fmt.Fprintf(&sb, "%d matches in %d files\n", parsed, len(byFile))`；`:289` `fmt.Fprintf(&sb, "%s (%d)\n", file, len(hits))`；`:298` `fmt.Fprintf(&sb, "  %s: %s\n", h.lineNo, strings.TrimSpace(h.text))`；`:302` `fmt.Fprintf(&sb, "  … +%d more matches\n", rest)`。新测试的 grouped 样本按这些真实格式构造。
- **`pkg/memory/recall_test.go` 里测试片段用到的真实 helper（已读确定，勿改签名）**
  - import 块（`:3-15`）：`context`, `encoding/json`, `fmt`, `os`, `path/filepath`, `strconv`, `strings`, `testing`，空行后 `pkg/llm` 与 `state "pkg/state"`。新测试**不需**新增 import。
  - `:20` `func newRecallFixture(t *testing.T) (context.Context, *state.SessionStore, *RecallCollector, string)`：真状态库 + `ResolveRootsForAgent(t.TempDir())` + `store.EnsureAt(ctx, "s-main", "Main", state.SessionBirth{Cwd: cwd})`，返回 `(ctx, store, collector, projectKey)`；`collector.roots` 在同包测试里可直接读。
  - `:51` `func ProjectScopeOrSkip(t *testing.T, key string) Scope`
  - `:60` `func appendStoredMessage(t *testing.T, store *state.SessionStore, session string, msg llm.Message)`
  - `:70` `func freezeManifest(t *testing.T, store *state.SessionStore, session, variant, instruction string, manifest *InstructionManifest)`
  - `:82` `func assistantWithCall(t *testing.T, name, arguments, callID string) llm.Message`
  - `:89` `func toolResult(t *testing.T, callID, text string) llm.Message`
  - `:95` `func recallScopeRoot(t *testing.T, roots Roots, projectKey string, global bool) string`（global=false 返回项目记忆根）
  - `:799` `func citationMessage(t *testing.T, path string, start, end int, note string) llm.Message`（assistant 消息带 `MemoryCitation` 一段）
  - `:476` `TestMemoryRecallCollectShellGrep`（既有裸文本 shell grep 夹具，本计划保持其全绿，其中 `:527` 断言 `summaryEntry.Excerpt == "also standalone"`）；`:239` `TestMemoryRecallNormalizerAliases`；`:725` `TestMemoryRecallDedupe`；`:1427` `TestMemoryRecallManifestExcerptComesFromSnapshot`（文件**最后一个测试函数**，本计划新增测试追加在它之后，锚点见 Step 1）。
  - 产品类型/常量：`RecalledEntry`、`RecallSnapshot{StartLine, Lines}`、`RecallSnapshotLine{Number, Text}`、`recalledSeed{entry, at}`（同包测试可直接构造，用于 `mergeRecalled` 单测）、`RecallSourceSearch`、`RecallSourceRead`、`RecallKindFile`、`RecallKindNote`、`RecallScopeProject`、`AdHocNotesDir`（`pkg/memory/backend.go:609` = `"extensions/ad_hoc/notes"`）。
- **`pkg/memory/turn_reads_test.go`:75-86（只读参照，不在 Scope）**：shell grep 的裸文本 fixture（`grep -rn standalone <root>` + `memory_summary.md:2:also standalone`），本计划保持裸文本兼容所以它应原样全绿。
- **项目约定**：`gofmt` 必须干净；Conventional Commits + `git commit -s` + `Executed-by:` footer；注释与正文不用中点 `·`；本计划**无模型可见文案**（纯收集器与过滤判定内部修复，不新增用户可见字符串）；跨平台路径对齐（路径比较一律 slash 形式；Windows 盘符在 `parseGrepHitLine` 与 `absoluteMemoryPath` 各按同一「字母 + 冒号」判据识别）；`pkg/tool` 已 import `pkg/memory`（5 个生产文件），`sameLayerEdges["tool"]` 已枚举 `memory`，无新依赖边。

## Commands you will need

在隔离树/worktree 根目录先执行：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
```

| Purpose | Command | Expected on success |
|---|---|---|
| 格式化 | `gofmt -l pkg/memory/recall.go pkg/memory/recall_test.go pkg/tool/semantic.go` | 无输出 |
| 静态检查 | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory ./pkg/tool` | exit 0 |
| 新增测试（Step 1/2/3 用 7 条） | 见下方 fenced 块 `TEST7` | 见各 Step 的 Verify |
| 新增测试（Step 5 起 8 条 = 7 条 + `TestMemoryRecallLooksLikeGrepCommand`） | 见下方 fenced 块 `TEST8` | exit 0，`^--- PASS: TestMemoryRecall` 计数 = 8，`no tests to run` 计数 = 0 |
| `pkg/memory` 全包 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -count=1` | `ok  github.com/forebrain-harness/forebrain-harness/pkg/memory`（约 18-30s） |
| `pkg/tool` 全包 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -count=1` | `ok  github.com/forebrain-harness/forebrain-harness/pkg/tool`（约 63-95s，可用后台日志轮询） |
| 架构门禁 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | `ok  github.com/forebrain-harness/forebrain-harness/pkg/architecture`（约 7-11s；`pkg/gateway/dist` 需有真实产物，见下） |

精确 `-run` 正则统一放这里：

```bash
TEST7='^TestMemoryRecallShellGrepEnvelopeShowsAllHitsAndCitationWindow$|^TestMemoryRecallShellGrepGroupedEnvelopeWithCRLF$|^TestMemoryRecallShellGrepPathWithSpacesAndWindowsDrive$|^TestMemoryRecallShellGrepCommandForms$|^TestMemoryRecallShellGrepNonGrepCommandStaysOut$|^TestMemoryRecallMergeRecalledKeepsTokenEstimate$|^TestMemoryRecallShellGrepEnvelopeTokensAndReadMerge$'
TEST8="$TEST7"'|^TestMemoryRecallLooksLikeGrepCommand$'

# 用法：把 $TEST7 / $TEST8 原样代入 -run（Go 的 -run 是 RE2，'|' 是交替，不要转义成 \|）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run "$TEST7" -count=1 -v > /tmp/p618-new.log 2>&1; echo "exit=$?"
grep -c '^--- PASS: TestMemoryRecall' /tmp/p618-new.log
grep -c '^--- FAIL: TestMemoryRecall' /tmp/p618-new.log
grep -c 'no tests to run' /tmp/p618-new.log
```

若在 fresh worktree（无 `pkg/gateway/dist` 产物）里跑 `./pkg/architecture`，先补产物再跑（`${MAIN_CHECKOUT}` 由派发方提供，**不要写死绝对路径**）：

```bash
mkdir -p pkg/gateway/dist
cp -R "${MAIN_CHECKOUT}/pkg/gateway/dist/." pkg/gateway/dist/
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1
```

## Scope

**In scope**（只许修改这些文件）：

- `pkg/memory/recall.go`
- `pkg/memory/recall_test.go`
- `pkg/tool/semantic.go`

**Out of scope**（不要碰）：

- `plans/README.md` 与本计划文件 `plans/618-recall-shell-grep-envelope-snapshot.md`（由 reviewer 维护状态）。
- `pkg/tool/semantic_test.go`：一字不改，作为「`matchGrepCommand` 委托后语义不变」的外部回归尺，必须原样全绿。
- `pkg/memory/turn_reads_test.go`：一字不改；本计划保持 `recordOfToolCall` 签名与裸 grep 文本兼容，它应原样全绿，只跑它当回归测试。
- `pkg/memory/recall.go` 里 605 已改好的 `recordMemoryRead` / `parseNumberedLines` / `collectManifests` / `pathClean`，以及兄弟计划负责的 `unionSnapshots` 不动；`recordOfToolCall` 函数签名不改（`case "shell"` 仍调 `c.recordShellGrep(...)`，本计划只改 `recordShellGrep` 与 grep helper 内部实现 + `mergeRecalled` 一处、新增包内 helper）。
- `pkg/memory/instruction.go`、`pkg/memory/turn_reads.go`、`pkg/memory/files.go`、`pkg/tool/shell_tool.go`、`pkg/memory/truncate.go`：只读参照，不改。
- `pkg/gateway`、`pkg/tui`、前端与 VS Code webview、`pkg/state`、任何 SQL / schema / 迁移文件。
- `pkg/tool/semantic.go` 的 `leadingUtilIs` / `hasGrepPattern` / `lastPipelineSegment` 三个 helper 定义：它们仍有其它调用点（Step 0 计数），**保留不动**，不要顺手删。

## Git workflow

在派发方提供的 worktree（形如 `.worktrees/<name>`，已含 605 的提交或由其 HEAD 切出）内工作，**不要自己创建 worktree**。按逻辑单元提交（Conventional Commits，建议 `fix(memory): collect shell grep hits from the JSON result envelope` 与 `refactor(tool): share the grep command predicate with the recall collector`），提交用 `git commit -s`（DCO）并带 footer `Executed-by: <你的 UI footer 模型显示名>@<effort>`（必须能通过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。**永不 push、永不 merge 到用户分支**。若派发简报要求留工作区不提交则按简报执行。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

在 worktree 根目录执行，逐条确认输出与期望一致（计数与失败原文均在「已含 605 的基线树」上实跑核对过；行号仅供参考）：

```bash
git status --porcelain -- pkg/memory/recall.go pkg/memory/recall_test.go pkg/tool/semantic.go
grep -rn 'looksLikeGrepCommand' --include='*.go' pkg
grep -rn 'LooksLikeGrepCommand' --include='*.go' pkg | wc -l
grep -n 'matchGrepCommand' pkg/tool/semantic.go
grep -n 'leadingUtilIs' pkg/tool/semantic.go
grep -n 'lastPipelineSegment' pkg/tool/semantic.go
grep -n 'hasGrepPattern' pkg/tool/semantic.go
grep -c 'func (c \*RecallCollector) recordShellGrep(' pkg/memory/recall.go
grep -c 'func mergeRecalled(' pkg/memory/recall.go
grep -c 'func (c \*RecallCollector) recordOfToolCall(' pkg/memory/recall.go
grep -c 'func parseGrepHitLine(' pkg/memory/recall.go
grep -c 'func parseGroupedGrepHits(' pkg/memory/recall.go
grep -n 'matches in' pkg/tool/semantic.go | head -3
grep -c 'func snapshotFromNumbered\|func snapshotLinesOf' pkg/memory/instruction.go
grep -c 'func approxTokens' pkg/memory/truncate.go
grep -c 'func TestMemoryRecallShellGrepEnvelopeShowsAllHitsAndCitationWindow\|func TestMemoryRecallShellGrepGroupedEnvelopeWithCRLF\|func TestMemoryRecallShellGrepPathWithSpacesAndWindowsDrive\|func TestMemoryRecallShellGrepCommandForms\|func TestMemoryRecallShellGrepNonGrepCommandStaysOut\|func TestMemoryRecallMergeRecalledKeepsTokenEstimate\|func TestMemoryRecallShellGrepEnvelopeTokensAndReadMerge\|func TestMemoryRecallLooksLikeGrepCommand' pkg/memory/recall_test.go
grep -c 'manifest entry excerpt should come from snapshot lines' pkg/memory/recall_test.go
grep -n '"github.com/forebrain-harness/forebrain-harness/pkg/memory"' pkg/tool/*.go | grep -v _test.go | wc -l
```

期望（在「已含 605」的树上实跑得到）：

- 第一条：干净 worktree 为空；若 worktree 带着 605 之外的未提交 Excerpt 修复，改动只落在 `pkg/memory/recall.go` 与 `pkg/memory/recall_test.go`，属**预期**。
- `looksLikeGrepCommand` → **3 行**，全在 `pkg/memory/recall.go`：`:910` 调用行、`:994` 注释行、`:997` 定义行；**`pkg/memory` 之外没有调用点**（`pkg/tool` 与 `pkg/memory/turn_reads_test.go` 都不调它）。
- `LooksLikeGrepCommand` 出现次数 → **0**（导出名尚未存在）。
- `matchGrepCommand` → **2 行**（`pkg/tool/semantic.go:32` 注册表引用、`:135` 定义）。
- `leadingUtilIs` → **8 行**（`:102`、`:121`、`:136`、`:137`、`:141` 五个调用行，`:151` 在 `hasGrepPattern` 内，`:154` 注释，`:156` 定义）→ 改完 `matchGrepCommand` 后 `hasGrepPattern` 与 `leadingUtilIs` 仍各有调用点，**保留**。
- `lastPipelineSegment` → **4 行**（`:105` `matchEnvCommand` 调用、`:157` `leadingUtilIs` 调用、`:187` 注释、`:189` 定义）→ 保留。
- `hasGrepPattern` → **4 行**（`:121` `matchPathListCommand` 调用、`:137` `matchGrepCommand` 调用、`:146` 注释、`:148` 定义）→ 改掉 `:137` 后仍有 `:121` 一个调用点，**保留**。
- `recordShellGrep(` / `mergeRecalled(` / `recordOfToolCall(` / `parseGrepHitLine(` / `parseGroupedGrepHits(` 各 **1**。
- `FilterGrep` 里的 grouped 头格式行 → 1 行（`semantic.go:280` `fmt.Fprintf(&sb, "%d matches in %d files\n", parsed, len(byFile))`）。
- `snapshotFromNumbered`/`snapshotLinesOf` 在 `instruction.go` → **2**；`approxTokens` 在 `truncate.go` → **1**。
- 新测试名计数 → **0**（8 个新测试名都尚未使用）。
- `manifest entry excerpt should come from snapshot lines` → **1**（`TestMemoryRecallManifestExcerptComesFromSnapshot` 尾部锚点唯一，位于文件最后）。
- `pkg/memory` 在 `pkg/tool` 非测试文件中的 import 行数 → **5**（`tool -> memory` 边已存在，`sameLayerEdges["tool"]` 已列举，不是新边）。

再核对 `## Current state` 里本计划要改的逐段摘录逐字出现（`looksLikeGrepCommand`、`recordShellGrep` 整段、`mergeRecalled` 尾部、`parseGroupedGrepHits` 循环头 5 行、`parseGrepHitLine` 整段、`matchGrepCommand` 整段、`semantic.go` import 块）。任一不一致 → STOP 1。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

本步只有 **1 个 EDIT 块**，在 `pkg/memory/recall_test.go`：在文件最后一个测试函数 `TestMemoryRecallManifestExcerptComesFromSnapshot` 尾部之后追加 7 个新测试。**这些测试一律通过 `Collect` / `mergeRecalled` / 已存在的 `parseGrepHitLine` 断言行为，不调用尚不存在的 `LooksLikeGrepCommand`**，所以在红态（只回放到本块）能编译并断言红，不会 build failed（这是测试自身对现有 API 的覆盖，非放宽缺陷断言）。

<!-- EDIT pkg/memory/recall_test.go -->
Find:
```go
	if len(recall.Recalled) != 1 || recall.Recalled[0].Excerpt != "visible rule one\nvisible rule two" {
		t.Fatalf("manifest entry excerpt should come from snapshot lines: %+v", recall.Recalled)
	}
}
```
Replace:
```go
	if len(recall.Recalled) != 1 || recall.Recalled[0].Excerpt != "visible rule one\nvisible rule two" {
		t.Fatalf("manifest entry excerpt should come from snapshot lines: %+v", recall.Recalled)
	}
}

// TestMemoryRecallShellGrepEnvelopeShowsAllHitsAndCitationWindow drives the
// shape the shell tool really persists: a JSON envelope whose stdout holds the
// grep hits. Every shown hit of the file lands in the entry's snapshot under
// the absolute line it was shown at, the entry carries a token estimate, and a
// citation into a grepped line resolves to that line.
func TestMemoryRecallShellGrepEnvelopeShowsAllHitsAndCitationWindow(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	root := recallScopeRoot(t, collector.roots, projectKey, false)
	args, err := json.Marshal(map[string]any{"command": "grep -rn rule " + root})
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := json.Marshal(map[string]any{
		"stdout":    root + "/MEMORY.md:10:rule ten\n" + root + "/MEMORY.md:20:rule twenty\n",
		"stderr":    "",
		"exit_code": 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "shell", string(args), "c1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1", string(envelope)))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %d, want the one grepped memory file: %+v", len(recall.Recalled), recall.Recalled)
	}
	entry := recall.Recalled[0]
	if entry.Source != RecallSourceSearch || entry.Path != "MEMORY.md" || entry.Kind != RecallKindFile {
		t.Fatalf("grepped entry wrong: %+v", entry)
	}
	if entry.Snapshot == nil || len(entry.Snapshot.Lines) != 2 || entry.Snapshot.StartLine != 10 {
		t.Fatalf("snapshot must hold every shown hit: %+v", entry.Snapshot)
	}
	if entry.Snapshot.Lines[0].Number != 10 || entry.Snapshot.Lines[0].Text != "rule ten" ||
		entry.Snapshot.Lines[1].Number != 20 || entry.Snapshot.Lines[1].Text != "rule twenty" {
		t.Fatalf("shown hit line numbers must survive the snapshot: %+v", entry.Snapshot.Lines)
	}
	if entry.Tokens <= 0 {
		t.Fatalf("a grepped entry must carry a token estimate: %+v", entry)
	}

	appendStoredMessage(t, store, "s-main", citationMessage(t, "MEMORY.md", 10, 10, "grepped rule"))
	recall, err = collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Cited) != 1 || !recall.Cited[0].Available || recall.Cited[0].Window == nil ||
		len(recall.Cited[0].Window.Lines) != 1 || recall.Cited[0].Window.Lines[0].Text != "rule ten" {
		t.Fatalf("citing a grepped hit must be available: %+v", recall.Cited)
	}
}

// TestMemoryRecallShellGrepGroupedEnvelopeWithCRLF reads the grouped shape
// FilterGrep writes inside the same envelope, with Windows line endings: the
// per-file header names the file, each indented `line: text` hit keeps its own
// number, and the `… more` tail is a count, not a hit.
func TestMemoryRecallShellGrepGroupedEnvelopeWithCRLF(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	root := recallScopeRoot(t, collector.roots, projectKey, false)
	args, err := json.Marshal(map[string]any{"command": "grep -rn hit " + root})
	if err != nil {
		t.Fatal(err)
	}
	stdout := "3 matches in 1 files\n" +
		root + "/MEMORY.md (2)\n" +
		"  7: hit one\r\n" +
		"  9: hit two\r\n" +
		"  … +1 more matches\r\n"
	envelope, err := json.Marshal(map[string]any{"stdout": stdout, "stderr": "", "exit_code": 0})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "shell", string(args), "c1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1", string(envelope)))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %d, want the one grepped memory file: %+v", len(recall.Recalled), recall.Recalled)
	}
	snapshot := recall.Recalled[0].Snapshot
	if snapshot == nil || len(snapshot.Lines) != 2 {
		t.Fatalf("grouped hits behind the envelope were lost: %+v", snapshot)
	}
	if snapshot.StartLine != 7 || snapshot.Lines[0].Number != 7 || snapshot.Lines[0].Text != "hit one" ||
		snapshot.Lines[1].Number != 9 || snapshot.Lines[1].Text != "hit two" {
		t.Fatalf("grouped hit line numbers must survive the snapshot: %+v", snapshot.Lines)
	}
}

// TestMemoryRecallShellGrepPathWithSpacesAndWindowsDrive pins path parsing on
// both platforms: a memory file whose name carries a space is still a hit, a
// Windows drive prefix keeps its colon instead of being split at `C`, and a
// colon inside the shown text never moves the split.
func TestMemoryRecallShellGrepPathWithSpacesAndWindowsDrive(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	root := recallScopeRoot(t, collector.roots, projectKey, false)
	noteRel := AdHocNotesDir + "/my note.md"
	noteAbs := filepath.Join(root, filepath.FromSlash(noteRel))
	if err := os.MkdirAll(filepath.Dir(noteAbs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(noteAbs, []byte("note body\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	args, err := json.Marshal(map[string]any{"command": "grep -rn rule " + root})
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := json.Marshal(map[string]any{
		"stdout":    root + "/" + noteRel + ":5:spaced rule here\n",
		"stderr":    "",
		"exit_code": 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "shell", string(args), "c1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1", string(envelope)))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %d, want the spaced note: %+v", len(recall.Recalled), recall.Recalled)
	}
	entry := recall.Recalled[0]
	if entry.Path != noteRel || entry.Kind != RecallKindNote {
		t.Fatalf("spaced-path entry wrong: %+v", entry)
	}
	if entry.Snapshot == nil || len(entry.Snapshot.Lines) != 1 ||
		entry.Snapshot.Lines[0].Number != 5 || entry.Snapshot.Lines[0].Text != "spaced rule here" {
		t.Fatalf("spaced-path hit snapshot wrong: %+v", entry.Snapshot)
	}

	cases := []struct {
		line     string
		wantFile string
	}{
		{"C:/memories/MEMORY.md:4:win rule", "C:/memories/MEMORY.md"},
		{`C:\memories\MEMORY.md:4:win rule`, `C:\memories\MEMORY.md`},
		{"/memories/MEMORY.md:12:log at 12:34:56", "/memories/MEMORY.md"},
	}
	for _, tc := range cases {
		hit, ok := parseGrepHitLine(tc.line)
		if !ok || hit.file != tc.wantFile {
			t.Fatalf("parseGrepHitLine(%q) = (%+v, %v), want file %q", tc.line, hit, ok, tc.wantFile)
		}
	}
	if hit, _ := parseGrepHitLine(cases[0].line); hit.line != 4 || hit.text != "win rule" {
		t.Fatalf("drive-prefixed hit split wrong: %+v", hit)
	}
	if hit, _ := parseGrepHitLine(cases[2].line); hit.line != 12 || hit.text != "log at 12:34:56" {
		t.Fatalf("a colon inside the shown text must not move the split: %+v", hit)
	}
}

// TestMemoryRecallShellGrepCommandForms collects the shapes a real shell grep
// is written in: an absolute binary path, an env-var prefix, a wrapper, a
// pipeline whose last stage greps, and ripgrep with a pattern. `rg --files`
// lists paths rather than hits and is not grep output. The stdout is a fixed
// hit line so only the command line under test differs.
func TestMemoryRecallShellGrepCommandForms(t *testing.T) {
	cases := []struct {
		name    string
		command func(root string) string
		want    int
	}{
		{"absolute binary path", func(root string) string { return "/usr/bin/grep -rn rule " + root }, 1},
		{"env prefix", func(root string) string { return "FOO=1 grep -rn rule " + root }, 1},
		{"sudo wrapper", func(root string) string { return "sudo grep -rn rule " + root }, 1},
		{"pipeline tail", func(root string) string { return "cat " + root + "/MEMORY.md | grep -n rule" }, 1},
		{"ripgrep with a pattern", func(root string) string { return "rg -n rule " + root }, 1},
		{"ripgrep with -l", func(root string) string { return "rg -l rule " + root }, 1},
		{"ripgrep listing files", func(root string) string { return "rg --files " + root }, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, store, collector, projectKey := newRecallFixture(t)
			root := recallScopeRoot(t, collector.roots, projectKey, false)
			command := tc.command(root)
			args, err := json.Marshal(map[string]any{"command": command})
			if err != nil {
				t.Fatal(err)
			}
			envelope, err := json.Marshal(map[string]any{
				"stdout":    root + "/MEMORY.md:3:matched rule\n",
				"stderr":    "",
				"exit_code": 0,
			})
			if err != nil {
				t.Fatal(err)
			}
			appendStoredMessage(t, store, "s-main", assistantWithCall(t, "shell", string(args), "c1"))
			appendStoredMessage(t, store, "s-main", toolResult(t, "c1", string(envelope)))
			recall, err := collector.Collect(ctx, "s-main")
			if err != nil {
				t.Fatal(err)
			}
			if len(recall.Recalled) != tc.want {
				t.Fatalf("%q recalled = %d, want %d: %+v", command, len(recall.Recalled), tc.want, recall.Recalled)
			}
		})
	}
}

// TestMemoryRecallShellGrepNonGrepCommandStaysOut pins that the command text
// decides: a command whose output merely looks like grep hits is not grep
// evidence, even when that output sits in a shell result envelope.
func TestMemoryRecallShellGrepNonGrepCommandStaysOut(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	root := recallScopeRoot(t, collector.roots, projectKey, false)
	args, err := json.Marshal(map[string]any{"command": "cat " + root + "/MEMORY.md"})
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := json.Marshal(map[string]any{
		"stdout":    root + "/MEMORY.md:4:fake hit\n",
		"stderr":    "",
		"exit_code": 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "shell", string(args), "c1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1", string(envelope)))
	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 0 {
		t.Fatalf("a non-grep command must not recall: %+v", recall.Recalled)
	}
}

// TestMemoryRecallMergeRecalledKeepsTokenEstimate pins the merge rule for the
// token estimate: a later arrival that carried none never zeroes an estimate
// another arrival of the same file already made.
func TestMemoryRecallMergeRecalledKeepsTokenEstimate(t *testing.T) {
	merged := map[string]*recalledSeed{}
	mergeRecalled(merged, recalledSeed{
		entry: RecalledEntry{Scope: RecallScopeProject, Path: "MEMORY.md", Tokens: 0, Excerpt: "rule ten"},
		at:    100,
	})
	mergeRecalled(merged, recalledSeed{
		entry: RecalledEntry{Scope: RecallScopeProject, Path: "MEMORY.md", Tokens: 9, Excerpt: "rule ten"},
		at:    200,
	})
	seed, ok := merged[RecallScopeProject+"|MEMORY.md"]
	if !ok || seed.entry.Tokens != 9 {
		t.Fatalf("merged entry lost the token estimate: %+v", seed)
	}
	mergeRecalled(merged, recalledSeed{
		entry: RecalledEntry{Scope: RecallScopeProject, Path: "MEMORY.md", Tokens: 0},
		at:    300,
	})
	if seed.entry.Tokens != 9 {
		t.Fatalf("a zero estimate must not overwrite a nonzero one: %+v", seed.entry)
	}
}

// TestMemoryRecallShellGrepEnvelopeTokensAndReadMerge pins that a grepped
// entry carries the token estimate its shown lines earn and that a later full
// read of the same file keeps a nonzero estimate while both windows union into
// the one snapshot.
func TestMemoryRecallShellGrepEnvelopeTokensAndReadMerge(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	root := recallScopeRoot(t, collector.roots, projectKey, false)
	memoryPath := root + "/MEMORY.md"
	args, err := json.Marshal(map[string]any{"command": "grep -rn rule " + root})
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := json.Marshal(map[string]any{
		"stdout":    memoryPath + ":10:rule ten\n" + memoryPath + ":20:rule twenty\n",
		"stderr":    "",
		"exit_code": 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "shell", string(args), "c1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1", string(envelope)))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 || recall.Recalled[0].Tokens <= 0 {
		t.Fatalf("a grepped entry must carry a token estimate: %+v", recall.Recalled)
	}
	grepTokens := recall.Recalled[0].Tokens

	readArgs, err := json.Marshal(map[string]any{"file_path": memoryPath, "offset": 0, "limit": 30})
	if err != nil {
		t.Fatal(err)
	}
	numbered := make([]string, 0, 30)
	for i := 1; i <= 30; i++ {
		numbered = append(numbered, strconv.Itoa(i)+"|line "+strconv.Itoa(i))
	}
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "read_file", string(readArgs), "c2"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c2", strings.Join(numbered, "\n")))

	recall, err = collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %d, want the one merged entry: %+v", len(recall.Recalled), recall.Recalled)
	}
	entry := recall.Recalled[0]
	if entry.Tokens <= 0 {
		t.Fatalf("merged entry lost its token estimate (grep was %d): %+v", grepTokens, entry)
	}
	byNumber := map[int]string{}
	for _, line := range entry.Snapshot.Lines {
		byNumber[line.Number] = line.Text
	}
	if byNumber[10] != "rule ten" || byNumber[20] != "rule twenty" || byNumber[1] != "line 1" {
		t.Fatalf("snapshot must union the grepped hits and the read window: %+v", entry.Snapshot)
	}
}
```

**Verify（红态）**：本步结束后累计补丁块数 = **1**（K_red = 1）。在 `/tmp` 副本树上先 `python3 /tmp/memory-plans-gen/replay.py --plan <本计划绝对路径> --tree <副本树绝对路径> --upto-block 1`，再跑七个新测试：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory \
  -run '^TestMemoryRecallShellGrepEnvelopeShowsAllHitsAndCitationWindow$|^TestMemoryRecallShellGrepGroupedEnvelopeWithCRLF$|^TestMemoryRecallShellGrepPathWithSpacesAndWindowsDrive$|^TestMemoryRecallShellGrepCommandForms$|^TestMemoryRecallShellGrepNonGrepCommandStaysOut$|^TestMemoryRecallMergeRecalledKeepsTokenEstimate$|^TestMemoryRecallShellGrepEnvelopeTokensAndReadMerge$' \
  -count=1 -v > /tmp/p618-red.log 2>&1; echo "exit=$?"
grep -c '^--- FAIL: TestMemoryRecall' /tmp/p618-red.log
grep -c '^--- PASS: TestMemoryRecall' /tmp/p618-red.log
grep -c 'no tests to run' /tmp/p618-red.log
```

**预期（实测原文见 `## 评审记录`）**：不是编译失败、不是 `no tests to run`：`exit=1`、`^--- FAIL: TestMemoryRecall` 计数 = **6**、`^--- PASS: TestMemoryRecall` 计数 = **1**（`TestMemoryRecallShellGrepNonGrepCommandStaysOut` 这条守卫红绿两态都过）、`no tests to run` 计数 = 0。六条失败测试与断言关键字：

- `TestMemoryRecallShellGrepEnvelopeShowsAllHitsAndCitationWindow`：`recalled = 0, want the one grepped memory file: []`（信封没解，0 命中）。
- `TestMemoryRecallShellGrepGroupedEnvelopeWithCRLF`：`recalled = 0, want the one grepped memory file: []`。
- `TestMemoryRecallShellGrepPathWithSpacesAndWindowsDrive`：`recalled = 0, want the spaced note: []`（含空格路径被 `strings.Contains(file, " ")` 拒）。
- `TestMemoryRecallShellGrepCommandForms`：6 个子测试红（`absolute_binary_path`、`env_prefix`、`sudo_wrapper`、`pipeline_tail`、`ripgrep_with_a_pattern`、`ripgrep_with_-l`，各自 `recalled = 0, want 1: []`），`ripgrep_listing_files` 子测试绿（`want 0`）。
- `TestMemoryRecallMergeRecalledKeepsTokenEstimate`：`merged entry lost the token estimate: &{entry:{... Tokens:0 ...} at:100}`。
- `TestMemoryRecallShellGrepEnvelopeTokensAndReadMerge`：`a grepped entry must carry a token estimate: []`。

若红态出现的是编译失败、或某条预期失败转 PASS、或上面关键字对不上 → STOP 2（说明基线与审计复现不符，不要改测试去迁就代码）。

### Step 2: `mergeRecalled` 补 Tokens 只填 0 的守卫（F05 后半）

本步 1 个 EDIT 块（`pkg/memory/recall.go`）：在「最早到达者胜」那段之后补 Tokens 守卫（只填 0，不动非零口径；**必须在 at 段之后**，否则更早到达的 0 仍会覆盖）。

<!-- EDIT pkg/memory/recall.go -->
Find:
```go
		existing.entry.Excerpt = record.entry.Excerpt
		existing.at = record.at
	}
}
```
Replace:
```go
		existing.entry.Excerpt = record.entry.Excerpt
		existing.at = record.at
	}
	// An arrival that carried no token estimate never zeroes one another
	// arrival of the same file already made: a nonzero count wins over none.
	if existing.entry.Tokens == 0 && record.entry.Tokens > 0 {
		existing.entry.Tokens = record.entry.Tokens
	}
}
```

**Verify**：`gofmt -l pkg/memory/recall.go` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory` exit 0；跑七个新测试命令（同 `TEST7`）：`^--- PASS: TestMemoryRecall` 计数 = **2**（`TestMemoryRecallMergeRecalledKeepsTokenEstimate` 与本步无关的守卫 `TestMemoryRecallShellGrepNonGrepCommandStaysOut`）、`^--- FAIL: TestMemoryRecall` 计数 = **5**、`no tests to run` 计数 = 0。此刻 5 条红是信封/快照/解析还没改，**属预期**；不要在此时跑整包 `./pkg/memory`（会红，Step 3 之后才全绿）。若 `TestMemoryRecallMergeRecalledKeepsTokenEstimate` 仍红 → 先看是否把守卫放到了 at 段之前（STOP 3）。

### Step 3: grep 采集解 JSON 信封 + 共享命令判定 + 跨平台命中解析 + 聚合快照（F02 + F05 主体）

本步 4 个 EDIT 块（都在 `pkg/memory/recall.go`），顺序：① `looksLikeGrepCommand` 换成导出 `LooksLikeGrepCommand` + 三个私有 helper；② `recordShellGrep` 整段重写 + 新增 `shellGrepOutput`；③ `parseGroupedGrepHits` 去行尾 `\r`；④ `parseGrepHitLine` 支持盘符/空格/`\r`。四块都只在本文件内闭环：块 ① 之后 `looksLikeGrepCommand` 消失，块 ② 同时把调用点换成 `LooksLikeGrepCommand`，所以**块 ① 与块 ② 必须按序连续应用**（只回放到块 ① 时旧调用点会编译失败，这是本步中间的半块状态；本步 Verify 在四块都应用后执行）。

<!-- EDIT pkg/memory/recall.go -->
Find:
```go
// looksLikeGrepCommand mirrors the semantic filter's own match: grep, egrep,
// fgrep, ack, or ripgrep with a pattern. pkg/tool cannot be imported here (it
// imports this package), so the small predicate is restated.
func looksLikeGrepCommand(command string) bool {
	fields := strings.Fields(strings.TrimSpace(command))
	if len(fields) == 0 {
		return false
	}
	switch fields[0] {
	case "grep", "egrep", "fgrep", "ack":
		return true
	case "rg":
		return len(fields) > 1
	default:
		return false
	}
}
```
Replace:
```go
// LooksLikeGrepCommand reports whether a shell command line is a grep whose
// output is `file:line:text` hits: grep, egrep, fgrep, ack, or ripgrep with a
// pattern. pkg/tool cannot be imported here (it imports this package), so the
// predicate lives here and the semantic filter that shapes the persisted
// output delegates to it — one predicate, no drift.
func LooksLikeGrepCommand(command string) bool {
	return grepLeadingUtilIs(command, "grep", "egrep", "fgrep", "ack") ||
		(grepLeadingUtilIs(command, "rg") && grepHasPattern(command))
}

// grepHasPattern reports whether an rg invocation carries a search pattern
// (as opposed to `rg --files`, which is a path lister).
func grepHasPattern(cmd string) bool {
	return strings.Contains(cmd, "--files-with-matches") ||
		strings.Contains(cmd, "-l ") ||
		(!strings.Contains(cmd, "--files") && grepLeadingUtilIs(cmd, "rg"))
}

// grepLeadingUtilIs reports whether the last pipeline segment's first word is
// one of names, ignoring env-var assignments and common wrappers.
func grepLeadingUtilIs(cmd string, names ...string) bool {
	seg := grepLastPipelineSegment(cmd)
	fields := strings.Fields(seg)
	for len(fields) > 0 {
		word := fields[0]
		// Skip `VAR=value` prefixes and simple wrappers.
		if strings.Contains(word, "=") && !strings.HasPrefix(word, "-") {
			fields = fields[1:]
			continue
		}
		if word == "sudo" || word == "command" || word == "time" {
			fields = fields[1:]
			continue
		}
		break
	}
	if len(fields) == 0 {
		return false
	}
	base := fields[0]
	if i := strings.LastIndexByte(base, '/'); i >= 0 {
		base = base[i+1:]
	}
	for _, n := range names {
		if base == n {
			return true
		}
	}
	return false
}

// grepLastPipelineSegment returns the final stage of a pipeline, which is what
// actually produced the text; a trailing pager still shows the upstream tool's
// format, so the stage before it is returned.
func grepLastPipelineSegment(cmd string) string {
	cmd = strings.TrimSpace(cmd)
	// Split on | but not ||.
	parts := []string{}
	start := 0
	for i := 0; i < len(cmd); i++ {
		if cmd[i] != '|' {
			continue
		}
		if i+1 < len(cmd) && cmd[i+1] == '|' {
			i++
			continue
		}
		if i > 0 && cmd[i-1] == '|' {
			continue
		}
		parts = append(parts, cmd[start:i])
		start = i + 1
	}
	parts = append(parts, cmd[start:])
	last := strings.TrimSpace(parts[len(parts)-1])
	// A trailing pager/limiter still shows the upstream tool's format.
	for _, passthrough := range []string{"head", "tail", "cat", "more", "less", "tee", "sort", "uniq"} {
		if fields := strings.Fields(last); len(fields) > 0 && fields[0] == passthrough && len(parts) > 1 {
			return strings.TrimSpace(parts[len(parts)-2])
		}
	}
	return last
}
```

<!-- EDIT pkg/memory/recall.go -->
Find:
```go
// recordShellGrep folds a shell grep's shown hits. The command text decides
// whether the result is grep output at all (the persisted arguments are the
// only evidence); hit paths are filesystem paths and are resolved as such — a
// hit that cannot be resolved from persisted data is skipped, never guessed.
// Only the hits the result actually shows are recorded: the sampling caps mean
// everything else never entered context.
func (c *RecallCollector) recordShellGrep(ctx context.Context, node sessionNode, projectKey string, agent, args, result string, at int64, cwds map[string]*sessionDir) []recalledSeed {
	var input struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal([]byte(args), &input); err != nil || !looksLikeGrepCommand(input.Command) {
		return nil
	}
	hits := parseGrepHits(result)
	if len(hits) == 0 {
		return nil
	}
	seen := make(map[string]bool)
	var records []recalledSeed
	for _, hit := range hits {
		scope, path, ok := c.resolveFileToolPath(ctx, node, projectKey, hit.file, cwds)
		if !ok || seen[string(scope)+"|"+path] {
			continue
		}
		seen[string(scope)+"|"+path] = true
		records = append(records, recalledSeed{
			entry: RecalledEntry{
				Scope:  string(scope),
				Path:   path,
				Kind:   RecallKindForPath(path),
				Source: RecallSourceSearch,
				FirstSeen: RecallFirstSeen{
					At:        rfc3339(at),
					SessionID: node.id,
					Agent:     agent,
				},
				Excerpt: clipLine(hit.text),
			},
			at: at,
		})
	}
	return records
}
```
Replace:
```go
// recordShellGrep folds a shell grep's shown hits. The command text decides
// whether the result is grep output at all (the persisted arguments are the
// only evidence); hit paths are filesystem paths and are resolved as such — a
// hit that cannot be resolved from persisted data is skipped, never guessed.
// Only the hits the result actually shows are recorded: the sampling caps mean
// everything else never entered context. The shell tool persists its result as
// a JSON envelope (`stdout`/`stderr`/`exit_code`), so the hits come out of its
// stdout; every shown hit of one file lands in that entry's snapshot under the
// line number it was shown at, so a citation into any grepped line resolves.
func (c *RecallCollector) recordShellGrep(ctx context.Context, node sessionNode, projectKey string, agent, args, result string, at int64, cwds map[string]*sessionDir) []recalledSeed {
	var input struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal([]byte(args), &input); err != nil || !LooksLikeGrepCommand(input.Command) {
		return nil
	}
	output, ok := shellGrepOutput(result)
	if !ok {
		return nil
	}
	hits := parseGrepHits(output)
	if len(hits) == 0 {
		return nil
	}
	type shownFile struct {
		scope  ScopeKind
		path   string
		byLine map[int]string
	}
	order := make([]string, 0, len(hits))
	byFile := make(map[string]*shownFile, len(hits))
	for _, hit := range hits {
		scope, path, ok := c.resolveFileToolPath(ctx, node, projectKey, hit.file, cwds)
		if !ok {
			continue
		}
		name := string(scope) + "|" + path
		file, seen := byFile[name]
		if !seen {
			file = &shownFile{scope: scope, path: path, byLine: map[int]string{}}
			byFile[name] = file
			order = append(order, name)
		}
		if _, dup := file.byLine[hit.line]; !dup {
			file.byLine[hit.line] = hit.text
		}
	}
	records := make([]recalledSeed, 0, len(order))
	for _, name := range order {
		file := byFile[name]
		numbers := make([]int, 0, len(file.byLine))
		for number := range file.byLine {
			numbers = append(numbers, number)
		}
		sort.Ints(numbers)
		if len(numbers) > RecallMaxSnapshotLines {
			numbers = numbers[:RecallMaxSnapshotLines]
		}
		lines := make([]RecallSnapshotLine, 0, len(numbers))
		for _, number := range numbers {
			lines = append(lines, RecallSnapshotLine{Number: number, Text: clipLine(file.byLine[number])})
		}
		texts := snapshotLinesOf(lines)
		records = append(records, recalledSeed{
			entry: RecalledEntry{
				Scope:  string(file.scope),
				Path:   file.path,
				Kind:   RecallKindForPath(file.path),
				Source: RecallSourceSearch,
				FirstSeen: RecallFirstSeen{
					At:        rfc3339(at),
					SessionID: node.id,
					Agent:     agent,
				},
				Tokens:   approxTokens(len(strings.Join(texts, "\n"))),
				Excerpt:  excerptOf(texts),
				Snapshot: &RecallSnapshot{StartLine: lines[0].Number, Lines: lines},
			},
			at: at,
		})
	}
	return records
}

// shellGrepOutput unwraps the shell tool's persisted JSON envelope and returns
// the stdout the hits were shown in. A result that is not an envelope (a bare
// text row, a fixture) is returned unchanged; a broken envelope yields false
// rather than being scanned as if it were hits.
func shellGrepOutput(result string) (string, bool) {
	trimmed := strings.TrimSpace(result)
	if !strings.HasPrefix(trimmed, "{") {
		return result, true
	}
	var envelope struct {
		Stdout string `json:"stdout"`
	}
	if err := json.Unmarshal([]byte(trimmed), &envelope); err != nil {
		return "", false
	}
	return envelope.Stdout, true
}
```

<!-- EDIT pkg/memory/recall.go -->
Find:
```go
func parseGroupedGrepHits(result string) []grepHit {
	var hits []grepHit
	file := ""
	for _, line := range strings.Split(result, "\n") {
		if strings.HasPrefix(line, "  ") {
```
Replace:
```go
func parseGroupedGrepHits(result string) []grepHit {
	var hits []grepHit
	file := ""
	for _, line := range strings.Split(result, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.HasPrefix(line, "  ") {
```

<!-- EDIT pkg/memory/recall.go -->
Find:
```go
// parseGrepHitLine reads one `file:line:text` line.
func parseGrepHitLine(line string) (grepHit, bool) {
	file, rest, ok := strings.Cut(line, ":")
	if !ok || file == "" || strings.Contains(file, " ") {
		return grepHit{}, false
	}
	numberText, text, ok := strings.Cut(rest, ":")
	if !ok {
		return grepHit{}, false
	}
	number, err := strconv.Atoi(strings.TrimSpace(numberText))
	if err != nil || number < 1 {
		return grepHit{}, false
	}
	return grepHit{file: file, line: number, text: text}, true
}
```
Replace:
```go
// parseGrepHitLine reads one `file:line:text` line. A path may carry spaces
// and a Windows drive prefix whose colon belongs to the path; the shown text
// may carry colons of its own, so the split is the first colon after the path
// and never a re-split of the text.
func parseGrepHitLine(line string) (grepHit, bool) {
	line = strings.TrimSuffix(line, "\r")
	file, rest, ok := strings.Cut(line, ":")
	if !ok {
		return grepHit{}, false
	}
	// A Windows drive prefix (`C:/...`, `C:\...`) keeps its colon inside the
	// path: the path/line split is the next colon, not this one.
	if len(file) == 1 && ((file[0] >= 'A' && file[0] <= 'Z') || (file[0] >= 'a' && file[0] <= 'z')) {
		pathPart, tail, found := strings.Cut(rest, ":")
		if !found {
			return grepHit{}, false
		}
		file, rest = file+":"+pathPart, tail
	}
	if file == "" || strings.HasPrefix(file, "\"") {
		return grepHit{}, false
	}
	numberText, text, ok := strings.Cut(rest, ":")
	if !ok {
		return grepHit{}, false
	}
	number, err := strconv.Atoi(strings.TrimSpace(numberText))
	if err != nil || number < 1 {
		return grepHit{}, false
	}
	return grepHit{file: file, line: number, text: text}, true
}
```

**Verify**：`gofmt -l pkg/memory/recall.go` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory` exit 0；跑七个新测试命令（`TEST7`）：`^--- PASS: TestMemoryRecall` 计数 = **7**、`^--- FAIL` 计数 = 0、`no tests to run` 计数 = 0、`exit=0`；再跑既有 shell grep 回归 `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run '^TestMemoryRecallCollectShellGrep$|^TestTurnMemoryReadsFromSearchAndFileTools$' -count=1 -v > /tmp/p618-compat.log 2>&1` → `exit=0`、`^--- PASS:` 计数 = **2**（裸文本兼容与既有 `Excerpt == "also standalone"` 断言仍绿）。若 `TestMemoryRecallCollectShellGrep` 或 `TestTurnMemoryReadsFromSearchAndFileTools` 变红 → STOP 3（兼容路径被破坏，不要改既有断言去迁就）。

### Step 4: `pkg/tool` 的 `matchGrepCommand` 委托给 `memory.LooksLikeGrepCommand`（F02 去漂移）

本步 2 个 EDIT 块（都在 `pkg/tool/semantic.go`），顺序：① import 块加 `pkg/memory`（stdlib 组空行后单独 ext 组，满足 `TestImportsAreGroupedStdlibFirst`）；② `matchGrepCommand` 函数体改为委托。两块必须一起应用：只回放到块 ① 时 `memory` 未被使用会编译失败（本步中间的半块状态，Verify 在两块都应用后执行）。`leadingUtilIs` / `hasGrepPattern` / `lastPipelineSegment` 仍各有调用点，**不动**。

<!-- EDIT pkg/tool/semantic.go -->
Find:
```go
import (
	"fmt"
	"path"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
)
```
Replace:
```go
import (
	"fmt"
	"path"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
)
```

<!-- EDIT pkg/tool/semantic.go -->
Find:
```go
func matchGrepCommand(cmd string) bool {
	return leadingUtilIs(cmd, "grep", "egrep", "fgrep", "ack") ||
		(leadingUtilIs(cmd, "rg") && hasGrepPattern(cmd))
}
```
Replace:
```go
func matchGrepCommand(cmd string) bool {
	// One predicate for both halves: pkg/memory's collector asks this same
	// function whether a persisted shell result is grep output, so the filter
	// that shapes the output and the collector that reads it back cannot drift.
	return memory.LooksLikeGrepCommand(cmd)
}
```

**Verify**：`gofmt -l pkg/tool/semantic.go` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory ./pkg/tool` exit 0；`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run '^TestSemanticFiltersNeverLoseNonEmptyOutput$|^TestSemanticFiltersAreDeterministic$|^TestFilterGrepCapsTotalHits$|^TestRealWorldSemanticMeasurements$' -count=1 -v > /tmp/p618-tool-semantic.log 2>&1` → `exit=0`、`^--- PASS:` 计数 = **4**、`no tests to run` 计数 = 0（`pkg/tool/semantic_test.go` 未改一字）；`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` → `ok`（含 `TestSameLayerEdgesAreEnumerated` / `TestFanOutOnlyShrinks` / `TestImportsAreGroupedStdlibFirst` / `TestNoDuplicateImportsWithinAFile`）；七个新测试仍 `^--- PASS: TestMemoryRecall` 计数 = **7**。若 `./pkg/tool` 或 `./pkg/architecture` 变红 → STOP 3（委托改变语义或引入门禁违规，先报告，不要抬 `fanOutBudgets` 或改 `sameLayerEdges`）。

### Step 5: 补 `LooksLikeGrepCommand` 判定表测试（此时导出名已存在，可编译）

本步 1 个 EDIT 块（`pkg/memory/recall_test.go`），在 Step 1 追加的最后一个测试 `TestMemoryRecallShellGrepEnvelopeTokensAndReadMerge` 尾部之后追加表测试。放在 Step 3 之后是因为它直接调用导出函数 `LooksLikeGrepCommand`：红态（只回放到 Step 1）不会把它算进去，才不会 build failed（这是补全测试覆盖，非放宽缺陷断言）。

<!-- EDIT pkg/memory/recall_test.go -->
Find:
```go
	if byNumber[10] != "rule ten" || byNumber[20] != "rule twenty" || byNumber[1] != "line 1" {
		t.Fatalf("snapshot must union the grepped hits and the read window: %+v", entry.Snapshot)
	}
}
```
Replace:
```go
	if byNumber[10] != "rule ten" || byNumber[20] != "rule twenty" || byNumber[1] != "line 1" {
		t.Fatalf("snapshot must union the grepped hits and the read window: %+v", entry.Snapshot)
	}
}

// TestMemoryRecallLooksLikeGrepCommand pins the shared predicate: the same
// command forms pkg/tool's semantic filter matches, so the filter that shapes
// the persisted output and the collector that reads it back cannot drift.
func TestMemoryRecallLooksLikeGrepCommand(t *testing.T) {
	cases := []struct {
		command string
		want    bool
	}{
		{"grep -rn rule .", true},
		{"/usr/bin/grep -rn rule .", true},
		{"FOO=1 grep -rn rule .", true},
		{"sudo grep -rn rule .", true},
		{"command grep -rn rule .", true},
		{"time grep -rn rule .", true},
		{"cat MEMORY.md | grep -n rule", true},
		{"grep -rn rule . | head -20", true},
		{"rg -n rule .", true},
		{"rg -l rule .", true},
		{"rg --files-with-matches rule .", true},
		{"path/to/rg rule .", true},
		{"rg --files .", false},
		{"cat MEMORY.md", false},
		{"echo 'MEMORY.md:1:rule'", false},
		{"git diff | head -20", false},
		{"/usr/bin/rg --files .", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := LooksLikeGrepCommand(tc.command); got != tc.want {
			t.Fatalf("LooksLikeGrepCommand(%q) = %v, want %v", tc.command, got, tc.want)
		}
	}
}
```

**Verify**：`gofmt -l pkg/memory/recall.go pkg/memory/recall_test.go pkg/tool/semantic.go` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory ./pkg/tool` exit 0；跑八个新测试（`TEST8`）：`^--- PASS: TestMemoryRecall` 计数 = **8**、`^--- FAIL` 计数 = 0、`no tests to run` 计数 = 0、`exit=0`；整包 `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -count=1` → `ok`（约 18-30s，含既有 `TestMemoryRecallCollectShellGrep`、`TestTurnMemoryReadsFromSearchAndFileTools`、`TestMemoryRecallNormalizerAliases`、`TestMemoryRecallManifestExcerptComesFromSnapshot`）。若整包失败点落在本计划未改的文件 → STOP 6。

## Test plan

新增测试（都在 `pkg/memory/recall_test.go`，测试名不与既有 `TestMemoryRecall*` 重复，Step 0 已 grep 计数 0；全部复用文件既有 import，参照既有测试模式 `TestMemoryRecallCollectShellGrep`（shell grep 夹具）、`TestMemoryRecallCitationMatchedAndClamped`（引用窗口断言）、`TestMemoryRecallDedupe`（合并/最早到达））：

- `TestMemoryRecallShellGrepEnvelopeShowsAllHitsAndCitationWindow`（Step 1）：真实 `json.Marshal` 信封（`stdout` 两行命中 `MEMORY.md:10` 与 `:20`）经 `shell` tool call 写入 → `Collect` 后 `Recalled==1`、`Source==search`、`Path=="MEMORY.md"`、`Kind=="file"`、`Snapshot.StartLine==10`、恰 2 行且 `Number` 为 **10 与 20**（多命中与真实行号保留）、`Tokens > 0`；再写一条 assistant `MemoryCitation{Path:"MEMORY.md", LineStart:10, LineEnd:10}` → `Cited==1`、`Available`、`Window.Lines[0].Text=="rule ten"`。覆盖 F02 信封缺陷回归 + F05 快照/引用闭环（修前红：`recalled = 0`）。
- `TestMemoryRecallShellGrepGroupedEnvelopeWithCRLF`（Step 1）：信封 `stdout` = 真实 FilterGrep 格式（`3 matches in 1 files` + `<root>/MEMORY.md (2)` + `  7: hit one\r\n` + `  9: hit two\r\n` + `  … +1 more matches\r\n`）→ `Recalled==1`、`Snapshot` 恰 2 行且 `StartLine==7`、行号 7/9、文本 `hit one`/`hit two`，`… +1 more matches` 不成 hit。覆盖 F02 grouped + CRLF 缺陷回归（修前红：`recalled = 0`）。
- `TestMemoryRecallShellGrepPathWithSpacesAndWindowsDrive`（Step 1）：真实临时记忆根下建含空格文件 `extensions/ad_hoc/notes/my note.md`（`AdHocNotesDir`），信封命中 `:5:spaced rule here` → 召回且 `Path` 为该相对路径、`Kind==note`、`Snapshot.Lines[0].Number==5`；`parseGrepHitLine` 直接断言 `C:/memories/MEMORY.md:4:win rule` → file `C:/memories/MEMORY.md`/line 4/text `win rule`，`C:\memories\MEMORY.md:4:win rule` 同理（跨平台对齐），`/memories/MEMORY.md:12:log at 12:34:56` → line 12 且 text 完整保留（text 里的冒号数字不移动切点）。覆盖 F02 路径/盘符/CRLF 缺陷回归 + 含空格边界 + 文本冒号边界（修前红：`recalled = 0, want the spaced note`）。
- `TestMemoryRecallShellGrepCommandForms`（Step 1，子测试表驱动 7 例）：`/usr/bin/grep`、`FOO=1 grep`、`sudo grep`、`cat <file> | grep`、`rg -n`、`rg -l` 都要采到 1 条；`rg --files` 必须 0 条（列路径不是命中）。覆盖 F02 命令判定双份漂移缺陷回归与 `rg --files` 负例（修前红：6 个子测试红）。
- `TestMemoryRecallShellGrepNonGrepCommandStaysOut`（Step 1，守卫）：命令 `cat <root>/MEMORY.md`、信封 `stdout` 写着 `<root>/MEMORY.md:4:fake hit` → `Recalled==0`（非 grep 命令的像样输出不采）。红绿两态都绿，防「不加命令判定直接解信封」的偷懒修法。
- `TestMemoryRecallMergeRecalledKeepsTokenEstimate`（Step 1，`mergeRecalled` 直测）：同 `(project, MEMORY.md)` 先合 `Tokens:0`（at=100）再合 `Tokens:9`（at=200）→ `Tokens==9`；再合 `Tokens:0`（at=300）→ 仍 `9`（零不覆盖非零）。覆盖 F05 合并缺陷回归（修前红：`merged entry lost the token estimate`）。
- `TestMemoryRecallShellGrepEnvelopeTokensAndReadMerge`（Step 1）：信封 grep 先到 → `Tokens > 0`；随后 `read_file` 读到同一文件 30 行 → 仍 `Recalled==1`、`Tokens > 0`、`Snapshot` 并集含 grep 的 10/20（文本为 grep 首见 `rule ten`/`rule twenty`）与读窗口的 1。覆盖 F05 「grep 先到 + 全量读后到」合并路径。
- `TestMemoryRecallLooksLikeGrepCommand`（Step 5，18 例表）：`grep -rn`、`/usr/bin/grep`、`FOO=1 grep`、`sudo grep`、`command grep`、`time grep`、`cat | grep`、`grep | head -20`、`rg -n`、`rg -l`、`rg --files-with-matches`、`path/to/rg` → true；`rg --files`、`/usr/bin/rg --files`、`cat MEMORY.md`、`echo '<hit>'`、`git diff | head -20`、空串 → false。与 `pkg/tool/semantic_test.go`（不改一字）共同钉住两侧同一把尺。

回归范围与预期：`./pkg/memory` 整包（约 18-30s，`ok`，含既有 `TestMemoryRecallCollectShellGrep` 裸文本夹具与 `TestTurnMemoryReadsFromSearchAndFileTools`）；`./pkg/tool` 整包（约 63-95s，`ok`，含未改的 `semantic_test.go`）；`./pkg/architecture` 整包（约 7-11s，`ok`）。

## Done criteria

- [ ] `gofmt -l pkg/memory/recall.go pkg/memory/recall_test.go pkg/tool/semantic.go` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory ./pkg/tool` exit 0。
- [ ] 八个新测试：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run '^TestMemoryRecallShellGrepEnvelopeShowsAllHitsAndCitationWindow$|^TestMemoryRecallShellGrepGroupedEnvelopeWithCRLF$|^TestMemoryRecallShellGrepPathWithSpacesAndWindowsDrive$|^TestMemoryRecallShellGrepCommandForms$|^TestMemoryRecallShellGrepNonGrepCommandStaysOut$|^TestMemoryRecallMergeRecalledKeepsTokenEstimate$|^TestMemoryRecallShellGrepEnvelopeTokensAndReadMerge$|^TestMemoryRecallLooksLikeGrepCommand$' -count=1 -v > /tmp/p618-done.log 2>&1; echo "exit=$?"` → `exit=0`、`grep -c '^--- PASS: TestMemoryRecall' /tmp/p618-done.log` = **8**、`grep -c '^--- FAIL' /tmp/p618-done.log` = 0、`grep -c 'no tests to run' /tmp/p618-done.log` = 0。
- [ ] 整包：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -count=1` → `ok`。
- [ ] `./pkg/tool` 整包：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -count=1` → `ok`（`pkg/tool/semantic_test.go` 未改一字）。
- [ ] `./pkg/architecture` 整包：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` → `ok`。
- [ ] 代码形状（grep 计数必须实跑等于给定期望，均在作者绿态树实测）：`grep -c 'func LooksLikeGrepCommand(command string) bool' pkg/memory/recall.go` = 1；`grep -c 'looksLikeGrepCommand' pkg/memory/recall.go` = 0；`grep -c 'func grepLeadingUtilIs(' pkg/memory/recall.go` = 1；`grep -c 'func grepHasPattern(' pkg/memory/recall.go` = 1；`grep -c 'func grepLastPipelineSegment(' pkg/memory/recall.go` = 1；`grep -c 'func shellGrepOutput(result string) (string, bool)' pkg/memory/recall.go` = 1；`grep -c 'existing.entry.Tokens == 0 && record.entry.Tokens > 0' pkg/memory/recall.go` = 1；`grep -c 'Snapshot: &RecallSnapshot{StartLine: lines\[0\].Number, Lines: lines}' pkg/memory/recall.go` = 1；`grep -c 'strings.Contains(file, " ")' pkg/memory/recall.go` = 0（空格路径不再被拒）；`grep -c 'return memory.LooksLikeGrepCommand(cmd)' pkg/tool/semantic.go` = 1；`grep -c 'func leadingUtilIs(' pkg/tool/semantic.go` = 1 且 `grep -c 'func hasGrepPattern(' pkg/tool/semantic.go` = 1 且 `grep -c 'func lastPipelineSegment(' pkg/tool/semantic.go` = 1（三个 helper 仍在）；`grep -c 'func (c \*RecallCollector) recordOfToolCall(' pkg/memory/recall.go` = 1（签名未改）；`grep -c 'func (c \*RecallCollector) recordShellGrep(' pkg/memory/recall.go` = 1；`grep -c 'func mergeRecalled(' pkg/memory/recall.go` = 1。
- [ ] `git status --porcelain -- pkg/memory/recall.go pkg/memory/recall_test.go pkg/tool/semantic.go` 只列出这三个文件；`git diff --name-only` 里**没有** Scope 外的文件（在只执行本计划的 worktree 里，改动文件集 ⊆ {`pkg/memory/recall.go`, `pkg/memory/recall_test.go`, `pkg/tool/semantic.go`}；605 已提交的改动不算本计划；若 worktree 带着基线树未提交的 Excerpt 修复，它只落在 `pkg/memory/recall.go` 与 `pkg/memory/recall_test.go`，属预期）。
- [ ] 未碰 605 与兄弟边界（判据是命令**打印出的数字**，不是退出码：`grep -c` 计数 0 时退出码为 1，所以三条命令都接 `|| true`，只看 stdout 是否为 `0`）：`git diff -U0 -- pkg/memory/recall.go | grep -c -E '^[+-].*(parseNumberedLines|collectManifests|pathClean|recordFileRead)' || true` → 输出 `0`；`git diff --name-only -- pkg/memory/turn_reads_test.go pkg/tool/semantic_test.go` 为空；`git diff -U0 -- pkg/memory/recall.go | grep -c -E '^[+-].*func \(c \*RecallCollector\) recordMemoryRead' || true` → 输出 `0`。两条 `-U0` + `^[+-]` 的写法是刻意的：diff 的 hunk 头（`@@ -902,38 +907,78 @@ func (c *RecallCollector) recordFileRead(...)`）会带出未改动函数名，不锚定增删行就会假红。
- [ ] 无 SQL 字面量改动（同上看打印出的数字）：`git diff -U0 -- pkg/memory/recall.go pkg/tool/semantic.go | grep -c -i -E '^[+-].*(SQL|sqlite)' || true` → 输出 `0`（本计划不需要再生 `pkg/architecture/testdata/sqlite_sql_snapshot.json`）。
- [ ] 提交（如派发方要求提交）：Conventional Commit + `git commit -s` + `Executed-by:` footer，`scripts/check-commit-message.sh` 通过；未 push、未 merge。

## STOP conditions

1. Step 0 的锚点/摘录与 `## Current state` 不符（**内容漂移**，不是行号移动）：`looksLikeGrepCommand`、`recordShellGrep` 整段、`mergeRecalled` 尾部、`parseGroupedGrepHits` 循环头、`parseGrepHitLine` 整段、`matchGrepCommand` 整段、`semantic.go` import 块有任一不是逐字摘录的样子，或 Step 0 的计数与给定期望不符——停止并报告。
2. Step 1 红态不是「6 条断言红 + 1 条守卫绿」：出现编译失败、出现 `no tests to run`、或某条预期失败转 PASS、或失败关键字与期望列表不符——说明基线与审计复现不符，停止并附完整输出，不要改测试去迁就代码。
3. 任一 Step 的 Verify 里既有回归测试变红（`TestMemoryRecallCollectShellGrep`、`TestTurnMemoryReadsFromSearchAndFileTools`、`TestMemoryRecallDedupe`、`TestMemoryRecallNormalizerAliases`、`pkg/tool/semantic_test.go` 里的 `TestSemanticFilters*`/`TestFilterGrepCapsTotalHits`）或 PASS 计数不等于期望值——停止并附输出，不要放宽既有断言。
4. 前置计划 605 的契约符号缺失（`parseNumberedLines` 仍返回 `(int, []string, bool)`，或 `collectManifests` 签名没有 `projectKey`）——说明 605 未落地，停止并报告，先合 605 再执行本计划。
5. 需要修改 Out of scope 文件才能实现（例如要改 `pkg/tool/semantic_test.go` 去迁就委托后的 `matchGrepCommand`、要改 `pkg/memory/turn_reads_test.go`、要改 `pkg/memory/turn_reads.go` 或 `pkg/tool/shell_tool.go`、要动 `recordOfToolCall` 签名、要改 `pkg/tool/semantic.go` 的 `leadingUtilIs`/`hasGrepPattern`/`lastPipelineSegment` 删除或改签名）——停止并报告，不要擅自扩 Scope。
6. 全量 `./pkg/memory` 失败点落在本计划改动的文件之外（例如 peer 计划的文件）——原样上报，不修、不回退、不绕过。
7. 架构门禁 `fanOutBudgets` / `sameLayerEdges` / `TestImportsAreGroupedStdlibFirst` / SQL 快照因本计划变红（例如 `pkg/tool` fan-out 需要加 1，或 `tool -> memory` 边需要新登记）——停止并报告，不抬预算、不加例外、不改快照。
8. Step 4 / Step 5 里 `pkg/tool` 的语义过滤行为发生可见变化（某条既有 `TestSemanticFilters*` 变红）——停止并附输出，不要改 `pkg/tool/semantic_test.go`。
9. 同一 Verify 修正一次后第二次仍失败——停止并附两次完整输出。

## Maintenance notes

- **非功能权衡**：`recordShellGrep` 由「每文件留第一条」变为「每文件聚合所有 shown hit 并按行号排序」：每文件至多 `RecallMaxSnapshotLines`（500）行、每行至多 `RecallMaxLineRunes`（2000）字符（`clipLine`），快照体量与 `read_file`/`memories_search` 同量级，不再是无界字符串；一个 `Collect` 多一次 map 分组 + 一次 `sort.Ints`（每个被 grep 到的记忆文件一次，条数受 grep 采样上限 ≤300 hit 约束），无 I/O、无 SQL、无 goroutine、无等待/超时/取消路径。
- **延迟/资源**：`LooksLikeGrepCommand` 与 `pkg/tool` 原实现同复杂度（字符串切分 + `strings.Fields`），委托调用只多一层函数调用；`pkg/memory` 每次 `Collect` 对每条 shell tool call 仍按原来一次 `json.Unmarshal(args)` + 最多一次信封 `json.Unmarshal(result)`（结果文本已在内存，无额外解析器注册开销）。
- **健壮性**：信封解析失败（半段 JSON）返回 nil 而非把残片当命中（不会产生假 recalled）；非 `{` 开头的裸文本保持兼容（既有测试与旧数据行）；`stdout` 为空 → 0 hit → nil；含空格路径、`C:\` 反斜杠盘符、`\r\n` 行尾、文本内 `12:34:56` 这类冒号数字都有测试钉住；`resolveFileToolPath` 仍是记忆根包含判定的唯一出口（非记忆路径的「像 grep 命中的行」依旧被拒，`TestMemoryRecallFileToolsNeverReadWorkspacePathsAsMemory` 仍绿）。
- **跨平台**：Windows 盘符在 `parseGrepHitLine` 用「单字母 + 冒号」判据识别（与 `absoluteMemoryPath` 同一口径），`C:/` 与 `C:\` 两种写法都覆盖；CRLF 在 grouped 与 raw 两条解析路径都去 `\r`；路径归一化仍走 slash 形式（`resolveFileToolPath` / `NormalizeMemoryPath`），未新增平台分支。
- **reviewer 必查点**：① `pkg/memory` 的 `grepLeadingUtilIs` / `grepHasPattern` / `grepLastPipelineSegment` 与 `pkg/tool/semantic.go` 的三个原函数逐行等价（不同名，逻辑一字不差）；② `matchGrepCommand` 委托后 `leadingUtilIs` / `hasGrepPattern` / `lastPipelineSegment` 仍各有调用点、未删除；③ `shellGrepOutput` 只在 `TrimSpace` 后以 `{` 开头时解信封，失败返回 false；④ `recordShellGrep` 的 `Snapshot.StartLine == lines[0].Number`、行号取 `hit.line`（非连续、不重编号），排序 `sort.Ints` 且封顶 `RecallMaxSnapshotLines`；⑤ `mergeRecalled` 的 Tokens 守卫在 at 段**之后**且只 `Tokens == 0` 时填；⑥ 未改 `recordOfToolCall` 签名、未碰 605 的 `parseNumberedLines`/`collectManifests`/`recordFileRead`/`pathClean` 与 `unionSnapshots`。
- **刻意延后**：`recordShellGrep` 仍只读信封的 `stdout`（`stderr` 与 `output_retrieval` 里的全量输出不是模型看到的行，不采）；`FilterGrep` 的 `… +N more matches` 尾巴继续只当计数（模型没看到那些行，绝不进快照）；`unionSnapshots` 的 500 行封顶语义与 `RecallExcerptMaxRunes` 口径不变；`pkg/tool/semantic.go` 里 `hasGrepPattern` 与 `pkg/memory.grepHasPattern` 仍是两份等价实现（前者只被 `matchPathListCommand` 用，且不在本计划契约内导出），若后续要收敛，另立计划；`recordMemorySearch` 仍用 `snapshotFromLines` 连续编号（searched window 的行号来自 `ContentStartLineNumber`+i，属既有口径，不在 F02/F05 范围）。
- **回滚**：`git revert` 本提交即可；无数据迁移、无 schema 变化、无持久化格式变化（新采集的快照只存在于内存响应里，不落库）。

## 评审记录

### 起草 dry-run 自验（作者实跑）

全部在 `/tmp` 隔离树完成（主检出零写入）：

- **基线树**：`/private/tmp/memory-plans-gen/base/for-618`（= 已回放 605 全部 11 块的树）。自建树配方：`python3 /tmp/memory-plans-gen/mktree.py <目录> --from-tree /private/tmp/memory-plans-gen/base/for-618 --go`（stdout 打印 `/private/tmp/...` 真实路径；`pkg/gateway/dist` 已带真实 18MB 产物）。做变异与等价性比对的树是 `scratch/a618`，做「计划文本机械回放」红/绿/分步验证的树是 `scratch/b618`（红态、绿态）与 `scratch/c618`（分步中间态），三者用完即删。
- **完整回放命令**：`python3 /tmp/memory-plans-gen/replay.py --plan <计划绝对路径> --tree /private/tmp/memory-plans-gen/scratch/b618` → `OK 618-recall-shell-grep-envelope-snapshot.md: edits=9 new_files=0 files=pkg/memory/recall.go,pkg/memory/recall_test.go,pkg/tool/semantic.go`；`--list-blocks` 列出 9 块（1 测试，2 `mergeRecalled` Tokens 守卫，3 `LooksLikeGrepCommand`+helpers，4 `recordShellGrep`+`shellGrepOutput`，5 `parseGroupedGrepHits` CRLF，6 `parseGrepHitLine`，7 `semantic.go` import，8 `matchGrepCommand` 委托，9 `LooksLikeGrepCommand` 表测试）。K_total = 9，K_red = 1。`gofmt -l` 对三个文件无输出。
- **红态验证**（`scratch/b618`，`--upto-block 1` → `OK ... edits=1 new_files=0 files=pkg/memory/recall_test.go`，本步累计块数 K_red = 1）：
  `FOREBRAIN_HOME="$(mktemp -d)" GOTMPDIR="$PWD/.gotmp" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run '^TestMemoryRecallShellGrepEnvelopeShowsAllHitsAndCitationWindow$|^TestMemoryRecallShellGrepGroupedEnvelopeWithCRLF$|^TestMemoryRecallShellGrepPathWithSpacesAndWindowsDrive$|^TestMemoryRecallShellGrepCommandForms$|^TestMemoryRecallShellGrepNonGrepCommandStaysOut$|^TestMemoryRecallMergeRecalledKeepsTokenEstimate$|^TestMemoryRecallShellGrepEnvelopeTokensAndReadMerge$' -count=1 -v > /tmp/p618-red.log 2>&1`
  → `exit=1`、`^--- FAIL: TestMemoryRecall` 计数 **6**、`^--- PASS: TestMemoryRecall` 计数 **1**、`no tests to run` 计数 **0**（非编译失败）。失败断言原文（该树 `recall_test.go` 行号）：
  - `recall_test.go:1479: recalled = 0, want the one grepped memory file: []`（`TestMemoryRecallShellGrepEnvelopeShowsAllHitsAndCitationWindow`）
  - `recall_test.go:1535: recalled = 0, want the one grepped memory file: []`（`TestMemoryRecallShellGrepGroupedEnvelopeWithCRLF`）
  - `recall_test.go:1582: recalled = 0, want the spaced note: []`（`TestMemoryRecallShellGrepPathWithSpacesAndWindowsDrive`）
  - `recall_test.go:1658` 6 个子测试同句：`"<cmd>" recalled = 0, want 1: []`（`absolute_binary_path`、`env_prefix`、`sudo_wrapper`、`pipeline_tail`、`ripgrep_with_a_pattern`、`ripgrep_with_-l`）；同表 `ripgrep_listing_files` 子测试绿（`want 0`）
  - `recall_test.go:1708: merged entry lost the token estimate: &{entry:{ID: Scope:project Path:MEMORY.md Kind: Source: FirstSeen:{At: SessionID: Agent:} Tokens:0 Excerpt:rule ten Snapshot:<nil>} at:100}`（`TestMemoryRecallMergeRecalledKeepsTokenEstimate`）
  - `recall_test.go:1747: a grepped entry must carry a token estimate: []`（`TestMemoryRecallShellGrepEnvelopeTokensAndReadMerge`）
  唯一 PASS：`TestMemoryRecallShellGrepNonGrepCommandStaysOut`（守卫，红绿两态都过，与 Step 1 预期一致）。
- **分步中间态验证**（`scratch/c618`，每步换回基线三文件后重新回放前缀）：
  - `--upto-block 2`：`exit=1`、`^--- PASS: TestMemoryRecall` 计数 **2**（`TestMemoryRecallShellGrepNonGrepCommandStaysOut`、`TestMemoryRecallMergeRecalledKeepsTokenEstimate`）、`^--- FAIL: TestMemoryRecall` 计数 **5**（与 Step 2 Verify 一致）。
  - `--upto-block 6`（只改 `recall.go`，`semantic.go` 未动）：`gofmt -l` 无输出；九条 `-run`（7 新测试 + `TestMemoryRecallCollectShellGrep` + `TestTurnMemoryReadsFromSearchAndFileTools`）→ `exit=0`、`^--- PASS:` 计数 **9**、`^--- FAIL` 计数 0（7 个新测试全绿，既有裸文本夹具仍绿）。
  - 再续应用块 7 与块 8（`semantic.go` import 与委托）：`gofmt -l pkg/tool/semantic.go` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory ./pkg/tool` exit 0；`./pkg/tool -run '^TestSemanticFiltersNeverLoseNonEmptyOutput$|^TestSemanticFiltersAreDeterministic$|^TestFilterGrepCapsTotalHits$|^TestRealWorldSemanticMeasurements$' -count=1 -v` → `exit=0`、`^--- PASS:` 计数 **4**。
- **绿态验证**（`scratch/b618`，全量回放 9 块之后）：
  - `gofmt -l pkg/memory/recall.go pkg/memory/recall_test.go pkg/tool/semantic.go` → 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory ./pkg/tool` → `vet-exit=0`。
  - 八条新测试（`TEST8` 同一 `-run`）→ `exit=0`、`^--- PASS: TestMemoryRecall` 计数 **8**（`TestMemoryRecallShellGrepEnvelopeShowsAllHitsAndCitationWindow`、`TestMemoryRecallShellGrepGroupedEnvelopeWithCRLF`、`TestMemoryRecallShellGrepPathWithSpacesAndWindowsDrive`、`TestMemoryRecallShellGrepCommandForms`、`TestMemoryRecallShellGrepNonGrepCommandStaysOut`、`TestMemoryRecallMergeRecalledKeepsTokenEstimate`、`TestMemoryRecallShellGrepEnvelopeTokensAndReadMerge`、`TestMemoryRecallLooksLikeGrepCommand`）、`^--- FAIL` 0、`no tests to run` 0。
  - 既有兼容两条：`-run '^TestMemoryRecallCollectShellGrep$|^TestTurnMemoryReadsFromSearchAndFileTools$' -count=1 -v` → `exit=0`、`^--- PASS:` 计数 **2**。
  - 全包：`FOREBRAIN_HOME="$PWD/.home" GOTMPDIR="$PWD/.gotmp" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -count=1` → `ok  github.com/forebrain-harness/forebrain-harness/pkg/memory 29.260s`（含既有 `TestMemoryRecallDedupe`、`TestMemoryRecallNormalizerAliases`、`TestMemoryRecallManifestExcerptComesFromSnapshot`）。
  - `./pkg/tool` 整包（`pkg/tool/semantic_test.go` 未改一字）：→ `ok  github.com/forebrain-harness/forebrain-harness/pkg/tool 94.742s`。
  - 架构门禁：→ `ok  github.com/forebrain-harness/forebrain-harness/pkg/architecture 10.498s`（本树 `pkg/gateway/dist` 带真实产物，`TestWebBuildLoadsNoExternalAsset` 不报错；含 `TestFanOutOnlyShrinks`、`TestSameLayerEdgesAreEnumerated`、`TestImportsAreGroupedStdlibFirst`、`TestNoDuplicateImportsWithinAFile`、`TestSQLiteStatementsUnchanged`）。
- **反证（mutation，在 `scratch/a618` 绿态树改、跑完 `cp` 恢复；恢复后 `cmp` 确认 `recall.go`/`recall_test.go`/`semantic.go` 与备份逐字节相同，b618 全量回放树复跑八测全绿）**：
  1. **信封解包退回原文直传**：`shellGrepOutput` 改为 `return result, true` → `exit=1`、`^--- FAIL: TestMemoryRecall` 计数 **5**：`TestMemoryRecallShellGrepEnvelopeShowsAllHitsAndCitationWindow`、`TestMemoryRecallShellGrepGroupedEnvelopeWithCRLF`、`TestMemoryRecallShellGrepPathWithSpacesAndWindowsDrive`、`TestMemoryRecallShellGrepCommandForms`、`TestMemoryRecallShellGrepEnvelopeTokensAndReadMerge`；其余 3 条（`NonGrepCommandStaysOut`、`MergeRecalledKeepsTokenEstimate`、`LooksLikeGrepCommand`）仍 PASS。
  2. **快照退回只留第一条 hit**：`recordShellGrep` 里 `if len(numbers) > RecallMaxSnapshotLines` 改成 `if len(numbers) > 1` 且切 `numbers[:1]` → `exit=1`、`^--- FAIL` 计数 **3**：`TestMemoryRecallShellGrepEnvelopeShowsAllHitsAndCitationWindow`（`snapshot must hold every shown hit: &{StartLine:10 Lines:[{Number:10 Text:rule ten}]}`）、`TestMemoryRecallShellGrepGroupedEnvelopeWithCRLF`、`TestMemoryRecallShellGrepEnvelopeTokensAndReadMerge`（快照并集缺 `byNumber[20]`）；其余 5 条 PASS。
  3. **删掉 `mergeRecalled` 的 Tokens 守卫**（整段 5 行含注释删除）→ `exit=1`、`^--- FAIL` 计数 **1**：`TestMemoryRecallMergeRecalledKeepsTokenEstimate`（`merged entry lost the token estimate: ... Tokens:0 ... at:100`）；其余 7 条 PASS。
  4. **`parseGrepHitLine` 退回旧实现**（恢复「拒绝含空格 file」并去掉盘符分支与 `\r` 去尾）→ `exit=1`、`^--- FAIL` 计数 **1**：`TestMemoryRecallShellGrepPathWithSpacesAndWindowsDrive`（`recalled = 0, want the spaced note: []`）；其余 7 条 PASS。
- **命令判定等价性实跑（一次性脚本，不在计划块内，跑完已删）**：在 `scratch/a618` 临时加 `pkg/tool/zz_grepdiff_test.go`，把新 `matchGrepCommand` 与旧的 `leadingUtilIs`/`hasGrepPattern`/`lastPipelineSegment` 三段原样副本在 39 条命令语料（`grep -rn foo .`、`/usr/bin/grep`、`/bin/egrep`、`FOO=1 grep`、`A=1 B=2 grep`、`sudo grep`、`command grep`、`time grep`、`sudo -u root grep`、`cat x | grep foo`、`grep foo | head -20`、`grep -rn foo . | tail -5`、`cat f | grep p | sort`、`cat f | grep p | wc -l`、`rg foo`、`rg --files`、`rg -l foo`、`rg --files-with-matches foo`、`/usr/bin/rg --files .`、`path/to/rg rule .`、`FOO=1 rg foo`、`RG foo`、`ls -la`、`find . -name x`、`git diff | head`、`a || b`、`grep`、`rg`、`wc -l foo`、`env`、`echo grep`、`xargs grep`、`awk '{print}' | grep x`、`grep -rn 'a|b' .`、`cat x || grep foo`、空串、纯空白、`git log | grep fix`）上逐条比对，并对 `MatchSemantic` 的 grep 归属做同样比对 → `--- PASS: TestZZGrepDelegationIsBehaviourIdentical`（全等，无一条差异）。
- **测试片段三问自检**：① helper 签名实读（`recall_test.go:20/51/60/70/82/89/95/799` 与 `AdHocNotesDir`（`backend.go:609`）均逐字取自基线树；新测试未新增任何 import，只复用文件既有 `os`/`filepath`/`json`/`strconv`/`strings`）；② 触发前置是真的：信封用 `json.Marshal(map[string]any{"stdout":..., "stderr":..., "exit_code":0})`（与 `shell_tool.go:711-715` 同构），grouped 样本按 `semantic.go:280/289/298/302` 的真实格式构造，含空格文件先 `os.MkdirAll`+`os.WriteFile` 落盘在 fixture 记忆根下；③ 没有 stub/默认值顶掉被测对象：`newRecallFixture` 用真状态库 + 真 `ResolveRootsForAgent(t.TempDir())` + 真 `appendStoredMessage`，无并发、无网络、无真实模型。
- **哪些检查未跑及原因**：Windows / Linux 真机未跑（只用单字母盘符判据与 `\r` 去尾的纯字符串逻辑，平台分支由 `go test` 在两套用例上覆盖）；真实模型会话不适用（纯收集器内部修复，无模型可见文案变化）；`./...` 全仓其余包未跑（改动只在这三个文件，`pkg/tool` 与 `pkg/memory` 与 `pkg/architecture` 已整包实跑）。

### 修订记录（第 1 轮评审后）

冷读评审结论 REVISE（1 MAJOR + 1 MINOR），两条修法与自验如下（验证仍在 `/tmp` 隔离树里做，主检出只改了本计划文件）：

- **CR618-01（MAJOR，Done criteria 的两条 `git diff | grep` 会命中 hunk 头）**：修法 = Done criteria「未碰 605 与兄弟边界」的两条判据都改成 `-U0` 且用 `-E '^[+-]...'` 只匹配增删行，并接 `|| true`（`grep -c` 计数 0 时退出码为 1），判据明确写成「看命令打印出的数字是否为 `0`」；「无 SQL 字面量改动」那条同族判据也一并加上 `^[+-]` 锚定与 `|| true`。实跑证据（`/private/tmp/p618rev/tree` = 从 `for-618` 建树、全量回放 9 块，再在树内 `git init` 并把基线五文件提交为 HEAD，即评审用的临时 git 仓库）：
  - 修订前：`git diff -- pkg/memory/recall.go | grep -c 'parseNumberedLines\|collectManifests\|pathClean\|recordFileRead'` → 输出 **1**（命中 hunk 头 `@@ -902,38 +907,78 @@ func (c *RecallCollector) recordFileRead(ctx context.Context, node sessionNode,`，该函数逐字节未改）→ 确定性假红。
  - 修订后四条命令逐条实跑：`git diff -U0 -- pkg/memory/recall.go | grep -c -E '^[+-].*(parseNumberedLines|collectManifests|pathClean|recordFileRead)' || true` → 输出 `0`（exit 0）；`git diff -U0 -- pkg/memory/recall.go | grep -c -E '^[+-].*func \(c \*RecallCollector\) recordMemoryRead' || true` → 输出 `0`（exit 0）；`git diff -U0 -- pkg/memory/recall.go pkg/tool/semantic.go | grep -c -i -E '^[+-].*(SQL|sqlite)' || true` → 输出 `0`（exit 0）；`git diff --name-only -- pkg/memory/turn_reads_test.go pkg/tool/semantic_test.go` → 空输出（exit 0）。
  - 复核依据：回放后 `git diff -- pkg/memory/recall.go | grep '^@@'` 六个 hunk 头里的函数名是 `mergeRecalled` / `recordFileRead` / `recordShellGrep` / `resolveFileToolPath` / `parseGroupedGrepHits`×2，其中 `recordFileRead` 正是旧写法的误命中源；修订后只匹配 `^[+-]` 增删行，「增删行里出现 `parseNumberedLines`/`collectManifests`/`pathClean`/`recordFileRead`/`recordMemoryRead`」实测 0 行（grep exit 1）。
- **CR618-02（MINOR，评审记录笔误）**：`### 起草 dry-run 自验` 的分步中间态 `--upto-block 6` 条目里「八条 `-run`（7 新测试 + `TestMemoryRecallCollectShellGrep` + `TestTurnMemoryReadsFromSearchAndFileTools`）」是 7+2=9，已改为「九条 `-run`」，与同条实跑的 `^--- PASS:` 计数 **9** 一致。全文同类计数已复查：「八个新测试」/「八条新测试（`TEST8` 同一 `-run`）」确为 7 新 + `TestMemoryRecallLooksLikeGrepCommand` = 8，「七个新测试」确为 Step 1 的 7 条，均正确未改。
- **修订未触碰任何回放块**：`--list-blocks` 仍 9 块（目标仍 ⊆ `pkg/memory/recall.go` / `pkg/memory/recall_test.go` / `pkg/tool/semantic.go`），在 /tmp 新建的干净副本上全量回放仍成功（`edits=9 new_files=0`）；块内容一字未改，故未重跑 `./pkg/memory` / `./pkg/tool` / `./pkg/architecture` 整包（前面绿态实测结论照旧）。

（后续冷读评审记录由 reviewer/advisor 追加）

### 第 1 轮评审结论与闭环（独立冷读评审 → 修订 → 闭环复核）

- **第 1 轮冷读评审**：`VERDICT: REVISE`（CR618-01 MAJOR：Done 两条 `git diff | grep` 会命中 hunk 头带出未改动函数名 → 改 `-U0` 只匹配 `^[+-]` 增删行并 `|| true`；CR618-02 MINOR：评审记录 `--upto-block 6` 「八条 `-run`」改「九条 `-run`」）。评审在 /tmp 干净树实跑确认：红态 `--upto-block 1` 6 FAIL / 1 PASS、绿态 8 PASS、`./pkg/memory`/`./pkg/tool`/`./pkg/architecture` 全绿、3 组 mutation 均红、helper 三对逐行等价。
- **修订**：只改 Done 两条判据（`git diff -U0 -- pkg/memory/recall.go | grep -c -E '^[+-].*...' || true` 期望 0；`recordMemoryRead` 同型；无 SQL 条加 `^[+-]` 与 `|| true`）与评审记录笔误；9 块回放内容未变。
- **闭环复核（新独立评审员，未参与起草/修订）**：`VERDICT: APPROVE`，CR618-01/02 均 `CLOSED`。实跑证据：/tmp 临时 git 仓库回放 9 块后旧写法输出 1、新三条判据输出 0/0/0（exit 0），人为追加含相关符号的 `+` 行后三条分别打印 1/1/1（非恒绿，还原后复测 0/0/0）；红态 `6 FAIL / 1 PASS (7 组)`、绿态 8 PASS、兼容 2 PASS、`gofmt` 空、`go vet` exit 0、`./pkg/memory` ok（5.56s）、`./pkg/architecture` ok（3.18s）、`./pkg/tool` 语义 4 条 PASS（整包 `./pkg/tool` 因只改文本未重跑，沿用上一轮整包 ok 结论）；9 块目标 ⊆ 3 In scope；STOP 1..9 引用闭合；无 `/Users/` 硬编码或 `git stash`。
- **评审新增 MINOR（可选、不阻塞 APPROVE）**：CR618-03 —— 建议在 Done 代码形状条与 Step 0 测试名计数条补一句「`grep -c` 期望 0 时退出码为 1，只看打印数字」的说明（判据本身按打印数字 0 判定，实测三条均打印 0，不构成假红）。本次未改判据，留作后续措辞优化。
- **评审轮次**：full round = 1（第 1 轮 REVISE），闭环复核 1 次（不计新 full round），最终 `APPROVE`。未跑项：`./pkg/tool` 整包（仅文本修订后未重跑；上一轮评审已全包 ok 803 PASS）、全仓 `./...`、Windows 真机、真实模型会话。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。8 条新测试 8 PASS、`pkg/memory` `ok 11.507s`、`pkg/tool` `ok 37.603s`、`pkg/architecture` `ok 3.486s`；16 条形状 grep 全中（`LooksLikeGrepCommand` 定义 1 / 旧名 0、三个私有 helper 与 `pkg/tool` 侧三个都在、`shellGrepOutput` 1、Tokens 守卫 1、`Snapshot: &RecallSnapshot{StartLine: lines[0].Number, Lines: lines}` 1、`strings.Contains(file, " ")` = 0）；兄弟边界三条判据均 0、零 SQL 字面量。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-618-shell-grep-envelope`，提交 `09903630`（`fix(memory): collect shell grep hits from the JSON result envelope`）+ `8d29151e`（`refactor(tool): share the grep command predicate with the recall collector`）。
- **收口**：ff-only 落 dev `8d29151e`（未 push）；worktree/分支已删。
