# Plan 630: memories_read 按行边界截断并回传尾部行号，修复快照错位高亮（F03）

- **Generated and delivered by**: qkey/deepseek-flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (round 1 REVISE → 修订 → focused 闭环评审 APPROVE；CR630-01..06 全部 CLOSED，新增 CR630-08 MINOR 已修)

> **Executor instructions**: 逐步执行本计划，每个 Step 末尾的 **Verify** 必须实跑并逐条确认输出与「Expected on success」一致（含 PASS 计数与 `no tests to run` 为 0）；任何 STOP 条件（见 `## STOP conditions`）一出现立即停止并在报告里附上原始输出，不得自行发挥或扩大范围。只许修改 `## Scope` 里列出的 7 个文件。不要修改 `plans/README.md`，不要修改本计划文件（状态由 reviewer 维护）。每个补丁块都是机器可回放的：`Find` 段必须原文命中且唯一，请用回放工具或手工逐字照抄，不要手改空白与对齐（gofmt 结果已写入块内）。

> **Drift check (run first)**:
> 1. 在 worktree 根执行 `git status --porcelain -- pkg/memory/truncate.go pkg/memory/truncate_test.go pkg/memory/backend.go pkg/memory/backend_test.go pkg/memory/recall.go pkg/memory/recall_test.go pkg/tool/session_tools_test.go`，预期无输出（干净）或只有本计划自己的未提交改动。
> 2. 逐段对照 `## Current state` 的摘录（都在基线树 `/private/tmp/memory-plans-gen/base/for-630` 上实读）。允许行号移动与前置计划（605/609/611/618/627）带来的非目标段变化；**内容**不符（函数签名、语句、测试函数体变了）→ 触发 `STOP 1`。
> 3. 本计划 `Depends on` 的 609/627 以及 627 依赖的 611/618/605 已合入基线树，属**预期**改动：`pkg/memory/recall.go` 已被多次改造，`Current state` 的摘录就是改造后的文本，请照它核对。主树（`7d193fea`）上还带一份未提交的「Recall 未引用 Excerpt 单行改多行」修复；从 `7d193fea` 切出的干净 worktree 不含它**属预期**，它改的是 `excerptOf` 及其调用段，本计划只触碰 `recordMemoryRead` 与新增的 `readSnapshotLines`，两段互不相交，`Current state` 因此不摘 `excerptOf` 函数体（只在 `## Current state` 里点名它存在）。
> 4. 若 `pkg/memory/truncate.go` 里的 `MiddleTokens`/`tokenMarker`、`pkg/memory/backend.go` 里的 `ReadResponse`/`func (b Backend) read`，或 `pkg/tool/session_tools_test.go` 里 `TestMemoriesReadCapsOneCallAtToolReadMaxTokens` 的 `strings.Contains(whole.Content, "tokens truncated")` 断言摘录与 `Current state` 不同 → `STOP 1`。

## Status

- **Priority**: P0
- **Effort**: M
- **Risk**: MED（改的是模型可见的 `memories_read` 内容形态与 recall 快照行号映射，影响引用高亮；不能偏行、不能把截断标记当文件行；但不改 SQL/schema，也不动 `MiddleTokens` 既有语义）
- **Depends on**: `plans/609-memory-backend-contracts-and-naming.md`、`plans/627-recall-collector-narrow-query.md`（均 APPROVE；627 又依赖 611/618/605；基线树已按 605 + 609 + 611 + 618 + 627 回放，SQLite 快照 299 语句）
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树含 605/609/611/618/627 前置补丁与主树未提交的 Excerpt 修复）

## Owner decisions

**owner 红线（逐字）**：「引用必须精准高亮源行，绝不猜测行号」。模型只能引用它真正看见的行，看见的行必须带着它真实的行号；没看见的行必须诚实 unavailable。

本计划把契约逐字定死，执行器不留二选一：

1. **截断算法（按整行切，定死）**：新增 `cutReadLines(value string, firstLine, maxTokens int) readCut`（`pkg/memory/truncate.go`，包内私有）。
   - 预算仍是既有 `approxBytesPerToken = 4`：`maxBytes = max(0, maxTokens) * 4`（调用方 `Backend.read` 已把 `MaxTokens == 0` 替换成 `DefaultReadMaxTokens`，因此进入本函数的预算恒为正）。
   - `len(value) <= maxBytes`：**原样返回 value**（与今天 `MiddleTokens` 的「不超预算就逐字节不变」完全一致），`StartLine = firstLine`，`OmittedFrom = OmittedTo = 0`。
   - 超预算时把 value 切成「各行自带换行符」的整行数组（`wholeLines`），然后：头部 = 从头累计、**整行**装得进 `leftBudget = maxBytes/2` 的最长前缀；尾部 = 从尾累计、**整行**装得进 `rightBudget = maxBytes - leftBudget` 的最长后缀；两者之间的整行就是被省略的行。永不切在行中、永不切在 rune 中。
   - 可见内容 = 头部各行 + 一行截断标记 + 尾部各行；头部与标记之间、标记与尾部之间各一个 `\n`（即标记永远**独自一行**，绝不粘在正文行里）。尾部第一行之后的行号不重排。
   - 单行本身超过预算：该行既不进头部也不进尾部（整行要么整行显示、要么整行省略，**不截断行内文本**），因此内容只有标记行，`Available` 类语义保持诚实。
   - `StartLine`（响应里的 `start_line_number`）= `Content` 里第一条可见文件行的绝对行号：头部非空时为 `firstLine`；头部为空且尾部非空时为尾部首行号；两者都空时为 `firstLine`。
   - `MiddleTokens` 的语义与实现**不变**（`pkg/memory/pipeline.go` 仍在使用），只是 `Backend.read` 不再调用它。
2. **截断标记文案（逐字定死，英文短句、无中点、不暴露内部字段/工具名/JSON）**：
   - 省略多行：`…lines %d-%d omitted…`（例：`…lines 76-330 omitted…`）
   - 省略单行：`…line %d omitted…`（例：`…line 1 omitted…`）
   - 数值是**绝对文件行号**（被省略段的首行与末行），与响应里回传的 `omitted_from_line`/`omitted_to_line` 一致；这样模型与收集器都能算出标记前后各自的行号。
3. **`ReadResponse` 新增字段（定死）**：在 `pkg/memory/backend.go` 的 `ReadResponse` 末尾新增
   - `OmittedFromLine int`（json `omitted_from_line,omitempty`）
   - `OmittedToLine int`（json `omitted_to_line,omitempty`）
   语义：开销切（token 预算切）实际省略掉的**整行**的绝对文件行号区间；没有省略任何行时两者都是 `0` 且因 `omitempty` **不出现在线上 JSON 里**（既有 golden/断言 JSON 不变）。`max_lines` 造成的行窗口截断不算省略（那种截断内容连续、没有省略行），此时 `Truncated=true` 而两个字段仍为 `0`。`Truncated` 表达式保持原样：`end < len(content) || cut.Content != selected`。
4. **收集器编号规则（定死）**：`recordMemoryRead` 不再用运行计数器给内容行编号，改为按响应自己回传的编号还原（新增 `readSnapshotLines`，`pkg/memory/recall.go`）：
   - 头部可见行从 `start_line_number` 起连续编号到 `omitted_from_line - 1`；
   - 标记行**只**是标记，**不进快照、不占任何真实行号**；标记行在 `Content` 里的位置**按索引**判定（`marker = max(0, omitted_from_line - start_line_number)`，循环里 `index == marker` 的那一行跳过并把号跳到 `omitted_to_line + 1`），**不能按行号相等判定**——头部为空时 `start_line_number` 已被前移到尾部首行号，按号相等永远命中不了标记，会把标记行当真实文件行、尾段整体 +1；
   - 尾部可见行从 `omitted_to_line + 1` 起连续编号；
   - 拆行沿用文件自己的行语义（复用已有的 `textLines`：行尾换行符只表示「最后一行结束」，不再凭空多出一个空行；CRLF 行的 `\r` 去掉）；
   - 快照用既有的 `snapshotFromNumbered` 建（保留行号空洞、不重排、仍受 `RecallMaxSnapshotLines`/`RecallMaxLineRunes` 上限约束），与 `recordFileRead` 的既有做法一致；`Tokens`/`Excerpt` 只统计真实可见行（标记行不算内容、不进 excerpt）。
   - `unionSnapshots` / `citationWindow` / `mergeRecalled` **不改**：前者已按 `Number` 有序合并并保留空洞，后者按 `Number` 匹配；被省略的区间因此在 `citationWindow` 里交集为空 → `Available=false`（诚实），引用的文案保持现有英文原句不变。
5. **模型可见内容形态**：`memories_read` 的 `Content` 保持现有形态（原始多行文本 + `start_line_number`，不改成 `NN|` 编号行）。新增的信息只有两条：内容里那行标记（写明被省略的绝对行号区间）与 JSON 的 `omitted_from_line`/`omitted_to_line`。不改工具描述、不改 `pkg/tool/session_tools.go`。
6. **工具层测试断言（定死）**：`pkg/tool/session_tools_test.go` 的 `TestMemoriesReadCapsOneCallAtToolReadMaxTokens` 现在断言的是**旧**标记（`strings.Contains(whole.Content, "tokens truncated")`）；按行切后该旧标记不再出现，此断言必须改成新契约的逐字标记 `strings.Contains(whole.Content, "…lines 14-17 omitted…")`（该测试的 30 行 × 300 字节文件在 `ToolReadMaxTokens=2000` 下：头部 13 行、省略 14-17、尾部 18-30，实跑确认），`Truncated` 与 `(len(whole.Content)+3)/4 <= memory.ToolReadMaxTokens+64` 等其余断言原样保留。`pkg/tool/session_tools_test.go` 因此纳入本计划 In scope（Wave 4 唯一改它的计划；626 只把它列为预期不改、未编辑）。

## Why this matters

`memories_read` 的 token 预算切过去按字节切中段，切口落在行中；而 recall 收集器又把响应里的每一行按 `start_line_number + i` 顺次编号。于是截断点之后的每一行都被贴上错误的绝对行号：模型引用一个它真正看见过的尾行时，`CitationRecord` 会高亮源文件里**另一行**的文本并标 `Available=true`——直接违反 owner「精准高亮源行、绝不猜测行号」的红线；模型按真实行号引用时反而拿到诚实的 unavailable。修后：模型看见的每一行都是完整文件行、带真实行号；引用尾行高亮到正确文本；引用被省略的区间老实 unavailable；未超预算的读与今天逐字节一致。

## Root cause and evidence

因果链（行号均为基线树 `/private/tmp/memory-plans-gen/base/for-630` 实读）：

1. `pkg/memory/backend.go:461`（`func (b Backend) read`）：
   `truncatedText := MiddleTokens(selected, maxTokens)` —— `selected` 是 `content[start:end]`，即从 `LineOffset` 起的一段**完整行**文本。
2. `pkg/memory/truncate.go:12` `MiddleTokens` → `:26-28`：
   `leftEnd, rightStart := split(value, leftBudget, rightBudget)` 后 `value[:leftEnd] + tokenMarker(removed) + value[rightStart:]`，其中 `split`（`truncate.go:31-51`）只保证不切断 rune，**不保证落在行边界**；`tokenMarker`（`truncate.go:57-59`）只吐 `…N tokens truncated…`，没有换行、也不写任何行号。结果：切口那一行变成「前半行 + marker + 后半行」粘成一行，且 marker 之后的所有行被压成连续的若干行。
3. `pkg/memory/backend.go:462` 把这份文本作为 `ReadResponse.Content` 交回，`StartLineNumber` 仍是 `request.LineOffset`。
4. 该响应 JSON 落在会话消息行里；`pkg/memory/recall.go:841` `func (c *RecallCollector) recordMemoryRead` 解析它，`:860` `lines := strings.Split(response.Content, "\n")`，再 `:861` `c.seed(..., lines, response.StartLineNumber)`。
5. `recall.go:818` `func (c *RecallCollector) seed` → `snapshotFromLines(contentStart, contentLines)`（`recall.go:368-380`）按 `Number: startLine + i` **连续编号**每个内容行。
6. 截断点之后的每一行因此都拿到「连续但错误」的绝对行号（且粘行那一行把两段文件文本拼成一行）。
7. `recall.go:1367` `citationWindow` 按 `Number` 在快照里取区间并把这些 `Text` 当成源行返回 → 模型引用截断后真实存在的行时，高亮到错误文本、`Available=true`。

复现（在 `/private/tmp/for-630-a` 隔离树实跑，基线代码）：400 行 `realfileline_1..realfileline_400` 文件、`Backend.Read{LineOffset:1, MaxTokens:600}` → 落库 → `Collect`，实测输出：

```
probe_f03_test.go:26: truncated=true start=1 content="realfileline_1\n...realfileline_75\nrealfilel…1073 tokens truncated…eline_330\nrealfileline_331\n...realfileline_400\n"
probe_f03_test.go:47: snapshot line 76 = "realfilel…1073 tokens truncated…eline_330", file line 76 = "realfileline_76"
probe_f03_test.go:47: snapshot line 77 = "realfileline_331", file line 77 = "realfileline_77"
probe_f03_test.go:47: snapshot line 78 = "realfileline_332", file line 78 = "realfileline_78"
probe_f03_test.go:51: snapshot lines=147 mismatched=72
probe_f03_test.go:53: snapshot misaligned: 72 of 147 lines do not name the file line they claim
```

注：`147` 行 = 75 头 + 粘行 1 + 70 尾 + 末尾换行造成的幽灵空行 1（`strings.Split` 对结尾 `\n` 多出的一个空元素，也顺带修掉）。同一次探针输出与审计一致：第 76 行的快照文本是粘起来的 `realfilel…1073 tokens truncated…eline_330`。

同缺陷的其它入口核查：`grep -n 'MiddleTokens(' -r pkg --include=*.go` 只命中 `truncate.go`（定义与两处使用）、`pipeline.go:426`（对话历史的公共截断，不经行号）、`backend.go:461`（本缺陷）与 `instruction.go` 的一处注释文字；`memories_search` 的窗口截断走 `recordMemorySearch`（`recall.go:866`，每窗口内容连续、无行中切），不在本缺陷链上；`read_file` 走 `parseNumberedLines` 从可见 `NN|` 前缀取号（`recall.go:899-907`），早已是「编号来自所见文本」的正确形态，本计划复刻它的做法。

## Current state

目标文件角色：`truncate.go` = token 预算截断工具；`backend.go` = 记忆后端的 list/read/search 与响应结构；`recall.go` = recall 收集器（从落库消息还原被召回/被引用的记忆）；三个 `_test.go` = 对应测试。以下全部为基线树实读逐字摘录（行号仅作参考）。

`pkg/memory/truncate.go`（全文 59 行）：

```go
import (
	"fmt"
	"unicode/utf8"
)
```

```go
// MiddleTokens truncates text using the common four-bytes-per-token estimate
// while retaining context from both ends of the input.
func MiddleTokens(value string, maxTokens int) string {
	if value == "" {
		return ""
	}
	maxBytes := max(0, maxTokens) * approxBytesPerToken
	if maxTokens > 0 && len(value) <= maxBytes {
		return value
	}
	if maxBytes == 0 {
		return tokenMarker(approxTokens(len(value)))
	}

	leftBudget := maxBytes / 2
	rightBudget := maxBytes - leftBudget
	leftEnd, rightStart := split(value, leftBudget, rightBudget)
	removed := approxTokens(max(0, len(value)-maxBytes))
	return value[:leftEnd] + tokenMarker(removed) + value[rightStart:]
}
```

```go
func tokenMarker(removed int) string {
	return fmt.Sprintf("…%d tokens truncated…", removed)
}
```

`pkg/memory/backend.go:154-159`（`ReadResponse`，全仓构造点见下）：

```go
type ReadResponse struct {
	Path            string `json:"path"`
	StartLineNumber int    `json:"start_line_number"`
	Content         string `json:"content"`
	Truncated       bool   `json:"truncated"`
}
```

`pkg/memory/backend.go:443-463`（`func (b Backend) read` 尾段，缺陷落点）：

```go
	data, err := os.ReadFile(path)
	if err != nil {
		return ReadResponse{}, fmt.Errorf("I/O error while reading memories: %w", err)
	}
	if !utf8.Valid(data) {
		return ReadResponse{}, fmt.Errorf("I/O error while reading memories: file is not valid UTF-8")
	}
	content := string(data)
	start, ok := lineStart(content, request.LineOffset)
	if !ok {
		return ReadResponse{}, fmt.Errorf("line_offset exceeds file length")
	}
	end := lineEnd(content, start, request.MaxLines)
	selected := content[start:end]
	maxTokens := request.MaxTokens
	if maxTokens == 0 {
		maxTokens = DefaultReadMaxTokens
	}
	truncatedText := MiddleTokens(selected, maxTokens)
	return ReadResponse{Path: request.Path, StartLineNumber: request.LineOffset, Content: truncatedText, Truncated: end < len(content) || truncatedText != selected}, nil
}
```

`ReadResponse{` 全部构造点（`grep -rn 'ReadResponse{' pkg --include=*.go`）：生产代码只有 `pkg/memory/backend.go` 的 `read`（本计划唯一要改的构造点，`Read` 只转交 `target.read` 并补 `Path`）与 `pkg/tool/session_tools.go:1281/1286/1291` 的错误空返回；测试里 `pkg/memory/turn_reads_test.go:24`、`pkg/memory/recall_test.go:368/563/617/701/734/765/771/1170/1397`、`pkg/run/citation_reminder_test.go:48`、`pkg/gateway/api_routes_test.go:12295` 只填 `Path/StartLineNumber/Content`（新字段是 `omitempty` 的零值，线上 JSON 不变）。

`pkg/memory/backend.go:1150-1167`（`textLines`，本计划在 `recall.go` 里复用它拆行）：

```go
func textLines(content string) []string {
	if content == "" {
		return nil
	}
	lines := strings.Split(content, "\n")
	endedWithNewline := strings.HasSuffix(content, "\n")
	if endedWithNewline {
		lines = lines[:len(lines)-1]
	}
	terminatedLines := len(lines)
	if !endedWithNewline {
		terminatedLines--
	}
	for index := 0; index < terminatedLines; index++ {
		lines[index] = strings.TrimSuffix(lines[index], "\r")
	}
	return lines
}
```

`pkg/memory/recall.go:839-862`（`recordMemoryRead`，本计划要改）：

```go
// recordMemoryRead folds a memories_read result: the response's own path and
// start line anchor the content the model saw.
func (c *RecallCollector) recordMemoryRead(node sessionNode, projectKey string, agent, args, result string, at int64) []recalledSeed {
	var response struct {
		Path            string `json:"path"`
		StartLineNumber int    `json:"start_line_number"`
		Content         string `json:"content"`
	}
	if err := json.Unmarshal([]byte(result), &response); err != nil || response.Content == "" {
		return nil
	}
	// The result's own path is what the model was shown; prefer it when it
	// normalizes (retryMemoryPath may have resolved a different alias than
	// the argument named).
	scope, path, ok := NormalizeMemoryPath(c.roots, projectKey, response.Path)
	if !ok {
		scope, path, ok = NormalizeMemoryPath(c.roots, projectKey, readArgPath(args))
	}
	if !ok {
		return nil
	}
	lines := strings.Split(response.Content, "\n")
	return []recalledSeed{c.seed(node, agent, scope, path, RecallSourceRead, at, lines, response.StartLineNumber)}
}
```

`pkg/memory/recall.go:363-380`（`snapshotFromLines`）与 `:818-837`（`seed`）：

```go
func snapshotFromLines(startLine int, lines []string) *RecallSnapshot {
	if len(lines) == 0 {
		return nil
	}
	capped := make([]RecallSnapshotLine, 0, len(lines))
	for i, text := range lines {
		if len(capped) >= RecallMaxSnapshotLines {
			break
		}
		capped = append(capped, RecallSnapshotLine{Number: startLine + i, Text: clipLine(text)})
	}
	return &RecallSnapshot{StartLine: capped[0].Number, Lines: capped}
}
```

```go
func (c *RecallCollector) seed(node sessionNode, agent string, scope ScopeKind, path, source string, at int64, contentLines []string, contentStart int) recalledSeed {
	kind := RecallKindForPath(path)
	return recalledSeed{
		entry: RecalledEntry{
			Scope:  string(scope),
			Path:   path,
			Kind:   kind,
			Source: source,
			FirstSeen: RecallFirstSeen{
				At:        rfc3339(at),
				SessionID: node.id,
				Agent:     agent,
			},
			Tokens:   approxTokens(len(strings.Join(contentLines, "\n"))),
			Excerpt:  excerptOf(contentLines),
			Snapshot: snapshotFromLines(contentStart, contentLines),
		},
		at: at,
	}
}
```

`pkg/memory/recall.go:894-909`（`recordFileRead`，本计划照抄它「编号来自所见文本」的收尾方式）：

```go
	numbered, parsed := parseNumberedLines(result)
	if !parsed {
		return nil
	}
	seed := c.seed(node, agent, scope, path, RecallSourceRead, at, snapshotLinesOf(numbered), numbered[0].Number)
	// seed numbers its lines start+i; a read's own `NN|` prefixes are the only
	// absolute numbers the model saw, so a gap between them survives instead of
	// being filled by a running counter.
	seed.entry.Snapshot = snapshotFromNumbered(numbered)
	return []recalledSeed{seed}
```

`pkg/memory/recall.go:606-638`（`unionSnapshots`，不改，按 `Number` 合并保空洞）与 `:1363-1388`（`citationWindow`，不改，按 `Number` 取交集）：

```go
func unionSnapshots(a, b *RecallSnapshot) *RecallSnapshot {
	if a == nil || len(a.Lines) == 0 {
		return b
	}
	if b == nil || len(b.Lines) == 0 {
		return a
	}
	textByNumber := make(map[int]string, len(a.Lines)+len(b.Lines))
	for _, line := range a.Lines {
		textByNumber[line.Number] = line.Text
	}
	for _, line := range b.Lines {
		if _, seen := textByNumber[line.Number]; !seen {
			textByNumber[line.Number] = line.Text
		}
	}
	numbers := make([]int, 0, len(textByNumber))
	for number := range textByNumber {
		numbers = append(numbers, number)
	}
	sort.Ints(numbers)
	if len(numbers) > RecallMaxSnapshotLines {
		numbers = numbers[:RecallMaxSnapshotLines]
	}
	lines := make([]RecallSnapshotLine, 0, len(numbers))
	for _, number := range numbers {
		lines = append(lines, RecallSnapshotLine{Number: number, Text: textByNumber[number]})
	}
	return &RecallSnapshot{StartLine: lines[0].Number, Lines: lines}
}
```

`pkg/memory/instruction.go:322-338`（`snapshotFromNumbered`，本计划复用它而不是另写一个）：

```go
func snapshotFromNumbered(lines []RecallSnapshotLine) *RecallSnapshot {
	if len(lines) == 0 {
		return nil
	}
	if len(lines) > RecallMaxSnapshotLines {
		lines = lines[:RecallMaxSnapshotLines]
	}
	out := make([]RecallSnapshotLine, 0, len(lines))
	for _, line := range lines {
		out = append(out, RecallSnapshotLine{Number: line.Number, Text: clipLine(line.Text)})
	}
	return &RecallSnapshot{StartLine: out[0].Number, Lines: out}
}
```

既有测试 helper（本计划的新测试直接复用，签名已在基线树核对）：

- `pkg/memory/recall_test.go:20` `func newRecallFixture(t *testing.T) (context.Context, *state.SessionStore, *RecallCollector, string)` —— 真实 state 库 + 项目 scope 的记忆根 + 会话 `s-main`，返回 `projectKey`。
- `pkg/memory/recall_test.go:60` `func appendStoredMessage(t *testing.T, store *state.SessionStore, session string, msg llm.Message)`。
- `pkg/memory/recall_test.go:82` `func assistantWithCall(t *testing.T, name, arguments, callID string) llm.Message`。
- `pkg/memory/recall_test.go:89` `func toolResult(t *testing.T, callID, text string) llm.Message`。
- `pkg/memory/recall_test.go:95` `func recallScopeRoot(t *testing.T, roots Roots, projectKey string, global bool) string`。
- `pkg/memory/recall_test.go:799` `func citationMessage(t *testing.T, path string, start, end int, note string) llm.Message`。
- 测试模式参考（实读）：`TestMemoryRecallCollectMemoriesRead`（`recall_test.go:365`，读写走 JSON 往返）、`TestMemoryRecallSnapshotLimits`（`:758`）、`TestMemoryRecallCitationMatchedAndClamped`（`:822`，`Available`/`Window`/`UnavailableReason` 断言）、`TestReadUsesOneIndexedLines`（`backend_test.go:74`）、`TestReadTruncatesTheMiddleByApproximateTokenBudget`（`backend_test.go:89`，**它把缺陷行为写死了，本计划 Step 1 改写它**）、`TestMiddleTokens`（`truncate_test.go:5`）。
- 现有 `pkg/memory/backend_test.go:89-101`（要被 Step 1 改写的旧测试）：

```go
func TestReadTruncatesTheMiddleByApproximateTokenBudget(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "MEMORY.md"), []byte("example output"), 0o644); err != nil {
		t.Fatal(err)
	}
	response, err := New(root).Read(ReadRequest{Path: "MEMORY.md", LineOffset: 1, MaxTokens: 1})
	if err != nil {
		t.Fatal(err)
	}
	if response.Content != "ex…3 tokens truncated…ut" || !response.Truncated {
		t.Fatalf("response = %#v", response)
	}
}
```

模型可见面（`pkg/tool/session_tools.go` 生产代码不在本计划改动范围；`pkg/tool/session_tools_test.go` 在 In scope）：`pkg/tool/session_tools.go:1279-1299` 把 `Backend.Read` 的返回值原样作为 `memories_read` 工具结果（`ReadResponse` 的 JSON），`MaxTokens: memory.ToolReadMaxTokens`（2000）；`:1298` 只读 `response.Truncated` 打点。`pkg/memory/turn_reads.go` 只取 `seed.entry.Path`，不看快照文本。`pkg/memory/instruction.go` 的 `middleLines`/`renderInjectedLines` 是注入摘要的同类「按行切 + 带行号快照」实现，但它的标记是 `…N tokens truncated…`、返回的只有 `headCount/tailStart`，且 `middleLines` 在「单行超预算」时用 `startAt[tailStart]` 取下标会越界，故本计划在 `truncate.go` 里写自己的行对齐切法而不是调用它。

`pkg/tool/session_tools_test.go:1937-1985`（`TestMemoriesReadCapsOneCallAtToolReadMaxTokens`，Step 6 的补丁块锚点；它把旧标记写死了，按行切后必红）：

```go
func TestMemoriesReadCapsOneCallAtToolReadMaxTokens(t *testing.T) {
	home := t.TempDir()
	root := testMemoryScopeRoot(t, home)
	if err := os.MkdirAll(root.MemoryRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	var lines []string
	for i := 1; i <= 30; i++ {
		lines = append(lines, fmt.Sprintf("%03d %s", i, strings.Repeat("m", 296)))
	}
	if err := os.WriteFile(filepath.Join(root.MemoryRoot, "MEMORY.md"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	handlers := memoryToolHandlers(t, home)

	result, err := handlers["memories_read"](context.Background(), `{"path":"MEMORY.md"}`)
	if err != nil {
		t.Fatalf("read MEMORY.md: %v", err)
	}
	whole, ok := result.(memory.ReadResponse)
	if !ok {
		t.Fatalf("response = %#v", result)
	}
	if !whole.Truncated {
		t.Fatal("a file past the per-call cap must come back truncated")
	}
	if !strings.Contains(whole.Content, "tokens truncated") {
		t.Fatalf("the cap must mark the cut: %q", whole.Content)
	}
	if got := (len(whole.Content) + 3) / 4; got > memory.ToolReadMaxTokens+64 {
		t.Fatalf("one read returned %d tokens, cap %d", got, memory.ToolReadMaxTokens)
	}
```

（该测试后半段用 `max_lines:10` 读同一文件并断言 `part.Content == strings.Join(lines[:10], "\n") + "\n"`、`part.Truncated` 为真——本计划不改那部分，保持原样。）

项目约定：Go 代码必须 gofmt 干净；提交用 Conventional Commits + `git commit -s`；文案中文用中文、英文用英文短句，**禁止中点 `·`**，不向用户/模型暴露内部字段名、工具名、JSON 片段；Windows/macOS/Linux 路径与 CRLF 行为一致（`textLines` 已统一 CRLF 处理）；测试文件名最多 2 个下划线（本计划不新建文件）。

## Commands you will need

环境前缀（在 worktree 根执行一次，后续命令沿用）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export FOREBRAIN_HOME="$(mktemp -d)"
```

| Purpose | Command | Expected on success |
| --- | --- | --- |
| 基线漂移检查 | `git status --porcelain -- pkg/memory/truncate.go pkg/memory/truncate_test.go pkg/memory/backend.go pkg/memory/backend_test.go pkg/memory/recall.go pkg/memory/recall_test.go pkg/tool/session_tools_test.go` | 只列出本计划自己改的文件（或空） |
| 锚点存在性 | 见下方锚点 grep 代码块 | 每项计数与 Step 0 给的期望值一致 |
| 只跑新测试（绿态判据） | 用下方『全量新测试一起跑（Done criteria 用）』那一行的正则：`go test -tags fts5 ./pkg/memory -run '<该行正则>' -count=1 -v > /tmp/f630.log 2>&1; echo exit=$?; grep -c '^--- PASS:' /tmp/f630.log; grep -c '^--- FAIL:' /tmp/f630.log; grep -c 'no tests to run' /tmp/f630.log` | `exit=0`，`--- PASS` 计数恰等于预期整数，`--- FAIL` 为 0，`no tests to run` 为 0 |
| 红态（Step 1 后） | 用下方『焦点正则（Step 1 红态用）』那一行的正则（同一条命令） | `exit=1`，`--- PASS:` 为 0，`--- FAIL:` 恰等于 4，`no tests to run` 为 0，输出含下方列出的断言原文 |
| 整包回归 | `go test -tags fts5 ./pkg/memory -count=1` | `ok  github.com/forebrain-harness/forebrain-harness/pkg/memory` |
| 工具包回归（CR630-01） | `go test -tags fts5 ./pkg/tool -count=1` | **整包 `ok`**（Step 6 之后才成立；Step 3-5 期间 `TestMemoriesReadCapsOneCallAtToolReadMaxTokens` 因旧断言仍红，属预期） |
| 相邻包回归 | `go test -tags fts5 ./pkg/tool ./pkg/gateway ./pkg/architecture ./pkg/run -count=1` | `pkg/tool`/`pkg/gateway`/`pkg/architecture` 全 `ok`；`pkg/run` 的失败测试集合必须与**未打补丁基线树**上实跑的集合逐条一致（见 `## Maintenance notes` 的 CR630-05 做法），不一致才按 `STOP 7` 停下 |
| 架构门禁 | `go test -tags fts5 ./pkg/architecture -count=1` | `ok`（`TestFileNamesHaveAtMostTwoUnderscores`、fan-out 预算、SQL 快照全绿；本计划不改 SQL） |
| 格式化 | `gofmt -l pkg/memory/truncate.go pkg/memory/truncate_test.go pkg/memory/backend.go pkg/memory/backend_test.go pkg/memory/recall.go pkg/memory/recall_test.go pkg/tool/session_tools_test.go` | 无输出 |
| 静态检查 | `go vet -tags fts5 ./pkg/memory ./pkg/tool` | 无输出，exit 0 |

`-run` 正则统一放这里（不要在表格里写带 `|` 的正则）：

```
# 焦点正则（Step 1 红态用）
'^TestReadTruncatesOnLineBoundariesByApproximateTokenBudget$|^TestReadTruncatedLinesStayWhole$|^TestMemoryRecallTruncatedReadKeepsSnapshotLineNumbers$|^TestMemoryRecallFullReadSnapshotMatchesFileLines$'
# 焦点正则（Step 2 用）
'^TestCutReadLinesSnapsToWholeLines$|^TestMiddleTokens$'
# 焦点正则（Step 3 用）
'^TestReadTruncatesOnLineBoundariesByApproximateTokenBudget$|^TestReadTruncatedLinesStayWhole$|^TestReadUsesOneIndexedLines$|^TestReadRejectsTheLineAfterATrailingNewline$'
# 焦点正则（Step 4 用）
'^TestMemoryRecallTruncatedReadKeepsSnapshotLineNumbers$|^TestMemoryRecallFullReadSnapshotMatchesFileLines$|^TestMemoryRecallCollectMemoriesRead$'
# 焦点正则（Step 5 用）
'^TestReadReportsTheOmittedLineRange$|^TestReadTruncatedLinesStayWhole$'
# 全量新测试一起跑（Done criteria 用）
'^TestCutReadLinesSnapsToWholeLines$|^TestMiddleTokens$|^TestReadTruncatesOnLineBoundariesByApproximateTokenBudget$|^TestReadTruncatedLinesStayWhole$|^TestReadReportsTheOmittedLineRange$|^TestMemoryRecallTruncatedReadKeepsSnapshotLineNumbers$|^TestMemoryRecallFullReadSnapshotMatchesFileLines$'
# 焦点正则（Step 6 用，在 ./pkg/tool 上跑）
'^TestMemoriesReadCapsOneCallAtToolReadMaxTokens$'
```

在隔离树/worktree 里跑（`$TREE` 是你的树根，`cd "$TREE"` 后再设上面的环境前缀）：

```bash
go test -tags fts5 ./pkg/memory -run '<上面的正则>' -count=1 -v > /tmp/f630.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/f630.log; grep -c '^--- FAIL:' /tmp/f630.log; grep -c 'no tests to run' /tmp/f630.log
```

（本计划**不需要** `pkg/gateway/dist` 拷贝或 `third_party` 软链补齐之外的任何 worktree 特化：派发方给的 worktree 已含 `third_party/libtokenizers` 与 `third_party/pdfium`，`go test ./pkg/gateway` 只在整包回归里跑，需要 `${MAIN_CHECKOUT}/pkg/gateway/dist` 时按仓库通行做法 `cp -R "${MAIN_CHECKOUT}/pkg/gateway/dist" pkg/gateway/dist` 再跑。）禁止在命令里写死 `/Users/...` 绝对路径；禁止 `git stash`。

## Scope

**In scope**（只许修改这些文件，7 个，不得增删）：

- `pkg/memory/truncate.go`
- `pkg/memory/truncate_test.go`
- `pkg/memory/backend.go`
- `pkg/memory/backend_test.go`
- `pkg/memory/recall.go`
- `pkg/memory/recall_test.go`
- `pkg/tool/session_tools_test.go`（第 1 轮评审后扩入：`TestMemoriesReadCapsOneCallAtToolReadMaxTokens` 的旧标记断言必须随新标记一起改，见 CR630-01；Wave 4 唯一改它的计划，626 只把它列为预期不改、未编辑）

**Out of scope**（不要碰）：

- `plans/README.md` 与本计划文件 `plans/630-memories-read-line-aligned-truncation.md`（由 reviewer 维护）。
- `pkg/memory/citation_backfill.go`（引用回填细节归计划 632）。
- `pkg/memory/ftsindex.go` 与搜索索引相关文件（归计划 633）。
- `pkg/tool/session_tools.go`（`memories_read` 工具壳与描述不改）、`pkg/tool/format.go`、`pkg/tool` 下除 `session_tools_test.go` 以外的任何文件、`pkg/cardview`、`pkg/tui`、`pkg/gateway`、`frontend`、`editors/vscode`。
- `pkg/memory/instruction.go`（注入摘要的 `middleLines`/`renderInjectedLines`/`snapshotFromNumbered` 只被复用，不改）。
- `pkg/memory/pipeline.go`（`MiddleTokens` 的语义与调用点不动）。
- 任何 SQL/schema/迁移/`pkg/state`/`pkg/architecture/testdata/sqlite_sql_snapshot.json`（本计划不改 SQL，不需要再生快照）。
- 别的 recall 来源（`recordMemorySearch`、`recordFileRead`、`recordShellGrep`、manifest 注入）的编号逻辑与 `citationWindow`/`unionSnapshots` 的实现。

## Git workflow

- 在派发方提供的 worktree（形如 `.worktrees/630-memories-read-line-aligned-truncation`）内工作，**不要自己创建 worktree**。
- 按逻辑单元提交，Conventional Commits：先 `test(memory): pin line-aligned memories_read truncation`（Step 1 的红态测试可以单独提交或与修复合并，由你按 worktree 状态决定），再 `fix(memory): cut memories_read by whole lines and report omitted line numbers`。
- 提交一律 `git commit -s`（DCO），并带 footer `Executed-by: qkey/deepseek-flash@max`（必须能过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。
- **永不 push、永不 merge 到用户分支**；不要 `git stash`、不要 `git checkout --` 别人的改动。若派发简报要求留工作区不提交，按简报执行。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

在 worktree 根跑：

```bash
cd "$TREE"   # 你的隔离树或 worktree
git status --porcelain -- pkg/memory/truncate.go pkg/memory/truncate_test.go pkg/memory/backend.go pkg/memory/backend_test.go pkg/memory/recall.go pkg/memory/recall_test.go pkg/tool/session_tools_test.go
grep -c 'func MiddleTokens(' pkg/memory/truncate.go
grep -c 'func tokenMarker(' pkg/memory/truncate.go
grep -n 'func (b Backend) read(' pkg/memory/backend.go
grep -c 'func (c \*RecallCollector) recordMemoryRead(' pkg/memory/recall.go
grep -c 'func textLines(' pkg/memory/backend.go
grep -c 'func snapshotFromNumbered(' pkg/memory/instruction.go
grep -c 'func snapshotLinesOf(' pkg/memory/instruction.go
grep -c 'func TestReadTruncatesTheMiddleByApproximateTokenBudget' pkg/memory/backend_test.go
grep -c 'func TestMiddleTokens' pkg/memory/truncate_test.go
grep -c 'func TestMemoryRecallNarrowRowsKeepEveryRecallSignal' pkg/memory/recall_test.go
grep -c 'func TestEmptyListAndSearchEncodeAsEmptyArrays' pkg/memory/backend_test.go
grep -c 'func TestMemoriesReadCapsOneCallAtToolReadMaxTokens' pkg/tool/session_tools_test.go
grep -c 'strings.Contains(whole.Content, "tokens truncated")' pkg/tool/session_tools_test.go
grep -c 'omitted' pkg/tool/session_tools_test.go
grep -rn 'MiddleTokens' pkg/memory/truncate.go pkg/memory/backend.go pkg/memory/pipeline.go pkg/memory/instruction.go
grep -rn 'OmittedFromLine\|omitted_from_line\|cutReadLines\|readSnapshotLines\|lineGapMarker' pkg --include=*.go | wc -l
```

期望（已在基线树 `/private/tmp/memory-plans-gen/base/for-630` 实跑核对）：

- `git status --porcelain -- <7 文件>`：空（或只有本计划自己的改动）。
- `func MiddleTokens(` = `1`；`func tokenMarker(` = `1`；`func (b Backend) read(` 命中 1 行（`backend.go:415`）；`func (c *RecallCollector) recordMemoryRead(` = `1`；`func textLines(` = `1`；`func snapshotFromNumbered(` = `1`；`func snapshotLinesOf(` = `1`；`func TestReadTruncatesTheMiddleByApproximateTokenBudget` = `1`；`func TestMiddleTokens` = `1`；`func TestMemoryRecallNarrowRowsKeepEveryRecallSignal` = `1`；`func TestEmptyListAndSearchEncodeAsEmptyArrays` = `1`；`func TestMemoriesReadCapsOneCallAtToolReadMaxTokens` = `1`；`strings.Contains(whole.Content, "tokens truncated")` = `1`（Step 6 要换掉的旧断言）；`omitted` in `pkg/tool/session_tools_test.go` = `0`（新标记断言尚未存在）。
- `MiddleTokens` 行数：`truncate.go:2`、`backend.go:1`、`pipeline.go:1`、`instruction.go:1`。
- 最后一条 grep（新符号不存在）= `0`：证明 `OmittedFromLine`/`omitted_from_line`/`cutReadLines`/`readSnapshotLines`/`lineGapMarker` 都还是新的。
- 再逐段对照 `## Current state` 的摘录（`MiddleTokens`、`tokenMarker`、`ReadResponse`、`read` 尾段、`recordMemoryRead`、`seed`、`snapshotFromLines`、`recordFileRead` 尾段、`textLines`、`snapshotFromNumbered`、`TestMemoriesReadCapsOneCallAtToolReadMaxTokens` 断言段）。内容不符 → `STOP 1`。
- 记下未打补丁基线树的 `./pkg/run` 失败测试**名字**集合：`go test -tags fts5 ./pkg/run -count=1 > /tmp/run-base.log 2>&1; grep -E '^--- FAIL' /tmp/run-base.log | sed -E 's/ \([0-9.]+s\)$//' | sort > /tmp/run-base.fails; cat /tmp/run-base.fails`（要比的是名字集合，耗时后缀每轮都变；Done criteria 与 `STOP 7` 都与这份集合逐条对照，不写死测试名）。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

三个新断言都只使用**现有** API（`Backend.Read` 的 `Content/Truncated/StartLineNumber` 与 `Collect` 的结果），所以在修复前是「编译通过 + 断言失败」，不是 build failed。

<!-- EDIT pkg/memory/backend_test.go -->
Find:
```go
func TestReadTruncatesTheMiddleByApproximateTokenBudget(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "MEMORY.md"), []byte("example output"), 0o644); err != nil {
		t.Fatal(err)
	}
	response, err := New(root).Read(ReadRequest{Path: "MEMORY.md", LineOffset: 1, MaxTokens: 1})
	if err != nil {
		t.Fatal(err)
	}
	if response.Content != "ex…3 tokens truncated…ut" || !response.Truncated {
		t.Fatalf("response = %#v", response)
	}
}
```
Replace:
```go
func TestReadTruncatesOnLineBoundariesByApproximateTokenBudget(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "MEMORY.md"), []byte("example output"), 0o644); err != nil {
		t.Fatal(err)
	}
	response, err := New(root).Read(ReadRequest{Path: "MEMORY.md", LineOffset: 1, MaxTokens: 1})
	if err != nil {
		t.Fatal(err)
	}
	if response.Content != "…line 1 omitted…\n" || !response.Truncated || response.StartLineNumber != 1 {
		t.Fatalf("response = %#v", response)
	}
}

// TestReadTruncatedLinesStayWhole pins the line-aligned cut: every line the
// model is shown is a whole file line, the marker stands as a line of its own
// naming the range it hides, and the visible tail resumes at the file line it
// really is.
func TestReadTruncatedLinesStayWhole(t *testing.T) {
	root := t.TempDir()
	fileLines := make([]string, 0, 400)
	for i := 1; i <= 400; i++ {
		fileLines = append(fileLines, fmt.Sprintf("realfileline_%d", i))
	}
	if err := os.WriteFile(filepath.Join(root, "MEMORY.md"), []byte(strings.Join(fileLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	response, err := New(root).Read(ReadRequest{Path: "MEMORY.md", LineOffset: 1, MaxTokens: 600})
	if err != nil {
		t.Fatal(err)
	}
	if !response.Truncated || response.StartLineNumber != 1 {
		t.Fatalf("response = %#v", response)
	}
	want := append(append(append([]string{}, fileLines[:75]...), "…lines 76-330 omitted…"), fileLines[330:]...)
	got := textLines(response.Content)
	if len(got) != len(want) {
		t.Fatalf("content has %d lines, want %d: %q", len(got), len(want), response.Content)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("content line %d = %q, want %q", i+1, got[i], want[i])
		}
	}
}
```

接着给 `recall_test.go` 追加两个端到端测试（锚点是文件末尾测试函数的结尾四行，全文唯一）：

<!-- EDIT pkg/memory/recall_test.go -->
Find:
```go
	want := RecallCounts{Recalled: 2, Cited: 1, CitedPercent: 50}
	if recall.Counts != want {
		t.Fatalf("counts = %+v, want %+v", recall.Counts, want)
	}
}
```
Replace:
```go
	want := RecallCounts{Recalled: 2, Cited: 1, CitedPercent: 50}
	if recall.Counts != want {
		t.Fatalf("counts = %+v, want %+v", recall.Counts, want)
	}
}

// TestMemoryRecallTruncatedReadKeepsSnapshotLineNumbers holds a budget-cut
// memories_read to the file's own line numbers: the snapshot keeps the visible
// head and tail under the numbers they really carry, the marker line stands
// for no file line, a citation into the tail validates against the text the
// file holds there, and a citation into what the cut hid stays honest.
func TestMemoryRecallTruncatedReadKeepsSnapshotLineNumbers(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	root := recallScopeRoot(t, collector.roots, projectKey, false)
	fileLines := make([]string, 0, 400)
	for i := 1; i <= 400; i++ {
		fileLines = append(fileLines, fmt.Sprintf("realfileline_%d", i))
	}
	if err := os.WriteFile(filepath.Join(root, "MEMORY.md"), []byte(strings.Join(fileLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	response, err := New(root).Read(ReadRequest{Path: "MEMORY.md", LineOffset: 1, MaxTokens: 600})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "memories_read", `{"path":"MEMORY.md"}`, "c1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1", string(encoded)))
	appendStoredMessage(t, store, "s-main", citationMessage(t, "MEMORY.md", 375, 380, "tail"))
	appendStoredMessage(t, store, "s-main", citationMessage(t, "MEMORY.md", 200, 201, "hidden"))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %+v", recall.Recalled)
	}
	entry := recall.Recalled[0]
	if entry.Snapshot == nil {
		t.Fatalf("entry lost its snapshot: %+v", entry)
	}
	numbers := make([]int, 0, len(entry.Snapshot.Lines))
	for _, line := range entry.Snapshot.Lines {
		numbers = append(numbers, line.Number)
		if line.Number < 1 || line.Number > len(fileLines) {
			t.Fatalf("snapshot line %d names no line of the file", line.Number)
		}
		if want := fileLines[line.Number-1]; line.Text != want {
			t.Fatalf("snapshot line %d = %q, the file holds %q there", line.Number, line.Text, want)
		}
		if strings.Contains(line.Text, "omitted") {
			t.Fatalf("the cut marker must not stand for a file line: %+v", line)
		}
	}
	if len(numbers) != 75+70 || numbers[0] != 1 || numbers[74] != 75 || numbers[75] != 331 || numbers[len(numbers)-1] != 400 {
		t.Fatalf("snapshot numbers = %d lines, ...%v..., want 75 head lines then the tail from 331", len(numbers), numbers[max(0, len(numbers)-6):])
	}
	if strings.Contains(entry.Excerpt, "omitted") {
		t.Fatalf("excerpt quoted the cut marker: %q", entry.Excerpt)
	}
	if len(recall.Cited) != 2 {
		t.Fatalf("cited = %+v", recall.Cited)
	}
	for _, record := range recall.Cited {
		switch record.Note {
		case "tail":
			if !record.Available || record.Window == nil || record.Window.StartLine != 375 || record.Window.EndLine != 380 {
				t.Fatalf("tail citation = %+v", record)
			}
			if record.Window.Lines[0].Text != "realfileline_375" || record.Window.Lines[5].Text != "realfileline_380" {
				t.Fatalf("tail citation window = %+v", record.Window.Lines)
			}
		case "hidden":
			if record.Available || record.Window != nil || record.UnavailableReason == "" {
				t.Fatalf("a citation into the omitted range must stay honest: %+v", record)
			}
		default:
			t.Fatalf("unexpected citation record: %+v", record)
		}
	}

	// A cut whose very first line is over budget leaves no visible head: the
	// content opens on the marker line, which must still stand for no file
	// line, so the visible tail keeps the numbers the file really holds.
	headless := "extensions/ad_hoc/notes/headless.md"
	headlessLines := []string{strings.Repeat("x", 60), "shortline", "tail2"}
	if err := os.MkdirAll(filepath.Dir(filepath.Join(root, headless)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, headless), []byte(strings.Join(headlessLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	headlessRead, err := New(root).Read(ReadRequest{Path: headless, LineOffset: 1, MaxTokens: 10})
	if err != nil {
		t.Fatal(err)
	}
	if headlessRead.Content != "…line 1 omitted…\nshortline\ntail2\n" || headlessRead.StartLineNumber != 2 {
		t.Fatalf("head-empty read = %#v", headlessRead)
	}
	encoded, err = json.Marshal(headlessRead)
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "memories_read", `{"path":"`+headless+`"}`, "c2"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c2", string(encoded)))
	appendStoredMessage(t, store, "s-main", citationMessage(t, headless, 2, 2, "headless tail"))

	recall, err = collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	var headlessEntry *RecalledEntry
	var headlessCitation *CitationRecord
	for i := range recall.Recalled {
		if recall.Recalled[i].Path == headless {
			headlessEntry = &recall.Recalled[i]
		}
	}
	for i := range recall.Cited {
		if recall.Cited[i].Note == "headless tail" {
			headlessCitation = &recall.Cited[i]
		}
	}
	if headlessEntry == nil || headlessEntry.Snapshot == nil {
		t.Fatalf("head-empty read lost its snapshot: %+v", recall.Recalled)
	}
	snapshot := headlessEntry.Snapshot.Lines
	if len(snapshot) != 2 || snapshot[0].Number != 2 || snapshot[0].Text != "shortline" ||
		snapshot[1].Number != 3 || snapshot[1].Text != "tail2" {
		t.Fatalf("head-empty snapshot = %+v", snapshot)
	}
	if headlessCitation == nil || !headlessCitation.Available || headlessCitation.Window == nil ||
		headlessCitation.Window.Lines[0].Text != "shortline" {
		t.Fatalf("head-empty tail citation = %+v", headlessCitation)
	}
}

// TestMemoryRecallFullReadSnapshotMatchesFileLines holds an uncut read to the
// file's own lines: a trailing line break ends the last line instead of
// inventing an empty one after it.
func TestMemoryRecallFullReadSnapshotMatchesFileLines(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	root := recallScopeRoot(t, collector.roots, projectKey, false)
	if err := os.WriteFile(filepath.Join(root, "MEMORY.md"), []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	response, err := New(root).Read(ReadRequest{Path: "MEMORY.md", LineOffset: 1})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "memories_read", `{"path":"MEMORY.md"}`, "c1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1", string(encoded)))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 || recall.Recalled[0].Snapshot == nil {
		t.Fatalf("recalled = %+v", recall.Recalled)
	}
	lines := recall.Recalled[0].Snapshot.Lines
	if len(lines) != 2 || lines[0].Number != 1 || lines[0].Text != "one" || lines[1].Number != 2 || lines[1].Text != "two" {
		t.Fatalf("snapshot = %+v", lines)
	}
}
```

**Verify**（预期**失败**；本步结束后累计补丁块数 = **2**，`K_red = 2`；用 `--upto-block 2` 回放到这里应得红）。本步的两条 recall 断言里，「头部为空」那半段写在同一测试函数 `TestMemoryRecallTruncatedReadKeepsSnapshotLineNumbers` 内（不新增测试函数，焦点 FAIL 数因此仍是 4）：

```bash
go test -tags fts5 ./pkg/memory -run '^TestReadTruncatesOnLineBoundariesByApproximateTokenBudget$|^TestReadTruncatedLinesStayWhole$|^TestMemoryRecallTruncatedReadKeepsSnapshotLineNumbers$|^TestMemoryRecallFullReadSnapshotMatchesFileLines$' -count=1 -v > /tmp/f630-red.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/f630-red.log; grep -c '^--- FAIL:' /tmp/f630-red.log; grep -c 'no tests to run' /tmp/f630-red.log; grep -E '^(    backend_test|    recall_test)' /tmp/f630-red.log
```

期望：`exit=1`，`--- PASS:` = `0`，`--- FAIL:` = `4`，`no tests to run` = `0`，且输出含下面四行断言原文（作者实跑值，行号可能随前置计划移动）：

- `backend_test.go:99: response = memory.ReadResponse{Path:"MEMORY.md", StartLineNumber:1, Content:"ex…3 tokens truncated…ut", Truncated:true, ...}`
- `backend_test.go:130: content line 76 = "realfilel…1073 tokens truncated…eline_330", want "…lines 76-330 omitted…"`
- `recall_test.go` 里 `snapshot line 76 = "realfilel…1073 tokens truncated…eline_330", the file holds "realfileline_76" there`
- `recall_test.go` 里 `snapshot = [{1 one} {2 two} {3 }]`（未截断读多出幽灵空行那一例）

若失败信息是 `build failed` / `undefined:` / `no tests to run` → 不是有效的红，停下按 `STOP 5` 报告。

### Step 2: 落地行对齐截断原语与单元测试

先加 `strings` 导入（新代码用 `strings.Builder`），再在 `truncate.go` 末尾追加 `lineGapMarker`/`readCut`/`cutReadLines`/`wholeLines`/`wholeLineRuns`。

<!-- EDIT pkg/memory/truncate.go -->
Find:
```go
import (
	"fmt"
	"unicode/utf8"
)
```
Replace:
```go
import (
	"fmt"
	"strings"
	"unicode/utf8"
)
```

<!-- EDIT pkg/memory/truncate.go -->
Find:
```go
func tokenMarker(removed int) string {
	return fmt.Sprintf("…%d tokens truncated…", removed)
}
```
Replace:
```go
func tokenMarker(removed int) string {
	return fmt.Sprintf("…%d tokens truncated…", removed)
}

// lineGapMarker is the standalone line a budget-cut read shows in place of the
// whole lines it left out. It names the omitted range in absolute file line
// numbers, so both a reader and a citation can tell which file line each
// visible run around it names.
func lineGapMarker(firstLine, lastLine int) string {
	if firstLine == lastLine {
		return fmt.Sprintf("…line %d omitted…", firstLine)
	}
	return fmt.Sprintf("…lines %d-%d omitted…", firstLine, lastLine)
}

// readCut is one budget cut's outcome: the content a read shows and the
// absolute file line numbers its visible runs occupy.
type readCut struct {
	Content     string
	StartLine   int // absolute line number of Content's first visible file line
	OmittedFrom int // first whole line the cut hid; 0 when nothing was hid
	OmittedTo   int // last whole line the cut hid; 0 when nothing was hid
}

// cutReadLines applies the read token budget to a run of whole lines. It never
// cuts inside a line or a rune: the visible head is the longest run of leading
// whole lines that fits half the budget, the visible tail is the longest
// suffix that fits the other half, and the line between them is the marker
// naming the range it stands for. maxTokens is a positive budget.
func cutReadLines(value string, firstLine, maxTokens int) readCut {
	maxBytes := max(0, maxTokens) * approxBytesPerToken
	if value == "" || len(value) <= maxBytes {
		return readCut{Content: value, StartLine: firstLine}
	}
	lines := wholeLines(value)
	headCount, tailStart := wholeLineRuns(lines, maxBytes/2, maxBytes-maxBytes/2)
	omittedFrom := firstLine + headCount
	omittedTo := firstLine + tailStart - 1
	startLine := firstLine
	if headCount == 0 && tailStart < len(lines) {
		startLine = firstLine + tailStart
	}
	var visible strings.Builder
	for _, line := range lines[:headCount] {
		visible.WriteString(line)
	}
	visible.WriteString(lineGapMarker(omittedFrom, omittedTo))
	visible.WriteString("\n")
	for _, line := range lines[tailStart:] {
		visible.WriteString(line)
	}
	return readCut{Content: visible.String(), StartLine: startLine, OmittedFrom: omittedFrom, OmittedTo: omittedTo}
}

// wholeLines splits text into its lines, each keeping its own line terminator,
// so joining them reproduces the input byte for byte. A trailing newline ends
// the last line instead of starting an empty one.
func wholeLines(value string) []string {
	var lines []string
	start := 0
	for index := 0; index < len(value); index++ {
		if value[index] == '\n' {
			lines = append(lines, value[start:index+1])
			start = index + 1
		}
	}
	if start < len(value) {
		lines = append(lines, value[start:])
	}
	return lines
}

// wholeLineRuns picks the two visible runs of a line cut: headCount leading
// lines that fit whole inside the left budget, and the index the longest
// suffix fitting the right budget starts at (len(lines) when not even the last
// line fits, which leaves the tail run empty).
func wholeLineRuns(lines []string, leftBudget, rightBudget int) (headCount, tailStart int) {
	consumed := 0
	for headCount < len(lines) && consumed+len(lines[headCount]) <= leftBudget {
		consumed += len(lines[headCount])
		headCount++
	}
	consumed = 0
	tailStart = len(lines)
	for index := len(lines) - 1; index >= 0 && consumed+len(lines[index]) <= rightBudget; index-- {
		consumed += len(lines[index])
		tailStart = index
	}
	return headCount, tailStart
}
```

再给 `truncate_test.go` 追加单元测试（锚点是 `TestMiddleTokens` 的结尾；新测试只用到 `testing`，不新增 import）：

<!-- EDIT pkg/memory/truncate_test.go -->
Find:
```go
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := MiddleTokens(test.input, test.budget); got != test.want {
				t.Fatalf("MiddleTokens() = %q, want %q", got, test.want)
			}
		})
	}
}
```
Replace:
```go
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := MiddleTokens(test.input, test.budget); got != test.want {
				t.Fatalf("MiddleTokens() = %q, want %q", got, test.want)
			}
		})
	}
}

// TestCutReadLinesSnapsToWholeLines holds the read budget to whole lines: no
// line and no rune is ever cut, the marker is a line of its own naming the
// range it hides, and Content is byte-identical to the input while the input
// fits.
func TestCutReadLinesSnapsToWholeLines(t *testing.T) {
	tests := []struct {
		name        string
		value       string
		firstLine   int
		maxTokens   int
		wantContent string
		wantStart   int
		wantFrom    int
		wantTo      int
	}{
		{
			name: "under budget", value: "first\nsecond\n", firstLine: 1, maxTokens: 100,
			wantContent: "first\nsecond\n", wantStart: 1,
		},
		{
			name: "exactly at budget", value: "aaa\nbbb\n", firstLine: 4, maxTokens: 2,
			wantContent: "aaa\nbbb\n", wantStart: 4,
		},
		{
			name: "over budget by one line", value: "aaa\nbbb\nccc\n", firstLine: 1, maxTokens: 2,
			wantContent: "aaa\n…line 2 omitted…\nccc\n", wantStart: 1, wantFrom: 2, wantTo: 2,
		},
		{
			name: "no tail fits", value: "a\nxxxxxxxxxx\n", firstLine: 1, maxTokens: 1,
			wantContent: "a\n…line 2 omitted…\n", wantStart: 1, wantFrom: 2, wantTo: 2,
		},
		{
			name: "no head fits", value: "xxxxxxxxxx\nb\n", firstLine: 1, maxTokens: 1,
			wantContent: "…line 1 omitted…\nb\n", wantStart: 2, wantFrom: 1, wantTo: 1,
		},
		{
			name: "single over-long line", value: "example output", firstLine: 1, maxTokens: 1,
			wantContent: "…line 1 omitted…\n", wantStart: 1, wantFrom: 1, wantTo: 1,
		},
		{
			name: "crlf lines keep their terminator", value: "one\r\ntwo\r\nthree\r\nfour\r\n", firstLine: 1, maxTokens: 3,
			wantContent: "one\r\n…lines 2-3 omitted…\nfour\r\n", wantStart: 1, wantFrom: 2, wantTo: 3,
		},
		{
			name: "wide characters stay whole", value: "汉字行一\n汉字行二\n汉字行三\n", firstLine: 1, maxTokens: 7,
			wantContent: "汉字行一\n…line 2 omitted…\n汉字行三\n", wantStart: 1, wantFrom: 2, wantTo: 2,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cut := cutReadLines(test.value, test.firstLine, test.maxTokens)
			if cut.Content != test.wantContent || cut.StartLine != test.wantStart ||
				cut.OmittedFrom != test.wantFrom || cut.OmittedTo != test.wantTo {
				t.Fatalf("cutReadLines() = %#v, want content %q start %d omitted %d-%d",
					cut, test.wantContent, test.wantStart, test.wantFrom, test.wantTo)
			}
		})
	}
}
```

**Verify**（预期全绿；本步结束后累计块数 = **5**）：

```bash
go test -tags fts5 ./pkg/memory -run '^TestCutReadLinesSnapsToWholeLines$|^TestMiddleTokens$' -count=1 -v > /tmp/f630-step2.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/f630-step2.log; grep -c '^--- FAIL:' /tmp/f630-step2.log; grep -c 'no tests to run' /tmp/f630-step2.log; gofmt -l pkg/memory/truncate.go pkg/memory/truncate_test.go
```

期望：`exit=0`，`--- PASS:` = `2`（`TestCutReadLinesSnapsToWholeLines` 与 `TestMiddleTokens`；子测试行缩进以 4 空格开头，不计入 `^--- PASS:`），`--- FAIL:` = `0`，`no tests to run` = `0`，`gofmt -l` 无输出。Step 1 的 4 条测试此步仍红（`Backend.read` 还没接上新原语），属预期。

### Step 3: `Backend.read` 改按行切并把省略区间写进 `ReadResponse`

<!-- EDIT pkg/memory/backend.go -->
Find:
```go
type ReadResponse struct {
	Path            string `json:"path"`
	StartLineNumber int    `json:"start_line_number"`
	Content         string `json:"content"`
	Truncated       bool   `json:"truncated"`
}
```
Replace:
```go
type ReadResponse struct {
	Path            string `json:"path"`
	StartLineNumber int    `json:"start_line_number"`
	Content         string `json:"content"`
	Truncated       bool   `json:"truncated"`

	// OmittedFromLine and OmittedToLine are the absolute file line numbers of
	// the whole lines a token-budget cut left out of Content. Both are 0 when
	// Content holds no cut; when it holds one, every visible run keeps its own
	// absolute numbers — the head from StartLineNumber through
	// OmittedFromLine-1, the tail from OmittedToLine+1 — and the marker line
	// between them names no file line.
	OmittedFromLine int `json:"omitted_from_line,omitempty"`
	OmittedToLine   int `json:"omitted_to_line,omitempty"`
}
```

<!-- EDIT pkg/memory/backend.go -->
Find:
```go
	truncatedText := MiddleTokens(selected, maxTokens)
	return ReadResponse{Path: request.Path, StartLineNumber: request.LineOffset, Content: truncatedText, Truncated: end < len(content) || truncatedText != selected}, nil
```
Replace:
```go
	cut := cutReadLines(selected, request.LineOffset, maxTokens)
	return ReadResponse{
		Path:            request.Path,
		StartLineNumber: cut.StartLine,
		Content:         cut.Content,
		Truncated:       end < len(content) || cut.Content != selected,
		OmittedFromLine: cut.OmittedFrom,
		OmittedToLine:   cut.OmittedTo,
	}, nil
```

**Verify**（预期全绿；本步结束后累计块数 = **7**）：

```bash
go test -tags fts5 ./pkg/memory -run '^TestReadTruncatesOnLineBoundariesByApproximateTokenBudget$|^TestReadTruncatedLinesStayWhole$|^TestReadUsesOneIndexedLines$|^TestReadRejectsTheLineAfterATrailingNewline$' -count=1 -v > /tmp/f630-step3.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/f630-step3.log; grep -c '^--- FAIL:' /tmp/f630-step3.log; grep -c 'no tests to run' /tmp/f630-step3.log; grep -c 'no tests to run' /tmp/f630-step3.log; gofmt -l pkg/memory/backend.go
```

期望：`exit=0`，`--- PASS:` = `4`，`--- FAIL:` = `0`，`no tests to run` = `0`，`gofmt -l` 无输出。（Step 1 的两条 recall 测试仍红，直到 Step 4；`./pkg/tool` 也从此步起变红——`TestMemoriesReadCapsOneCallAtToolReadMaxTokens` 还在断言旧标记 `tokens truncated`，属预期，Step 6 修掉。）

### Step 4: `recordMemoryRead` 按响应回传的编号建快照

<!-- EDIT pkg/memory/recall.go -->
Find:
```go
// recordMemoryRead folds a memories_read result: the response's own path and
// start line anchor the content the model saw.
func (c *RecallCollector) recordMemoryRead(node sessionNode, projectKey string, agent, args, result string, at int64) []recalledSeed {
	var response struct {
		Path            string `json:"path"`
		StartLineNumber int    `json:"start_line_number"`
		Content         string `json:"content"`
	}
```
Replace:
```go
// recordMemoryRead folds a memories_read result: the response's own path, start
// line and omitted range anchor the content the model saw.
func (c *RecallCollector) recordMemoryRead(node sessionNode, projectKey string, agent, args, result string, at int64) []recalledSeed {
	var response struct {
		Path            string `json:"path"`
		StartLineNumber int    `json:"start_line_number"`
		Content         string `json:"content"`
		OmittedFromLine int    `json:"omitted_from_line"`
		OmittedToLine   int    `json:"omitted_to_line"`
	}
```

<!-- EDIT pkg/memory/recall.go -->
Find:
```go
	lines := strings.Split(response.Content, "\n")
	return []recalledSeed{c.seed(node, agent, scope, path, RecallSourceRead, at, lines, response.StartLineNumber)}
}
```
Replace:
```go
	numbered := readSnapshotLines(response.Content, response.StartLineNumber, response.OmittedFromLine, response.OmittedToLine)
	if len(numbered) == 0 {
		return nil
	}
	seed := c.seed(node, agent, scope, path, RecallSourceRead, at, snapshotLinesOf(numbered), numbered[0].Number)
	// The response's own numbers are the only absolute line numbers the model
	// saw: a budget cut jumps over the lines it hid, so the snapshot follows
	// the response instead of a running counter that would renumber the tail.
	seed.entry.Snapshot = snapshotFromNumbered(numbered)
	return []recalledSeed{seed}
}

// readSnapshotLines maps a memories_read response back onto the absolute file
// line numbers the response reports: the visible head runs from the response's
// start line, the cut marker line stands for no file line at all, and the
// visible tail resumes one line after the range the cut hid. Where the marker
// sits is the head's length, which the reported numbers give even when the
// head is empty and the content opens on the marker. Lines are split with the
// file's own line semantics, so a trailing newline ends the last line instead
// of inventing an empty one.
func readSnapshotLines(content string, startLine, omittedFrom, omittedTo int) []RecallSnapshotLine {
	lines := textLines(content)
	if len(lines) == 0 {
		return nil
	}
	cut := omittedFrom > 0 && omittedTo >= omittedFrom
	marker := max(0, omittedFrom-startLine)
	number := startLine
	out := make([]RecallSnapshotLine, 0, len(lines))
	for index, text := range lines {
		if cut && index == marker {
			number = omittedTo + 1
			cut = false
			continue
		}
		out = append(out, RecallSnapshotLine{Number: number, Text: text})
		number++
	}
	return out
}
```

**Verify**（预期全绿；本步结束后累计块数 = **9**）：

```bash
go test -tags fts5 ./pkg/memory -run '^TestMemoryRecallTruncatedReadKeepsSnapshotLineNumbers$|^TestMemoryRecallFullReadSnapshotMatchesFileLines$|^TestMemoryRecallCollectMemoriesRead$' -count=1 -v > /tmp/f630-step4.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/f630-step4.log; grep -c '^--- FAIL:' /tmp/f630-step4.log; grep -c 'no tests to run' /tmp/f630-step4.log; gofmt -l pkg/memory/recall.go; go test -tags fts5 ./pkg/memory -count=1 2>&1 | tail -2
```

期望：`exit=0`，`--- PASS:` = `3`，`--- FAIL:` = `0`，`no tests to run` = `0`，`gofmt -l` 无输出，整包 `./pkg/memory` 输出 `ok  github.com/forebrain-harness/forebrain-harness/pkg/memory`。

### Step 5: 补上「省略区间 / 无线段」的响应契约测试（测试修正块：不是放宽缺陷断言，而是给 Step 3 新字段补断言）

<!-- EDIT pkg/memory/backend_test.go -->
Find:
```go
	if !strings.Contains(string(encodedSearch), `"matches":[]`) {
		t.Fatalf("empty search encoded = %s, want matches as []", encodedSearch)
	}
}
```
Replace:
```go
	if !strings.Contains(string(encodedSearch), `"matches":[]`) {
		t.Fatalf("empty search encoded = %s, want matches as []", encodedSearch)
	}
}

// TestReadReportsTheOmittedLineRange holds the response's own account of a
// cut: the omitted range names the whole lines the budget hid, a read with no
// cut carries no range at all, and a line-window cut that hid nothing reports
// truncation without inventing one.
func TestReadReportsTheOmittedLineRange(t *testing.T) {
	root := t.TempDir()
	fileLines := make([]string, 0, 400)
	for i := 1; i <= 400; i++ {
		fileLines = append(fileLines, fmt.Sprintf("realfileline_%d", i))
	}
	if err := os.WriteFile(filepath.Join(root, "MEMORY.md"), []byte(strings.Join(fileLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	backend := New(root)
	cut, err := backend.Read(ReadRequest{Path: "MEMORY.md", LineOffset: 1, MaxTokens: 600})
	if err != nil {
		t.Fatal(err)
	}
	if cut.OmittedFromLine != 76 || cut.OmittedToLine != 330 {
		t.Fatalf("omitted range = %d-%d, want 76-330", cut.OmittedFromLine, cut.OmittedToLine)
	}
	encoded, err := json.Marshal(cut)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"omitted_from_line":76,"omitted_to_line":330`) {
		t.Fatalf("wire payload = %s", encoded)
	}
	full, err := backend.Read(ReadRequest{Path: "MEMORY.md", LineOffset: 1, MaxTokens: 100000})
	if err != nil {
		t.Fatal(err)
	}
	if full.Truncated || full.OmittedFromLine != 0 || full.OmittedToLine != 0 {
		t.Fatalf("full = %#v", full)
	}
	if full.Content != strings.Join(fileLines, "\n")+"\n" {
		t.Fatalf("an uncut read must return the file byte for byte: %q", full.Content)
	}
	encoded, err = json.Marshal(full)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "omitted") {
		t.Fatalf("an uncut read named an omitted range: %s", encoded)
	}
	two := 2
	window, err := backend.Read(ReadRequest{Path: "MEMORY.md", LineOffset: 1, MaxLines: &two})
	if err != nil {
		t.Fatal(err)
	}
	if !window.Truncated || window.Content != "realfileline_1\nrealfileline_2\n" || window.OmittedFromLine != 0 {
		t.Fatalf("line-window read = %#v", window)
	}
}
```

**Verify**（预期全绿；本步结束后累计块数 = **10**，Step 6 之后 = 11 = 全部补丁块）：

```bash
go test -tags fts5 ./pkg/memory -run '^TestReadReportsTheOmittedLineRange$|^TestReadTruncatedLinesStayWhole$' -count=1 -v > /tmp/f630-step5.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/f630-step5.log; grep -c '^--- FAIL:' /tmp/f630-step5.log; grep -c 'no tests to run' /tmp/f630-step5.log; gofmt -l pkg/memory/backend_test.go pkg/memory/backend.go pkg/memory/recall.go pkg/memory/truncate.go pkg/memory/truncate_test.go pkg/memory/recall_test.go; go vet -tags fts5 ./pkg/memory
```

期望：`exit=0`，`--- PASS:` = `2`，`--- FAIL:` = `0`，`no tests to run` = `0`，`gofmt -l` 无输出，`go vet` 无输出。

### Step 6: 把工具层那条写死旧标记的断言改成新契约（`pkg/tool/session_tools_test.go`，CR630-01）

Step 3 之后 `memories_read` 给模型的内容里标记已变成 `…lines A-B omitted…`，而 `TestMemoriesReadCapsOneCallAtToolReadMaxTokens` 仍断言旧的 `tokens truncated`，`./pkg/tool` 因此变红（`session_tools_test.go:1963: the cap must mark the cut: "..."`）。本块的替换只改那一条断言，`Truncated`、token 预算与 `max_lines` 半段断言原样保留。该测试的文件是 30 行 × 300 字节（`%03d ` + 296 个 `m`）+ 行尾换行 = 9030 字节，`ToolReadMaxTokens=2000`（8000 字节）下头部取 13 行、尾部取 13 行，被省略的正是第 14-17 行，所以断言里的 `…lines 14-17 omitted…` 是这台测试的确定值。

<!-- EDIT pkg/tool/session_tools_test.go -->
Find:
```go
	if !strings.Contains(whole.Content, "tokens truncated") {
		t.Fatalf("the cap must mark the cut: %q", whole.Content)
	}
```
Replace:
```go
	if !strings.Contains(whole.Content, "…lines 14-17 omitted…") {
		t.Fatalf("the cap must mark the cut with the lines it left out: %q", whole.Content)
	}
```

**Verify**（预期全绿；本步结束后累计块数 = **11** = 全部补丁块，`K_red` 仍是 `2`）：

```bash
go test -tags fts5 ./pkg/tool -run '^TestMemoriesReadCapsOneCallAtToolReadMaxTokens$' -count=1 -v > /tmp/f630-step6.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/f630-step6.log; grep -c '^--- FAIL:' /tmp/f630-step6.log; grep -c 'no tests to run' /tmp/f630-step6.log; gofmt -l pkg/tool/session_tools_test.go; go test -tags fts5 ./pkg/tool -count=1 2>&1 | tail -1
```

期望：`exit=0`，`--- PASS:` = `1`，`--- FAIL:` = `0`，`no tests to run` = `0`，`gofmt -l` 无输出，最后一行 `ok  github.com/forebrain-harness/forebrain-harness/pkg/tool`（整包约 33s）。

## Test plan

新增 6 个测试函数 + 1 处既有断言改写（全部在 In scope 的 4 个测试文件里，均为已有文件的追加或改写，不新建文件）：

1. `TestCutReadLinesSnapsToWholeLines`（`pkg/memory/truncate_test.go`，8 个表驱动子例）：`cutReadLines` 的单元契约——不超预算逐字节不变（`under budget`/`exactly at budget`）、按整行切并写明省略区间（`over budget by one line`）、尾段为空（`no tail fits`）、头段为空且 `StartLine` 指向尾部首行（`no head fits`）、单行超预算只留标记（`single over-long line`）、CRLF 行保留 `\r\n` 而标记行只带 `\n`（`crlf lines keep their terminator`）、宽字符整行不被切开（`wide characters stay whole`）。覆盖边界与编码，不含失败路径（该函数不返回 error；非法预算在 `Backend.read` 早已 refuse）。
2. `TestReadTruncatesOnLineBoundariesByApproximateTokenBudget`（`pkg/memory/backend_test.go`，改写旧 `TestReadTruncatesTheMiddleByApproximateTokenBudget`）：单行超预算时模型只看到 `…line 1 omitted…\n`，`Truncated=true`、`StartLineNumber=1`。这是旧缺陷断言的替换（旧断言写死了 `ex…3 tokens truncated…ut`）。
3. `TestReadTruncatedLinesStayWhole`（`pkg/memory/backend_test.go`）：400 行文件 + `MaxTokens: 600` 经真实 `Backend.Read`，逐行断言可见内容是 75 行整行 + 一行 `…lines 76-330 omitted…` + 70 行整行，尾段首行是最真实的 `realfileline_331`。
4. `TestReadReportsTheOmittedLineRange`（`pkg/memory/backend_test.go`）：`OmittedFromLine/OmittedToLine` = 76/330 且线上 JSON 逐字含 `"omitted_from_line":76,"omitted_to_line":330`；无截断读两字段为 0、content 与文件逐字节相同、线上 JSON 不含 `omitted`；仅 `MaxLines` 的行窗口截断 `Truncated=true` 但 `OmittedFromLine=0`（不凭空造省略区间）。
5. `TestMemoryRecallTruncatedReadKeepsSnapshotLineNumbers`（`pkg/memory/recall_test.go`）：端到端——真实 `Backend.Read` 截断响应落库 → `Collect` → 快照 145 行（1..75 与 331..400），每行 `Text` 与真实文件对应行逐字相同、无标记行、excerpt 不含 `omitted`；引用尾行 375-380 `Available=true` 且窗口文本是 `realfileline_375..380`；引用被省略区间 200-201 `Available=false`、`Window=nil`、`UnavailableReason` 非空。**同函数后半段**（第 1 轮评审 CR630-02 补入）覆盖「头部为空」布局：文件 `60 个 x` + `shortline` + `tail2`，`MaxTokens: 10` → `Content == "…line 1 omitted…\nshortline\ntail2\n"`、`StartLineNumber == 2`（这两条只用既有字段，Step 1 红态里能编译、靠断言红），快照恰是 `{2 shortline} {3 tail2}`（标记行不入快照、尾行号等于真实文件行号），引用真实第 2 行 `Available=true` 且窗口文本是 `shortline`。该布局的 `OmittedFromLine/OmittedToLine` 数值（`1`/`1`）由单元测试 `TestCutReadLinesSnapsToWholeLines` 的 `no head fits` 子例与 `TestReadReportsTheOmittedLineRange` 钉住。
6. `TestMemoryRecallFullReadSnapshotMatchesFileLines`（`pkg/memory/recall_test.go`）：未截断读 `"one\ntwo\n"` 的快照恰是 2 行（`1 one`、`2 two`），不再凭空出现第 3 个空行。
7. `TestMemoriesReadCapsOneCallAtToolReadMaxTokens`（`pkg/tool/session_tools_test.go`，**改写现有断言**，CR630-01）：30 行 × 300 字节文件在 `ToolReadMaxTokens=2000` 下头部 13 行、省略 14-17、尾部 18-30；断言从旧的 `tokens truncated` 改成新契约的逐字标记 `…lines 14-17 omitted…`，`Truncated`、token 预算与 `max_lines` 半段断言原样保留。

参照的现有测试模式：`TestMemoryRecallCollectMemoriesRead`（JSON 往返 + 快照锚点断言）、`TestMemoryRecallCitationMatchedAndClamped`（`Available`/`Window`/`UnavailableReason`）、`TestMemoryRecallSnapshotLimits`（内联造行）、`TestReadUsesOneIndexedLines`（`t.TempDir()` + `os.WriteFile` + `New(root).Read`）。

回归包与预期（作者已在基线树 + 补丁树上实跑，见 `## 评审记录`）：

- `./pkg/memory` 全量：`ok`。
- `./pkg/tool` 全量：`ok`（Step 6 之后再跑；Step 3-5 期间该包的 `TestMemoriesReadCapsOneCallAtToolReadMaxTokens` 因旧标记断言仍红，属预期）。
- `./pkg/gateway`、`./pkg/architecture`、`./pkg/cardview` 全量：`ok`。
- `./pkg/run`：失败测试集合必须与**未打补丁基线树**上实跑的集合逐条一致（Step 0 先记录基线集合）；一致即通过，不一致才按 `STOP 7` 上报，不写死测试名、不修。

## Done criteria

- [ ] `git status --porcelain -- pkg/memory/truncate.go pkg/memory/truncate_test.go pkg/memory/backend.go pkg/memory/backend_test.go pkg/memory/recall.go pkg/memory/recall_test.go pkg/tool/session_tools_test.go` 只列出这 7 个路径（提交后为空），且 `git status --porcelain` 不含这 7 个路径之外的未提交改动。
- [ ] `go test -tags fts5 ./pkg/memory -run '^TestCutReadLinesSnapsToWholeLines$|^TestMiddleTokens$|^TestReadTruncatesOnLineBoundariesByApproximateTokenBudget$|^TestReadTruncatedLinesStayWhole$|^TestReadReportsTheOmittedLineRange$|^TestMemoryRecallTruncatedReadKeepsSnapshotLineNumbers$|^TestMemoryRecallFullReadSnapshotMatchesFileLines$' -count=1 -v > /tmp/f630.log 2>&1; echo exit=$?; grep -c '^--- PASS:' /tmp/f630.log; grep -c '^--- FAIL:' /tmp/f630.log; grep -c 'no tests to run' /tmp/f630.log` → `exit=0`、`--- PASS:` = `7`、`--- FAIL:` = `0`、`no tests to run` = `0`。
- [ ] `go test -tags fts5 ./pkg/memory -count=1` 输出 `ok`。
- [ ] `go test -tags fts5 ./pkg/tool -count=1` **整包输出 `ok`**（CR630-01：`TestMemoriesReadCapsOneCallAtToolReadMaxTokens` 已改成新标记契约）。
- [ ] `go test -tags fts5 ./pkg/architecture ./pkg/cardview -count=1` 两个包全 `ok`（`./pkg/gateway` 若跑了也须 `ok`）；`./pkg/run` 的失败测试**名字**集合与 Step 0 记录的未打补丁基线树集合逐条一致：`go test -tags fts5 ./pkg/run -count=1 > /tmp/run-patched.log 2>&1; grep -E '^--- FAIL' /tmp/run-patched.log | sed -E 's/ \([0-9.]+s\)$//' | sort | diff /tmp/run-base.fails - && echo SAME-SET` → 输出 `SAME-SET`（不一致才按 `STOP 7` 上报）。
- [ ] `gofmt -l pkg/memory/truncate.go pkg/memory/truncate_test.go pkg/memory/backend.go pkg/memory/backend_test.go pkg/memory/recall.go pkg/memory/recall_test.go pkg/tool/session_tools_test.go` 无输出；`go vet -tags fts5 ./pkg/memory ./pkg/tool` 无输出。
- [ ] `grep -c 'cutReadLines(' pkg/memory/truncate.go` = `1`、`grep -c 'cutReadLines(' pkg/memory/backend.go` = `1`（生产调用点只有 `read`）。
- [ ] `grep -c 'MiddleTokens' pkg/memory/backend.go` = `0`（`Backend.read` 不再走字节中段切）；`grep -c 'MiddleTokens' pkg/memory/pipeline.go` = `1`、`grep -c 'func MiddleTokens(' pkg/memory/truncate.go` = `1`（原语义保留给其它调用点）。
- [ ] `grep -c 'func cutReadLines(' pkg/memory/truncate.go` = `1`、`grep -c 'func lineGapMarker(' pkg/memory/truncate.go` = `1`、`grep -c 'func wholeLines(' pkg/memory/truncate.go` = `1`、`grep -c 'func wholeLineRuns(' pkg/memory/truncate.go` = `1`、`grep -c 'lineGapMarker(' pkg/memory/truncate.go` = `2`（1 定义 + 1 处拼装）。
- [ ] `grep -c 'OmittedFromLine' pkg/memory/backend.go` = `4`（字段声明 1 + 注释 2 + 赋值 1）、`grep -c 'omitted_from_line,omitempty' pkg/memory/backend.go` = `1`、`grep -c 'omitted_to_line,omitempty' pkg/memory/backend.go` = `1`。
- [ ] `grep -c 'omitted_from_line' pkg/memory/recall.go` = `1` 且 `grep -c 'omitted_to_line' pkg/memory/recall.go` = `1`（收集器读的正是线上字段名）。
- [ ] `grep -c 'strings.Split(response.Content' pkg/memory/recall.go` = `0`（旧的运行计数器编号已不存在）；`grep -c 'snapshotFromLines(response.StartLineNumber' pkg/memory/recall.go` = `0`。
- [ ] `grep -c 'func readSnapshotLines(' pkg/memory/recall.go` = `1`，且 `grep -c 'snapshotFromNumbered(numbered)' pkg/memory/recall.go` = `2`（`recordFileRead` 1 处既有 + `recordMemoryRead` 1 处新增）。
- [ ] 标记行按**索引**判定（CR630-02）：`grep -c 'marker := max(0, omittedFrom-startLine)' pkg/memory/recall.go` = `1`、`grep -c 'index == marker' pkg/memory/recall.go` = `1`、`grep -c 'number == omittedFrom' pkg/memory/recall.go` = `0`。
- [ ] 截断标记文案逐字落地：`grep -c '…line %d omitted…' pkg/memory/truncate.go` = `1`、`grep -c '…lines %d-%d omitted…' pkg/memory/truncate.go` = `1`。
- [ ] 工具层旧断言已换掉（CR630-01）：`grep -c 'tokens truncated' pkg/tool/session_tools_test.go` = `0`、`grep -c '…lines 14-17 omitted…' pkg/tool/session_tools_test.go` = `1`、`grep -c 'func TestMemoriesReadCapsOneCallAtToolReadMaxTokens' pkg/tool/session_tools_test.go` = `1`（测试函数体仍在，只有那一条断言变了；该文件里测试名还出现在测试上方的文档注释 `:1931`，故这一条必须锚 `func ` 前缀，裸测试名计数是 2 不是 1，CR630-08）。
- [ ] `pkg/memory/instruction.go`、`pkg/memory/citation_backfill.go`、`pkg/memory/ftsindex.go`、`pkg/memory/pipeline.go`、`pkg/tool/session_tools.go`、任何 SQL/schema/`pkg/architecture/testdata/sqlite_sql_snapshot.json` 未被改动（`git diff --name-only` 限定路径为空）。
- [ ] 提交存在且合规：`git log -1 --format=%B` 含 `Executed-by: qkey/deepseek-flash@max` 与 `Signed-off-by:`，提交信息过 `scripts/check-commit-message.sh`；未 push。

## STOP conditions

1. Step 0 的锚点计数或 `## Current state` 摘录与工作树内容不符（内容漂移，不是行号移动）——例如 `MiddleTokens`/`tokenMarker`/`ReadResponse`/`func (b Backend) read`/`recordMemoryRead` 的摘录对不上，或 `ReadResponse{` 的构造点集合与 `Current state` 列的不同。
2. 前置计划（609/627 及 627 依赖的 605/611/618）的契约符号缺失：`textLines`、`snapshotFromNumbered`、`snapshotLinesOf`、`RecallSnapshotLine`、`clipLine`、`approxBytesPerToken` 任一不存在或签名不同。
3. 光改 In scope 的 7 个文件无法完成（例如需要改 `pkg/tool/session_tools.go`、`pkg/memory/instruction.go`、`pkg/memory/pipeline.go` 或任何前端/网关/VS Code 文件才成立）——立即停下报告，不要越界改文件。
4. 需要改 SQL/字符串字面量/schema/迁移，或 `./pkg/architecture` 的 `fanOutBudgets`、分层约束、文件名门禁要求与本计划契约冲突——本计划不改 SQL，若发现非改不可则停。
5. Step 1 的红不是断言失败（出现 `build failed`、`undefined:`、`panic`、`no tests to run`），或预期失败的测试数与实测不符（应恰为 4 条 `--- FAIL:`、0 条 `--- PASS:`）。
6. 同一 Verify 修一次后第二次仍失败——停止并附上两次完整输出。
7. 回归失败落在非本计划改动的 peer 文件上，或 `./pkg/run`（以及 `./pkg/gateway`/`./pkg/tui`）的失败测试集合与 Step 0 记录的**未打补丁基线树**集合不一致（集合相同即为既有环境相关失败，直接放行并在报告里列出；集合不同就停）：原样上报，不修、不回退、不绕过。
8. 发现 `ReadResponse` 的新字段会改变既有测试里逐字断言的线上 JSON（除本计划新增的断言外）。
9. Step 6 之后 `./pkg/tool` 整包仍不 `ok`，或 `TestMemoriesReadCapsOneCallAtToolReadMaxTokens` 的失败原因不是那一条被替换的标记断言（而是别处断言 / 编译错误 / `no tests to run`）。

## Maintenance notes

- **模型可见行为变化（必须写进交付说明）**：`memories_read` 截断时不再出现「行中残句 + `…N tokens truncated…` + 行中残句」粘行，改为「头部整行 + 独立一行 `…lines A-B omitted…`（或 `…line A omitted…`）+ 尾部整行」，并在 JSON 里多出两个可选字段 `omitted_from_line`/`omitted_to_line`。模型据此能算出头/尾各自的绝对行号，引用不会再落到错行。未超预算的读**逐字节不变**（`cutReadLines` 的早退分支直接返回 `value`）。
- **性能/资源**：`cutReadLines` 对选中区间做 3 趟线性扫描（切行 + 头累计 + 尾累计），无额外分配除 `[]string` 头切片与一个 `strings.Builder`；`readSnapshotLines` 一趟扫描。相比旧 `MiddleTokens`（一趟 rune 循环 + 两处字符串拼接）同阶，无热点路径上的额外 I/O、无 goroutine、无网络、无等待，不存在新的阻塞或超时面。`DefaultReadMaxTokens`(20000)/`ToolReadMaxTokens`(2000) 上限不变。
- **大文件/内存**：`Backend.read` 本来就整文件读入内存再切片（`os.ReadFile`），本计划没有改变峰值内存；`cutReadLines` 的整行切片只持有选中区间的子串切片头（Go 字符串共享底层数组），不复制字节。
- **健壮性/边界**：空串、单行、恰好等于预算、超 1 行、超多行、单行超预算、头部为空、尾部为空、UTF-8 宽字符、Windows CRLF 都有单元测试钉住；UTF-8 安全性由「按 `\n` 切」直接保证（`\n` 不会出现在多字节序列内部）。`Backend.read` 对非法入参（`line_offset<=0`、`max_lines<=0`、`max_tokens<0`、符号链接、非普通文件、非 UTF-8、越界行号）的错误路径未改。
- **「内容只剩标记行」时的采集行为（CR630-06，必须写进交付说明）**：单行自身超预算时 `Content` 只有一行 `…line N omitted…`，`readSnapshotLines` 把这一行按索引跳掉后 `numbered` 为空，`recordMemoryRead` 于是**不产生任何 `RecalledEntry`**（该文件这一轮不计入召回）；模型若引用它，`citationWindow` 因条目无快照返回 `Available=false` + 既有英文原因句，方向诚实（宁可不记，不猜行号）。旧的实现会把这些残句记成一条行号错位的条目，属于本计划有意去掉的行为。**头部为空但有尾部**的布局（首行超预算 + 后续短行）仍会正常建快照：标记行按索引跳过，尾部行拿真实文件行号（`TestMemoryRecallTruncatedReadKeepsSnapshotLineNumbers` 后半段钉住）。
- **并发**：`cutReadLines`/`readSnapshotLines` 是纯函数，无共享状态；`Select` 相关的锁序未触碰。
- **跨平台**：标记行与头部之间恒为 `\n`（与原 `Content` 的换行一致），文件行的 `\r\n` 原样保留；`textLines` 已在 Windows/macOS/Linux 下同一语义（`\r` 只在终结行去掉）。没有硬编码分隔符或路径。
- **与 632/633 的边界**：`citation_backfill.go`（632）不回写快照、不做编号；`ftsindex.go`（633）只管检索索引，`memories_search` 窗口内容由后端产出且连续，不在本计划改动。本计划在 `recordMemoryRead` 里用的 `textLines` 是 `backend.go` 的既有 helper，632/633 若也用它不会冲突（只读调用）。
- **刻意延后**：`recordMemorySearch` 仍用 `strings.Split(match.Content, "\n")` + 运行计数器（搜索窗口是连续行，且无缺陷；同样存在结尾换行带来幽灵空行的小瑕疵）——留给后续同族清理，本计划不顺手改。`prompt` 注入面的 `middleLines` 的「单行超预算越界」隐患也未在本计划修（Out of scope：`instruction.go`），建议单独立计划。
- **回滚**：整体回滚一个提交即可（`git revert`）。回滚后旧缺陷（快照错位高亮）复现，无数据/迁移残留——没有 schema 变更，没有落库结构变化，`ReadResponse` 新字段只是 JSON 可选字段，旧客户端读到缺字段走 `0` 的既有语义。
- **既有失败按基线集合对照（CR630-05）**：`./pkg/run` 在本环境里对**未打补丁的基线树**就有若干 sandbox/提醒相关的既有失败，且集合会随机器环境而变（起草时基线树实跑到的两条是 `TestActionHookRecordsTheRequestingSubagentOnTheAction`（`orchestration_llm_test.go:9965: an edit outside the workspace must ask, got <nil>`）与 `TestAdoptedReminderCompactionUnique`（`:13939: stored reminders = 0, want the one the compacted turn was sent (rows: [user user assistant])`）；评审回放树里另见到 `TestEditOutsideWorkspaceAppliesAfterApproval`、`TestEditInsideAnotherPrimaryWorkspaceStaysRefused`、`TestEditOutsideWorkspaceFromSubagentAsksForApproval`）。因此判据不是写死测试名，而是：**先在同一环境下跑未打补丁基线树的 `./pkg/run` 记下 `--- FAIL` 集合，打完补丁后再跑一次，两个集合逐条一致即放行，不一致才按 `STOP 7` 上报**；本计划不需要修这些失败。
- **工具层提示（CR630-01 之后）**：模型可见标记换成 `…lines A-B omitted…` 后，按旧 `tokens truncated` 文本断言的测试会失效。基线树 `grep -rn 'tokens truncated' pkg --include=*_test.go` 的命中里，只有 `pkg/tool/session_tools_test.go:1962` 与本计划相关（已改）；其余都在本计划不触碰的领域——`pkg/memory/truncate_test.go`（`TestMiddleTokens`，`MiddleTokens` 语义不变）、`pkg/memory/instruction_test.go`（注入摘要的 `…N tokens truncated…` 标记，不变）、`pkg/assembly/service_test.go`（自带 `truncateTextToTokenBudget`）。若执行时发现别处也因此变红，按 `STOP 7` 上报，不擅自改。

## 评审记录

### 起草 dry-run 自验（作者实跑；下列临时树路径均为**历史记录**，那些树已在起草结束时删除，勿当现存目录使用）

- **基线树**：`/private/tmp/memory-plans-gen/base/for-630`（= w1-src + 605 + 609 + 611 + 618 + 627，SQLite 快照 299 语句）。
- **验证树**：`python3 /tmp/memory-plans-gen/mktree.py /tmp/for-630-a --from-tree /private/tmp/memory-plans-gen/base/for-630 --go`（另建 `/tmp/for-630-base` 作为补丁树 / 反证树，已按要求删除；均为历史路径）。
- **红态复现（修复前，探针）**：`/private/tmp/for-630-a` 上先跑 400 行 + `MaxTokens:600` 的探针（后删除，断言进 Step 1 的正式测试）：
  `snapshot lines=147 mismatched=72` / `snapshot misaligned: 72 of 147 lines do not name the file line they claim`，并打印
  `snapshot line 76 = "realfilel…1073 tokens truncated…eline_330", file line 76 = "realfileline_76"`、`snapshot line 77 = "realfileline_331", file line 77 = "realfileline_77"`（与审计 F03 一致）。
- **回放命令**：`python3 /tmp/memory-plans-gen/replay.py --plan /Users/doudou/workspace/unionj-cloud/forebrain-harness/plans/630-memories-read-line-aligned-truncation.md --tree /tmp/for-630-r --list-blocks`（**初稿**实跑列出 10 个块：块 1-2 测试、3-5 `truncate.go`/`truncate_test.go`、6-7 `backend.go`、8-9 `recall.go`、10 `backend_test.go`；第 1 轮评审后为 11 块，新增的块 11 是 `pkg/tool/session_tools_test.go`，见下节）；**初稿**全量回放输出 `OK 630-…: edits=10 new_files=0 files=pkg/memory/backend.go,pkg/memory/backend_test.go,pkg/memory/recall.go,pkg/memory/recall_test.go,pkg/memory/truncate.go,pkg/memory/truncate_test.go`；`--upto-block K` 用于下列分步验证（每次都在干净 `/private/tmp/for-630-p` 上先还原 6 个文件再回放，历史路径）。
- **红态（`--upto-block 2` 后）**：`exit=1`，`--- PASS:` = `0`，`--- FAIL:` = `4`，`no tests to run` = `0`（`/tmp/f630-red.log`），失败测试名与断言原文：
  `--- FAIL: TestReadTruncatesOnLineBoundariesByApproximateTokenBudget` / `backend_test.go:99: response = memory.ReadResponse{Path:"MEMORY.md", StartLineNumber:1, Content:"ex…3 tokens truncated…ut", Truncated:true}`；
  `--- FAIL: TestReadTruncatedLinesStayWhole` / `backend_test.go:130: content line 76 = "realfilel…1073 tokens truncated…eline_330", want "…lines 76-330 omitted…"`；
  `--- FAIL: TestMemoryRecallTruncatedReadKeepsSnapshotLineNumbers` / `recall_test.go:2050: snapshot line 76 = "realfilel…1073 tokens truncated…eline_330", the file holds "realfileline_76" there`；
  `--- FAIL: TestMemoryRecallFullReadSnapshotMatchesFileLines` / `recall_test.go:2113: snapshot = [{Number:1 Text:one} {Number:2 Text:two} {Number:3 Text:}]`。
- **分步红绿（`--upto-block`）**：`--upto-block 5` → Step 2 焦点 `exit=0`、`--- PASS:` = `2`、`--- FAIL:` = `0`，同树上重跑 Step 1 的 4 条仍 `--- FAIL:` = `4`（`backend.go` 尚未接上新原语，属预期）；`--upto-block 7` → Step 3 焦点 `exit=0`、`--- PASS:` = `4`、`--- FAIL:` = `0`，两条 recall 测试仍 `--- FAIL:` = `2`；`--upto-block 9` → Step 4 焦点 `exit=0`、`--- PASS:` = `3`、`--- FAIL:` = `0`、`no tests to run` = `0`，且 `grep -c 'func TestReadReportsTheOmittedLineRange' pkg/memory/backend_test.go` = `0`（块 10 尚未应用）。
- **绿态（全量回放后，`/tmp/for-630-r`，历史路径）**：焦点命令 `exit=0`、`--- PASS:` = `7`、`--- FAIL:` = `0`、`no tests to run` = `0`——`TestCutReadLinesSnapsToWholeLines`（8 子例）、`TestMiddleTokens`（4 子例）、`TestReadTruncatesOnLineBoundariesByApproximateTokenBudget`、`TestReadTruncatedLinesStayWhole`、`TestReadReportsTheOmittedLineRange`、`TestMemoryRecallTruncatedReadKeepsSnapshotLineNumbers`、`TestMemoryRecallFullReadSnapshotMatchesFileLines`；`gofmt -l` 6 个文件无输出；`go vet -tags fts5 ./pkg/memory` 无输出。整包 `./pkg/memory` `ok`（7.9s，在补丁树 `/tmp/for-630-a` 上实跑）；`./pkg/architecture`、`./pkg/cardview` 全 `ok`；`./pkg/gateway` 全包 `ok`（14.7s）。**初稿此处写「`./pkg/tool` 全 `ok`」是不实的**：初稿那一轮把 `./pkg/tool` 和别的包合在一条命令里跑、输出被 `tail` 截掉了 `pkg/tool` 的结论行，实际 `pkg/tool` 因 `TestMemoriesReadCapsOneCallAtToolReadMaxTokens` 断言旧标记而**红**（评审 CR630-01 抓到，已在第 1 轮修订里修掉并把该测试文件纳入 In scope，见下节实测）。`./pkg/run` 在**未打补丁的基线树**（`/tmp/for-630-base`，历史路径）上实跑就有既有失败，报错逐字一致；按 CR630-05 判据改为与基线集合逐条对照，不写死测试名。`## Done criteria` 的 grep 计数均在补丁树实跑核对过（`cutReadLines(`/`lineGapMarker(`/`whole*`/`OmittedFromLine`/`omitted_*`/`snapshotFromNumbered(numbered)` = 1/2/1/1/1/4/1/2，`strings.Split(response.Content` 与 `MiddleTokens` in `backend.go` = 0）。
- **反证（mutation，在 `/tmp/for-630-base` 副本上改完即恢复）**：
  1. `recall.go` 的 `readSnapshotLines` 里删掉 `number = omittedTo + 1`（回到运行计数器）→ `TestMemoryRecallTruncatedReadKeepsSnapshotLineNumbers` 变红：`snapshot line 76 = "realfileline_331", the file holds "realfileline_76" there`；`TestMemoryRecallFullReadSnapshotMatchesFileLines` 仍绿（证明该断言只钉幽灵空行，两条测试各钉一件）。
  2. `backend.go` 的 `read()` 改回 `MiddleTokens(selected, maxTokens)` 且不回传省略区间 → 4 条变红：`TestReadTruncatesOnLineBoundariesByApproximateTokenBudget`（`Content:"ex…3 tokens truncated…ut"`）、`TestReadTruncatedLinesStayWhole`（`content line 76 = "realfilel…1073 tokens truncated…eline_330"`）、`TestReadReportsTheOmittedLineRange`（`omitted range = 0-0, want 76-330`）、`TestMemoryRecallTruncatedReadKeepsSnapshotLineNumbers`（`snapshot line 76 = "realfilel…1073 tokens truncated…eline_330"`）。
  3. `recall.go` 的 `readSnapshotLines` 里把标记行也塞进快照（`out = append(out, RecallSnapshotLine{Number: 0, Text: text})`）→ `TestMemoryRecallTruncatedReadKeepsSnapshotLineNumbers` 变红：`snapshot line 0 names no line of the file`。
- **测试片段三问自检**：① helper 签名全部实读（`newRecallFixture`/`appendStoredMessage`/`assistantWithCall`/`toolResult`/`recallScopeRoot`/`citationMessage`，见 `## Current state`）；② 触发前置真实——新测试真的走 `New(root).Read` → `json.Marshal` → 落库 → `Collect`，不是手写 `ReadResponse` 绕过缺陷（旧测试 `TestMemoryRecallCollectMemoriesRead` 那种手写法保留原样，不删）；③ 断言不被 fixture 默认值顶掉：`newRecallFixture` 的 `ProjectScopeOrSkip` 只建记忆根，测试自己写 `MEMORY.md`、自己设 `MaxTokens: 600`，`collector.roots` 与 `root` 同一个 scope 根，无 stub 覆盖被测对象。
- **未跑的检查及原因**：`./...` 全仓全量（耗时与磁盘预算，且与本改动无关的包不受影响）；前端 `pnpm test`/`pnpm typecheck` 与 VS Code webview（本计划不动任何 `.ts`/`.vue`）；Windows 真机与真实模型会话（无法在此环境起真机；行号/CRLF 语义由 `TestCutReadLinesSnapsToWholeLines` 的 CRLF 子例与 `TestMemoryRecallFullReadSnapshotMatchesFileLines` 覆盖）；`pkg/tui` 未跑（只读消费 recall JSON，字段是新增的可选字段）。
- 起草完成后已删除临时树 `/private/tmp/for-630-a`、`/private/tmp/for-630-base`、`/tmp/for-630-r`（保留 `/private/tmp/memory-plans-gen/base/`、`replay.py`、`mktree.py`、`plans.json`）。

### 修订记录（第 1 轮评审后）

评审结论：REVISE（1 BLOCKER + 1 MAJOR + 5 MINOR），逐条修法与实测如下；本轮所有验证都在新建的 `/private/tmp/for-630-v`（补丁树）、`/private/tmp/for-630-b0`（未打补丁基线树）上跑，跑完已删除。

1. **CR630-01（BLOCKER，`./pkg/tool` 变红）**：确认成立并已修。在 `/tmp/for-630-v`（只回放初稿 10 块）上实跑 `./pkg/tool`：
   `session_tools_test.go:1963: the cap must mark the cut: "001 mmm…（30 行 × 300 字节文件，头部 13 行、`…lines 14-17 omitted…`、尾部 18-30）"` → `--- FAIL: TestMemoriesReadCapsOneCallAtToolReadMaxTokens`。修法：`pkg/tool/session_tools_test.go` 纳入 In scope（共 **7** 个文件，已同步 Executor instructions / Drift check / Step 0 / Scope / Commands / Test plan / Done criteria），新增**块 11**把该断言换成 `strings.Contains(whole.Content, "…lines 14-17 omitted…")`（`14-17` 由实跑确认：30 行 × 301 字节 = 9030 字节、`ToolReadMaxTokens=2000` → 8000 字节，头部 13 行、尾部 13 行、省略 14-17），`Truncated`、token 预算与 `max_lines` 半段断言原样保留。实测：Step 6 焦点 `exit=0`、`--- PASS:` = `1`、`--- FAIL:` = `0`、`no tests to run` = `0`；`./pkg/tool` **整包 `ok`（33.0s）**。同时在 `## 评审记录` 的起草小节里把初稿那句「`./pkg/tool` 全 `ok`」更正为不实（初稿把多包合在一条命令里跑、`tail` 截掉了 `pkg/tool` 的结论行）。
2. **CR630-02（MAJOR，头部为空时标记行被当真实行）**：确认成立并已修。初稿的 `readSnapshotLines` 用 `number == omittedFrom` 判标记行；头部为空时 `startLine` 已被 `cutReadLines` 前移到 `firstLine + tailStart`，永远命中不了标记。修法（块 9 的 Replace 文本已换）：改成按**索引**——`marker := max(0, omittedFrom-startLine)` + 循环里 `if cut && index == marker`（头部非空 → `index == headCount`；头部为空 → clamp 到 0；单行超预算 → 索引 0、`out` 为空）。`## Owner decisions` 第 4 条同步改成「按索引判定、不能按行号相等」并注明原因。新断言加在 `TestMemoryRecallTruncatedReadKeepsSnapshotLineNumbers` 后半段（不新增测试函数，焦点测试数仍是 7）：文件 `60 个 x` + `shortline` + `tail2`、`MaxTokens: 10` → `Content == "…line 1 omitted…\nshortline\ntail2\n"`、`StartLineNumber == 2`；断言只读既有字段（`OmittedFromLine` 在 Step 1 红态尚不存在，写它会变成编译失败），`omitted=1-1` 由单元测试 `no head fits` 与 `TestReadReportsTheOmittedLineRange` 钉住。**修复前/后实测**（同一探针即 mutation 1）：修前 `head-empty snapshot = [{Number:2 Text:…line 1 omitted…} {Number:3 Text:shortline} {Number:4 Text:tail2}]`（与评审探针逐字一致，文件仅 3 行全部错位）；修后快照 `{2 shortline} {3 tail2}`，引用第 2 行 `Available=true` 且窗口文本 `shortline`。
3. **CR630-03（MINOR，假常量名）**：`## Owner decisions` 第 4 条的常量名已改成真实存在的 `RecallMaxLineRunes`（那条 bullet 现在只出现 `RecallMaxSnapshotLines`/`RecallMaxLineRunes` 两个真名；旧写的那个不存在的名字已在全文删净）。
4. **CR630-04（MINOR，悬空引用）**：Commands 表里两处指向未定义名字（旧写法把正则代码块里某一行当成了变量名）的说法，已改成指向下方正则代码块的具体条目名（「全量新测试一起跑（Done criteria 用）」「焦点正则（Step 1 红态用）」），另加「工具包回归（CR630-01）」行与「焦点正则（Step 6 用，在 `./pkg/tool` 上跑）」条目；表里不再出现任何未定义的名字。`## 评审记录` 起草小节里的 `/tmp/for-630-a`、`/tmp/for-630-base`、`/tmp/for-630-r`、`/tmp/for-630-p` 等已删路径都标注为历史记录（标题处明确写了「勿当现存目录使用」），可执行命令未改。check_plan 的 `line 415: -run inside markdown table row` 属误报（表里没有 `-run` 正则，正则都放在下方代码块），保留。
5. **CR630-05（MINOR，`./pkg/run` 失败集合写死且与实测不符）**：Done criteria / `STOP 7` / Commands / Test plan / Maintenance 全部改成「与**未打补丁基线树**的失败测试**名字**集合逐条对照」，并给出剥耗时候缀的对照命令（`grep -E '^--- FAIL' log | sed -E 's/ \([0-9.]+s\)$//' | sort | diff /tmp/run-base.fails - && echo SAME-SET`）。本轮实测：未打补丁基线树 `/tmp/for-630-b0` 的 `./pkg/run` 名字集合是 **5** 条（`TestActionHookRecordsTheRequestingSubagentOnTheAction`、`TestAdoptedReminderCompactionUnique`、`TestEditInsideAnotherPrimaryWorkspaceStaysRefused`、`TestEditOutsideWorkspaceAppliesAfterApproval`、`TestEditOutsideWorkspaceFromSubagentAsksForApproval`），补丁树 `/tmp/for-630-v` 是同样 5 条，`diff` 无差异（`SAME-SET`）；写死测试名不成立，初稿只列 2 条是环境依赖所致。
6. **CR630-06（MINOR，内容只剩标记行时的行为未记）**：`## Maintenance notes` 新增一条写明：单行自身超预算时 `Content` 只有一行标记，`readSnapshotLines` 按索引跳掉它后 `numbered` 为空，`recordMemoryRead` **不产生任何 `RecalledEntry`**，后续引用因条目无快照给 `Available=false` + 既有英文原因句（诚实），并说明旧的残句条目是有意去掉的；同时写明「头部为空但有尾部」仍正常建快照。
7. **CR630-07（MINOR，`instruction.go` `middleLines` 崩溃）**：只报告不改，`## Maintenance notes` 的「刻意延后」里保留该记载；本轮回执里再次提请主控（未改 `pkg/memory/instruction.go`）。

**修订后的整体实测**（`/private/tmp/for-630-v`，`mktree.py --from-tree /private/tmp/memory-plans-gen/base/for-630 --go`）：

- 块数：`replay.py --list-blocks` = **11**（1-2 测试、3-5 `truncate.go`/`truncate_test.go`、6-7 `backend.go`、8-9 `recall.go`、10 `backend_test.go`、11 `pkg/tool/session_tools_test.go`），`K_red = 2`，目标文件 ⊆ 7 个 In scope。
- 全量回放：`OK 630-…: edits=11 new_files=0 files=pkg/memory/backend.go,pkg/memory/backend_test.go,pkg/memory/recall.go,pkg/memory/recall_test.go,pkg/memory/truncate.go,pkg/memory/truncate_test.go,pkg/tool/session_tools_test.go`。
- 红态（`--upto-block 2`）：`exit=1`、`--- PASS:` = `0`、`--- FAIL:` = `4`、`no tests to run` = `0`；四条断言原文：`backend_test.go:99: response = memory.ReadResponse{… Content:"ex…3 tokens truncated…ut" …}`、`backend_test.go:130: content line 76 = "realfilel…1073 tokens truncated…eline_330", want "…lines 76-330 omitted…"`、`recall_test.go:2050: snapshot line 76 = "realfilel…1073 tokens truncated…eline_330", the file holds "realfileline_76" there`、`recall_test.go:2168: snapshot = [{Number:1 Text:one} {Number:2 Text:two} {Number:3 Text:}]`（第 4 条行号由 2113 变为 2168，因函数变长）。
- 绿态（全量回放后）：焦点命令 `exit=0`、`--- PASS:` = `7`、`--- FAIL:` = `0`、`no tests to run` = `0`；`gofmt -l` 7 个文件无输出；`go vet -tags fts5 ./pkg/memory ./pkg/tool` 无输出。整包：`./pkg/memory` `ok`（8.0s）、`./pkg/tool` `ok`（33.0s）、`./pkg/architecture` `ok`（3.0s）；`./pkg/run` 与基线树同名集合 `SAME-SET`（5 条，见第 5 条）。
- 反证（mutation，改完即恢复）：
  1. `recall.go` 的 `readSnapshotLines` 把按索引跳标记改回按 `number == omittedFrom` → `TestMemoryRecallTruncatedReadKeepsSnapshotLineNumbers` 红：`head-empty snapshot = [{Number:2 Text:…line 1 omitted…} {Number:3 Text:shortline} {Number:4 Text:tail2}]`（CR630-02 的回归护栏）。
  2. `pkg/tool/session_tools_test.go` 的断言贴回旧 `tokens truncated` → `TestMemoriesReadCapsOneCallAtToolReadMaxTokens` 红：`session_tools_test.go:1963: the cap must mark the cut: "001 mmm…"`（CR630-01 的回归护栏）。
  3. `backend.go` 的 `read()` 改回 `MiddleTokens(selected, maxTokens)` 且不回传省略区间 → 3 条红：`TestReadTruncatedLinesStayWhole`（`content line 76 = "realfilel…1073 tokens truncated…eline_330"`）、`TestReadReportsTheOmittedLineRange`（`omitted range = 0-0, want 76-330`）、`TestMemoryRecallTruncatedReadKeepsSnapshotLineNumbers`（`snapshot line 76 = "realfilel…1073 tokens truncated…eline_330"`）。（初稿的另外两组 mutation——删 `number = omittedTo + 1`、把标记行塞进快照——未在本轮复跑，其对应断言仍在原处。）

### 第 1 轮修订 focused 闭环（同一评审员，qkey/deepseek-flash@max）

评审结论：**APPROVE**。CR630-01..06 全部 CLOSED；仅新增 1 条 MINOR（CR630-08，计划文档内 Done 判据计数）已由主控改掉。

- **CR630-01 CLOSED**：块 11 只改 `pkg/tool/session_tools_test.go` 那一条断言（diff vs 基线仅 `:1962-1963` 两行，`Truncated`/token 预算/`max_lines` 半段原样）；全量 11 块回放后 `go test -tags fts5 ./pkg/tool -count=1` => `ok …/pkg/tool 33.201s`；评审探针复算 fixture 切口 `omitted=14-17 start=1 truncated=true lines=27 bytes=7852`（确定值、非平凡）；Done 的 `grep -c 'tokens truncated'` = 0、`grep -c '…lines 14-17 omitted…'` = 1 一致；mutation（贴回旧断言）=> `session_tools_test.go:1963: the cap must mark the cut …` → `--- FAIL: TestMemoriesReadCapsOneCallAtToolReadMaxTokens`。
- **CR630-02 CLOSED**：块 9 的 `readSnapshotLines` 改为按索引 `marker := max(0, omittedFrom-startLine)` + `index == marker`（`number == omittedFrom` 计数 0）；评审探针修后 `readSnapshotLines=[{2 shortline} {3 tail2}]`、`cite 2-2 -> Available=true text="shortline"`（修前为假高亮）；mutation（改回按 number 匹配）=> `recall_test.go:2131: head-empty snapshot = [{Number:2 Text:…line 1 omitted…}…]` 红（护栏承重）。
- **CR630-03 CLOSED**：`RecallMaxLineLines` 全文 = 0、`RecallMaxLineRunes` = 2（真实常量 `pkg/memory/recall.go:164`）。
- **CR630-04 CLOSED**：`FOCUS_RUN` 全文 = 0，Commands 表改指具体正则条目并新增「工具包回归（CR630-01）」行；`/tmp/for-630-*` 已标注历史记录。check_plan 剩余 3 条 warning 经核均为误报/非可执行文本（表行占位 `<该行正则>` 无 `|`；`/Users/` 为禁令句与历史回执）。
- **CR630-05 CLOSED**：`./pkg/run` 判据改为「与未打补丁基线树失败测试名集合逐条对照」；评审亲跑基线树与补丁树各 4 条同名 FAIL、`diff` 空 → `SAME-SET`（本环境 4 条，正是「按环境对照集合」的用意）。
- **CR630-06 CLOSED**：`## Maintenance notes` 新增「内容只剩标记行」小节（不产生 `RecalledEntry`、后续引用 `Available=false`；头部为空但有尾部仍正常建快照，与块 9 一致）。
- **CR630-07**：只报不改已接受（`pkg/memory/instruction.go:291` `middleLines` 越界 panic 由主控在交付时单独上报 owner）。
- **CR630-08（新增 MINOR，主控已修）**：Done criteria 原写 `grep -c 'TestMemoriesReadCapsOneCallAtToolReadMaxTokens' pkg/tool/session_tools_test.go` = `1`，实跑为 **2**（`:1931` 测试上方文档注释也含测试名）；已改为锚 `func ` 前缀的 `grep -c 'func TestMemoriesReadCapsOneCallAtToolReadMaxTokens' pkg/tool/session_tools_test.go` = `1`（与 Step 0 同型）。

评审复跑：11 块、`K_red = 2`、目标 ⊆ 7 个 In scope 文件；红态 `--upto-block 2` exit=1 / `--- FAIL:` 4 / `--- PASS:` 0 / `no tests to run` 0（行号 99/130/2050/2168）；全量绿焦点 `--- PASS:` 7 / `--- FAIL:` 0；`gofmt -l` 7 文件无输出、`go vet -tags fts5 ./pkg/memory ./pkg/tool` 无输出；`./pkg/memory` ok(7.306s)、`./pkg/tool` ok(33.201s)、`./pkg/architecture` ok(2.673s)、`./pkg/cardview` ok(0.309s)；check_plan `ok=true`（11 块、7 文件、untouched 空）；未跑：`./...` 全仓全量、前端 `pnpm test`（本计划不碰 `.ts`/`.vue`）、`go clean -cache`（规则禁止）、Windows 真机。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。焦点 7 PASS、`pkg/memory` `ok 9.992s`、`pkg/tool` 整包 `ok 36.842s`、`pkg/architecture` `ok 3.872s`、`pkg/cardview` `ok 0.323s`；18 项契约 grep 全中（`cutReadLines` 定义 1 / `backend.go` 生产调用 1、`MiddleTokens` 在 `backend.go` 0 而在 `pipeline.go` 与 `truncate.go` 各保留 1、`OmittedFromLine` 4 + 两个 `omitempty` 各 1、`recall.go` 读线上字段各 1、旧计数器写法 0、`snapshotFromNumbered(numbered)` 2、标记按索引判定 1/1 且 `number == omittedFrom` 0、两条标记文案各 1、工具测试旧断言 0 / 新 `…lines 14-17 omitted…` 1）。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-630-read-line-truncation`，提交 `a69fbad5`（`test(memory): pin line-aligned memories_read truncation`）+ `e4c77487`（`fix(memory): cut memories_read by whole lines and report omitted line numbers`）。
- **收口**：ff-only 落 dev `e4c77487`（未 push）；worktree/分支已删。
- **`./pkg/run` SAME-SET 独立复验**：主树（未含 630 的基线）与 worktree 各跑一次，`--- FAIL` 名字集合逐条相同（5 条既有环境失败），确认与本计划无关。
