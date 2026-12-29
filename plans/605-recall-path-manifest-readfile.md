# Plan 605: 统一召回归一与全局 manifest 键并修复 read_file 预算前缀解析

- **Generated and delivered by**: qoqo/Kimi-K3.2-Flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE

> **Executor instructions**: 逐步执行本计划，每条 **Verify** 都跑并确认预期结果后再进入下一步。
> 遇到 `STOP conditions` 里的任何一条立即停止并原样上报，不得自行发挥或绕过。
> 不要修改 `plans/README.md` 与本计划文件（由 reviewer 维护状态）；不要动 Scope 之外的文件。
>
> **Drift check (run first)**:
> `git status --porcelain -- pkg/memory/recall.go pkg/memory/recall_test.go`
> 以及逐段对照本文 `## Current state` 的摘录（锚点是 `func 精确签名` + 短逐字摘录，`file:line` 只作参考，允许行号移动）。
> 本计划与主树那份未提交的「Recall 未引用 Excerpt 单行改多行」修复**完全解耦、互不依赖**：你的 worktree 若带这份未提交修复，`git status` 非空属**预期**；若你的 worktree 是从 `7d193fea` 干净切出、没有这份修复，`collectManifests` 里未锚定的 Excerpt 局部行会是旧版 `lines := make(...)` 形状，属**预期**。本计划对 `collectManifests` 的 EDIT 只锚在两种形状共有的行上，全部测试只断言 `Snapshot.Lines` 行号与文本（不依赖 `excerptOf` 单/多行形态），两种基线下都能精确回放并通过。
> `Depends on` 为空，无前置计划补丁。`Current state` 里本计划**直接要改**的代码块摘录（`pathClean`、`parseNumberedLines`、`recordFileRead`、`collectManifests` 签名、`collectSession` 调用行、`NormalizeMemoryPath` 注释、`TestMemoryRecallCitationAliasMatch` 夹具）与你的树对不上（内容漂移，不是行号移动）→ 触发 STOP 1。

## Status

- **Priority**: P0
- **Effort**: M
- **Risk**: LOW（只改 `pkg/memory` 收集器与它的测试：归一化、manifest 键、read_file 结果解析；不写库、不迁数据、不改 schema、不改 SQL 字面量；回滚 = 回退提交）
- **Depends on**: none
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树含简报说明的 Excerpt 多行修复）

## Owner decisions（审计发现 F01、F04 的定死契约，不给执行器留二选一）

1. **F01 manifest 键**：`collectManifests` 对每条 manifest entry 走 `NormalizeMemoryPath(c.roots, projectKey, entry.Path)` 归一，并要求归一出的 scope 等于 `entry.Scope`（不同则 `continue` 跳过，不跨作用域串账；该守卫有专属反例断言 `cross-scope manifest entry must be skipped`，删掉守卫即变红）。`global/` 前缀归一为「相对 global 根的裸 `path` + `ScopeGlobal`」；`NormalizeMemoryPath` 注释里「`global/` is kept」那句过期说法改成这一真实约定。**不做数据库迁移、不改写已持久化的 manifest 行**：旧行在读取时归一即恢复一致。
2. **F04 路径折叠**：`pathClean` 改调标准库 `path.Clean`（`resolveMemoryPath` 已有 `..`/越界拒绝，折叠后 `a/../../b` → `../b` 被拒，`sub/../MEMORY.md` 与 `extensions/../MEMORY.md` 都归一为 `MEMORY.md`）。
3. **F04 read_file 解析**：`parseNumberedLines` 返回 `[]RecallSnapshotLine`（每行自带前缀里的绝对行号）；见到**第一个合法编号行**之前跳过前导非编号行（`note: ...` 头注、空行），见到第一个编号行后遇非编号行即停止收集；行号一律取前缀，绝不按 `start+i` 编造。`recordFileRead` 用真实行号构造快照（`snapshotFromNumbered`），**不改 `seed` 签名**（留给兄弟计划 618 / 630 各自路径）。

## Why this matters

- **F01（P0，账目错）**：全局记忆摘要/全局 pending note 的 manifest 行带 `global/` 前缀（真实 writer `pkg/memory/instruction.go:477-480`、`:805` 这么写），而 `mergeRecalled`、`matchCitations`、`byName` 的键都是「归一后的 `Scope|Path`」。今天的收集器原样采用 `entry.Path`，于是每一条全局注入条目：① 模型按工具口径引用 `global/memory_summary.md` 时，引用归一成 `global|memory_summary.md` 匹配不上注入的 `global|global/memory_summary.md` → **被当虚构引用内部丢弃**（`cited=0`，面板与计数直接失真）；② 再 `memories_read` 同一文件时召回集合出现两条（`global|global/...` 与 `global|...`），一条文件裂成两条召回、`recalled` 翻倍。
- **F04（P0，漏采）**：`read_file` 超预算时工具把 `note: this read was shortened ...` 放在编号内容**前面**（`pkg/tool/file_tools.go:264`），`parseNumberedLines` 从第一行起解析、首行非编号即 `break` → **整篇 `read_file` 漏采**（模型明明读到了记忆却不出现在 recalled）；另外 `pathClean` 不折叠 `..`，`<root>/sub/../MEMORY.md` 这样的真实读到被 `isMemoryFile` 拒掉漏采，`extensions/../MEMORY.md` 反而成为同文件的第二个键。
- 修后：全局注入与工具/引用共用同一把键；超预算 `read_file` 与带 `..` 的路径都被正确记账，且跳号行号不再被编造。

## Root cause and evidence

审计发现编号：**F01**（全局 manifest 键）与 **F04**（`read_file` 预算前缀 + `pathClean` 不折叠 `..`）。主控已实跑复现；本计划的红态验证把它们固化成回归测试（见 `## 评审记录`）。

**F01 因果链**

1. 触发：会话开场冻结记忆指令，全局摘要由 `readSummaryWithManifest(globalRoot, ScopeGlobal, globalSummaryBudgets())`（`pkg/memory/instruction.go:465`）写 manifest entry：`:477` `scopePath := "memory_summary.md"`，`:479` `scopePath = "global/" + scopePath` → `ManifestEntry{Scope: "global", Path: "global/memory_summary.md"}`。全局 pending note 同理：`renderPendingNotesSectionWithManifest`（`:637`）→ `pendingAdHocNotes(globalRoot, "global")`（`:644`）→ `:805` `path = prefix + "/" + path` → `ManifestEntry{Scope: "global", Path: "global/extensions/ad_hoc/notes/<file>.md"}`（`noteScope` 见 `:767`，见 `global/` 前缀即 `global`）。
2. 中间函数：`collectManifests`（`pkg/memory/recall.go:696`，调用处 `collectSession` `:663`）把 `entry.Scope` / `entry.Path` **原样**塞进 `RecalledEntry{Scope: scope, Path: path}`（`:723-724`），不做归一；`collectSession` 也没有把 `projectKey` 传下来。
3. 合并与匹配侧却都走归一：`Collect`（`:516-519`）用 `entry.Scope+"|"+entry.Path` 建 `byName`；`mergeRecalled`（`:580-581`）键同；`matchCitations`（`:1144-1153`）对引用 `NormalizeMemoryPath` 后建 `string(scope)+"|"+path`；`resolveMemoryPath`（`:240`）global 分支（`:270-275`）与绝对路径分支（`:254-255`）一律返回**去掉 `global/`** 的根相对路径。
4. 症状（主控实测复现）：真实 `readSummaryWithManifest(globalRoot, ScopeGlobal, globalSummaryBudgets())` 产 manifest 冻结到 `s-main`，模型引用 `path:"global/memory_summary.md", line 1-2` → `recalled=1 cited=0`（被当未召回虚构引用丢弃）；再 `memories_read("global/memory_summary.md")` → `recalled=2`（注入 `global|global/memory_summary.md` 与工具读 `global|memory_summary.md` 各一条）。
5. 掩盖测试：`pkg/memory/recall_test.go:937` `TestMemoryRecallCitationAliasMatch` 手造 `Scope: "global", Path: "memory_summary.md"`（**不是**真实 writer 产物，真实 writer 必带 `global/`），所以它一直是绿的。

**F04 因果链**

1. 触发 A（预算前缀）：`read_file` 窗口超过 `ReadFileMaxResultTokens`（`pkg/tool/file_tools.go:51` = 25000）时 `:264` `out = readBudgetNote(offset, lineCount, limit, windowTokens, totalLines) + "\n\n" + out`；`skillPathRepairNote` 同理 `:268` `out = note + "\n\n" + out`。编号行格式是 `fmt.Fprintf(&b, "%d|%s\n", line, ...)`（`:1007`，`|` 后**无空格**）。
2. 中间函数：`recordFileRead`（`recall.go:882`）调 `parseNumberedLines(result)`（`:1249`）；后者 `for _, line := range strings.Split(result, "\n")` 第一行 `strings.Cut(line, "|")` 对 `note: ...` 无 `|` → `!ok` → 立刻 `break` → `start == 0` → `parsed=false` → `recordFileRead` 返回 `nil`（整篇漏采）。
3. 触发 B（`..` 不折叠）：`pathClean`（`recall.go:338`）只丢空段和 `"."`。工具侧 `read_file` 用 `filepath.Join`/`ResolvePath` 折叠 `..`，实际读的是 `MEMORY.md`，但收集器 `NormalizeMemoryPath` 得到 `rel="sub/../MEMORY.md"` → `isMemoryFile`（`files.go:156`）不认 → `ok=false` 漏采；`extensions/../MEMORY.md` 反而因 `extensions/` 前缀通过 `isMemoryFile`，成为与 `MEMORY.md` 不同的路径键（同文件拆两条）。
4. 掩盖测试：`recall_test.go:456` 把 note 放**末尾**（`"1| alpha\n2| beta\n\nnote: ..."`），与真实工具输出（note 在前）相反。
5. 附加缺陷（同一函数）：`parseNumberedLines` 只返回 `start`，`seed` 用 `snapshotFromLines(start, lines)` 按 `start+i` 编号 —— 中间跳号（`1|a`、`4|b`）会被编造出行号 2。

**已排除的竞争解释**：不是 `isMemoryFile` 的白名单问题（`MEMORY.md`/`extensions/...` 都在白名单内，见 `recall_test.go:239` `TestMemoryRecallNormalizerAliases` 的 34 条用例全绿）；不是 `read_file` 工具输出格式问题（`file_tools.go:1007` 实证 `NN|text`）；不是 manifest 写错（writer 的 `global/` 前缀正是工具寻址口径，`TestMemoryRecallNormalizerAliases` 的 `global prefix` 用例即以 `global/...` 为合法输入）。

## Current state

目标文件角色：`pkg/memory/recall.go` 是召回视图的唯一收集器与路径归一化器（`MemoryRecall` 类型 + `NormalizeMemoryPath` 别名映射 + `RecallCollector`）；`pkg/memory/recall_test.go` 是它的测试夹具与回归集。摘录来自基线树（含 Excerpt 修复的 `pkg/memory/recall.go` / `recall_test.go`）：

- **`pkg/memory/recall.go`**
  - 归一化注释（`:217-229`，本计划要改的一句在中间）：
    ```go
    // `projects/<key>/...` alias for the session's own project. `./`, backslash
    // and duplicate-slash forms are cleaned; case is preserved and `global/` is
    // kept. A path resolving to something a memory root carries but is not a
    ```
  - `resolveMemoryPath` 的过界检查与 global 分支（`:266-275`，本计划不改，只用来说明 `path.Clean` 折叠后仍安全）：
    ```go
    	cleaned := pathClean(trimmed)
    	if cleaned == "" || cleaned == "." || strings.HasPrefix(cleaned, "../") || cleaned == ".." || absoluteMemoryPath(cleaned) {
    		return "", "", false
    	}
    	if rest, found := cutDirAlias(cleaned, "global", ""); found {
    ```
  - `pathClean`（`:336-350`，F04 改动点）：
    ```go
    // pathClean normalizes a slash path: `.` segments, `./` prefixes and
    // duplicate slashes collapse; case is preserved.
    func pathClean(p string) string {
    	segments := strings.Split(p, "/")
    	out := make([]string, 0, len(segments))
    	for _, segment := range segments {
    		switch segment {
    		case "", ".":
    			continue
    		default:
    			out = append(out, segment)
    		}
    	}
    	return strings.Join(out, "/")
    }
    ```
  - `collectSession` 的调用行（`:662-666`，F01 改动点）：
    ```go
    func (c *RecallCollector) collectSession(ctx context.Context, node sessionNode, projectKey string) ([]recalledSeed, []citationSeed, error) {
    	records, err := c.collectManifests(ctx, node)
    	if err != nil {
    		return nil, nil, err
    	}
    ```
  - `collectManifests` 签名（`:693-696`，F01 改动点）：
    ```go
    // collectManifests reads the session's frozen instruction manifests and turns
    // every entry into an injected-recall record. The manifest row's updated_at is
    // the freeze instant — when the content entered context.
    func (c *RecallCollector) collectManifests(ctx context.Context, node sessionNode) ([]recalledSeed, error) {
    ```
  - `collectManifests` 循环头与 RecalledEntry 两行（`:710-715` 与 `:722-725`，F01 改动点；两段在「有/无 Excerpt 修复」两种树里都逐字一致）：
    ```go
    		for _, entry := range manifest.Entries {
    			scope := entry.Scope
    			path := entry.Path
    			if scope == "" || path == "" {
    				continue
    			}
    ```
    ```go
    				entry: RecalledEntry{
    					Scope:  scope,
    					Path:   path,
    					Kind:   entry.Kind,
    ```
    （摘录故意不贴 `:716-721` 的 Excerpt 两行：那两行在带/不带 Excerpt 修复的树里不同，本计划不碰它们。）
  - `recordFileRead` 尾部（`:882-892`，F04 改动点）：
    ```go
    func (c *RecallCollector) recordFileRead(ctx context.Context, node sessionNode, projectKey string, agent, args, result string, at int64, cwds map[string]*sessionDir) []recalledSeed {
    	scope, path, ok := c.resolveFileToolPath(ctx, node, projectKey, readArgPath(args), cwds)
    	if !ok {
    		return nil
    	}
    	start, lines, parsed := parseNumberedLines(result)
    	if !parsed {
    		return nil
    	}
    	return []recalledSeed{c.seed(node, agent, scope, path, RecallSourceRead, at, lines, start)}
    }
    ```
  - `parseNumberedLines`（`:1246-1267`，F04 改动点）：
    ```go
    // parseNumberedLines reads a read_file result's leading `NN| text` lines and
    // returns their absolute numbers. Anything past the first non-numbered line
    // (a budget note, a refusal) is not file content.
    func parseNumberedLines(result string) (int, []string, bool) {
    	var lines []string
    	start := 0
    	for _, line := range strings.Split(result, "\n") {
    		numberText, text, ok := strings.Cut(line, "|")
    		number, err := strconv.Atoi(strings.TrimSpace(numberText))
    		if !ok || err != nil || number < 1 {
    			break
    		}
    		if start == 0 {
    			start = number
    		}
    		lines = append(lines, text)
    	}
    	if start == 0 {
    		return 0, nil, false
    	}
    	return start, lines, true
    }
    ```
  - 可直接复用的同包既有 helper（**不要新写**）：`snapshotFromNumbered(lines []RecallSnapshotLine) *RecallSnapshot`（`pkg/memory/instruction.go:326`，裁剪超长行 + 上限 `RecallMaxSnapshotLines` + `StartLine = 首行号`）；`snapshotLinesOf(lines []RecallSnapshotLine) []string`（`pkg/memory/instruction.go:372`）；`seed`（`recall.go:806`，**不改签名**）；`snapshotFromLines`（`:370`）；`excerptOf`（`:407`，**不改**）。
  - import 块（`recall.go:14-26`）：`context`, `encoding/json`, `fmt`, `path/filepath`, `sort`, `strconv`, `strings`, `time`, 然后空行后 `pkg/llm`、`pkg/state`。本计划在 stdlib 组加 `"path"`（按 gofmt 字母序在 `"fmt"` 之后、`"path/filepath"` 之前）。
- **`pkg/memory/instruction.go`（只读参照，不在 Scope）**
  - `:465` `func readSummaryWithManifest(root Root, scope ScopeKind, budgets summaryBudgets) (string, *ManifestEntry, error)`；`:477-479` `scopePath := "memory_summary.md"` / `if scope == ScopeGlobal { scopePath = "global/" + scopePath }`。
  - `:637` `func renderPendingNotesSectionWithManifest(roots Roots, projectKey string, projectOnly bool) (string, []ManifestEntry)`；`:644` `notes = append(notes, pendingAdHocNotes(globalRoot, "global")...)`；`:805` `path = prefix + "/" + path`；`:767` `noteScope`。
  - `:40` `func SummaryPath(root Root) string`；`:49` `projectSummaryBudgets()` / `:53` `globalSummaryBudgets()`。
  - `:166` `func scopeMemoryRoots(roots Roots, projectKey string) (project *Root, global Root)`；`pkg/memory/scope.go:43` `func GlobalScope() Scope`；`pkg/memory/scope.go:148` `func (r Roots) Scope(scope Scope) Root`；`pkg/memory/backend.go:609` `const AdHocNotesDir = "extensions/ad_hoc/notes"`。
- **`pkg/tool/file_tools.go`（只读参照，不在 Scope）**
  - `:51` `ReadFileMaxResultTokens = 25000`；`:264` `out = readBudgetNote(offset, lineCount, limit, windowTokens, totalLines) + "\n\n" + out`；`readBudgetNote`（`:966`）文案为 `note: this read was shortened to the %d-token budget for one read (the window asked for is %d tokens): lines %d-%d are shown, …`；`:1007` `fmt.Fprintf(&b, "%d|%s\n", line, truncateReadFileLine(sc.Text()))`（`|` 后无空格）。
- **`pkg/memory/recall_test.go` 里测试片段用到的真实 helper（已读确定，勿改它们的签名）**
  - `import` 块（`:3-15`）：`context`, `encoding/json`, `fmt`, `os`, `path/filepath`, `strconv`, `strings`, `testing`, 空行后 `pkg/llm` 与 `state "pkg/state"` —— 新测试**不需**新增 import。
  - `:20` `func newRecallFixture(t *testing.T) (context.Context, *state.SessionStore, *RecallCollector, string)`：真状态库 + `ResolveRootsForAgent(t.TempDir())` + `store.EnsureAt(ctx, "s-main", "Main", state.SessionBirth{Cwd: cwd})`，返回 `(ctx, store, collector, projectKey)`；`collector.roots` 在同包测试里可直接读。
  - `:51` `func ProjectScopeOrSkip(t *testing.T, key string) Scope`
  - `:60` `func appendStoredMessage(t *testing.T, store *state.SessionStore, session string, msg llm.Message)`
  - `:70` `func freezeManifest(t *testing.T, store *state.SessionStore, session, variant, instruction string, manifest *InstructionManifest)`（写 `MemoryInstructionStateKey+"|"+variant` 与其 `|manifest` 兄弟行）
  - `:82` `func assistantWithCall(t *testing.T, name, arguments, callID string) llm.Message`
  - `:89` `func toolResult(t *testing.T, callID, text string) llm.Message`
  - `:95` `func recallScopeRoot(t *testing.T, roots Roots, projectKey string, global bool) string`（global=true 返回 global 根，否则项目根）
  - `:799` `func citationMessage(t *testing.T, path string, start, end int, note string) llm.Message`
  - `:806` `func manifestWithLines(start, end int) *InstructionManifest`
  - `:239` `TestMemoryRecallNormalizerAliases`（归一化 34 条用例表，本计划保持其全绿）；`:448` `TestMemoryRecallCollectReadFile`（末尾带 note 的旧夹具，本计划保持其全绿）；`:937` `TestMemoryRecallCitationAliasMatch`（本计划修正它的伪夹具）；`:1076` `TestMemoryRecallCountsPercentRounding`（两种形状基线都存在的锚点函数，新测试追加在它之后）。
  - 测试里使用的产品类型：`ReadResponse{Path, StartLineNumber, Content, Truncated}`、`InstructionManifest{Entries: []ManifestEntry{...}}`、`ManifestEntry{Scope, Path, Kind, Source, Tokens, Excerpt, Snapshot}`、`RecallSnapshot{StartLine, Lines: []RecallSnapshotLine{{Number, Text}}}`；常量 `RecallScopeGlobal`、`RecallKindSummary`、`RecallKindNote`、`RecallSourceInjected`、`RecallSourceRead`。
- **项目约定**：`gofmt` 必须干净；Conventional Commits + `git commit -s` + `Executed-by:` footer；注释与正文不用中点 `·`；模型可见文案不在本计划（纯收集器内部修复）；跨平台路径对齐（路径比较一律走 slash 形式的 `pathClean`，Windows 盘符走 `absoluteMemoryPath`）。

## Commands you will need

在隔离树/worktree 根目录先执行：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
```

若在 fresh worktree 里要跑 `./pkg/architecture`（含 `TestWebBuildLoadsNoExternalAsset`），先保证 `pkg/gateway/dist` 有真实构建产物（fresh worktree 里通常只有 `.gitkeep`，否则该测试会报 `no documents were read under .../pkg/gateway/dist`）：

```bash
cp -R "$MAIN_CHECKOUT/pkg/gateway/dist/." pkg/gateway/dist/
```

（`MAIN_CHECKOUT` 由派发方告知主检出路径；本计划不改 `pkg/gateway`，这一步只为让可选的架构门禁能跑。）

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l pkg/memory/recall.go pkg/memory/recall_test.go` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory` | exit 0 |
| 聚焦测试（各步的具体 `-run` 见下方代码块） | 见下方 fenced code block | 见各步 Verify |
| 受影响包全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -count=1` | `ok` |
| 架构门禁（可选回归） | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | `ok` |

```
# 六个回归测试（alias 修正 1 条 + 新增 5 条）；Step 1 红态与最终绿态都用这一条
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory \
  -run '^TestMemoryRecallCitationAliasMatch$|^TestMemoryRecallGlobalSummaryManifestKeyMatchesCitationAndRead$|^TestMemoryRecallGlobalPendingNoteManifestKeyMatchesCitation$|^TestMemoryRecallNormalizeFoldsDotDotInsideRoots$|^TestMemoryRecallReadFileBudgetNotePrefixIsSkipped$|^TestMemoryRecallReadFileKeepsPrefixedLineNumbers$' \
  -count=1 -v > /tmp/p605-six.log 2>&1; echo "exit=$?"
grep -c '^--- PASS: TestMemoryRecall' /tmp/p605-six.log
grep -c '^--- FAIL: TestMemoryRecall' /tmp/p605-six.log
grep -c 'no tests to run' /tmp/p605-six.log

# Step 2 焦点：归一化折叠 + 既有 34 条别名表
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory \
  -run '^TestMemoryRecallNormalizeFoldsDotDotInsideRoots$|^TestMemoryRecallNormalizerAliases$' \
  -count=1 -v > /tmp/p605-step2.log 2>&1; echo "exit=$?"
grep -c '^--- PASS: TestMemoryRecall' /tmp/p605-step2.log

# Step 3 焦点：manifest 键三例 + 既有注入/后窗引用两例
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory \
  -run '^TestMemoryRecallCitationAliasMatch$|^TestMemoryRecallGlobalSummaryManifestKeyMatchesCitationAndRead$|^TestMemoryRecallGlobalPendingNoteManifestKeyMatchesCitation$|^TestMemoryRecallCollectInstruction$|^TestMemoryRecallCitationUsesLaterSearchWindow$' \
  -count=1 -v > /tmp/p605-step3.log 2>&1; echo "exit=$?"
grep -c '^--- PASS: TestMemoryRecall' /tmp/p605-step3.log
```

（`-run` 是 RE2：交替写未转义的 `|`；表格里不放裸 `|` 是为了不让 GFM 表格吞掉它。）

## Scope

**In scope**（只许修改这两个文件）：
- `pkg/memory/recall.go`
- `pkg/memory/recall_test.go`

**Out of scope**（不要碰，哪怕看起来相关）：
- 本计划文件 `plans/605-recall-path-manifest-readfile.md` 与 `plans/README.md`（由 reviewer 维护状态，不归执行器）。
- **兄弟计划 618** 之后要改的：`recordShellGrep`、`mergeRecalled`、grep 解析函数（`parseGrepHits`/`parseRawGrepHits`/`parseGroupedGrepHits`/`parseGrepHitLine`/`looksLikeGrepCommand`）与 `pkg/tool/semantic.go` —— 本计划**不要改** `recordShellGrep`、`mergeRecalled` 与任何 grep 相关 helper。
- **兄弟计划 627** 之后要改的：`Collect` / `collectSession` 的消息查询循环（`ListAllMessages` 及其循环体）—— 本计划对 `collectSession` **只改 `collectManifests` 调用传参那一行**（`c.collectManifests(ctx, node)` → `c.collectManifests(ctx, node, projectKey)`）。
- **兄弟计划 630** 之后要改的：`recordMemoryRead` 与 `unionSnapshots` —— 本计划**不改**这两个函数。
- `excerptOf`（工作树已是多行版）、`seed` 的函数签名、`snapshotFromLines`、`collectManifests` 循环里 Excerpt/Snapshot 相关的行（`snapshot := boundedSnapshot(...)` / `excerpt := ...` / `Excerpt: excerpt,` / `Snapshot: snapshot,`）—— 本计划不改，也不要把多行版回退成旧版。
- `pkg/memory/files.go`（`isMemoryFile`，由兄弟计划 607 改）、`pkg/memory/instruction.go`（manifest writer，不改）、`pkg/tool/file_tools.go`、`pkg/tool/**`。
- `pkg/memory/scope.go`、`pkg/memory/backend.go`、`pkg/memory/citations.go`、`pkg/state/**`、`pkg/tui/**`、`frontend/**`、`editors/**`。
- 数据库迁移 / 改写已持久化的 `fb_session_prompt_state` manifest 行（本计划只在读取时归一）。
- 任何 SQL 字面量（本计划不改 SQL，故不需要再生 `pkg/architecture/testdata/sqlite_sql_snapshot.json`）。

## Git workflow

- 在派发方提供的 worktree（形如 `.worktrees/<name>`）内工作，**不要自己创建 worktree、不要切分支**。
- 按逻辑单元提交（Conventional Commits，例如：`fix(memory): key global manifests by the normalized recall path`；测试与实现可拆成两个提交或一个提交）。提交用 `git commit -s`（DCO），footer 带 `Executed-by: <你的 UI footer 模型显示名>@<effort>`，必须能通过 `scripts/check-commit-message.sh`。
- **永不 push、永不 merge 到用户分支**；不碰任何非本计划文件。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

在 worktree 根目录执行，逐条确认输出与期望一致（计数在基线树上实跑核对过；行号仅供参考）：

```bash
git status --porcelain -- pkg/memory/recall.go pkg/memory/recall_test.go
grep -rn -F 'collectManifests(' pkg/memory --include=*.go
grep -rn -F 'parseNumberedLines(' pkg/memory --include=*.go
grep -rn -F 'pathClean(' pkg/memory --include=*.go
grep -n -F 'scopePath = "global/" + scopePath' pkg/memory/instruction.go
grep -n -F 'path = prefix + "/" + path' pkg/memory/instruction.go
grep -n -F 'out = readBudgetNote(offset, lineCount, limit, windowTokens, totalLines) + "\n\n" + out' pkg/tool/file_tools.go
grep -n -F 'fmt.Fprintf(&b, "%d|%s\n", line, truncateReadFileLine(sc.Text()))' pkg/tool/file_tools.go
grep -c 'func TestMemoryRecallGlobalSummaryManifestKeyMatchesCitationAndRead\|func TestMemoryRecallGlobalPendingNoteManifestKeyMatchesCitation\|func TestMemoryRecallNormalizeFoldsDotDotInsideRoots\|func TestMemoryRecallReadFileBudgetNotePrefixIsSkipped\|func TestMemoryRecallReadFileKeepsPrefixedLineNumbers' pkg/memory/recall_test.go
```

期望：

- 第一条：带 Excerpt 未提交修复的树非空（只有这两个文件，属预期）；干净 worktree 为空。
- `collectManifests(` → 2 行，都在 `pkg/memory/recall.go`：`records, err := c.collectManifests(ctx, node)` 与 `func (c *RecallCollector) collectManifests(ctx context.Context, node sessionNode) ([]recalledSeed, error) {`；**没有任何测试文件调用它**。
- `parseNumberedLines(` → 2 行，都在 `pkg/memory/recall.go`（调用行与定义行）；**没有测试直接调用它**。
- `pathClean(` → 3 行，都在 `pkg/memory/recall.go`（`:266`、`:313` 两处调用与定义）。
- `scopePath = "global/" + scopePath` → 1 行（`instruction.go:479`，全局摘要 manifest 带 `global/` 前缀）。
- `path = prefix + "/" + path` → 1 行（`instruction.go:805`，全局 pending note manifest 带 `global/` 前缀）。
- `out = readBudgetNote(...) + "\n\n" + out` → 1 行（`file_tools.go:264`，预算提示在编号内容**前面**）。
- `fmt.Fprintf(&b, "%d|%s\n", ...)` → 1 行（`file_tools.go:1007`，`|` 后无空格）。
- 最后一条 grep（新测试名计数）→ `0`（5 个新测试名尚未使用）。

再核对 `## Current state` 里本计划要改的逐段摘录逐字出现（`pathClean`、`parseNumberedLines`、`recordFileRead`、`collectManifests` 签名与循环头 5 行、`Scope:  scope,`/`Path:   path,` 两行、`collectSession` 的 `c.collectManifests(ctx, node)` 行、`NormalizeMemoryPath` 注释里的 `global/` is kept 句、`TestMemoryRecallCitationAliasMatch` 的 `Path: "memory_summary.md"` 行）。不一致 → STOP 1。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

本步只有 **2 个 EDIT 块**，都在 `pkg/memory/recall_test.go`：

- **块 1**：修正被掩盖的 `TestMemoryRecallCitationAliasMatch` 夹具 —— 真实 writer 给全局摘要写的是 `global/memory_summary.md`（`instruction.go:479`），旧夹具的 `memory_summary.md` 不是任何 writer 会写的形状。这是**修正测试自身夹具使其符合真实产物，非放宽缺陷断言**（修复前它因此变红：引用 `global/memory_summary.md` 归一到 `global|memory_summary.md`，匹配不上注入的原样键 `global|global/memory_summary.md`）。
- **块 2**：在 `TestMemoryRecallCountsPercentRounding`（`recall_test.go:1076`，带/不带 Excerpt 修复的树都存在的锚点函数）之后追加 5 个新测试。

<!-- EDIT pkg/memory/recall_test.go -->
Find:
```go
// TestMemoryRecallCitationAliasMatch matches a citation written in the tools'
// global addressing against the entry the manifest injected.
func TestMemoryRecallCitationAliasMatch(t *testing.T) {
	ctx, store, collector, _ := newRecallFixture(t)
	manifest := &InstructionManifest{Entries: []ManifestEntry{{
		Scope: string(ScopeGlobal), Path: "memory_summary.md", Kind: RecallKindSummary, Source: RecallSourceInjected,
```
Replace:
```go
// TestMemoryRecallCitationAliasMatch matches a citation written in the tools'
// global addressing against the entry the manifest injected. The manifest
// names a global entry the way its writer does — readSummaryWithManifest
// (pkg/memory/instruction.go) prefixes the global scope's summary path with
// `global/` — so the fixture uses the writer's own shape.
func TestMemoryRecallCitationAliasMatch(t *testing.T) {
	ctx, store, collector, _ := newRecallFixture(t)
	manifest := &InstructionManifest{Entries: []ManifestEntry{{
		Scope: string(ScopeGlobal), Path: "global/memory_summary.md", Kind: RecallKindSummary, Source: RecallSourceInjected,
```

<!-- EDIT pkg/memory/recall_test.go -->
Find:
```go
		if got := countsOf(tc.recalled, records); got.CitedPercent != tc.want || got.Recalled != tc.recalled || got.Cited != tc.cited {
			t.Fatalf("countsOf(%d, %d cited entries) = %+v, want percent %d", tc.recalled, tc.cited, got, tc.want)
		}
	}
}
```
Replace:
```go
		if got := countsOf(tc.recalled, records); got.CitedPercent != tc.want || got.Recalled != tc.recalled || got.Cited != tc.cited {
			t.Fatalf("countsOf(%d, %d cited entries) = %+v, want percent %d", tc.recalled, tc.cited, got, tc.want)
		}
	}
}

// TestMemoryRecallGlobalSummaryManifestKeyMatchesCitationAndRead drives the
// real manifest writer: a global summary is recorded under the writer's own
// `global/memory_summary.md` path. The collector must key it as the bare path
// under the global scope, so citations written in the tools' global
// addressing (relative or absolute) match it, and a later memories_read of
// the same file unions into the one entry instead of splitting it in two.
func TestMemoryRecallGlobalSummaryManifestKeyMatchesCitationAndRead(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	globalRoot := collector.roots.Scope(GlobalScope())
	if err := os.MkdirAll(globalRoot.MemoryRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(SummaryPath(globalRoot), []byte("global rule one\nglobal rule two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, entry, err := readSummaryWithManifest(globalRoot, ScopeGlobal, globalSummaryBudgets())
	if err != nil {
		t.Fatal(err)
	}
	if entry == nil || entry.Scope != string(ScopeGlobal) || entry.Path != "global/memory_summary.md" {
		t.Fatalf("the manifest writer must name the global summary under global/: %+v", entry)
	}
	freezeManifest(t, collector.store, "s-main", "gs|"+projectKey, "i", &InstructionManifest{Entries: []ManifestEntry{*entry}})

	appendStoredMessage(t, store, "s-main", citationMessage(t, "global/memory_summary.md", 1, 2, "relative global path"))
	appendStoredMessage(t, store, "s-main", citationMessage(t, globalRoot.MemoryRoot+"/memory_summary.md", 1, 1, "absolute global path"))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %d, want the one injected global summary: %+v", len(recall.Recalled), recall.Recalled)
	}
	recalled := recall.Recalled[0]
	if recalled.Scope != string(ScopeGlobal) || recalled.Path != "memory_summary.md" || recalled.Kind != RecallKindSummary || recalled.Source != RecallSourceInjected {
		t.Fatalf("global manifest entry keyed wrong: %+v", recalled)
	}
	if len(recall.Cited) != 2 {
		t.Fatalf("cited = %d, want both citations matched: %+v", len(recall.Cited), recall.Cited)
	}
	for _, record := range recall.Cited {
		if !record.Available || record.Window == nil || record.RecalledID != recalled.ID {
			t.Fatalf("citation into the global summary must be available: %+v", record)
		}
	}
	if recall.Counts.Recalled != 1 || recall.Counts.Cited != 1 || recall.Counts.CitedPercent != 100 {
		t.Fatalf("counts wrong: %+v", recall.Counts)
	}

	// A manifest row whose declared scope disagrees with the scope its path
	// normalizes to is skipped, never booked to the wrong ledger: this one
	// declares global but names a project-relative file.
	freezeManifest(t, collector.store, "s-main", "gs-mismatch|"+projectKey, "i", &InstructionManifest{Entries: []ManifestEntry{{
		Scope: string(ScopeGlobal), Path: "MEMORY.md", Kind: RecallKindFile, Source: RecallSourceInjected,
		Snapshot: &RecallSnapshot{StartLine: 1, Lines: []RecallSnapshotLine{{Number: 1, Text: "project registry"}}},
	}}})
	recall, err = collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("cross-scope manifest entry must be skipped: %+v", recall.Recalled)
	}

	// A later memories_read of the same global file is the same recalled
	// entry, not a second one keyed `global|global/...`.
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "memories_read", `{"path":"global/memory_summary.md"}`, "c-read"))
	readResult, err := json.Marshal(ReadResponse{Path: "global/memory_summary.md", StartLineNumber: 1, Content: "global rule one\nglobal rule two\nglobal rule three"})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", toolResult(t, "c-read", string(readResult)))
	recall, err = collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %d after the memories_read, want the single merged global entry: %+v", len(recall.Recalled), recall.Recalled)
	}
	if recall.Recalled[0].Source != RecallSourceInjected {
		t.Fatalf("the earlier injected arrival must keep the source: %+v", recall.Recalled[0])
	}
	byNumber := map[int]string{}
	for _, line := range recall.Recalled[0].Snapshot.Lines {
		byNumber[line.Number] = line.Text
	}
	if len(byNumber) != 3 || byNumber[1] != "global rule one" || byNumber[3] != "global rule three" {
		t.Fatalf("snapshot union wrong: %+v", recall.Recalled[0].Snapshot)
	}
}

// TestMemoryRecallGlobalPendingNoteManifestKeyMatchesCitation drives the real
// pending-note writer: a global note's manifest entry carries the writer's
// `global/extensions/...` path with the global scope. The collector must key
// it as the bare `extensions/...` path under the global scope so a citation
// in the tools' global addressing still matches it.
func TestMemoryRecallGlobalPendingNoteManifestKeyMatchesCitation(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	globalRoot := collector.roots.Scope(GlobalScope())
	notesDir := filepath.Join(globalRoot.MemoryRoot, filepath.FromSlash(AdHocNotesDir))
	if err := os.MkdirAll(notesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(notesDir, "n1.md"), []byte("global note rule\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, entries := renderPendingNotesSectionWithManifest(collector.roots, projectKey, false)
	if len(entries) != 1 || entries[0].Scope != string(ScopeGlobal) || entries[0].Path != "global/extensions/ad_hoc/notes/n1.md" {
		t.Fatalf("the pending-note writer must name the global note under global/: %+v", entries)
	}
	freezeManifest(t, collector.store, "s-main", "gn|"+projectKey, "i", &InstructionManifest{Entries: entries})

	appendStoredMessage(t, store, "s-main", citationMessage(t, "global/extensions/ad_hoc/notes/n1.md", 1, 1, "global note used"))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %d, want the one global note: %+v", len(recall.Recalled), recall.Recalled)
	}
	entry := recall.Recalled[0]
	if entry.Scope != string(ScopeGlobal) || entry.Path != "extensions/ad_hoc/notes/n1.md" || entry.Kind != RecallKindNote {
		t.Fatalf("global pending note keyed wrong: %+v", entry)
	}
	if len(recall.Cited) != 1 || !recall.Cited[0].Available || recall.Cited[0].RecalledID != entry.ID || recall.Counts.Cited != 1 {
		t.Fatalf("citation into the global pending note must match: cited=%+v counts=%+v", recall.Cited, recall.Counts)
	}
}

// TestMemoryRecallNormalizeFoldsDotDotInsideRoots pins the alias map's `..`
// folding: a path the file tools resolve to a real memory file (filepath.Join
// collapses `sub/..`) must key the same normalized path, and one that escapes
// the root must stay refused.
func TestMemoryRecallNormalizeFoldsDotDotInsideRoots(t *testing.T) {
	roots, err := ResolveRootsForAgent(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const key = "-Users-ada-work-api"
	project := roots.Scope(ProjectScopeOrSkip(t, key)).MemoryRoot
	base := roots.Base()

	cases := []struct {
		name   string
		raw    string
		scope  ScopeKind
		path   string
		wantOK bool
	}{
		{"relative dot-dot inside root", "sub/../MEMORY.md", ScopeProject, "MEMORY.md", true},
		{"absolute dot-dot inside root", project + "/sub/../MEMORY.md", ScopeProject, "MEMORY.md", true},
		{"extensions dot-dot to registry", "extensions/../MEMORY.md", ScopeProject, "MEMORY.md", true},
		{"absolute projects alias dot-dot", base + "/projects/" + key + "/sub/../MEMORY.md", ScopeProject, "MEMORY.md", true},
		{"relative escape refused", "../MEMORY.md", "", "", false},
		{"nested escape refused", "a/../../b", "", "", false},
		{"escape out of extensions refused", "extensions/../../global/MEMORY.md", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scope, path, ok := NormalizeMemoryPath(roots, key, tc.raw)
			if ok != tc.wantOK {
				t.Fatalf("NormalizeMemoryPath(%q) ok=%v, want %v", tc.raw, ok, tc.wantOK)
			}
			if !ok {
				return
			}
			if string(scope) != string(tc.scope) || path != tc.path {
				t.Fatalf("NormalizeMemoryPath(%q) = (%s, %s), want (%s, %s)", tc.raw, scope, path, tc.scope, tc.path)
			}
		})
	}
}

// TestMemoryRecallReadFileBudgetNotePrefixIsSkipped pins the read_file result
// shape the tool actually writes: a budget note line IN FRONT of the numbered
// content. The note is not file content and must not stop the numbered block
// from being collected; a `|` inside a file line stays in the line's text.
func TestMemoryRecallReadFileBudgetNotePrefixIsSkipped(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	memoryPath := recallScopeRoot(t, collector.roots, projectKey, false) + "/MEMORY.md"
	args, err := json.Marshal(map[string]any{"file_path": memoryPath, "offset": 0, "limit": 5})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "read_file", string(args), "c1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1",
		"note: this read was shortened to the 25000-token budget for one read "+
			"(the window asked for is 40000 tokens): lines 1-2 are shown, 2 of the 5 lines asked for; "+
			"the rest starts at offset 2.\n\n"+
			"1|rule alpha\n2|rule beta|with pipe\n"))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %d, want the one read memory file: %+v", len(recall.Recalled), recall.Recalled)
	}
	entry := recall.Recalled[0]
	if entry.Scope != string(ScopeProject) || entry.Path != "MEMORY.md" || entry.Source != RecallSourceRead {
		t.Fatalf("entry wrong: %+v", entry)
	}
	if entry.Snapshot == nil || len(entry.Snapshot.Lines) != 2 {
		t.Fatalf("numbered lines behind the budget note were lost: %+v", entry.Snapshot)
	}
	if entry.Snapshot.StartLine != 1 ||
		entry.Snapshot.Lines[0].Number != 1 || entry.Snapshot.Lines[0].Text != "rule alpha" ||
		entry.Snapshot.Lines[1].Number != 2 || entry.Snapshot.Lines[1].Text != "rule beta|with pipe" {
		t.Fatalf("snapshot lines wrong: %+v", entry.Snapshot.Lines)
	}
}

// TestMemoryRecallReadFileKeepsPrefixedLineNumbers pins that a read's snapshot
// carries the absolute numbers its own line prefixes show: a gap between what
// read_file rendered stays a gap instead of being filled by a running counter.
func TestMemoryRecallReadFileKeepsPrefixedLineNumbers(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	memoryPath := recallScopeRoot(t, collector.roots, projectKey, false) + "/MEMORY.md"
	args, err := json.Marshal(map[string]any{"file_path": memoryPath})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "read_file", string(args), "c1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1", "1|first rule\n4|fourth rule\n"))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %d, want 1: %+v", len(recall.Recalled), recall.Recalled)
	}
	snapshot := recall.Recalled[0].Snapshot
	if snapshot == nil || len(snapshot.Lines) != 2 || snapshot.StartLine != 1 {
		t.Fatalf("snapshot wrong: %+v", snapshot)
	}
	if snapshot.Lines[0].Number != 1 || snapshot.Lines[0].Text != "first rule" || snapshot.Lines[1].Number != 4 || snapshot.Lines[1].Text != "fourth rule" {
		t.Fatalf("a gap between shown line numbers must survive the snapshot: %+v", snapshot.Lines)
	}
}
```

**Verify（红态）**：本步结束后累计补丁块数 = **2**（K_red = 2）。先把本计划回放到只含这 2 块（在 `/tmp` 副本树上；在执行器 worktree 里则是直接跑下面命令），再跑六个回归测试：

```bash
python3 /tmp/memory-plans-gen/replay.py --plan <本计划绝对路径> --tree <副本树绝对路径> --upto-block 2
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory \
  -run '^TestMemoryRecallCitationAliasMatch$|^TestMemoryRecallGlobalSummaryManifestKeyMatchesCitationAndRead$|^TestMemoryRecallGlobalPendingNoteManifestKeyMatchesCitation$|^TestMemoryRecallNormalizeFoldsDotDotInsideRoots$|^TestMemoryRecallReadFileBudgetNotePrefixIsSkipped$|^TestMemoryRecallReadFileKeepsPrefixedLineNumbers$' \
  -count=1 -v > /tmp/p605-red.log 2>&1; echo "exit=$?"
grep -c '^--- FAIL: TestMemoryRecall' /tmp/p605-red.log; grep -c '^--- PASS: TestMemoryRecall' /tmp/p605-red.log; grep -c 'no tests to run' /tmp/p605-red.log
```

**预期（实测原文见 `## 评审记录`）**：不是编译失败、不是 `no tests to run`：`exit=1`、`^--- FAIL: TestMemoryRecall` 计数 = **6**、`^--- PASS: TestMemoryRecall` 计数 = **0**、`no tests to run` 计数 = 0。六个测试各自的失败断言关键字：

- `TestMemoryRecallCitationAliasMatch`：`alias citation must match: ...`（`global/memory_summary.md` 归一到 `global|memory_summary.md`，匹配不上原样键 `global|global/memory_summary.md`）。
- `TestMemoryRecallGlobalSummaryManifestKeyMatchesCitationAndRead`：`global manifest entry keyed wrong: ...`（`Path: "global/memory_summary.md"` 而非 `memory_summary.md`）。
- `TestMemoryRecallGlobalPendingNoteManifestKeyMatchesCitation`：`global pending note keyed wrong: ...`（`Path: "global/extensions/..."`）。
- `TestMemoryRecallNormalizeFoldsDotDotInsideRoots`：`NormalizeMemoryPath("sub/../MEMORY.md") ok=false, want true`。
- `TestMemoryRecallReadFileBudgetNotePrefixIsSkipped`：`recalled = 0, want the one read memory file: []`。
- `TestMemoryRecallReadFileKeepsPrefixedLineNumbers`：`a gap between shown line numbers must survive the snapshot: ...`（旧代码按 `start+i` 编造出 2）。

若红态出现的是编译失败、或某个测试意外 PASS、或上面关键字对不上 → STOP 2（说明基线与审计复现不符，不要改测试去迁就代码）。

### Step 2: `pathClean` 折叠 `..` 并修正 `NormalizeMemoryPath` 的过期注释（F04 后半）

本步 3 个 EDIT 块（都在 `pkg/memory/recall.go`）：加 `"path"` import、修注释、换 `pathClean` 实现。

<!-- EDIT pkg/memory/recall.go -->
Find:
```go
	"encoding/json"
	"fmt"
	"path/filepath"
```
Replace:
```go
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
```

<!-- EDIT pkg/memory/recall.go -->
Find:
```go
// `projects/<key>/...` alias for the session's own project. `./`, backslash
// and duplicate-slash forms are cleaned; case is preserved and `global/` is
// kept. A path resolving to something a memory root carries but is not a
```
Replace:
```go
// `projects/<key>/...` alias for the session's own project. `./`, `..`,
// backslash and duplicate-slash forms are cleaned the way the filesystem
// resolves them; case is preserved, and `global/`-prefixed input resolves to
// the bare path under the global scope (ScopeGlobal), never a path that keeps
// the prefix. A path resolving to something a memory root carries but is not a
```

<!-- EDIT pkg/memory/recall.go -->
Find:
```go
// pathClean normalizes a slash path: `.` segments, `./` prefixes and
// duplicate slashes collapse; case is preserved.
func pathClean(p string) string {
	segments := strings.Split(p, "/")
	out := make([]string, 0, len(segments))
	for _, segment := range segments {
		switch segment {
		case "", ".":
			continue
		default:
			out = append(out, segment)
		}
	}
	return strings.Join(out, "/")
}
```
Replace:
```go
// pathClean normalizes a slash path the way the filesystem resolves it: `.`
// and `..` segments fold, duplicate slashes and a trailing slash collapse,
// case is preserved. A leading `..` (a path that escapes the root) survives
// for the caller's own bounds check to refuse.
func pathClean(p string) string {
	if p == "" {
		return ""
	}
	return path.Clean(p)
}
```

**Verify**：`gofmt -l pkg/memory/recall.go` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory` exit 0；跑 Step 2 焦点命令（见 `## Commands you will need`）：`^--- PASS: TestMemoryRecall` 计数 = **2**（`TestMemoryRecallNormalizeFoldsDotDotInsideRoots` 与既有 `TestMemoryRecallNormalizerAliases` 全绿，后者 34 个子用例仍全过）、`no tests to run` 计数 = 0、exit 0。此刻其余 5 个新增/修正测试仍红（F01 与 read_file 解析还没改），**不要**在此时跑整包 `./pkg/memory`（会红，属预期）；若 `TestMemoryRecallNormalizerAliases` 有子用例变红 → STOP 3（`path.Clean` 改变了某个既有别名语义，先报告）。

### Step 3: `collectManifests` 按归一化键记账并校验 scope（F01）

本步 4 个 EDIT 块（都在 `pkg/memory/recall.go`）：签名加 `projectKey`（含注释）、`collectSession` 传参、循环头归一化、`RecalledEntry` 的 `Scope`/`Path` 改用归一结果。块序为：签名 → 调用点 → 循环头 → 字面量两行（`Find` 在各自之前的块应用后仍精确 1 次）。

<!-- EDIT pkg/memory/recall.go -->
Find:
```go
// collectManifests reads the session's frozen instruction manifests and turns
// every entry into an injected-recall record. The manifest row's updated_at is
// the freeze instant — when the content entered context.
func (c *RecallCollector) collectManifests(ctx context.Context, node sessionNode) ([]recalledSeed, error) {
```
Replace:
```go
// collectManifests reads the session's frozen instruction manifests and turns
// every entry into an injected-recall record. The manifest row's updated_at is
// the freeze instant — when the content entered context. Each entry's path is
// normalized through the same alias map citations and tool reads use, so a
// manifest row written under `global/` addressing and a citation written in
// any other alias are one key; a row whose path resolves to a different scope
// than the one it declares is skipped rather than booked to the wrong ledger.
func (c *RecallCollector) collectManifests(ctx context.Context, node sessionNode, projectKey string) ([]recalledSeed, error) {
```

<!-- EDIT pkg/memory/recall.go -->
Find:
```go
	records, err := c.collectManifests(ctx, node)
```
Replace:
```go
	records, err := c.collectManifests(ctx, node, projectKey)
```

<!-- EDIT pkg/memory/recall.go -->
Find:
```go
		for _, entry := range manifest.Entries {
			scope := entry.Scope
			path := entry.Path
			if scope == "" || path == "" {
				continue
			}
```
Replace:
```go
		for _, entry := range manifest.Entries {
			normScope, normPath, ok := NormalizeMemoryPath(c.roots, projectKey, entry.Path)
			if !ok || string(normScope) != entry.Scope {
				continue
			}
```

<!-- EDIT pkg/memory/recall.go -->
Find:
```go
				entry: RecalledEntry{
					Scope:  scope,
					Path:   path,
					Kind:   entry.Kind,
```
Replace:
```go
				entry: RecalledEntry{
					Scope:  string(normScope),
					Path:   normPath,
					Kind:   entry.Kind,
```

**Verify**：`gofmt -l pkg/memory/recall.go` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory` exit 0；跑 Step 3 焦点命令：`^--- PASS: TestMemoryRecall` 计数 = **5**（`TestMemoryRecallCitationAliasMatch`、`TestMemoryRecallGlobalSummaryManifestKeyMatchesCitationAndRead`、`TestMemoryRecallGlobalPendingNoteManifestKeyMatchesCitation`、既有 `TestMemoryRecallCollectInstruction`、既有 `TestMemoryRecallCitationUsesLaterSearchWindow`）、`no tests to run` 计数 = 0、exit 0。此刻 2 个 read_file 测试仍红（Step 4 才修），**不要**在此时跑整包；若既有 `TestMemoryRecallCollectInstruction` 或 `TestMemoryRecallCitationUsesLaterSearchWindow` 变红 → STOP 3（归一化改变了项目条目的键语义，先报告）。

### Step 4: `parseNumberedLines` 跳过前导注记并保留真实行号 + `recordFileRead` 用真实行号建快照（F04 前半）

本步 2 个 EDIT 块（都在 `pkg/memory/recall.go`）：先换 `parseNumberedLines`（新签名 `([]RecallSnapshotLine, bool)`，调用点只有 `recordFileRead` 一处），再换 `recordFileRead` 的调用与快照构造。**不改 `seed` 签名**（`seed` 留给兄弟计划 618 / 630）；`parseNumberedLines` 在 `pkg/memory` 外无调用点（Step 0 已核对）。

<!-- EDIT pkg/memory/recall.go -->
Find:
```go
// parseNumberedLines reads a read_file result's leading `NN| text` lines and
// returns their absolute numbers. Anything past the first non-numbered line
// (a budget note, a refusal) is not file content.
func parseNumberedLines(result string) (int, []string, bool) {
	var lines []string
	start := 0
	for _, line := range strings.Split(result, "\n") {
		numberText, text, ok := strings.Cut(line, "|")
		number, err := strconv.Atoi(strings.TrimSpace(numberText))
		if !ok || err != nil || number < 1 {
			break
		}
		if start == 0 {
			start = number
		}
		lines = append(lines, text)
	}
	if start == 0 {
		return 0, nil, false
	}
	return start, lines, true
}
```
Replace:
```go
// parseNumberedLines reads a read_file result's `NN|text` lines and returns
// them with the absolute file numbers their own prefixes carry. The tool may
// put a note line IN FRONT of the content (a budget cut, a skill path repair)
// and a note or refusal after it: leading lines that are not numbered content
// are skipped, and the first non-numbered line after content ends the block.
// Numbers come from the prefix, never from a running counter, so a gap in what
// was shown stays a gap.
func parseNumberedLines(result string) ([]RecallSnapshotLine, bool) {
	var lines []RecallSnapshotLine
	for _, line := range strings.Split(result, "\n") {
		numberText, text, ok := strings.Cut(line, "|")
		number, err := strconv.Atoi(strings.TrimSpace(numberText))
		if !ok || err != nil || number < 1 {
			if len(lines) == 0 {
				continue
			}
			break
		}
		lines = append(lines, RecallSnapshotLine{Number: number, Text: text})
	}
	if len(lines) == 0 {
		return nil, false
	}
	return lines, true
}
```

<!-- EDIT pkg/memory/recall.go -->
Find:
```go
	start, lines, parsed := parseNumberedLines(result)
	if !parsed {
		return nil
	}
	return []recalledSeed{c.seed(node, agent, scope, path, RecallSourceRead, at, lines, start)}
```
Replace:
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

**Verify**：`gofmt -l pkg/memory/recall.go pkg/memory/recall_test.go` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory` exit 0；跑六个回归测试命令：`^--- PASS: TestMemoryRecall` 计数 = **6**、`^--- FAIL:` 计数 = 0、`no tests to run` 计数 = 0、exit 0；再跑整包 `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -count=1` → `ok`（既有 `TestMemoryRecallCollectReadFile` 的末尾-note 夹具也须仍绿）。若整包失败点落在本计划未改的文件 → STOP 8（原样上报）。

## Test plan

新增/修正的测试（都在 `pkg/memory/recall_test.go`，测试名不与既有 `TestMemoryRecall*` 重复，Step 0 已 grep 计数 0）：

- `TestMemoryRecallCitationAliasMatch`（**修正既有伪夹具**）：夹具改为真实 writer 产物 `Scope: "global", Path: "global/memory_summary.md"`；覆盖 F01 的「引用全局寻址匹配注入条目」，断言 `Cited==1`、`Available`、`CitedPercent==100`。缺陷回归：未修时必红。
- `TestMemoryRecallGlobalSummaryManifestKeyMatchesCitationAndRead`：**真实 writer** `readSummaryWithManifest(globalRoot, ScopeGlobal, globalSummaryBudgets())` 生成 manifest → `freezeManifest`；断言 recalled 恰 1 条且 `Scope=="global"`、`Path=="memory_summary.md"`、`Kind=="summary"`、`Source=="injected"`；两条引用（`global/memory_summary.md` 1-2 与绝对 global 路径 1-1）都匹配且 `Available`、`RecalledID` 指向该条；`Counts{Recalled:1, Cited:1, CitedPercent:100}`；再冻结一条声明 `Scope: "global"` 但路径为项目相对的 `MEMORY.md` 的 manifest 行（`gs-mismatch|` variant）重新 `Collect`，断言 `len(recall.Recalled) == 1`（跨作用域 manifest 行被跳过，失败消息 `cross-scope manifest entry must be skipped: %+v`）；再追加 `memories_read("global/memory_summary.md")` 后 recalled 仍 1 条、Source 仍 `injected`、快照并集为 3 行（1/2/3 且第 3 行来自读窗口）。覆盖正常路径 + F01 缺陷回归 + 同文件不裂键 + 快照并集 + scope-agreement 守卫。
- `TestMemoryRecallGlobalPendingNoteManifestKeyMatchesCitation`：**真实 writer** `renderPendingNotesSectionWithManifest(roots, projectKey, false)` 写全局 pending note（磁盘上先建 `global/extensions/ad_hoc/notes/n1.md`）→ manifest entry 必须是 `Scope=="global", Path=="global/extensions/ad_hoc/notes/n1.md"`；引用 `global/extensions/ad_hoc/notes/n1.md` 后 recalled 1 条（`Scope=="global"`, `Path=="extensions/ad_hoc/notes/n1.md"`, `Kind=="note"`）、`Cited==1` 且 `Available`。覆盖 F01 的第二类注入条目（note）。
- `TestMemoryRecallNormalizeFoldsDotDotInsideRoots`：表驱动 7 例 + 子测试：`sub/../MEMORY.md`、`<project>/sub/../MEMORY.md`、`extensions/../MEMORY.md`、`<base>/projects/<key>/sub/../MEMORY.md` → 都归一为 `(project, MEMORY.md, ok=true)`；`../MEMORY.md`、`a/../../b`、`extensions/../../global/MEMORY.md` → `ok=false`。覆盖 F04 的 `..` 漏采与同文件拆键 + 越界拒绝边界；参照既有 `TestMemoryRecallNormalizerAliases`（`:239`）的表驱动形状。
- `TestMemoryRecallReadFileBudgetNotePrefixIsSkipped`：`read_file` 结果用真实前缀 `note: this read was shortened to the 25000-token budget ...\n\n1|rule alpha\n2|rule beta|with pipe` → recalled 1 条（project `MEMORY.md`，`Source=="read"`）、`Snapshot.StartLine==1`、两行行号 1/2 且文本分别为 `rule alpha` 与 `rule beta|with pipe`（行内 `|` 保留不截断，只钉 Snapshot 不依赖 `excerptOf` 形态）。覆盖 F04 预算前缀缺陷回归 + 行内 `|` 边界。
- `TestMemoryRecallReadFileKeepsPrefixedLineNumbers`：结果 `1|first rule\n4|fourth rule` → 快照行号为 1 与 4（中间跳号绝不被 `start+i` 填成 2），文本对应。覆盖行号来源缺陷回归。

回归范围：`./pkg/memory` 整包（含 `TestMemoryRecallNormalizerAliases` 34 条、`TestMemoryRecallCollectReadFile` 末尾-note 旧夹具、`TestMemoryRecallCollectInstruction`、`TestMemoryRecallCitationUsesLaterSearchWindow`、`TestMemoryRecallManifestExcerptComesFromSnapshot` 等）；可选的 `./pkg/architecture`（fan-out 只数 `pkg/...` import，本计划只加 stdlib `path`，预计不变）。预期全部 `ok`。

## Done criteria

- [ ] `gofmt -l pkg/memory/recall.go pkg/memory/recall_test.go` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory` exit 0。
- [ ] 六个回归测试：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run '^TestMemoryRecallCitationAliasMatch$|^TestMemoryRecallGlobalSummaryManifestKeyMatchesCitationAndRead$|^TestMemoryRecallGlobalPendingNoteManifestKeyMatchesCitation$|^TestMemoryRecallNormalizeFoldsDotDotInsideRoots$|^TestMemoryRecallReadFileBudgetNotePrefixIsSkipped$|^TestMemoryRecallReadFileKeepsPrefixedLineNumbers$' -count=1 -v > /tmp/p605-done.log 2>&1; echo "exit=$?"` → `exit=0`、`grep -c '^--- PASS: TestMemoryRecall' /tmp/p605-done.log` = **6**、`grep -c 'no tests to run' /tmp/p605-done.log` = 0。
- [ ] 整包：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -count=1` → `ok`。
- [ ] 代码形状（grep 计数必须实跑等于给定期望）：`grep -c 'c.collectManifests(ctx, node, projectKey)' pkg/memory/recall.go` = 1；`grep -c 'func (c \*RecallCollector) collectManifests(ctx context.Context, node sessionNode, projectKey string)' pkg/memory/recall.go` = 1；`grep -c 'NormalizeMemoryPath(c.roots, projectKey, entry.Path)' pkg/memory/recall.go` = 1；`grep -c 'return path.Clean(p)' pkg/memory/recall.go` = 1；`grep -c 'func parseNumberedLines(result string) (\[\]RecallSnapshotLine, bool)' pkg/memory/recall.go` = 1；`grep -c 'seed.entry.Snapshot = snapshotFromNumbered(numbered)' pkg/memory/recall.go` = 1；`grep -c 'is preserved and' pkg/memory/recall.go` = 0（过期注释「case is preserved and `global/` is kept」已改成真实约定；改前该串为 1）；`grep -c 'func (c \*RecallCollector) seed(' pkg/memory/recall.go` = 1 且其签名行仍为 `func (c *RecallCollector) seed(node sessionNode, agent string, scope ScopeKind, path, source string, at int64, contentLines []string, contentStart int) recalledSeed {`（`seed` 签名未变）；`grep -c 'func mergeRecalled(' pkg/memory/recall.go` = 1 且 `grep -c 'func (c \*RecallCollector) recordShellGrep(' pkg/memory/recall.go` = 1 且 `grep -c 'func (c \*RecallCollector) recordMemoryRead(' pkg/memory/recall.go` = 1（兄弟计划负责的函数未碰）；`grep -c 'func unionSnapshots(' pkg/memory/recall.go` = 1；`grep -c 'cross-scope manifest entry must be skipped' pkg/memory/recall_test.go` = 1（scope-agreement 守卫的反例测试在位）。
- [ ] `git status --porcelain -- pkg/memory/recall.go pkg/memory/recall_test.go` 只列出这两个文件（改动文件集 ⊆ {`pkg/memory/recall.go`, `pkg/memory/recall_test.go`}；若树带着基线树未提交的 Excerpt 修复，它也只在这两个文件里，属预期）。**这一条是任何树（含共享树）都跑的路径限定判据。**
- [ ] **仅当在独立 worktree（或只含本计划与基线 Excerpt 两文件改动的树）里执行时**，才跑下面两条全仓 diff 判据：`git diff --name-only` 里**没有** Scope 外的文件；`git diff --stat -- . ':(exclude)pkg/memory/recall.go' ':(exclude)pkg/memory/recall_test.go'` 为空。**共享树含他人未提交改动时不跑这两条全仓 diff 判据**（会列出兄弟文件而假红，不算失败），只看上一条路径限定的 `git status --porcelain -- pkg/memory/recall.go pkg/memory/recall_test.go`。
- [ ] 无 SQL 字面量改动：`git diff -U0 -- pkg/memory/recall.go | grep -c -i 'SQL\|sqlite'` = 0（本计划不需要再生 `pkg/architecture/testdata/sqlite_sql_snapshot.json`）。
- [ ] 提交（如派发方要求提交）：Conventional Commit + `git commit -s` + `Executed-by:` footer，`scripts/check-commit-message.sh` 通过；未 push、未 merge。

## STOP conditions

1. Step 0 的锚点/摘录与 `## Current state` 不符（**内容漂移**，不是行号移动）：`collectManifests` / `parseNumberedLines` / `pathClean` / `recordFileRead` / `collectSession` 的 `c.collectManifests(ctx, node)` 行 / `NormalizeMemoryPath` 注释里的 `global/` is kept 句 / `TestMemoryRecallCitationAliasMatch` 的 `Path: "memory_summary.md"` 行有任一不是逐字摘录的样子——停止并报告（`excerptOf` 单/多行两版均允许，本计划不依赖它）。
2. Step 1 红态不是「6 个测试全部断言红」：出现编译失败、出现 `no tests to run`、或某个新增/修正测试意外 PASS、或失败关键字与期望列表不符——说明基线与审计复现不符，停止并附完整输出，不要改测试去迁就代码。
3. Step 2 / Step 3 的焦点命令里既有回归测试（`TestMemoryRecallNormalizerAliases` / `TestMemoryRecallCollectInstruction` / `TestMemoryRecallCitationUsesLaterSearchWindow`）变红，或 PASS 计数不等于期望值——停止并附输出，不要放宽既有断言。
4. `parseNumberedLines` 的新签名导致 `pkg/memory` 之外的包或测试编译失败（Step 0 已核对本仓无其他调用点；若出现，说明有兄弟计划的改动已经落地并依赖旧签名）——停止并报告，不要跨界改别的文件或加兼容包装。
5. 需要修改 Out of scope 文件才能实现（例如要改 `instruction.go` 的 manifest writer、`files.go` 的 `isMemoryFile`、`pkg/tool/file_tools.go`、`seed` 签名，或要给 `fb_session_prompt_state` 加迁移/改写旧行）——停止并报告，不要擅自扩 Scope。
6. 架构门禁 `fanOutBudgets` / 分层 / SQL 快照因本计划变红，或要求超出本计划契约的 schema 迁移——停止并报告，不抬预算、不加例外、不改快照。
7. 同一 Verify 修正一次后第二次仍失败——停止并附两次完整输出。
8. 全量 `./pkg/memory` 失败点落在本计划改动的文件之外（例如 peer 计划的文件）——原样上报，不修、不回退、不绕过。

## Maintenance notes

- **非功能权衡**：`collectManifests` 每条 manifest entry 多做一次 `NormalizeMemoryPath`（纯字符串运算，无 I/O、无 SQL；manifest 条数受注入预算上限约束，每次 `Collect` 一次遍历）——可忽略。`parseNumberedLines` 由单遍改单遍，复杂度不变。无新增 goroutine、连接、文件句柄；无等待/超时/取消路径；不写库。
- **向后兼容/数据**：不迁移、不改写已持久化的 manifest 行；旧行（`global/...`）在读取时归一后与工具读/引用一致，立即修复存量会话的 `cited` 与 `recalled` 计数。若某条 manifest 行的声明 `Scope` 与其 `Path` 归一的 scope 不一致（畸形行），该条被跳过而不是串账——这是有意收紧，属于已定死契约。
- **跨平台**：`path.Clean` 是 slash 语义，`resolveMemoryPath` 在绝对路径分支用 `filepath.ToSlash` 后比较；Windows 盘符走 `absoluteMemoryPath`，不经过 `path.Clean` 的相对分支。`pathClean("")` 保留返回 `""`（避免 `path.Clean` 返回 `"."` 改变 `relSlash` 的空值语义）。
- **reviewer 必查点**：① `collectManifests` 的 `string(normScope) != entry.Scope` 守卫在位，且 `TestMemoryRecallGlobalSummaryManifestKeyMatchesCitationAndRead` 里的跨作用域 manifest 反例断言（`cross-scope manifest entry must be skipped`）在跑——删掉守卫这一条会红（复核方法：在 `/tmp` 副本树把守卫改成 `if !ok {`，六测里该测试必须变红）；② `seed` 签名未变、`recordFileRead` 内替换 `seed.entry.Snapshot` 用的是 `snapshotFromNumbered`（真实行号）而非 `snapshotFromLines`；③ `parseNumberedLines` 用 `strings.Cut(line, "|")` 的首列做行号、`|` 后文本原样保留，前导非编号行跳过、正文后非编号行停止；④ 没有碰 `mergeRecalled` / `recordShellGrep` / `recordMemoryRead` / `unionSnapshots` / grep helper（兄弟计划 618 / 627 / 630 各自负责）；⑤ 没有回退多行 `excerptOf`。
- **刻意延后**：`collectManifests` 仍按原样读取 `fb_session_prompt_state` 的 manifest 行并 `json.Unmarshal`，没有对 `Gaps`/`Sections` 做任何新校验（不在本计划契约）；`pathClean` 不处理 Windows 反斜杠（`resolveMemoryPath` 已先 `ReplaceAll("\\", "/")`）；绝对路径含 `..` 且跨出所属 scope 根（如 `<globalRoot>/../global/MEMORY.md`）仍被 `isMemoryFile` 拒绝，属既有保守行为、非本计划引入。
- **回滚**：`git revert` 本提交即可；无数据迁移、无 schema 变化、无持久化格式变化。

## 评审记录

### 起草 dry-run 自验（作者实跑）

全部在 `/tmp` 隔离树完成（主检出零写入）：

- **基线树**：`/private/tmp/memory-plans-gen/base/w1-src`（= 主树工作区，含 Excerpt 多行未提交修复）；自建树的配方：`python3 /tmp/memory-plans-gen/mktree.py /tmp/memory-plans-gen/scratch/<name> --from-tree /private/tmp/memory-plans-gen/base/w1-src --go`（stdout 为 `/private/tmp/...` 真实路径）。做红态与分步验证的树是 `scratch/a605` 与 `scratch/d605`，做绿态/全量/变异验证的是 `scratch/b605`，做「最终发布块逐字一致」复核的是 `scratch/c605`（从基线全量回放）与 `scratch/old605`（`git show 7d193fea:` 两文件版本，验证无 Excerpt 修复树的回放）。
- **完整回放命令**：`python3 /tmp/memory-plans-gen/replay.py --plan <计划绝对路径> --tree /private/tmp/memory-plans-gen/scratch/c605` → `OK 605-recall-path-manifest-readfile.md: edits=11 new_files=0 files=pkg/memory/recall.go,pkg/memory/recall_test.go`；`--list-blocks` 列出 11 块（1–2 测试，3–5 `pathClean`/import/注释，6–9 `collectManifests`，10–11 `parseNumberedLines`/`recordFileRead`）。`cmp` 复核 `scratch/c605` 与 `scratch/b605` 两个文件逐字节相同、`diff -rq pkg` 无输出；对 `scratch/old605`（`7d193fea` 版两文件）同一命令也输出 `edits=11` 且 `gofmt -l` 无输出（两版文件都能精确回放）。
- **红态验证**（`scratch/a605`，`--upto-block 2` → `OK ... edits=2 ... files=pkg/memory/recall_test.go`，本步累计块数 K_red = 2）：
  `FOREBRAIN_HOME="$(mktemp -d)" GOTMPDIR="$PWD/.gotmp" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run '^TestMemoryRecallCitationAliasMatch$|^TestMemoryRecallGlobalSummaryManifestKeyMatchesCitationAndRead$|^TestMemoryRecallGlobalPendingNoteManifestKeyMatchesCitation$|^TestMemoryRecallNormalizeFoldsDotDotInsideRoots$|^TestMemoryRecallReadFileBudgetNotePrefixIsSkipped$|^TestMemoryRecallReadFileKeepsPrefixedLineNumbers$' -count=1 -v > /tmp/p605-red.log 2>&1`
  → `exit=1`、`^--- FAIL: TestMemoryRecall` 计数 **6**、`^--- PASS: TestMemoryRecall` 计数 **0**、`no tests to run` 计数 **0**（非编译失败）。六条失败断言原文（`recall_test.go` 行号为该树实测）：
  - `recall_test.go:954: alias citation must match: &{Recalled:[{ID:r1 Scope:global Path:global/memory_summary.md Kind:summary Source:injected FirstSeen:{At:2026-12-28T07:19:03Z SessionID:s-main Agent:main} Tokens:0 Excerpt:global rule Snapshot:0x...}] Cited:[] Counts:{Recalled:1 Cited:0 CitedPercent:0} Sessions:[{ID:s-main Role:main Name:}]}`
  - `recall_test.go:1138: global manifest entry keyed wrong: {ID:r1 Scope:global Path:global/memory_summary.md Kind:summary Source:injected ... Tokens:8 Excerpt:global rule one ...}`
  - `recall_test.go:1211: global pending note keyed wrong: {ID:r1 Scope:global Path:global/extensions/ad_hoc/notes/n1.md Kind:note Source:injected ... Tokens:4 Excerpt:global note rule ...}`
  - `recall_test.go:1250: NormalizeMemoryPath("sub/../MEMORY.md") ok=false, want true`（另有 `absolute dot-dot inside root` 同句、`extensions/../MEMORY.md = (project, extensions/../MEMORY.md), want (project, MEMORY.md)`、`NormalizeMemoryPath("extensions/../../global/MEMORY.md") ok=true, want false` 等子测试失败；`../MEMORY.md` 与 `a/../../b` 两条拒绝用例红/绿两态都过）
  - `recall_test.go:1285: recalled = 0, want the one read memory file: []`
  - `recall_test.go:1329: a gap between shown line numbers must survive the snapshot: [{Number:1 Text:first rule} {Number:2 Text:fourth rule}]`
- **分步中间态验证**（`scratch/d605`）：到第 5 块（`pathClean` 步）跑 Step 2 焦点命令 → `step2-exit=0`、`^--- PASS: TestMemoryRecall` 计数 **2**（`TestMemoryRecallNormalizeFoldsDotDotInsideRoots` + `TestMemoryRecallNormalizerAliases` 34 条子用例全过）、FAIL 0、`no tests to run` 0；把第 6–9 块（`collectManifests` 步）续应用到同一树后跑 Step 3 焦点命令 → `step3-exit=0`、`^--- PASS: TestMemoryRecall` 计数 **5**（alias + 全局摘要 + 全局 note + `TestMemoryRecallCollectInstruction` + `TestMemoryRecallCitationUsesLaterSearchWindow`）、FAIL 0、`no tests to run` 0；两次 `gofmt -l pkg/memory/recall.go pkg/memory/recall_test.go` 均无输出。
- **绿态验证**（`scratch/b605`，全量回放 11 块之后）：
  - `gofmt -l pkg/memory/recall.go pkg/memory/recall_test.go` → 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory` → `vet-exit=0`。
  - 六个回归测试同一命令 → `exit=0`、`^--- PASS: TestMemoryRecall` 计数 **6**（`TestMemoryRecallCitationAliasMatch`、`TestMemoryRecallGlobalSummaryManifestKeyMatchesCitationAndRead`、`TestMemoryRecallGlobalPendingNoteManifestKeyMatchesCitation`、`TestMemoryRecallNormalizeFoldsDotDotInsideRoots`、`TestMemoryRecallReadFileBudgetNotePrefixIsSkipped`、`TestMemoryRecallReadFileKeepsPrefixedLineNumbers`）、`^--- FAIL` 0、`no tests to run` 0。
  - 全包：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -count=1` → `ok github.com/forebrain-harness/forebrain-harness/pkg/memory 16.333s`（首次 15.851s，两跑均 `ok`；含既有 `TestMemoryRecallCollectReadFile` 末尾-note 夹具、`TestMemoryRecallNormalizerAliases` 34 条、`TestMemoryRecallManifestExcerptComesFromSnapshot`）。
  - 架构门禁：把主检出 `pkg/gateway/dist/.` 拷进本树的 `pkg/gateway/dist/`（之前只有 `.gitkeep` 时 `TestWebBuildLoadsNoExternalAsset` 报 `no documents were read under .../pkg/gateway/dist`，同一失败在公共基线树复跑相同，确认属环境性）后，`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` → `ok github.com/forebrain-harness/forebrain-harness/pkg/architecture 4.342s`（整包全绿；其中与计划相关的四条 `TestFanOutOnlyShrinks` / `TestLayer3PackagesDoNotImportEachOther` / `TestFileNamesHaveAtMostTwoUnderscores` / `TestSQLiteStatementsUnchanged` 也在拷 `dist` 之前单独 `-run` 跑过，四条全 PASS）。
  - SQL 快照：`go run ./scripts/sqlite-sql-snapshot -out /tmp/p605-snapshot.json` → `wrote 295 statements to /tmp/p605-snapshot.json`；`cmp -s /tmp/p605-snapshot.json pkg/architecture/testdata/sqlite_sql_snapshot.json` → 相同（`SNAPSHOT-SAME`），确认本计划未改 SQL 字面量。
- **反证（mutation，在 `scratch/b605` 改、跑完 `cp` 恢复；恢复后 `cmp` 与 fresh 回放树 `scratch/c605` 逐字节相同，再跑六测全绿）**：
  1. 把 `collectManifests` 退回原样键（`NormalizeMemoryPath(...)` 块换回旧的空值守卫，并把 `Scope:  string(normScope),` / `Path:   normPath,` 换回 `Scope:  entry.Scope,` / `Path:   entry.Path,`）→ `exit=1`，**3 条**预期红：`TestMemoryRecallCitationAliasMatch`（`alias citation must match: ... Cited:[]`）、`TestMemoryRecallGlobalSummaryManifestKeyMatchesCitationAndRead`（`global manifest entry keyed wrong`）、`TestMemoryRecallGlobalPendingNoteManifestKeyMatchesCitation`（`global pending note keyed wrong`）；其余 3 条 PASS。
  2. 把 `pathClean` 换回旧手写段循环实现（并删掉 `"path"` import 以保编译）→ `exit=1`，**1 条**红：`TestMemoryRecallNormalizeFoldsDotDotInsideRoots`（`NormalizeMemoryPath("sub/../MEMORY.md") ok=false, want true` 等）；其余 5 条 PASS。
  3. 把 `parseNumberedLines` 的「前导非编号行 `continue`」改回 `break` → `exit=1`，**1 条**红：`TestMemoryRecallReadFileBudgetNotePrefixIsSkipped`（`recalled = 0, want the one read memory file: []`）；其余 5 条 PASS。
  4. 删掉 `seed.entry.Snapshot = snapshotFromNumbered(numbered)`（退回 `seed` 的 `start+i` 编号）→ `exit=1`，**1 条**红：`TestMemoryRecallReadFileKeepsPrefixedLineNumbers`（`a gap between shown line numbers must survive the snapshot: [{Number:1 Text:first rule} {Number:2 Text:fourth rule}]`）；其余 5 条 PASS。
- **测试片段三问自检**：① helper 签名实读（`recall_test.go:20/51/60/70/82/89/95/799` 与 `instruction.go:40/465/637`、`scope.go:43/148`、`backend.go:609/614` 均逐字取自基线树；新测试未新增任何 import，只复用文件既有 `os`/`filepath`/`json`/`strings`）；② 触发前置是真的：全局摘要用 `os.WriteFile(SummaryPath(globalRoot), ...)` + 真实 `readSummaryWithManifest`（红态首跑时因为漏了 `os.MkdirAll(globalRoot.MemoryRoot, 0o755)` 报 `open .../memories/global/memory_summary.md: no such file or directory`，已补并重跑确认是断言红），全局 pending note 先在 `globalRoot.MemoryRoot/extensions/ad_hoc/notes/n1.md` 落盘再由真实 `renderPendingNotesSectionWithManifest` 产 manifest，`read_file` 夹具按 `file_tools.go:264`（note 在前）与 `:1007`（`NN|text` 无空格）的真实输出形状构造；③ 没有 stub/默认值顶掉被测对象：`newRecallFixture` 用真状态库 + 真 `ResolveRootsForAgent(t.TempDir())` + 真 `freezeManifest`/`appendStoredMessage`，无并发、无网络、无真实模型。
- **未跑及原因**：`./...` 全仓其余包未跑（本计划只改 `pkg/memory` 两文件，且改动不涉及任何导出签名——`parseNumberedLines` 是包内私有函数，Step 0 已核对全仓无第二调用点）；未跑 Windows / Linux 真机（只用 `path.Clean` 的 slash 语义与 `filepath.ToSlash`，无平台分支改动）；真实模型会话不适用（纯收集器内部修复，无模型可见文本变化）；主控预检进一步去掉了测试中对 `Excerpt` 的冗余断言（其上方 `Snapshot.Lines` 精确断言已覆盖），使计划完全不依赖未提交 Excerpt 修复，并在含/不含该修复两棵树上独立复跑红绿（见下节）。

### 主控预检调整（送冷读评审前）

- 调整内容：去掉 `TestMemoryRecallReadFileBudgetNotePrefixIsSkipped` 末尾两行冗余 `Excerpt` 断言（同测试前段 `Snapshot.Lines` 已精确断言两行行号 1/2 与完整文本含 `|`），同步更新 Drift check、Test plan、STOP 1 的 `excerptOf` 依赖说明。块数不变（K_total=11、K_red=2）。
- 调整原因：消除对主树未提交 Excerpt 修复的测试依赖，使从 `7d193fea` 切出的干净 worktree（无未提交改动）与含该修复的工作树都能直接执行、不因环境差异误触发 STOP。
- 主控独立复跑结果：在「含 Excerpt 修复基线树」与「纯 `git show 7d193fea` 两文件树」两棵隔离 `/tmp` 树上用 `check_plan.py` 实测：前缀 2 块回放均为 6 条断言红（`rc=1`、无 build failed、无 no tests to run），全量回放均为 6 条精确测试 PASS（`gofmt` 空）。

### 修订记录（第 1 轮评审后）

独立冷读第 1 轮结论 **REVISE（1 MAJOR + 2 MINOR）**，三条全部收到本版；`--list-blocks` 仍为 **11 块**（前 2 块为测试），**K_total = 11、K_red = 2** 不变，未新增补丁块。

- **CR605-01（MAJOR：`string(normScope) != entry.Scope` 守卫无测试覆盖）**：在**块 2 的 Replace 文本内部**（`Find` 不变）、`TestMemoryRecallGlobalSummaryManifestKeyMatchesCitationAndRead` 的首次 `Counts` 断言之后、`// A later memories_read` 注释之前插入跨作用域反例：另用 `freezeManifest` 在 `s-main` freeze 一个 variant 为 `"gs-mismatch|"+projectKey` 的 manifest，entry 为 `Scope: string(ScopeGlobal), Path: "MEMORY.md", Kind: RecallKindFile, Source: RecallSourceInjected` 并带非空 `Snapshot{StartLine: 1, Lines: [{Number: 1, Text: "project registry"}]}`（声明 global 但路径归一为 project scope）；重新 `Collect` 后断言 `len(recall.Recalled) == 1`，失败消息 `cross-scope manifest entry must be skipped: %+v`。同步更新：Owner decisions ① 注明该守卫有专属反例断言；Test plan 该测试条目补上此断言；Maintenance notes reviewer 必查点 ① 说明删掉守卫此测试必须变红；Done criteria 代码形状加 `grep -c 'cross-scope manifest entry must be skipped' pkg/memory/recall_test.go` = 1（另把 `grep -c 'if !ok || string(normScope) != entry.Scope {' pkg/memory/recall.go` = 1 并入核对，两树实测均为 1）。
  - 守卫 mutation 复证（在回放树副本把 `if !ok || string(normScope) != entry.Scope {` 改成 `if !ok {`）：六测 `exit=1`、**恰 1 条 FAIL**——`TestMemoryRecallGlobalSummaryManifestKeyMatchesCitationAndRead`，失败原文 `recall_test.go:1164: cross-scope manifest entry must be skipped: [{ID:r1 Scope:global Path:memory_summary.md Kind:summary Source:injected ... Tokens:8 Excerpt:global rule one ...} {ID:r2 Scope:project Path:MEMORY.md Kind:file Source:injected ... Excerpt:project registry ...}]`；其余 5 条 PASS。恢复后六测 PASS=6、`go vet` exit 0。
  - 红态关键字不变：`--upto-block 2` 仍精确 6 FAIL，`TestMemoryRecallGlobalSummaryManifestKeyMatchesCitationAndRead` 仍先失败于 `global manifest entry keyed wrong`（新断言在其后，红态不改变失败信息）。
- **CR605-02（MINOR：Done criteria 无路径限定 `git diff` 在共享树假红）**：Done criteria 拆成两条——路径限定 `git status --porcelain -- pkg/memory/recall.go pkg/memory/recall_test.go` 为**任何树（含共享树）都跑**的判据；`git diff --name-only` 与 `git diff --stat -- . ':(exclude)pkg/memory/recall.go' ':(exclude)pkg/memory/recall_test.go'` 两条前置改为「**仅当在独立 worktree（或只含本计划与基线 Excerpt 两文件改动的树）里执行时**」，并明写「**共享树含他人未提交改动时不跑这两条全仓 diff 判据**（会列出兄弟文件而假红，不算失败），只看路径限定的 `git status --porcelain -- ...`」。
- **CR605-03（MINOR：`TestMemoryRecallNormalizerAliases` 子用例数 36 实为 34）**：逐处把指该测试子用例数的 `36` 改为 `34`（共 7 处：排除竞争解释、`Current state` 该 helper 行、`Commands you will need` 的 Step 2 注释、Step 2 Verify、Test plan 回归范围、起草 dry-run 的中间态与全包两处）；其它无关数字未动（如 `pathClean` 的 `:336-350`）。
- **两棵基线树复跑（修订后最终发布块，均用 `mktree.py --from-tree <基线> --go` 自建副本树，跑完已删）**：
  - 树 A = 派生自 `/private/tmp/memory-plans-gen/base/w1-src`（含主树未提交 Excerpt 多行修复）：`--upto-block 2` → `OK ... edits=2 ... files=pkg/memory/recall_test.go`、`exit=1`、`^--- FAIL: TestMemoryRecall` = **6**、`^--- PASS: TestMemoryRecall` = **0**、`no tests to run` = 0、`build failed` = 0（六条关键字同上节：`alias citation must match` / `global manifest entry keyed wrong` / `global pending note keyed wrong` / `NormalizeMemoryPath("sub/../MEMORY.md") ok=false, want true` / `recalled = 0, want the one read memory file: []` / `a gap between shown line numbers must survive the snapshot: ...`）；全量回放 `edits=11` → 六测 `exit=0` PASS=**6** FAIL=0 NOTESTS=0、`gofmt -l pkg/memory/recall.go pkg/memory/recall_test.go` 空、`go vet -tags fts5 ./pkg/memory` exit 0、整包 `go test -tags fts5 ./pkg/memory -count=1` → `ok github.com/forebrain-harness/forebrain-harness/pkg/memory 17.944s`。
  - 树 B = 派生自 `/tmp/memory-plans-gen/base/pure-head-605`（纯 `7d193fea` 文件，旧单行 `excerptOf`）：`--upto-block 2` → `exit=1`、FAIL = **6**、PASS = **0**、`no tests to run` = 0、`build failed` = 0（同六条关键字）；全量回放 `edits=11` → 六测 `exit=0` PASS=**6** FAIL=0 NOTESTS=0、`gofmt -l` 空、整包 `ok github.com/forebrain-harness/forebrain-harness/pkg/memory 28.562s`。
  - 两树 Done criteria 代码形状 grep 计数逐条核对相等（含新增的 `cross-scope manifest entry must be skipped` = 1 与 `if !ok || string(normScope) != entry.Scope {` = 1）。

（后续冷读评审记录由 reviewer/advisor 追加）

### 独立冷读评审闭环记录（第 1 轮 REVISE → 修订后闭环 APPROVE）

- **最终 Verdict**：**APPROVE**（原独立评审员 `qoqo/Kimi-K3.2-Flash` 闭环复核；CR605-01、CR605-02、CR605-03 均 **CLOSED**）。full review round = 1；主控机械验收 `check_plan.py` 在两基线（含/不含 Excerpt 未提交修复）均 PASS。
- **CR605-01 CLOSED**：跨 scope manifest 跳过分支已有真实反例测试（`gs-mismatch|` variant `ScopeGlobal` + `Path:"MEMORY.md"`，断言 `Recalled==1`、失败消息 `cross-scope manifest entry must be skipped`）；评审亲做删守卫 mutation → 恰 1 红该测试，恢复 `cmp` 一致；`--upto-block 2` 红态仍精确 6 FAIL；含 Excerpt 修复与纯 `7d193fea` 两棵树上全量回放六测 PASS=6、整包 `./pkg/memory` 全绿（29.2s / 17.6s）。
- **CR605-02 CLOSED**：路径限定 `git status` 与仅限独立 worktree 的全仓 `git diff` 拆开写清，共享树不跑全仓 diff 判据，假红消除。
- **CR605-03 CLOSED**：指子用例数的 7 处 `36` 全改为 `34`，残留 `36` 仅为 `pathClean` 行号引用（`:336-350`），无误指。Done 新增 `cross-scope manifest entry must be skipped` grep 两树实测=1，STOP 闭合。

## 执行记录（2026-12-29）

- **评审**：reviewer 在该 worktree 亲跑全部 Done 判据 → **APPROVE**（0 修订轮）。`gofmt` 空、`go vet ./pkg/memory` 0；六条回归 `exit=0` / 6 PASS / 0 FAIL；整包 `ok 5.591s`；11 项代码形状 grep 与期望逐一相同（`is preserved and` = 0、`path.Clean` / `parseNumberedLines` 新签名各 1、`seed(` 签名未变、兄弟函数未碰）；`git diff -U0` 零 SQL 字面量；改动文件集恰为两个 in-scope 文件。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-605-recall-path`（分支同名），提交 `d2a44615`（`fix(memory): normalize manifest keys and parse read_file budget notes`）。
- **收口**：`git merge --ff-only` 落 dev `d2a44615`（未 push）；worktree 与同名分支已删。
- **一处 reviewer 修正（非源码）**：执行器写的 footer `Executed-by: Qoder/Qoder@max` 违反「照抄 UI footer 模型显示名」的项目约定，reviewer 用 `git commit --amend` 改为 `qkey/deepseek-flash@max` 并过 `scripts/check-commit-message.sh`。
